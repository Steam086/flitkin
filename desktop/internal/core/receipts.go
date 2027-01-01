package core

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/hex"
	"io"
	"net"
	"sync"
	"time"

	"flitkin/internal/diag"
)

const (
	receiptQueryWait = 10 * time.Second
)

type savedReceipt struct {
	token [16]byte
	reply []byte
	until time.Time
}

type savedReceipts struct {
	sync.Mutex
	rows map[string][]savedReceipt
}

func (s *savedReceipts) clear(pin string) {
	s.Lock()
	defer s.Unlock()
	delete(s.rows, pin)
}

func (s *savedReceipts) answer(ctx context.Context, c net.Conn, pin string) error {
	var key [48]byte
	if _, err := io.ReadFull(c, key[:]); err != nil {
		return atStage("receipt_query_read", err)
	}
	s.Lock()
	reply := []byte{0}
	for _, r := range s.rows[pin] {
		if time.Now().Before(r.until) && bytes.Equal(r.token[:], key[:16]) && bytes.Equal(r.reply[1:33], key[16:]) {
			reply = r.reply
			break
		}
	}
	s.Unlock()
	detail := diag.Detail{Stage: "receipt_query", Reason: "query_miss", PeerRef: diag.Peer(pin)}
	if reply[0] == 1 {
		detail.Reason, detail.Published = "query_hit", true
	}
	if _, err := c.Write(reply); err != nil {
		detail.Stage = "receipt_query_write"
		return &transferFailure{public: err, detail: detail}
	}
	diag.FromContext(ctx).Info(diag.Receipt, detail)
	return nil
}

func (s *savedReceipts) confirm(c net.Conn, pin string, token *[16]byte, digest [32]byte, name string) error {
	reply := binary.BigEndian.AppendUint16(append([]byte{1}, digest[:]...), uint16(len(name)))
	reply = append(reply, name...)
	if token != nil {
		s.Lock()
		if s.rows == nil {
			s.rows = make(map[string][]savedReceipt)
		}
		rows := s.rows[pin]
		if len(rows) >= 16 {
			rows = rows[1:]
		}
		s.rows[pin] = append(rows, savedReceipt{*token, reply, time.Now().Add(2 * time.Minute)})
		s.Unlock()
	}
	c.SetWriteDeadline(time.Now().Add(10 * time.Second))
	_, err := c.Write(reply)
	if err != nil {
		return &transferFailure{public: err, detail: diag.Detail{Stage: "receipt_write", Reason: "receipt_lost", Published: true}}
	}
	return nil
}

func (d *desktop) recoverReceipt(ctx context.Context, p device, token [16]byte, r receipt) (receipt, error) {
	ctx, cancel := context.WithTimeout(ctx, receiptQueryWait)
	defer cancel()
	start := time.Now()
	c, err := d.fileChannel(ctx, p)
	if err != nil {
		return r, transferProblem("receipt_query", "query_connect", errReceipt, err)
	}
	defer c.Close()
	if !batchWire(c) {
		return r, transferProblem("receipt_query", "query_unsupported", errReceipt, nil)
	}
	digest, _ := hex.DecodeString(r.digest)
	frame := []byte{offerReceipt, 0, 0}
	frame = append(frame, token[:]...)
	if _, err = c.Write(append(frame, digest...)); err != nil {
		return r, transferProblem("receipt_query", "query_write", errReceipt, err)
	}
	r.recovered = true
	return readReceipt(c, digest, r, start)
}

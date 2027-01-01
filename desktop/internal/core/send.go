package core

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"time"

	"flitkin/internal/api"
	"flitkin/internal/diag"
	fileops "flitkin/internal/files"
	"flitkin/internal/i18n"
)

const (
	fileOfferWait = time.Minute
	approvalGrace = 15 * time.Second
	transferStall = 45 * time.Second
)

type receipt struct {
	name      string
	size      int64
	digest    string
	elapsed   time.Duration
	recovered bool
}

type progress func(sent, total int64)

func (d *desktop) send(ctx context.Context, p device, path string, update progress, selected func(string), batch *outgoing) (receipt, error) {
	var empty receipt
	original, err := fileops.Snapshot(path)
	if err != nil {
		return empty, err
	}
	if !original.Mode().IsRegular() {
		return empty, errors.New(i18n.Wire("file.regularOnly"))
	}
	file, err := os.Open(path)
	if err != nil {
		return empty, err
	}
	defer file.Close()
	start, err := fileops.SourceInfo(file)
	if err != nil || !start.Mode().IsRegular() || !fileops.SameSource(original, start) {
		return empty, transferProblem("source_stat", "source_changed", api.Fail("FILE_CHANGED", i18n.Wire("file.changed")), err)
	}
	if batch != nil && len(batch.sources) > 0 && !fileops.SameSource(batch.sources[batch.index], start) {
		return empty, transferProblem("source_stat", "source_changed", api.Fail("FILE_CHANGED", i18n.Wire("file.changed")), err)
	}
	header, err := fileops.Metadata(filepath.Base(path), start.Size())
	if err != nil {
		return empty, err
	}
	header, err = batch.encode(header)
	if err != nil {
		return empty, err
	}
	var c *channel
	if batch != nil {
		c = batch.stream
	}
	if c == nil {
		c, err = d.fileChannel(ctx, p)
		if err != nil {
			return empty, err
		}
	}
	current, err := d.readPair(p.Pin)
	if err != nil || ctx.Err() != nil || current.expired() || current.Expires != p.Expires ||
		(c.overlay && current.Policy == "") || (!c.overlay && current.Policy == "tail") {
		c.Close()
		if batch != nil {
			batch.stream = nil
		}
		return empty, api.Fail("ACCESS_REVOKED", i18n.Wire("job.revoked"))
	}
	retain := false
	defer func() {
		if !retain {
			c.Close()
		}
	}()
	via := i18n.Wire("route.lan")
	if c.overlay {
		via = "Tailscale"
	}
	if selected != nil {
		selected(via)
	}
	var done func(bool)
	if !c.overlay && !p.isComputer() {
		done = d.lanSend(p.Pin)
	}
	result, err := d.uploadOffer(ctx, p, c, file, start, header, update, false)
	if done != nil {
		done(err == nil)
	}
	if batch != nil && batchWire(c) && err == nil && !result.recovered && batch.index+1 < len(batch.headers) {
		batch.stream, retain = c, true
	} else if batch != nil {
		batch.stream = nil
	}
	return result, err
}

var errReceipt = errors.New(i18n.Wire("transfer.noReceipt"))

func upload(c net.Conn, file *os.File, start os.FileInfo, header []byte, update progress) (receipt, error) {
	return uploadStream(c, file, start, header, update, false)
}

// A lost receipt permits a read-only lookup. Never replay the payload.
func (d *desktop) uploadOffer(ctx context.Context, p device, c *channel, file *os.File, start os.FileInfo, header []byte, update progress, folder bool) (receipt, error) {
	if !batchWire(c) {
		return uploadStreamContext(ctx, c, file, start, header, update, folder)
	}
	var token [16]byte
	rand.Read(token[:])
	header = append(header, token[:]...)
	r, err := uploadStreamContext(ctx, c, file, start, header, update, folder || start.Size() >= api.ResumeMin)
	if !errors.Is(err, errReceipt) || r.digest == "" || ctx.Err() != nil {
		return r, err
	}
	c.Close()
	task := diag.FromContext(ctx)
	task.Warn(diag.Receipt, err, diag.Detail{PeerRef: diag.Peer(p.Pin)})
	r, err = d.recoverReceipt(ctx, p, token, r)
	detail := diag.Detail{Stage: "receipt_query", TimeoutMS: int(receiptQueryWait.Milliseconds()), PeerRef: diag.Peer(p.Pin)}
	if err != nil {
		task.Warn(diag.Receipt, err, detail)
	} else {
		detail.Reason, detail.Published = "recovered", true
		task.Info(diag.Receipt, detail)
	}
	return r, err
}

func uploadStream(c net.Conn, file *os.File, start os.FileInfo, header []byte, update progress, resume bool) (receipt, error) {
	return uploadStreamContext(context.Background(), c, file, start, header, update, resume)
}

func uploadStreamContext(ctx context.Context, c net.Conn, file *os.File, start os.FileInfo, header []byte, update progress, resume bool) (receipt, error) {
	var empty receipt
	renew := func() { c.SetDeadline(time.Now().Add(transferStall)) }
	renew()
	if _, err := c.Write(header); err != nil {
		return empty, atStage("offer_write", err)
	}
	c.SetReadDeadline(time.Now().Add(fileOfferWait + approvalGrace))
	var reply [1]byte
	if _, err := io.ReadFull(c, reply[:]); err != nil {
		return empty, atStage("approval_read", err)
	}
	switch reply[0] {
	case 1:
	case declined:
		return empty, approvalFailure(reply[0], errors.New(i18n.Wire("transfer.declined")))
	case receiverBusy:
		return empty, approvalFailure(reply[0], errors.New(i18n.Wire("transfer.busy")))
	case timedOut:
		return empty, approvalFailure(reply[0], errors.New(i18n.Wire("transfer.timeout")))
	default:
		return empty, approvalFailure(reply[0], errors.New(i18n.Wire("transfer.create")))
	}
	renew()
	started := time.Now()
	var skip int64
	if resume {
		if err := binary.Read(c, binary.BigEndian, &skip); err != nil || skip < 0 || skip > start.Size() {
			return empty, transferProblem("resume_read", "", errManifest, err)
		}
	}
	if update != nil {
		update(skip, start.Size())
	}
	hash, proof, err := prefixHash(checkedReader{ctx, file}, skip, batchWire(c))
	if err != nil {
		return empty, atStage("source_read", err)
	}
	if skip > 0 && batchWire(c) {
		c.SetDeadline(time.Now().Add(15 * time.Minute))
		if _, err = c.Write(proof); err != nil {
			return empty, atStage("resume_write", err)
		}
		if _, err = io.ReadFull(c, reply[:]); err != nil {
			return empty, atStage("resume_read", err)
		}
		switch reply[0] {
		case 1:
		case 0:
			return empty, transferProblem("resume_read", "digest_mismatch", api.Fail("FILE_CHANGED", i18n.Wire("transfer.resumeMismatch")), nil)
		default:
			return empty, errManifest
		}
	}
	last := started
	sent := skip
	err = readAhead(file, start.Size()-skip, func(block []byte) error {
		renew()
		if _, err := c.Write(block); err != nil {
			return atStage("payload_write", i18n.Error("transfer.interrupted", err))
		}
		hash.Write(block)
		sent += int64(len(block))
		if update != nil && (sent == start.Size() || time.Since(last) >= 200*time.Millisecond) {
			update(sent, start.Size())
			last = time.Now()
		}
		return nil
	})
	if err != nil {
		return empty, atStage("source_read", err)
	}
	end, err := fileops.SourceInfo(file)
	if err != nil || !fileops.SameSource(start, end) {
		return empty, transferProblem("source_stat", "source_changed", api.Fail("FILE_CHANGED", i18n.Wire("transfer.changed")), err)
	}
	renew()
	digest := hash.Sum(nil)
	if resume {
		c.SetReadDeadline(time.Now().Add(15 * time.Minute))
	}
	empty = receipt{size: start.Size(), digest: fmt.Sprintf("%x", digest), elapsed: time.Since(started)}
	if _, err = c.Write(digest); err != nil {
		return empty, transferProblem("digest_write", "receipt_lost", errReceipt, err)
	}
	return readReceipt(c, digest, empty, time.Now())
}

func readReceipt(c net.Conn, digest []byte, empty receipt, started time.Time) (receipt, error) {
	stage := "receipt_read"
	if empty.recovered {
		stage = "receipt_query"
	}
	var reply [1]byte
	if _, err := io.ReadFull(c, reply[:]); err != nil {
		return empty, transferProblem(stage, "receipt_lost", errReceipt, err)
	}
	switch reply[0] {
	case 1:
	case 0:
		if empty.recovered {
			return empty, transferProblem(stage, "query_miss", errReceipt, nil)
		}
		return empty, transferProblem(stage, "receipt_rejected", errReceipt, nil)
	default:
		return empty, transferProblem(stage, "receipt_invalid", errReceipt, nil)
	}
	var result [34]byte
	if _, err := io.ReadFull(c, result[:]); err != nil {
		return empty, transferProblem(stage, "receipt_lost", errReceipt, err)
	}
	if !bytes.Equal(result[:32], digest) {
		return empty, transferProblem(stage, "digest_mismatch", errReceipt, nil)
	}
	n := binary.BigEndian.Uint16(result[32:])
	if n == 0 || n > 255 {
		return empty, transferProblem(stage, "receipt_invalid", errReceipt, nil)
	}
	actual := make([]byte, n)
	if _, err := io.ReadFull(c, actual); err != nil {
		return empty, transferProblem(stage, "receipt_lost", errReceipt, err)
	}
	if fileops.ValidateName(string(actual), 255) != nil {
		return empty, transferProblem(stage, "receipt_invalid", errReceipt, nil)
	}
	empty.name = string(actual)
	empty.elapsed += time.Since(started)
	return empty, nil
}

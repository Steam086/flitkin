package core

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"io"
	"os"
	"time"

	"flitkin/internal/api"
	"flitkin/internal/files"
	"flitkin/internal/i18n"
)

const (
	offerFile byte = iota + 1
	offerBatch
	offerReceipt
	offerText
	offerPNG
	declined     byte = 3
	timedOut     byte = 4
	receiverBusy byte = 5
)

type outgoing struct {
	stream  *channel
	sources []os.FileInfo
	id      [16]byte
	headers [][]byte
	index   int
}

func (o *outgoing) encode(header []byte) ([]byte, error) {
	if o == nil || len(o.headers) == 1 {
		return fileOffer(header), nil
	}
	if !bytes.Equal(o.headers[o.index], header) {
		return nil, errors.New(i18n.Wire("file.reselect"))
	}
	b := []byte{offerBatch, 0, 0}
	b = binary.BigEndian.AppendUint32(b, uint32(len(o.headers)))
	b = binary.BigEndian.AppendUint32(b, uint32(o.index))
	b = append(b, o.id[:]...)
	if o.index != 0 {
		return append(b, header...), nil
	}
	for _, h := range o.headers {
		b = append(b, h...)
	}
	return b, nil
}

func newOutgoing(n int) *outgoing {
	o := &outgoing{headers: make([][]byte, n)}
	rand.Read(o.id[:])
	return o
}

type manifest struct {
	feedback     *inboxRun
	id           [16]byte
	index, count int
	items        []api.OfferedFile
	until        time.Time
}

var errManifest = errors.New(i18n.Wire("manifest.invalid"))

func fileOffer(entry []byte) []byte { return append([]byte{offerFile, 0, 0}, entry...) }

func readOfferKind(r io.Reader) (byte, error) {
	var h [3]byte
	if _, err := io.ReadFull(r, h[:]); err != nil {
		return 0, err
	}
	n := int(binary.BigEndian.Uint16(h[1:]))
	if h[0] < offerFile || h[0] > offerPNG || n > 1024 {
		return 0, errManifest
	}
	if n != 0 {
		b := make([]byte, n)
		if _, err := io.ReadFull(r, b); err != nil {
			return 0, err
		}
		var ext controlFrame
		if err := ext.readTLVs(b); err != nil {
			return 0, errManifest
		}
	}
	return h[0], nil
}

func readManifest(r io.Reader, kind byte) (*manifest, error) {
	m := &manifest{count: 1}
	n := 1
	if kind != offerFile && kind != offerBatch {
		return nil, errManifest
	}
	var hdr [10]byte
	if kind == offerBatch {
		if _, err := io.ReadFull(r, hdr[:8]); err != nil {
			return nil, err
		}
		m.count = int(binary.BigEndian.Uint32(hdr[:]))
		m.index = int(binary.BigEndian.Uint32(hdr[4:]))
		if m.count < 2 || m.count > api.MaxBatchFiles || m.index >= m.count {
			return nil, errManifest
		}
		if _, err := io.ReadFull(r, m.id[:]); err != nil {
			return nil, err
		}
		if m.index == 0 {
			n = m.count
		}
	}
	for i := 0; i < n; i++ {
		if _, err := io.ReadFull(r, hdr[:]); err != nil {
			return nil, err
		}
		length, size := binary.BigEndian.Uint16(hdr[:]), int64(binary.BigEndian.Uint64(hdr[2:]))
		if length == 0 || length > files.MaxNameBytes || size < 0 || size > files.MaxFileBytes {
			return nil, errManifest
		}
		name := make([]byte, length)
		if _, err := io.ReadFull(r, name); err != nil {
			return nil, err
		}
		if err := files.ValidateName(string(name), files.MaxNameBytes); err != nil {
			return nil, err
		}
		m.items = append(m.items, api.OfferedFile{Name: string(name), Size: size})
	}
	return m, nil
}

const needsApproval byte = 0

// Consume each continuation once, before opening the file.
func (r *requests) authorize(ctx context.Context, p device, m *manifest) byte {
	if ctx.Err() != nil || p.expired() {
		return declined
	}
	if m.index == 0 {
		if p.Expires != 0 {
			return needsApproval
		}
		return 1
	}
	r.Lock()
	defer r.Unlock()
	prev := r.next[p.Pin]
	if prev == nil || prev.id != m.id || prev.index+1 != m.index || prev.count != m.count ||
		!time.Now().Before(prev.until) || prev.items[m.index] != m.items[0] {
		return declined
	}
	delete(r.next, p.Pin)
	m.items = prev.items
	m.feedback = prev.feedback
	return 1
}

func (r *requests) advance(ctx context.Context, p device, m *manifest) {
	if m.index+1 >= m.count {
		return
	}
	r.Lock()
	defer r.Unlock()
	if ctx.Err() != nil || p.expired() {
		return
	}
	if r.next == nil {
		r.next = make(map[string]*manifest)
	}
	now := time.Now()
	ttl := time.Minute
	if p.Expires != 0 {
		ttl = min(ttl, time.UnixMilli(p.Expires).Sub(now))
	}
	m.until = now.Add(ttl)
	r.next[p.Pin] = m
}

func (r *requests) awaitingContinuation() bool {
	r.Lock()
	defer r.Unlock()
	now := time.Now()
	for pin, prev := range r.next {
		if !now.Before(prev.until) {
			delete(r.next, pin)
		}
	}
	return len(r.next) != 0
}

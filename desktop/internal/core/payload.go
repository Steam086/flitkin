package core

import (
	"bufio"
	"crypto/sha256"
	"hash"
	"io"
	"net"
	"sync"
	"time"

	"flitkin/internal/api"
	"flitkin/internal/diag"
)

const payloadBlock = 256 << 10

type payloadBuffer [payloadBlock]byte

var payloadPool = sync.Pool{New: func() any { return new(payloadBuffer) }}

func readAhead(src io.Reader, size int64, consume func([]byte) error) error {
	buf := payloadPool.Get().(*payloadBuffer)
	defer payloadPool.Put(buf)
	if size < api.ResumeMin {
		for size > 0 {
			b := buf[:min(size, payloadBlock)]
			if _, err := io.ReadFull(src, b); err != nil {
				return err
			}
			if err := consume(b); err != nil {
				return err
			}
			size -= int64(len(b))
		}
		return nil
	}
	other := payloadPool.Get().(*payloadBuffer)
	defer payloadPool.Put(other)
	type chunk struct {
		data []byte
		err  error
	}
	ready := make(chan chunk)
	stop := make(chan struct{})
	done := make(chan struct{})
	go func(a, b *payloadBuffer) {
		defer diag.Catch()
		defer close(done)
		defer close(ready)
		for size > 0 {
			block := a[:min(size, payloadBlock)]
			_, err := io.ReadFull(src, block)
			select {
			case ready <- chunk{block, err}:
			case <-stop:
				return
			}
			if err != nil {
				return
			}
			size -= int64(len(block))
			a, b = b, a
		}
	}(buf, other)
	defer func() { close(stop); <-done }()
	for block := range ready {
		if block.err != nil {
			return block.err
		}
		if err := consume(block.data); err != nil {
			return err
		}
	}
	return nil
}

var diskWriters = sync.Pool{New: func() any { return bufio.NewWriterSize(io.Discard, payloadBlock) }}

// Only network interruptions allow resuming from a flushed prefix.
func readBody(c net.Conn, dst io.Writer, h hash.Hash, left int64, slowFirst bool, progress func(int64)) (int64, bool, error) {
	buf := payloadPool.Get().(*payloadBuffer)
	defer payloadPool.Put(buf)
	sink := dst
	var w *bufio.Writer
	if left >= payloadBlock {
		w = diskWriters.Get().(*bufio.Writer)
		w.Reset(dst)
		defer func() { w.Reset(io.Discard); diskWriters.Put(w) }()
		sink = w
	}
	var readErr error
	for left > 0 {
		timeout := transferStall
		if slowFirst {
			timeout = 15 * time.Minute
			slowFirst = false
		}
		c.SetReadDeadline(time.Now().Add(timeout))
		n, err := c.Read(buf[:min(left, payloadBlock)])
		if n > 0 {
			if _, e := sink.Write(buf[:n]); e != nil {
				return left, false, atStage("payload_write", e)
			}
			h.Write(buf[:n])
			left -= int64(n)
			progress(left)
		}
		if err != nil || n == 0 {
			readErr = err
			if readErr == nil {
				readErr = io.ErrNoProgress
			}
			break
		}
	}
	if w != nil {
		if err := w.Flush(); err != nil {
			return left, false, atStage("payload_write", err)
		}
	}
	return left, readErr != nil, atStage("payload_read", readErr)
}

const checkpoint = 4 << 20

func prefixHash(r io.Reader, n int64, extended bool) (hash.Hash, []byte, error) {
	h := sha256.New()
	if n == 0 {
		return h, nil, nil
	}
	b := payloadPool.Get().(*payloadBuffer)
	defer payloadPool.Put(b)
	var sums []byte
	var dst io.Writer = h
	block := sha256.New()
	if extended {
		sums = make([]byte, 0, ((n+checkpoint-1)/checkpoint)*sha256.Size)
		dst = io.MultiWriter(h, block)
	}
	for n > 0 {
		length := min(n, checkpoint)
		count, err := io.CopyBuffer(dst, io.LimitReader(r, length), b[:])
		if err != nil {
			return nil, nil, err
		}
		if count != length {
			return nil, nil, io.ErrUnexpectedEOF
		}
		if extended {
			sums = block.Sum(sums)
			block.Reset()
		}
		n -= length
	}
	return h, sums, nil
}

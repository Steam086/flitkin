package core

import (
	"context"
	"encoding/binary"
	"net"
	"time"

	"flitkin/internal/diag"
)

const treeQueueDepth = 8

type treeSender struct {
	c            net.Conn
	idle         *time.Timer
	frames, free chan []byte
	done         chan error
	sent         scanRequest
	allocated    int
}

func (w *treeSender) allocate() []byte {
	w.allocated++
	p := &processSlots
	p.Lock()
	p.stats.BufferBytes += treeFrame + 2
	p.stats.PeakBufferBytes = max(p.stats.PeakBufferBytes, p.stats.BufferBytes)
	p.Unlock()
	return make([]byte, 4, treeFrame+2)
}

func (w *treeSender) discard() {
	processSlots.Lock()
	processSlots.stats.BufferBytes -= w.allocated * (treeFrame + 2)
	processSlots.Unlock()
}

func (w *treeSender) write(ctx context.Context, frame []byte) error {
	w.c.SetWriteDeadline(time.Now().Add(treeStall))
	if err := w.sent.write(ctx, w.c, frame, int(binary.BigEndian.Uint16(frame[2:]))); err != nil {
		return err
	}
	w.idle.Reset(treeStall)
	return nil
}

func (w *treeSender) run(ctx context.Context, cancel context.CancelCauseFunc) {
	defer diag.Catch()
	for frame := range w.frames {
		if err := w.write(ctx, frame); err != nil {
			cancel(err)
			w.done <- err
			return
		}
		w.free <- frame[:4]
	}
	w.done <- nil
}

func (w *treeSender) send(ctx context.Context, cancel context.CancelCauseFunc, frame []byte, scan *scanRequest) ([]byte, error) {
	if w.frames == nil {
		if err := w.write(ctx, frame); err != nil {
			return nil, err
		}
		w.frames = make(chan []byte, treeQueueDepth)
		w.free = make(chan []byte, treeQueueDepth+1)
		w.done = make(chan error, 1)
		go w.run(ctx, cancel)
		return frame[:4], nil
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case w.frames <- frame:
	}
	if len(w.frames) == treeQueueDepth {
		start := time.Now()
		processSlots.Lock()
		processSlots.stats.QueueFull++
		processSlots.Unlock()
		defer func() { scan.QueueWaitNS += uint64(time.Since(start)) }()
		var batch [treeQueueDepth / 2][]byte
		for i := range batch {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case batch[i] = <-w.free:
			}
		}
		for _, b := range batch[1:] {
			w.free <- b
		}
		return batch[0], nil
	}
	select {
	case next := <-w.free:
		return next, nil
	default:
		return w.allocate(), nil
	}
}

func (w *treeSender) join(s *scanRequest) error {
	var err error
	if w.frames != nil {
		close(w.frames)
		err = <-w.done
	}
	a := &w.sent
	s.first = a.first
	s.Returned = a.Returned
	s.Frames = a.Frames
	s.WrittenBytes += a.WrittenBytes
	s.EncodedBytes += a.EncodedBytes
	s.WriteNS += a.WriteNS
	s.WriteErrors += a.WriteErrors
	if a.outcome != scanPending {
		s.outcome = a.outcome
	}
	return err
}

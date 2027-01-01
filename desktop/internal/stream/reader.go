package stream

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"time"

	"flitkin/internal/api"
	"flitkin/internal/diag"
)

const (
	Block      = 256 << 10
	inFlight   = 4
	cacheSlots = 96
)

type demand struct {
	ctx      context.Context
	off, end int64
	step     int
	result   chan []byte
}

type block struct {
	off  int64
	data []byte
}

func (s *Session) read(ctx context.Context, off, end int64, step int) []byte {
	d := demand{ctx: ctx, off: off, end: end, step: step, result: make(chan []byte, 1)}
	select {
	case <-ctx.Done():
		return nil
	case <-s.ctx.Done():
		return nil
	case s.requests <- d:
	}
	select {
	case <-ctx.Done():
		return nil
	case <-s.ctx.Done():
		return nil
	case body := <-d.result:
		return body
	}
}

const retryDelay = 150 * time.Millisecond

func (s *Session) retry(attempt int, stage string, err error) {
	s.task.Warn(diag.StreamRequest, err, diag.Detail{Stage: stage, Reason: "retry", Retries: attempt, RetryMS: attempt * int(retryDelay.Milliseconds())})
}

func (s *Session) provide() {
	var waiting []demand
	attempt := 0
	for {
		if len(waiting) == 0 {
			select {
			case <-s.ctx.Done():
				return
			case d := <-s.requests:
				waiting = append(waiting, d)
			}
		}
		if attempt != 0 {
			select {
			case <-s.ctx.Done():
				return
			case <-time.After(time.Duration(attempt) * retryDelay):
			}
		}
		waiting = active(waiting)
		if len(waiting) == 0 {
			continue
		}
		s.mu.Lock()
		s.status.State = api.PlayerConnecting
		if attempt > 0 {
			s.status.State = api.PlayerReconnecting
			s.outcome.Retries = attempt
		}
		s.mu.Unlock()
		conn, route, err := s.open(s.ctx)
		if err != nil {
			code := api.Code(err)
			if code == "REQUEST_FAILED" {
				var transport net.Error
				if attempt < 2 && s.ctx.Err() == nil && (errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) ||
					errors.As(err, &transport) && transport.Timeout()) {
					attempt++
					s.retry(attempt, "open", err)
					continue
				}
				code = "NETWORK_INTERRUPTED"
			}
			reason := "open_failed"
			switch code {
			case "FILE_CHANGED":
				reason = "source_changed"
			case "INVALID_STREAM":
				reason = "invalid_frame"
			case "ACCESS_LOST", "ACCESS_DENIED", "ACCESS_REVOKED":
				reason = "access_lost"
			}
			s.fail(code, "open", reason, err)
			return
		}
		s.mu.Lock()
		s.status.Route = route
		s.mu.Unlock()
		if attempt > 0 {
			s.task.Info(diag.StreamRequest, diag.Detail{Stage: "open", Reason: "reconnected", Retries: attempt})
		}
		// Each authenticated connection gets a fresh cache and request queue.
		p := &pipeline{conn: conn, responses: make(chan block, inFlight), order: make(chan block, inFlight), done: make(chan struct{})}
		err = p.run(s, &waiting)
		if s.ctx.Err() != nil {
			return
		}
		if errors.Is(err, errFrame) {
			s.fail("INVALID_STREAM", "read", "invalid_frame", err)
			return
		}
		if attempt >= 2 || len(s.slots) == 0 {
			s.fail("NETWORK_INTERRUPTED", "read", "read_failed", err)
			return
		}
		attempt++
		s.retry(attempt, "read", err)
	}
}

func active(queue []demand) []demand {
	keep := queue[:0]
	for _, d := range queue {
		if d.ctx.Err() == nil {
			keep = append(keep, d)
		}
	}
	clear(queue[len(keep):])
	return keep
}

var errFrame = errors.New("invalid stream frame")

type pipeline struct {
	conn             net.Conn
	order, responses chan block
	done             chan struct{}
	err              error
	cache            [cacheSlots]block
	next             int
	pending          []block
}

// Read even when idle, so a revoked grant cannot continue serving cached bytes.
func (p *pipeline) receive() {
	defer diag.Catch()
	defer close(p.done)
	defer p.conn.Close()
	var length [4]byte
	for {
		if _, p.err = io.ReadFull(p.conn, length[:]); p.err != nil {
			return
		}
		var b block
		select {
		case b = <-p.order:
		default:
			p.err = errFrame
			return
		}
		if binary.BigEndian.Uint32(length[:]) != uint32(len(b.data)) {
			p.err = errFrame
			return
		}
		if _, p.err = io.ReadFull(p.conn, b.data); p.err != nil {
			return
		}
		p.responses <- b
	}
}

func (p *pipeline) run(s *Session, waiting *[]demand) error {
	stop := context.AfterFunc(s.ctx, func() { p.conn.Close() })
	defer stop()
	p.conn.SetReadDeadline(time.Time{})
	go p.receive()
	defer func() { p.conn.Close(); <-p.done }()
	for {
		queue := active(*waiting)
		*waiting = queue
		for i := 0; i < len(queue); {
			d := queue[i]
			data, err := p.schedule(d, len(queue) == 1)
			if err != nil {
				return err
			}
			select {
			case <-p.done:
				return p.err
			default:
			}
			if data == nil {
				i++
				continue
			}
			d.result <- data
			queue = append(queue[:i], queue[i+1:]...)
			*waiting = queue
		}
		select {
		case <-s.ctx.Done():
			return s.ctx.Err()
		case <-p.done:
			return p.err
		case d := <-s.requests:
			*waiting = append(queue, d)
		case b := <-p.responses:
			p.pending[0] = block{}
			p.pending = p.pending[1:]
			deadline := time.Time{}
			if len(p.pending) > 0 {
				deadline = time.Now().Add(20 * time.Second)
			}
			p.conn.SetReadDeadline(deadline)
			p.cache[p.next] = b
			p.next = (p.next + 1) % len(p.cache)
		}
	}
}

// Only expand the window after the player has consumed consecutive blocks.
func (p *pipeline) schedule(d demand, readAhead bool) ([]byte, error) {
	depth := 1
	if readAhead && d.step > 0 {
		depth = 2
	}
	if readAhead && d.step >= 4 {
		depth = inFlight
	}
	var result []byte
	pos := d.off
	for i := 0; i < depth && pos < d.end; i++ {
		end := min(d.end, pos+Block)
		if d.step == 0 {
			end = min(end, pos+(64<<10))
		}
		var hit block
		for _, b := range p.cache {
			if len(b.data) == 0 {
				continue
			}
			if b.off <= pos && pos < b.off+int64(len(b.data)) {
				hit = b
				break
			}
			if b.off > pos {
				end = min(end, b.off)
			}
		}
		if hit.data != nil {
			if i == 0 {
				result = hit.data[pos-hit.off : min(d.end-hit.off, int64(len(hit.data)))]
			}
			pos = hit.off + int64(len(hit.data))
			continue
		}
		for _, b := range p.pending {
			if b.off <= pos && pos < b.off+int64(len(b.data)) {
				hit = b
				break
			}
			if b.off > pos {
				end = min(end, b.off)
			}
		}
		if hit.data != nil {
			pos = hit.off + int64(len(hit.data))
			continue
		}
		if len(p.pending) >= inFlight || d.ctx.Err() != nil {
			break
		}
		b := block{off: pos, data: make([]byte, end-pos)}
		if len(p.pending) == 0 {
			p.conn.SetReadDeadline(time.Now().Add(20 * time.Second))
		}
		p.pending = append(p.pending, b)
		p.order <- b
		var frame [12]byte
		binary.BigEndian.PutUint64(frame[:], uint64(pos))
		binary.BigEndian.PutUint32(frame[8:], uint32(len(b.data)))
		p.conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
		if _, err := p.conn.Write(frame[:]); err != nil {
			return nil, err
		}
		pos = end
	}
	return result, nil
}

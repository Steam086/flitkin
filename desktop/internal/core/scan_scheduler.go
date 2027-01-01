package core

import (
	"context"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"flitkin/internal/api"
)

const (
	scanCapacity       = 2
	maxStreams         = 8
	streamsPerPeer     = 2
	interactiveWaiters = 8
)

type scanWaiter struct {
	ready  chan struct{}
	stream bool
}

var processSlots = struct {
	sync.Mutex
	stats       api.SlotStats
	peers       map[string]int
	queue       []*scanWaiter
	interactive int
	contended   atomic.Bool
}{
	stats: api.SlotStats{StartedAt: time.Now().UTC(), Capacity: scanCapacity, SessionLimit: maxStreams},
	peers: make(map[string]int),
}

func (s *scanRequest) admitStream(pin string) bool {
	p := &processSlots
	p.Lock()
	defer p.Unlock()
	if p.stats.Sessions >= maxStreams || p.peers[pin] >= streamsPerPeer {
		s.outcome = scanRejected
		p.stats.SessionRejected++
		return false
	}
	p.peers[pin]++
	p.stats.Sessions++
	p.stats.PeakSessions = max(p.stats.PeakSessions, p.stats.Sessions)
	s.stream = true
	return true
}

func endStream(pin string) {
	p := &processSlots
	p.Lock()
	defer p.Unlock()
	p.stats.Sessions--
	if p.peers[pin]--; p.peers[pin] == 0 {
		delete(p.peers, pin)
	}
}

func trackWriter(delta int) {
	p := &processSlots
	p.Lock()
	p.stats.Writers += delta
	p.stats.PeakWriters = max(p.stats.PeakWriters, p.stats.Writers)
	p.Unlock()
}

func scanContended() bool { return processSlots.contended.Load() }

// A cancellation racing a slot handoff must return the slot.
func unqueue(i int) {
	p := &processSlots
	if !p.queue[i].stream {
		p.interactive--
	}
	p.queue = slices.Delete(p.queue, i, i+1)
	p.stats.Waiting--
	p.contended.Store(len(p.queue) > 0)
}

func (s *scanRequest) acquire(ctx context.Context) bool {
	if err := ctx.Err(); err != nil {
		s.fail(ctx, err)
		return false
	}
	p := &processSlots
	p.Lock()
	if p.stats.Active < scanCapacity {
		p.stats.Active++
		p.stats.Peak = max(p.stats.Peak, p.stats.Active)
	} else {
		if !s.stream && p.interactive >= interactiveWaiters {
			p.stats.Rejected++
			p.Unlock()
			s.outcome = scanRejected
			return false
		}
		w := &scanWaiter{ready: make(chan struct{}), stream: s.stream}
		if !s.stream {
			p.interactive++
		}
		p.queue = append(p.queue, w)
		p.stats.Waiting++
		p.stats.PeakWaiting = max(p.stats.PeakWaiting, p.stats.Waiting)
		p.contended.Store(true)
		start := time.Now()
		p.Unlock()
		select {
		case <-w.ready:
		case <-ctx.Done():
		}
		p.Lock()
		dt := uint64(time.Since(start))
		p.stats.WaitNS += dt
		s.SlotWaitNS += dt
		if err := ctx.Err(); err != nil {
			if context.Cause(ctx) == context.DeadlineExceeded {
				p.stats.Timeouts++
			}
			if i := slices.Index(p.queue, w); i >= 0 {
				unqueue(i)
			} else {
				handoffSlot()
			}
			p.Unlock()
			s.fail(ctx, err)
			return false
		}
	}
	p.stats.Acquired++
	if s.hadSlot {
		p.stats.Resumed++
	}
	s.hadSlot = true
	s.slot = time.Now()
	p.Unlock()
	return true
}

func handoffSlot() {
	p := &processSlots
	if len(p.queue) == 0 {
		p.stats.Active--
		return
	}
	w := p.queue[0]
	unqueue(0)
	close(w.ready)
}

func (s *scanRequest) release()   { s.returnSlot(false) }
func (s *scanRequest) yieldSlot() { s.returnSlot(true) }

func (s *scanRequest) returnSlot(yield bool) {
	dt := uint64(time.Since(s.slot))
	s.SlotNS += dt
	s.slot = time.Time{}
	p := &processSlots
	p.Lock()
	p.stats.HeldNS += dt
	if yield {
		p.stats.Yields++
	}
	handoffSlot()
	p.Unlock()
}

func (s *scanRequest) rotate(ctx context.Context) error {
	s.yieldSlot()
	if !s.acquire(ctx) {
		return ctx.Err()
	}
	return nil
}

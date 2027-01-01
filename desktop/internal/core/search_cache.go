package core

import (
	"context"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"flitkin/internal/api"
	"flitkin/internal/diag"
	"golang.org/x/text/cases"
)

const (
	searchBudget     = 192 << 20
	maxSearchIndexes = 8
)

type searchCache struct {
	mu      sync.Mutex
	entries []*searchLoad
	closed  bool
}

// A single writer appends rows. Readers take a shallow snapshot of the
// published prefix and never wait for another reader's ranking or IPC.
type searchLoad struct {
	view     searchIndex
	updated  chan struct{}
	stale    chan struct{}
	reason   error
	finished chan struct{}
	cancel   context.CancelFunc
	expiry   *time.Timer
	users    int
	literal  string
	err      error
	crossed  atomic.Bool
	expired  bool
}

func (i *searchIndex) sameScope(k *searchIndex) bool {
	return i.pin == k.pin && i.route == k.route && i.scope == k.scope && i.grant == k.grant && slices.Equal(i.roots, k.roots)
}

func (c *searchCache) acquire(r *remoteResolver, key searchIndex, trail []api.FolderItem, literal string) (*searchLoad, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return nil, errUnknown
	}
	if r.live != nil && r.live.refresh {
		r.live.refresh = false
		for n := len(c.entries) - 1; n >= 0; n-- {
			if c.entries[n].view.sameScope(&key) {
				c.retire(n, errRefreshSearch)
			}
		}
	}
	for n, l := range c.entries {
		// A legacy literal walk can stop early. Only an identical query may join it.
		if l.literal != "" && l.literal != literal {
			continue
		}
		if l.err == nil && l.view.sameScope(&key) && (l.updated != nil || time.Now().Before(l.view.until)) {
			l.users++
			copy(c.entries[1:n+1], c.entries[:n])
			c.entries[0] = l
			return l, nil
		}
	}
	// The scan belongs to all subscribers. The last one leaving cancels it.
	ctx, cancel := context.WithCancel(context.WithoutCancel(r.ctx))
	r.ctx = ctx
	l := &searchLoad{view: key, users: 1, updated: make(chan struct{}), finished: make(chan struct{}), stale: make(chan struct{}), cancel: cancel, literal: literal}
	c.entries = slices.Insert(c.entries, 0, l)
	go func() {
		defer diag.Catch()
		defer close(l.finished)
		defer cancel()
		err := c.scan(r, l, &key, trail, literal)
		c.mu.Lock()
		defer c.mu.Unlock()
		l.view = key
		l.err = err
		close(l.updated)
		l.updated = nil
		if !slices.Contains(c.entries, l) {
			return
		}
		l.literal = ""
		l.view.until = time.Now().Add(searchTTL)
		l.expiry = time.AfterFunc(searchTTL, c.expire)
		c.trim()
	}()
	return l, nil
}

func (c *searchCache) scan(r *remoteResolver, l *searchLoad, idx *searchIndex, trail []api.FolderItem, literal string) error {
	fold := cases.Fold()
	if literal != "" {
		found := 0
		_, err := r.walk(trail, false, func(m api.RemoteMatch) error {
			if err := idx.add(m, fold); err != nil {
				return err
			}
			if strings.Contains(idx.row(idx.count-1).name, literal) {
				found++
				if found > maxMatches {
					return errEnoughMatches
				}
			}
			return r.ctx.Err()
		})
		return err
	}

	// Decode the next frame while the previous one is normalized and scored.
	batches := make(chan []api.RemoteMatch, 2)
	free := make(chan []api.RemoteMatch, 3)
	for range cap(free) {
		free <- make([]api.RemoteMatch, 0, 128)
	}
	var err error
	go func() {
		defer diag.Catch()
		defer close(batches)
		var firstRoot string
		batch := <-free
		last := time.Now()
		_, err = r.walk(trail, false, func(m api.RemoteMatch) error {
			if firstRoot == "" {
				firstRoot = m.GrantID
			} else if firstRoot != m.GrantID && !l.crossed.Load() {
				l.crossed.Store(true)
			}
			batch = append(batch, m)
			if len(batch) == cap(batch) || time.Since(last) >= 80*time.Millisecond {
				batches <- batch
				batch = <-free
				last = time.Now()
			}
			return r.ctx.Err()
		})
		if len(batch) > 0 {
			batches <- batch
		}
	}()
	var limit error
	for batch := range batches {
		if limit == nil {
			for _, m := range batch {
				if limit = idx.add(m, fold); limit != nil {
					l.cancel()
					break
				}
			}
			c.mu.Lock()
			l.view = *idx
			close(l.updated)
			l.updated = make(chan struct{})
			c.mu.Unlock()
		}
		free <- batch[:0]
	}
	if limit != nil {
		return limit
	}
	if err == nil && l.crossed.Load() && r.roots != nil {
		err = r.validate(r.ctx, idx)
	}
	return err
}

func (c *searchCache) release(l *searchLoad) {
	c.mu.Lock()
	l.users--
	last := l.users == 0
	if last && (l.updated != nil || l.err != nil) {
		if n := slices.Index(c.entries, l); n >= 0 {
			c.retire(n, errRefreshSearch)
		}
	}
	if last {
		c.trim()
	}
	c.mu.Unlock()
	if last {
		<-l.finished
	}
}

func (c *searchCache) expire() {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := time.Now()
	for n := len(c.entries) - 1; n >= 0; n-- {
		l := c.entries[n]
		if l.updated == nil && !now.Before(l.view.until) {
			l.expired = true
			c.retire(n, errRefreshSearch)
		}
	}
}

func (c *searchCache) retire(n int, reason error) {
	l := c.entries[n]
	c.entries = slices.Delete(c.entries, n, n+1)
	if l.expiry != nil {
		l.expiry.Stop()
	}
	l.reason = reason
	close(l.stale)
	l.cancel()
}

func (i *searchIndex) weight() int {
	return i.bytes + (len(i.chunks)*chunkSize-i.count)*208
}

// Active searches already own their rows. Only idle indexes are evictable.
func (c *searchCache) trim() {
	bytes, count := 0, 0
	for _, l := range c.entries {
		if l.updated == nil {
			bytes += l.view.weight()
			count++
		}
	}
	for n := len(c.entries) - 1; n >= 0 && (bytes > searchBudget || count > maxSearchIndexes); n-- {
		l := c.entries[n]
		if l.users == 0 {
			bytes -= l.view.weight()
			count--
			c.retire(n, errRefreshSearch)
		}
	}
}

func (c *searchCache) invalidate(pin string) {
	c.invalidateWith(pin, errRefreshSearch)
}

func (c *searchCache) invalidateWith(pin string, reason error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for n := len(c.entries) - 1; n >= 0; n-- {
		if c.entries[n].view.pin == pin {
			c.retire(n, reason)
		}
	}
}

func (c *searchCache) close() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.closed = true
	for len(c.entries) > 0 {
		c.retire(len(c.entries)-1, errUnknown)
	}
}

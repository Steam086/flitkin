package core

import (
	"container/list"
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"flitkin/internal/api"
	"flitkin/internal/files"
)

const (
	directoryBudget      = 128 << 20
	directoryBuildBudget = 80 << 20
	directoryMaxBytes    = 40 << 20
	directoryMaxCount    = 4096
	directoryFresh       = 15 * time.Second
	maxDirectoryLoads    = 2*(streamDepth+1) + 16
	maxDirectoryWaiters  = 8
)

type directoryView struct {
	cache        *directoryCache
	rootID, path string
	ancestors    *directoryAncestor
	building     int
}
type metadataKey struct {
	rootID, rootPath, relative string
}
type directoryAncestor struct {
	parent *directoryAncestor
	info   os.FileInfo
}
type directoryVersion struct {
	ancestors  *directoryAncestor
	info       os.FileInfo
	change     time.Time
	generation uint32
	strong     bool
}

func (v directoryVersion) sameIdentity(w directoryVersion) bool {
	if v.info == nil || w.info == nil || !os.SameFile(v.info, w.info) {
		return false
	}
	for a, b := v.ancestors, w.ancestors; a != b; a, b = a.parent, b.parent {
		if a == nil || b == nil || !files.SameIdentity(a.info, b.info) {
			return false
		}
	}
	return true
}
func (v directoryVersion) same(w directoryVersion) bool {
	return v.sameIdentity(w) &&
		v.strong == w.strong && v.generation == w.generation && v.change.Equal(w.change) &&
		v.info.ModTime().Equal(w.info.ModTime()) && v.info.Mode() == w.info.Mode()
}

type directorySnapshot struct {
	key       metadataKey
	version   directoryVersion
	until     time.Time
	data      *directoryData
	element   *list.Element
	namesOnce sync.Once
	names     map[string]int32
	nameBytes int
}

type directoryLoad struct {
	version  directoryVersion
	done     chan struct{}
	waiters  int
	joinable bool
	started  time.Time
}

// Acquire pairs before cache.mu. Keep I/O and callbacks outside cache.mu.
type directoryCache struct {
	mu            sync.Mutex
	entries       map[metadataKey]*directorySnapshot
	loads         map[metadataKey]*directoryLoad
	lru           list.List
	totals        api.DirectoryCacheStats
	timer         *time.Timer
	closed        bool
	epoch         uint64
	bulkWindow    int
	budget, limit int
}

func (c *directoryCache) capacity() int {
	if c.budget != 0 {
		return c.budget
	}
	return directoryBudget
}
func (c *directoryCache) maxBytes() int {
	if c.limit != 0 {
		return c.limit
	}
	return directoryMaxBytes
}
func (c *directoryCache) stats() api.DirectoryCacheStats {
	c.mu.Lock()
	defer c.mu.Unlock()
	s := c.totals
	s.Budget = c.capacity()
	s.Misses = s.Lookups - s.Hits
	if s.Lookups != 0 {
		s.HitRatio = float64(s.Hits) / float64(s.Lookups)
	}
	return s
}

func (c *directoryCache) account(data *directoryData, delta, derived int) {
	if data.refs == 0 {
		c.totals.Bytes += data.bytes
	}
	data.refs += delta
	if data.refs == 0 {
		c.totals.Bytes -= data.bytes
	}
	c.totals.DerivedBytes += derived
	c.totals.Bytes += derived
}
func (c *directoryCache) sorted(idx *folderIndex, delta int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.account(idx.data, delta, delta*(idx.bytes-idx.data.bytes))
	c.trim()
}

func (c *directoryCache) remove(s *directorySnapshot, reason *uint64) {
	delete(c.entries, s.key)
	c.lru.Remove(s.element)
	if s.data != nil {
		c.totals.Directories--
		c.totals.Entries -= s.data.count
		if s.nameBytes != 0 {
			c.totals.NameIndices--
		}
		c.account(s.data, -1, -s.nameBytes)
	}
	c.totals.Bytes -= snapshotCost(s.key)
	*reason++
}
func snapshotCost(k metadataKey) int { return 1024 + len(k.relative) + len(k.rootPath) + len(k.rootID) }
func (c *directoryCache) trim() {
	for c.lru.Len() > 0 && (c.totals.Bytes > c.capacity() || c.lru.Len() > directoryMaxCount) {
		c.remove(c.lru.Back().Value.(*directorySnapshot), &c.totals.Evicted)
	}
	c.totals.PeakBytes = max(c.totals.PeakBytes, c.totals.Bytes)
}
func (c *directoryCache) expire() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.timer = nil
	now := time.Now()
	next := directoryFresh
	for _, s := range c.entries {
		if left := s.until.Sub(now); left <= 0 {
			c.remove(s, &c.totals.Expired)
		} else {
			next = min(next, left)
		}
	}
	if !c.closed && len(c.entries) != 0 {
		c.timer = time.AfterFunc(next, c.expire)
	}
}

func (c *directoryCache) invalidate(match func(metadataKey) bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.invalidateLocked(match)
}
func (c *directoryCache) invalidateLocked(match func(metadataKey) bool) {
	c.epoch++
	for k, s := range c.entries {
		if match(k) {
			c.remove(s, &c.totals.Invalidated)
		}
	}
	for k, l := range c.loads {
		if match(k) {
			delete(c.loads, k)
			close(l.done)
			c.totals.Invalidated++
		}
	}
}
func (k metadataKey) contains(x metadataKey) bool {
	return x.rootID == k.rootID && x.rootPath == k.rootPath && (k.relative == "" || x.relative == k.relative || strings.HasPrefix(x.relative, k.relative+string(os.PathSeparator)))
}
func (c *directoryCache) close() {
	c.mu.Lock()
	c.closed = true
	if c.timer != nil {
		c.timer.Stop()
		c.timer = nil
	}
	c.mu.Unlock()
	c.invalidate(func(metadataKey) bool { return true })
}

func (r *directoryRead) lookup(ctx context.Context, join bool) (retry bool, err error) {
	c, k := r.view.cache, r.key
	c.mu.Lock()
	defer c.mu.Unlock()
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	if c.closed {
		return false, context.Canceled
	}
	r.epoch = c.epoch
	if s := c.entries[k]; s != nil {
		switch {
		case !time.Now().Before(s.until):
			c.remove(s, &c.totals.Expired)
		case !s.version.sameIdentity(r.version):
			c.totals.IdentityChanges++
			c.invalidateLocked(k.contains)
			r.epoch = c.epoch
		case !s.version.same(r.version):
			c.remove(s, &c.totals.Changed)
		case s.data == nil:
			c.totals.OverBudget++
			r.scan.CacheBypasses++
			return false, nil
		default:
			if r.scan.stream {
				cost := min(c.maxBytes(), snapshotCost(k)+s.data.bytes+256+48*s.data.count)
				if c.totals.ReaderBytes+cost > directoryBudget {
					r.scan.CacheBypasses++
					return false, nil
				}
				r.pinned = cost
				c.totals.ReaderBytes += cost
				c.totals.PeakReaderBytes = max(c.totals.PeakReaderBytes, c.totals.ReaderBytes)
			}
			c.lru.MoveToFront(s.element)
			r.snapshot = s
			return false, nil
		}
	}
	if l := c.loads[k]; l != nil {
		if !l.version.same(r.version) {
			delete(c.loads, k)
			close(l.done)
			c.totals.Changed++
		} else if join && l.joinable && !r.waited && l.waiters < maxDirectoryWaiters {
			l.waiters++
			c.totals.Waits++
			r.waited = true
			c.mu.Unlock()
			start := time.Now()
			select {
			case <-ctx.Done():
			case <-l.done:
			}
			c.mu.Lock()
			l.waiters--
			c.totals.WaitNS += uint64(time.Since(start))
			return true, ctx.Err()
		} else {
			// Waiting on a producer blocked on its own socket can deadlock traversal.
			r.scan.CacheBypasses++
			return false, nil
		}
	}
	if c.totals.Active >= maxDirectoryLoads {
		r.scan.CacheBypasses++
		return false, nil
	}
	r.beginLoad(join)
	return false, nil
}

func (r *directoryRead) beginLoad(join bool) {
	c, k := r.view.cache, r.key
	if c.loads == nil {
		c.loads = make(map[metadataKey]*directoryLoad)
	}
	l := &directoryLoad{version: r.version, started: time.Now(), done: make(chan struct{}), joinable: join}
	c.loads[k] = l
	r.load = l
	c.totals.Active++
	c.totals.Peak = max(c.totals.Peak, c.totals.Active)
	c.totals.Builds++
}

func (r *directoryRead) finish(ctx context.Context) {
	defer r.dir.Close()
	if r.view == nil {
		return
	}
	c := r.view.cache
	l := r.load
	var stable bool
	if l != nil && (r.complete || r.oversized) && ctx.Err() == nil && !r.unsafe {
		stable = r.stable()
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.totals.ReaderBytes -= r.pinned
	c.totals.Lookups++
	if r.hit {
		c.totals.Hits++
		if r.waited {
			c.totals.Coalesced++
		}
		r.scan.CacheHits++
	}
	if r.fallback {
		c.totals.Fallbacks++
		r.scan.CacheFallbacks++
	}
	if l == nil {
		return
	}
	r.view.building -= r.reserved
	c.totals.BuildingBytes -= r.reserved
	c.totals.Active--
	if c.loads[r.key] != l {
		c.totals.Stale++
		return
	}
	delete(c.loads, r.key)
	close(l.done)
	if ctx.Err() != nil {
		c.totals.Canceled++
		return
	}
	if r.oversized {
		c.totals.OverBudget++
	}
	if !stable || time.Since(l.started) >= directoryFresh {
		c.totals.Failed++
		return
	}
	s := &directorySnapshot{key: r.key, version: r.version, until: l.started.Add(directoryFresh)}
	if !r.oversized {
		s.data = r.data
		c.totals.Published++
		c.totals.Directories++
		c.totals.Entries += r.data.count
		c.account(r.data, 1, 0)
	} else {
		c.totals.Failed++
	}
	if c.entries == nil {
		c.entries = make(map[metadataKey]*directorySnapshot)
	}
	s.element = c.lru.PushFront(s)
	c.entries[r.key] = s
	c.totals.Bytes += snapshotCost(s.key)
	c.trim()
	if c.timer == nil && len(c.entries) > 0 {
		c.timer = time.AfterFunc(time.Until(s.until), c.expire)
	}
}

func (r *directoryRead) rejectSnapshot() {
	r.fallback = true
	c := r.view.cache
	c.mu.Lock()
	if c.entries[r.key] == r.snapshot {
		c.remove(r.snapshot, &c.totals.Changed)
		if !c.closed && c.totals.Active < maxDirectoryLoads && c.epoch == r.epoch {
			r.beginLoad(false)
		}
	}
	c.mu.Unlock()
}

func (b *folderBrowser) invalidatePath(path string, subtree bool) {
	match := func(p string) bool {
		return p == path || subtree && strings.HasPrefix(p, path+string(os.PathSeparator))
	}
	b.searches.invalidate(func(v providerIndex) bool {
		return match(v.path) || strings.HasPrefix(path, v.path+string(os.PathSeparator))
	})
	b.cache.invalidate(func(k metadataKey) bool { return match(filepath.Join(k.rootPath, k.relative)) })
	for token, idx := range b.indices {
		if match(idx.path) {
			b.removeIndex(token, &b.snapshots.Invalidated)
		}
	}
}

func (b *folderBrowser) invalidateGrants(grants folderGrants) {
	for _, g := range grants {
		b.cache.invalidate(metadataKey{rootID: g.Directory, rootPath: g.Path}.contains)
	}
}

func (b *folderBrowser) shutdown() {
	b.media = mediaCache{}
	b.searches.invalidate(nil)
	for req := range b.active {
		req.cancel()
	}
	if b.expiry != nil {
		b.expiry.Stop()
		b.expiry = nil
	}
	for token := range b.indices {
		b.removeIndex(token, &b.snapshots.Invalidated)
	}
	b.cache.close()
	b.entries = nil
	b.handles.Retained = 0
}

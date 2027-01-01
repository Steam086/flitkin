package core

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func (s scanPeer) beginRead(t testing.TB, dir string) *directoryRead {
	t.Helper()
	root, err := os.OpenRoot(dir)
	scanCheck(t, err)
	t.Cleanup(func() { root.Close() })
	p, err := s.e.d.readPair(s.p.Pin)
	scanCheck(t, err)
	g := p.shared()[0]
	scan := &scanRequest{view: &directoryView{cache: &s.e.d.browser.cache, rootID: g.Directory, path: g.Path}}
	r, err := scan.openDirectory(t.Context(), root, "", true)
	scanCheck(t, err)
	return r
}

func waitLoads(t *testing.T, s scanPeer, want uint64) {
	t.Helper()
	end := time.Now().Add(2 * time.Second)
	for s.stats(t).DirectoryCache.Waits < want {
		if time.Now().After(end) {
			t.Fatal("waiter never joined")
		}
		runtime.Gosched()
	}
}

func TestCoalescedLoad(t *testing.T) {
	for _, mode := range []string{"publish", "leaderCanceled", "allCanceled", "invalidated", "failed"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			cacheVersion(t, dir, true)
			scanFiles(t, dir, 8)
			a := scanServer(t, dir)
			b := grantScan(t, a.e, dir)
			leader := a.beginRead(t, dir)
			if leader.load == nil {
				t.Fatal("no leader")
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			first := a.start(t, ctx, a.request(findChild, 0, "item000001", 0))
			defer first.Close()
			waitLoads(t, a, 1)
			next := b.start(t, t.Context(), b.request(findChild, 0, "item000002", 0))
			defer next.Close()
			waitLoads(t, a, 2)
			if a.stats(t).Slots.Active != 0 {
				t.Fatal("waiter acquired a slot")
			}
			cancel()
			select {
			case <-first.done:
			case <-time.After(time.Second):
				t.Fatal("waiter not canceled")
			}
			work, stop := context.WithCancel(t.Context())
			defer stop()
			if mode == "allCanceled" {
				next.Close()
				select {
				case <-next.done:
				case <-time.After(time.Second):
					t.Fatal("waiter leak")
				}
				stop()
			}
			if mode == "leaderCanceled" {
				stop()
			}
			if mode == "invalidated" {
				a.e.d.browser.cache.invalidate(func(metadataKey) bool { return true })
			}
			err := leader.enumerate(work, 0, false, func(directoryRow) error {
				if mode == "failed" {
					return io.ErrUnexpectedEOF
				}
				return nil
			})
			if mode == "failed" && !errors.Is(err, io.ErrUnexpectedEOF) {
				t.Fatal(err)
			}
			leader.finish(work)
			if mode != "allCanceled" {
				data, err := io.ReadAll(next)
				scanCheck(t, err)
				scanCheck(t, <-next.done)
				if len(data) == 0 || data[0] != findChild {
					t.Fatal("leader affected surviving waiter")
				}
			}
			st := a.stats(t)
			c := st.DirectoryCache
			if c.Active != 0 || c.Waits != 2 || c.WaitNS == 0 || c.Peak == 0 || st.Slots.Active != 0 {
				t.Fatal(c)
			}
			switch mode {
			case "publish":
				if c.Coalesced != 1 || c.Published != 1 || st.Operations["find_child"].ReadDirs != 0 {
					t.Fatal(c)
				}
			case "invalidated":
				if c.Stale != 1 || c.Published != 1 {
					t.Fatal(c)
				}
			case "allCanceled":
				if c.Published != 0 || c.Canceled == 0 {
					t.Fatal(c)
				}
			default:
				if c.Published != 1 || st.Operations["find_child"].FullDirs != 1 {
					t.Fatal(c)
				}
			}
		})
	}
}

func TestDirectorySnapshotVersionFence(t *testing.T) {
	dir := t.TempDir()
	cacheVersion(t, dir, false)
	scanFiles(t, dir, 8)
	s := scanServer(t, dir)
	r := s.beginRead(t, dir)
	scanCheck(t, r.enumerate(t.Context(), 0, false, func(directoryRow) error { return nil }))
	scanCheck(t, os.WriteFile(filepath.Join(dir, "new"), nil, 0600))
	r.finish(t.Context())
	if c := s.stats(t).DirectoryCache; c.Published != 0 || c.Active != 0 {
		t.Fatal("published unstable scan", c)
	}
	s.stream(t, 9, 0)
	c := &s.e.d.browser.cache
	reader := s.beginRead(t, dir)
	c.mu.Lock()
	reader.snapshot.until = time.Now().Add(-time.Second)
	c.mu.Unlock()
	s.stream(t, 9, 0)
	reader.finish(t.Context())
	if st := c.stats(); st.Expired != 1 || st.Published != 2 || st.Directories != 1 {
		t.Fatal(st)
	}
}

func TestDirectoryCacheBudget(t *testing.T) {
	dir := t.TempDir()
	cacheVersion(t, dir, false)
	scanFiles(t, dir, 20)
	a := scanServer(t, dir)
	c := &a.e.d.browser.cache
	c.budget = 10 << 10
	a.stream(t, 20, 0)
	reader := a.beginRead(t, dir)
	if reader.snapshot == nil {
		t.Fatal("missing initial snapshot")
	}
	for range 5 {
		other := t.TempDir()
		scanFiles(t, other, 20)
		b := grantScan(t, a.e, other)
		b.stream(t, 20, 0)
		if st := c.stats(); st.Bytes > st.Budget || st.Directories != 1 {
			t.Fatal(st)
		}
	}
	if c.stats().Evicted != 5 || reader.snapshot.data.count != 20 {
		t.Fatal("eviction failed")
	}
	reader.finish(t.Context())
	a.stream(t, 20, 0)
	if c.stats().Evicted != 6 {
		t.Fatal("no rebuild")
	}
	large := t.TempDir()
	scanFiles(t, large, 100)
	b := grantScan(t, a.e, large)
	b.stream(t, 100, 0)
	builds := c.stats().Builds
	b.stream(t, 100, 0)
	if st := c.stats(); st.Builds != builds || st.OverBudget < 2 || st.Bytes > st.Budget {
		t.Fatal(st)
	}
}

func TestDirectoryCacheShutdown(t *testing.T) {
	dir := t.TempDir()
	scanFiles(t, dir, 256)
	for range 3 {
		s := scanServer(t, dir)
		s.e.ctx, s.e.stop = context.WithCancel(t.Context())
		s.stream(t, 256, 0)
		scanToken(t, s.call(t, s.request(sortedList, 0, "", 0)))
		pipe := s.blocked(t, t.Context())
		s.e.Close()
		select {
		case <-pipe.done:
		case <-time.After(time.Second):
			t.Fatal("shutdown failed to release reader")
		}
		pipe.Close()
		st := s.stats(t)
		if st.DirectoryCache.Bytes != 0 || st.DirectoryCache.Active != 0 || st.Snapshots.Active != 0 || st.Slots.Active != 0 || st.Handles.Retained != 0 {
			t.Fatal("shutdown retained state")
		}
	}
}

func TestDirectoryCacheParallelPages(t *testing.T) {
	dir := t.TempDir()
	cacheVersion(t, dir, false)
	scanFiles(t, dir, 280)
	a := scanServer(t, dir)
	b := grantScan(t, a.e, dir)
	a.stream(t, 280, 0)
	for _, offset := range []int{128, 0, 256} {
		one := a.start(t, t.Context(), a.request(0, offset, "", 0))
		two := b.start(t, t.Context(), b.request(0, offset, "", 0))
		for _, pipe := range []scanPipe{one, two} {
			data, err := io.ReadAll(pipe)
			pipe.Close()
			scanCheck(t, err)
			scanCheck(t, <-pipe.done)
			if data[0] != 2 || int(data[1]) != min(128, 280-offset) {
				t.Fatal("concurrent page")
			}
		}
	}
	if a.stats(t).Operations["browse"].CacheHits != 6 {
		t.Fatal("expected reuse")
	}
}

func TestDirectoryCacheAbandonedLoad(t *testing.T) {
	dir := t.TempDir()
	cacheVersion(t, dir, false)
	scanFiles(t, dir, 256)
	s := scanServer(t, dir)
	p := s.blocked(t, t.Context())
	p.Close()
	<-p.done
	if st := s.stats(t); st.DirectoryCache.Active != 0 || st.DirectoryCache.BuildingBytes != 0 || st.DirectoryCache.Directories != 0 || st.Slots.Active != 0 {
		t.Fatal(st.DirectoryCache)
	}
	s.stream(t, 256, 0)
	if s.stats(t).DirectoryCache.Published != 1 {
		t.Fatal("retry suppressed")
	}
}

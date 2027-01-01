package core

import (
	"context"
	"fmt"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"flitkin/internal/api"
)

func searchFixture(c *searchCache, pin string, stream func(string, func(api.RemoteMatch) error) error) *remoteResolver {
	roots := []api.FolderItem{{ID: "g", Name: "Docs", Size: -1, RootAccess: 1, Resume: true}}
	return &remoteResolver{pin: pin, cache: c, route: "LAN", remaining: 65536, stream: stream,
		pages: map[string]api.FolderPage{"": {Route: "LAN", Items: roots}}}
}

func TestSearchSwitchAndInvalidate(t *testing.T) {
	var c searchCache
	defer c.close()
	scans := 0
	for n, pin := range []string{"A", "B", "A", "B", "A"} {
		if n == 3 {
			c.invalidate("B")
		}
		r := searchFixture(&c, pin, func(_ string, emit func(api.RemoteMatch) error) error {
			scans++
			return emit(api.RemoteMatch{Path: "/file" + pin})
		})
		got, err := r.resolve(api.RemoteRequest{Op: "search", Paths: []string{"/Docs"}, Query: "?file"})
		if err != nil || len(got.page.Matches) != 1 || got.page.Matches[0].Path != "/Docs/file"+pin {
			t.Fatal(got, err)
		}
	}
	if scans != 3 {
		t.Fatalf("tree requests = %d, want 3", scans)
	}
}

func TestSearchSharedWalk(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var c searchCache
		defer c.close()
		var walks atomic.Int32
		release := make(chan struct{})
		stream := func(_ string, emit func(api.RemoteMatch) error) error {
			walks.Add(1)
			for i := range 128 {
				if err := emit(api.RemoteMatch{Path: fmt.Sprintf("/file%d", i)}); err != nil {
					return err
				}
			}
			<-release
			return emit(api.RemoteMatch{Path: "/file-late"})
		}
		var first [2]bool
		var final [2]int
		var stop [2]context.CancelFunc
		for i := range 2 {
			ctx, cancel := context.WithCancel(t.Context())
			stop[i] = cancel
			r := searchFixture(&c, "A", stream)
			q := make(chan string, 1)
			q <- "file"
			r.live = &liveSearch{ctx: ctx, queries: q, emit: func(u api.SearchUpdate) error {
				if u.Total == 128 {
					first[i] = true
				}
				if u.Done {
					final[i] = u.Total
					cancel()
				}
				return nil
			}}
			go func() { _, _ = r.resolve(api.RemoteRequest{Op: "search", Paths: []string{"/Docs"}}) }()
			synctest.Wait()
		}
		c.invalidate("B")
		time.Sleep(100 * time.Millisecond)
		stop[0]()
		synctest.Wait()
		close(release)
		synctest.Wait()
		stop[1]()
		if len(c.entries) != 1 {
			t.Fatal("invalidation on another peer prevented publication")
		}
		if walks.Load() != 1 || !first[0] || !first[1] || final[1] != 129 {
			t.Fatalf("walks=%d first=%v final=%v", walks.Load(), first, final)
		}
	})
}

func TestSearchActiveIndexExpiresOrChanges(t *testing.T) {
	for _, mode := range []string{"write", "ttl"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var c searchCache
				defer c.close()
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				q := make(chan string, 1)
				q <- "file"
				done := make(chan error, 1)
				var first bool
				r := searchFixture(&c, "A", func(_ string, emit func(api.RemoteMatch) error) error { return emit(api.RemoteMatch{Path: "/file"}) })
				r.roots = func(context.Context) (api.FolderPage, error) { return r.pages[""], nil }
				r.live = &liveSearch{ctx: ctx, queries: q,
					emit: func(u api.SearchUpdate) error {
						if u.Done && u.Total == 1 {
							first = true
						}
						return nil
					}}
				go func() { _, err := r.resolve(api.RemoteRequest{Op: "search", Paths: []string{"/Docs"}}); done <- err }()
				synctest.Wait()
				if !first {
					t.Fatal("missing initial result")
				}
				if mode == "write" {
					c.invalidate("A")
				} else {
					time.Sleep(searchTTL + time.Second)
				}
				synctest.Wait()
				select {
				case err := <-done:
					if err != errRefreshSearch {
						t.Fatal("ended without restarting", err)
					}
				default:
					t.Error("active search never requested a fresh tree")
				}
			})
		})
	}
}

func TestSearchSlowSubscriberAndLastCancel(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var c searchCache
		defer c.close()
		slow, next := make(chan struct{}), make(chan struct{})
		var walks, stopped atomic.Int32
		var blocked, received bool
		var stop [2]context.CancelFunc
		for i := range 2 {
			ctx, cancel := context.WithCancel(t.Context())
			stop[i] = cancel
			r := searchFixture(&c, "A", nil)
			r.stream = func(_ string, emit func(api.RemoteMatch) error) error {
				walks.Add(1)
				defer stopped.Add(1)
				for n := range 512 {
					if n == 128 {
						<-next
					}
					if err := emit(api.RemoteMatch{Path: fmt.Sprintf("/file%d", n)}); err != nil {
						return err
					}
				}
				<-r.ctx.Done()
				return r.ctx.Err()
			}
			q := make(chan string, 1)
			q <- "file"
			r.live = &liveSearch{ctx: ctx, queries: q, emit: func(u api.SearchUpdate) error {
				if i == 0 && u.Total > 0 && !blocked {
					blocked = true
					<-slow
				}
				if i == 1 && u.Total == 512 {
					received = true
				}
				return ctx.Err()
			}}
			go func() { _, _ = r.resolve(api.RemoteRequest{Op: "search", Paths: []string{"/Docs"}}) }()
			synctest.Wait()
		}
		if !blocked {
			t.Error("first matches delayed behind an empty progress update")
		}
		close(next)
		time.Sleep(100 * time.Millisecond)
		synctest.Wait()
		if !received || walks.Load() != 1 {
			t.Error("slow subscriber blocked shared scan", received, walks.Load())
		}
		stop[1]()
		synctest.Wait()
		if stopped.Load() != 0 {
			t.Error("other subscriber lost scan")
		}
		stop[0]()
		close(slow)
		synctest.Wait()
		if stopped.Load() != 1 || len(c.entries) != 0 {
			t.Fatal("unfinished scan survived cancellation", stopped.Load(), len(c.entries))
		}
	})
}

func TestSearchCacheEviction(t *testing.T) {
	var c searchCache
	defer c.close()
	scans := 0
	run := func(pin string) {
		r := searchFixture(&c, pin, func(_ string, emit func(api.RemoteMatch) error) error {
			scans++
			return emit(api.RemoteMatch{Path: "/file"})
		})
		_, err := r.resolve(api.RemoteRequest{Op: "search", Paths: []string{"/Docs"}, Query: "?file"})
		must(t, err)
	}
	for i := range maxSearchIndexes {
		run(fmt.Sprint(i))
	}
	run("0")
	run("extra")
	run("0")
	run("1")
	if scans != maxSearchIndexes+2 || len(c.entries) != maxSearchIndexes {
		t.Fatal("wrong LRU victim", scans, len(c.entries))
	}
	c.mu.Lock()
	c.entries[0].view.bytes = searchBudget - 1
	c.mu.Unlock()
	run("another")
	if len(c.entries) != 1 || c.entries[0].view.pin != "another" {
		t.Fatal("retained more than the total cache budget")
	}
}

func TestSearchRefreshReplacesOnlyCompleteResults(t *testing.T) {
	for _, mode := range []string{"ok", "changed", "partial"} {
		t.Run(mode, func(t *testing.T) {
			var c searchCache
			defer c.close()
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			q := make(chan string, 1)
			q <- "file"
			live := &liveSearch{ctx: ctx, queries: q}
			request := api.RemoteRequest{Op: "search", Paths: []string{"/Docs"}}
			r := searchFixture(&c, "A", func(_ string, emit func(api.RemoteMatch) error) error {
				return emit(api.RemoteMatch{Path: "/file-old"})
			})
			r.live = live
			live.emit = func(u api.SearchUpdate) error {
				if u.Done && u.Query == "file" {
					c.invalidate("A")
				}
				return nil
			}
			if _, err := r.resolve(request); err != errRefreshSearch {
				t.Fatal("no refresh", err)
			}
			r = searchFixture(&c, "A", func(_ string, emit func(api.RemoteMatch) error) error {
				for i := range 256 {
					if err := emit(api.RemoteMatch{Path: fmt.Sprintf("/file-new%d", i)}); err != nil {
						return err
					}
				}
				if mode == "partial" {
					return errTreeScan
				}
				return nil
			})
			if mode == "changed" {
				r.pages[""].Items[0].ID = "replacement"
			}
			r.roots = func(context.Context) (api.FolderPage, error) { return r.pages[""], nil }
			r.live = live
			pages := 0
			live.emit = func(u api.SearchUpdate) error {
				pages++
				if mode != "ok" || !u.Done || u.Query != "file" || u.Total != 256 {
					t.Errorf("unexpected replacement %s done=%v query=%q total=%d", mode, u.Done, u.Query, u.Total)
				}
				cancel()
				return nil
			}
			_, err := r.resolve(request)
			if mode == "ok" && (err != context.Canceled || pages != 1) ||
				mode == "changed" && err != errAccess ||
				mode == "partial" && (err != errTreeScan || len(c.entries) != 0) {
				t.Fatalf("pages=%d, err=%v, cached=%d", pages, err, len(c.entries))
			}
		})
	}
}

func TestSearchRevocationStopsSharedReaders(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var c searchCache
		defer c.close()
		done := make(chan error, 2)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		for i := range 2 {
			r := searchFixture(&c, "A", func(_ string, emit func(api.RemoteMatch) error) error {
				return emit(api.RemoteMatch{Path: "/file"})
			})
			r.roots = func(context.Context) (api.FolderPage, error) {
				if i == 0 {
					return api.FolderPage{}, errAccess
				}
				return r.pages[""], nil
			}
			q := make(chan string, 1)
			q <- "file"
			r.live = &liveSearch{ctx: ctx, queries: q, emit: func(api.SearchUpdate) error { return nil }}
			go func() { _, err := r.resolve(api.RemoteRequest{Op: "search", Paths: []string{"/Docs"}}); done <- err }()
			synctest.Wait()
		}
		time.Sleep(6 * time.Second)
		synctest.Wait()
		if len(done) != 2 || len(c.entries) != 0 {
			t.Fatalf("a revoked scope survived: ended=%d, entries=%d", len(done), len(c.entries))
		}
		for range 2 {
			if err := <-done; err != errAccess {
				t.Fatal(err)
			}
		}
	})
}

func TestSearchLegacyLiteralSharesOnlySameQuery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var cache searchCache
		defer cache.close()
		release := make(chan struct{})
		var walks atomic.Int32
		entries := make([]api.FolderItem, maxMatches+2)
		for n := range entries {
			entries[n] = api.FolderItem{ID: fmt.Sprint(n), Name: fmt.Sprintf("file%03d", n)}
		}
		entries[len(entries)-1].Name = "winner"
		for _, query := range []string{"file", "file", "winner"} {
			r := searchFixture(&cache, "peer", nil)
			r.browse = func(q api.BrowseRequest) (api.FolderPage, error) {
				if q.Offset == 0 {
					walks.Add(1)
					<-release
				}
				next := min(int(q.Offset)+pageSize, len(entries))
				return api.FolderPage{Route: "LAN", Items: entries[q.Offset:next], More: next < len(entries)}, nil
			}
			go func() {
				got, err := r.resolve(api.RemoteRequest{Op: "search", Paths: []string{"/Docs"}, Query: query})
				if err != nil || query == "file" && (!got.page.More || len(got.page.Matches) != maxMatches) ||
					query == "winner" && (got.page.More || len(got.page.Matches) != 1) {
					t.Errorf("bad literal results %s %d %v", query, len(got.page.Matches), err)
				}
			}()
			synctest.Wait()
		}
		close(release)
		synctest.Wait()
		if walks.Load() != 2 || len(cache.entries) != 1 || cache.entries[0].view.count != len(entries) {
			t.Fatal("unexpected walks or cached incomplete traversal", walks.Load(), len(cache.entries))
		}
	})
}

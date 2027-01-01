package core

import (
	"fmt"
	"os"
	"runtime"
	"testing"
	"time"
)

func BenchmarkDirectoryReload(b *testing.B) {
	dir := b.TempDir()
	scanFiles(b, dir, 10000)
	cacheVersion(b, dir, false)
	for _, mode := range []string{"Expired", "Evicted"} {
		b.Run(mode, func(b *testing.B) {
			s := scanServer(b, dir)
			c := &s.e.d.browser.cache
			c.budget = 4 << 20
			other := b.TempDir()
			scanFiles(b, other, 10000)
			peer := grantScan(b, s.e, other)
			s.stream(b, 10000, 0)
			if mode == "Expired" {
				c.mu.Lock()
				for _, v := range c.entries {
					v.until = time.Now().Add(-time.Second)
				}
				c.mu.Unlock()
			} else {
				peer.stream(b, 10000, 0)
			}
			q := s.request(0, 4992, "", 0)
			s.measure(b, func() {
				if r := s.call(b, q); r[0] != 2 || r[1] != 128 {
					b.Fatal("page failed")
				}
			})
			st := c.stats()
			if mode == "Expired" && st.Expired == 0 || mode == "Evicted" && st.Evicted == 0 {
				b.Fatal(st)
			}
		})
	}
}

func TestDirectoryRetention(t *testing.T) {
	if os.Getenv("FLITKIN_CACHE_MEMORY") != "1" {
		t.Skip("set FLITKIN_CACHE_MEMORY=1 for real filesystem retention samples")
	}
	heap := func() int64 { var m runtime.MemStats; runtime.ReadMemStats(&m); return int64(m.HeapAlloc) }
	for _, n := range []int{1000, 10000, 50000, 100000} {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			dir := t.TempDir()
			scanFiles(t, dir, n)
			s := scanServer(t, dir)
			cacheVersion(t, dir, true)
			runtime.GC()
			base := heap()
			report := func(stage string) {
				runtime.GC()
				delta := heap() - base
				c := s.stats(t).DirectoryCache
				t.Logf("n=%d stage=%s bytes=%d derived=%d retained=%d", n, stage, c.Bytes, c.DerivedBytes, delta)
			}
			report("empty")
			stop := make(chan struct{})
			result := make(chan int64, 1)
			go func() {
				ticker := time.NewTicker(time.Millisecond)
				defer ticker.Stop()
				peak := base
				for {
					select {
					case <-stop:
						result <- max(peak, heap()) - base
						return
					case <-ticker.C:
						peak = max(peak, heap())
					}
				}
			}()
			defer func() {
				if stop != nil {
					close(stop)
				}
			}()
			s.stream(t, n, 0)
			close(stop)
			peak := <-result
			stop = nil
			t.Logf("n=%d sampled_peak_delta=%d", n, peak)
			report("snapshot")
			s.exact(t, "item000000")
			report("names")
			if n <= directoryLimit {
				token := scanToken(t, s.call(t, s.request(sortedList, 0, "", 0)))
				scanToken(t, s.call(t, s.request(sortedList, 0, token, 5)))
				report("sorted")
			}
			reader := s.beginRead(t, dir)
			scanCheck(t, s.e.RevokeFolder(s.p.Pin, s.id))
			report("invalidated-with-reader")
			reader.finish(t.Context())
			reader = nil
			report("released")
			runtime.KeepAlive(s)
		})
	}
	t.Run("Churn", func(t *testing.T) {
		dir := t.TempDir()
		scanFiles(t, dir, 10000)
		s := scanServer(t, dir)
		s.e.d.browser.cache.budget = 4 << 20
		other := t.TempDir()
		scanFiles(t, other, 10000)
		b := grantScan(t, s.e, other)
		runtime.GC()
		base := heap()
		for i := 1; i <= 20; i++ {
			s.stream(t, 10000, 0)
			b.stream(t, 10000, 0)
			if i == 1 || i == 5 || i == 20 {
				runtime.GC()
				st := s.stats(t).DirectoryCache
				t.Logf("loads=%d evicted=%d estimated=%d retained=%d", i*2, st.Evicted, st.Bytes, heap()-base)
				if st.Bytes > st.Budget || st.Evicted != uint64(i*2-1) {
					t.Fatal(st)
				}
			}
		}
	})
}

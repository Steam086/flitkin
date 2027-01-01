package core

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"flitkin/internal/api"
)

// Keep this harness source-compatible with 9c13f038 for go test -overlay.
// Count actual tree frame bytes on TCP loopback, excluding setup and root metadata.
func BenchmarkSearchSessions(b *testing.B) {
	const rows = 100000
	var tree bytes.Buffer
	if _, err := syntheticTree(&tree, rows); err != nil {
		b.Fatal(err)
	}
	var sent atomic.Int64
	stream := func(_ string, emit func(api.RemoteMatch) error) error {
		ln, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			return err
		}
		defer ln.Close()
		reader, err := net.Dial("tcp4", ln.Addr().String())
		if err != nil {
			return err
		}
		defer reader.Close()
		writer, err := ln.Accept()
		if err != nil {
			return err
		}
		done := make(chan error, 1)
		go func() {
			defer writer.Close()
			n, err := writer.Write(tree.Bytes())
			sent.Add(int64(n))
			done <- err
		}()
		err = readTree(reader, emit)
		reader.Close()
		if writeErr := <-done; err == nil {
			err = writeErr
		}
		return err
	}

	for _, scenario := range []string{"edit", "switch", "concurrent"} {
		b.Run(scenario, func(b *testing.B) {
			b.StopTimer()
			sent.Store(0)
			var first, cold, prefix, last, broad time.Duration
			var retained int64
			for range b.N {
				var cache searchCache
				var before, after runtime.MemStats
				time.Sleep(time.Millisecond) // Let the runtime drop stopped cache timers.
				runtime.GC()
				runtime.ReadMemStats(&before)
				run := func(pin string) error {
					ctx, cancel := context.WithTimeout(b.Context(), 30*time.Second)
					defer cancel()
					edits := []string{"年报"}
					if scenario == "edit" {
						edits = append(edits, "9", "99", "999", "9999", "年", "年报")
					}
					queries := make(chan string, 1)
					queries <- edits[0]
					i := 0
					begin := time.Now()
					seen := false
					live := &liveSearch{ctx: ctx, queries: queries, emit: func(u api.SearchUpdate) error {
						if i == len(edits) || u.Query != edits[i] {
							return nil
						}
						elapsed := time.Since(begin)
						if scenario == "edit" && !seen && u.Total > 0 {
							first += elapsed
							seen = true
						}
						if !u.Done {
							return nil
						}
						if u.Scanned != rows || u.Partial != "" || u.Total == 0 ||
							u.Query == "年报" && (u.Total != rows || u.Page.Matches[0].Path != "/Docs/年报.pdf") {
							return fmt.Errorf("incomplete result for %q: scanned=%d matches=%d", u.Query, u.Scanned, u.Total)
						}
						if scenario == "edit" {
							switch i {
							case 0:
								cold += elapsed
							case 1, 2, 3, 4:
								prefix += elapsed
								if i == 4 {
									last += elapsed
								}
							case 6:
								broad += elapsed
							}
						}
						i++
						if i == len(edits) {
							close(queries)
						} else {
							begin = time.Now()
							queries <- edits[i]
						}
						return nil
					}}
					r := remoteResolver{live: live, pin: pin, cache: &cache, route: "LAN", stream: stream,
						pages: map[string]api.FolderPage{"": {Route: "LAN", Items: []api.FolderItem{{ID: "g", Name: "Docs", Size: -1, RootAccess: 1, Resume: true}}}}}
					_, err := r.resolve(api.RemoteRequest{Op: "search", Paths: []string{"/Docs"}})
					if err == nil && i != len(edits) {
						return fmt.Errorf("completed %d of %d edits", i, len(edits))
					}
					return err
				}
				b.StartTimer()
				switch scenario {
				case "edit":
					if err := run("A"); err != nil {
						b.Fatal(err)
					}
				case "switch":
					for _, pin := range []string{"A", "B", "A"} {
						if err := run(pin); err != nil {
							b.Fatal(err)
						}
					}
				case "concurrent":
					finished := make(chan error, 2)
					for range 2 {
						go func() { finished <- run("A") }()
					}
					for range 2 {
						if err := <-finished; err != nil {
							b.Fatal(err)
						}
					}
				}
				b.StopTimer()
				time.Sleep(time.Millisecond) // Let the runtime drop stopped cache timers.
				runtime.GC()
				runtime.ReadMemStats(&after)
				retained += int64(after.HeapAlloc) - int64(before.HeapAlloc)
				cache.close()
			}
			b.ReportMetric(float64(sent.Load())/float64(b.N), "tree-B/op")
			b.ReportMetric(float64(retained)/float64(b.N), "retained-B/op")
			if scenario == "edit" {
				for name, d := range map[string]time.Duration{"first": first, "cold": cold, "prefix": prefix, "last": last, "broad": broad} {
					b.ReportMetric(float64(d)/float64(b.N)/1e6, name+"-ms")
				}
			}
		})
	}
	runtime.KeepAlive(&tree)
}

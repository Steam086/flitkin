package core

import (
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"flitkin/internal/api"
	"golang.org/x/text/cases"
)

func providerFilename(i int) string {
	formats := [...]string{"Annual Report %06d.pdf", "IMG_%06d.jpg", "项目资料-%06d.txt", "résumé-%06d.docx", "Screenshot_%06d.png", "backup-%06d.tar", "東京旅行%06d.jpg", "meeting notes %06d.md"}
	return fmt.Sprintf(formats[i%len(formats)], i)
}

func BenchmarkProviderIndex(b *testing.B) {
	build := func() *searchIndex {
		idx := &searchIndex{}
		fold := cases.Fold()
		var dir string
		for i := range 100_000 {
			if i%1000 == 0 {
				dir = fmt.Sprintf("/folder%03d", i/1000)
				if err := idx.add(api.RemoteMatch{Path: dir, Size: -1}, fold); err != nil {
					b.Fatal(err)
				}
			}
			if err := idx.add(api.RemoteMatch{Path: dir + "/" + providerFilename(i)}, fold); err != nil {
				b.Fatal(err)
			}
		}
		return idx
	}
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	var idx *searchIndex
	b.ReportAllocs()
	for b.Loop() {
		idx = build()
	}
	runtime.GC()
	runtime.ReadMemStats(&after)
	live := float64(after.HeapAlloc) - float64(before.HeapAlloc)
	b.ReportMetric(live/(1<<20), "MiB/retained")
	runtime.KeepAlive(idx)
}

// Include the provider request, cache, ranking, permission recheck and wire reply,
// without a physical network or TLS. A refresh always rebuilds from the filesystem.
func BenchmarkProviderSearch(b *testing.B) {
	for _, n := range []int{10_000, 100_000} {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			root := b.TempDir()
			var dir string
			for i := range n {
				if i%1000 == 0 {
					dir = filepath.Join(root, fmt.Sprintf("folder%03d", i/1000))
					scanCheck(b, os.Mkdir(dir, 0700))
				}
				scanCheck(b, os.WriteFile(filepath.Join(dir, providerFilename(i)), nil, 0600))
			}
			s := scanServer(b, root)
			for _, tc := range []struct {
				name, query string
				refresh     byte
				want        int
			}{
				{"First", "arp", 0, n / 8},
				{"Refresh", "arp", 1, n / 8},
				{"Warm", "arp", 0, n / 8},
				{"Unicode", "项料", 0, n / 8},
				{"Broad", "0", 0, n + n/1000},
				{"Miss", "zzz", 0, 0},
			} {
				b.Run(tc.name, func(b *testing.B) {
					q := append(s.request(providerSearch, 0, "", 0), tc.refresh, byte(len(tc.query)))
					q = append(q, tc.query...)
					run := func() {
						client, server := net.Pipe()
						defer client.Close()
						client.SetDeadline(time.Now().Add(45 * time.Second))
						done := make(chan error, 1)
						go func() {
							done <- s.e.d.browse(b.Context(), negotiatedConn{server, testSearch}, s.p, false)
							server.Close()
						}()
						if !expectStandby(client, frameAccept, tailBrowse) {
							b.Fatal("missing browse acceptance")
						}
						_, err := client.Write(q)
						scanCheck(b, err)
						data, err := io.ReadAll(client)
						scanCheck(b, err)
						scanCheck(b, <-done)
						if len(data) < 12 || data[0] != providerSearch || data[1] != 0 ||
							int(binary.BigEndian.Uint32(data[2:])) != n+n/1000 ||
							int(binary.BigEndian.Uint32(data[6:])) != tc.want ||
							int(binary.BigEndian.Uint16(data[10:])) != min(tc.want, maxMatches) {
							b.Fatalf("unexpected provider response: %x", data[:min(len(data), 12)])
						}
					}
					if tc.name == "First" {
						b.ReportAllocs()
						for b.Loop() {
							b.StopTimer()
							d := s.e.d
							d.pairs.Lock()
							d.browser.searches.invalidate(nil)
							d.browser.cache.invalidate(func(metadataKey) bool { return true })
							d.pairs.Unlock()
							b.StartTimer()
							run()
						}
						return
					}
					run()
					cached := func() *searchIndex {
						d := s.e.d
						d.pairs.Lock()
						defer d.pairs.Unlock()
						if len(d.browser.searches.entries) != 1 {
							b.Fatal("missing complete provider index")
						}
						return d.browser.searches.entries[0].index
					}
					before := cached().until
					b.ReportAllocs()
					for b.Loop() {
						run()
					}
					after := cached()
					if (before == after.until) != (tc.refresh == 0) {
						b.Fatal("unexpected cache reuse")
					}
					b.ReportMetric(float64(after.weight())/(1<<20), "MiB/index-est")
				})
			}
		})
	}
}

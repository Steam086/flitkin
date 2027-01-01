package core

import (
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"flitkin/internal/api"
	"golang.org/x/text/unicode/norm"
)

func init() { scanReport = reportScanDelta }

func reportScanDelta(e *Engine) func(*testing.B) {
	before, _ := e.Stats()
	return func(b *testing.B) {
		after, _ := e.Stats()
		delta := func(f func(api.OperationStats) uint64) float64 {
			var n uint64
			for k, a := range after.Operations {
				n += f(a) - f(before.Operations[k])
			}
			return float64(n) / float64(b.N)
		}
		fields := map[string]func(api.OperationStats) uint64{
			"statat/op":       func(a api.OperationStats) uint64 { return a.StatAt },
			"statat-rows/op":  func(a api.OperationStats) uint64 { return a.VerifiedRows },
			"verified/op":     func(a api.OperationStats) uint64 { return a.Verifications },
			"uncertain/op":    func(a api.OperationStats) uint64 { return a.Uncertain },
			"complete/op":     func(a api.OperationStats) uint64 { return a.FullDirs },
			"partial/op":      func(a api.OperationStats) uint64 { return a.PartialDirs },
			"hits/op":         func(a api.OperationStats) uint64 { return a.CacheHits },
			"target-Lstat/op": func(a api.OperationStats) uint64 { return a.TargetLstats },
			"bulk-rows/op":    func(a api.OperationStats) uint64 { return a.BulkRows },
			"bulk-calls/op":   func(a api.OperationStats) uint64 { return a.BulkCalls },
			"dirs/op":         func(a api.OperationStats) uint64 { return a.Directories },
			"ReadDir/op":      func(a api.OperationStats) uint64 { return a.ReadDirs },
			"Lstat/op":        func(a api.OperationStats) uint64 { return a.Lstats },
			"entry-Lstat/op":  func(a api.OperationStats) uint64 { return a.Lstats - a.CheckLstats },
			"encoded-B/op":    func(a api.OperationStats) uint64 { return a.EncodedBytes },
			"raw-entries/op":  func(a api.OperationStats) uint64 { return a.Entries },
			"skipped/op":      func(a api.OperationStats) uint64 { return a.Skipped },
			"frames/op":       func(a api.OperationStats) uint64 { return a.Frames },
			"written-B/op":    func(a api.OperationStats) uint64 { return a.WrittenBytes },
			"failed/op":       func(a api.OperationStats) uint64 { return a.Failed },
			"rejected/op":     func(a api.OperationStats) uint64 { return a.Rejected },
			"canceled/op":     func(a api.OperationStats) uint64 { return a.Canceled },
			"timeouts/op":     func(a api.OperationStats) uint64 { return a.TimedOut },
			"requests/op":     func(a api.OperationStats) uint64 { return a.Requests },
			"returned/op":     func(a api.OperationStats) uint64 { return a.Returned },
		}
		b.ReportMetric(float64(after.DirectoryCache.Coalesced-before.DirectoryCache.Coalesced)/float64(b.N), "coalesced/op")
		for unit, f := range fields {
			b.ReportMetric(delta(f), unit)
		}
		b.ReportMetric(delta(fields["returned/op"])*float64(b.N)/b.Elapsed().Seconds(), "entries/s")
		b.ReportMetric(delta(func(a api.OperationStats) uint64 { return a.SlotNS })/1e6, "slot-ms/op")
		b.ReportMetric(delta(func(a api.OperationStats) uint64 { return a.WalkNS })/1e6, "walk-ms/op")
		b.ReportMetric(delta(func(a api.OperationStats) uint64 { return a.SortNS })/1e6, "sort-ms/op")
		b.ReportMetric(delta(func(a api.OperationStats) uint64 { return a.WriteNS })/1e6, "write-ms/op")
		b.ReportMetric(delta(func(a api.OperationStats) uint64 { return a.SlotWaitNS })/1e6, "wait-ms/op")
		b.ReportMetric(delta(func(a api.OperationStats) uint64 { return a.QueueWaitNS })/1e6, "queue-ms/op")
		if samples := delta(func(a api.OperationStats) uint64 { return a.EncodingSamples }); samples > 0 {
			b.ReportMetric(delta(func(a api.OperationStats) uint64 { return a.EncodingSampleNS })/samples, "encoding-ns/sample")
		}
		samples := delta(func(a api.OperationStats) uint64 { return a.FirstBatch.Samples })
		if samples > 0 {
			b.ReportMetric(delta(func(a api.OperationStats) uint64 { return a.FirstBatch.TotalNS })/samples/1e6, "first-ms")
		}
	}
}

func scanBranch(t testing.TB, dir string, depth int) int {
	rows := 0
	for i := range depth {
		dir = filepath.Join(dir, "d")
		scanCheck(t, os.Mkdir(dir, 0700))
		scanFiles(t, dir, i%5+1)
		rows += 2 + i%5
		if i%8 == 0 {
			branch := filepath.Join(dir, "side")
			scanCheck(t, os.Mkdir(branch, 0700))
			scanFiles(t, branch, 7)
			rows += 8
		}
	}
	return rows
}

func (s scanPeer) stream(t testing.TB, rows int, delay time.Duration) {
	c := s.start(t, t.Context(), s.request(streamTree, 0, "", 0))
	if drainScan(t, c, delay) != rows {
		t.Fatal("unexpected stream size")
	}
}

func benchmarkTraversal(b *testing.B, dir string, rows int) {
	for _, mode := range []string{"First", "Warm"} {
		b.Run(mode, func(b *testing.B) {
			s := scanServer(b, dir)
			if mode == "Warm" {
				s.stream(b, rows, 0)
			}
			s.measure(b, func() { s.stream(b, rows, 0) })
			if mode == "First" && b.N != 1 {
				b.Skip("use -benchtime=1x for a first request")
			}
		})
	}
}

func BenchmarkScanTreeFS(b *testing.B) {
	for _, n := range scanSizes() {
		b.Run(fmt.Sprintf("Flat%d", n), func(b *testing.B) {
			dir := b.TempDir()
			scanFiles(b, dir, n)
			benchmarkTraversal(b, dir, n)
			if n == 10000 || n == 100000 {
				benchmarkFindPositions(b, dir, n)
			}
			if n == 100000 {
				b.Run("SortedLimit", func(b *testing.B) {
					s := scanServer(b, dir)
					s.measure(b, func() {
						if r := s.call(b, s.request(sortedList, 0, "", 0)); len(r) != 2 || r[1] != sortLimit {
							b.Fatal("missing limit")
						}
					})
				})
			}
		})
	}
	for _, dirs := range []int{100, 1000} {
		b.Run(fmt.Sprintf("Branches%dx100", dirs), func(b *testing.B) {
			dir := b.TempDir()
			for i := range dirs {
				child := filepath.Join(dir, fmt.Sprint(i))
				scanCheck(b, os.Mkdir(child, 0700))
				scanFiles(b, child, 100)
			}
			benchmarkTraversal(b, dir, dirs*101)
		})
	}
	b.Run("Deep40", func(b *testing.B) {
		dir := b.TempDir()
		benchmarkTraversal(b, dir, scanBranch(b, dir, 40))
		b.Run("FindPath", func(b *testing.B) {
			s := scanServer(b, dir)
			s.measure(b, func() {
				parent := s
				for i := range 41 {
					name := "d"
					if i == 40 {
						name = "item000000"
					}
					data := parent.call(b, parent.request(findChild, 0, name, 0))
					if len(data) < 9 || data[0] != findChild {
						b.Fatal("failed to rebind component")
					}
					parent.id = string(data[9 : 9+int(data[8])])
				}
			})
		})
	})
	b.Run("Mixed", func(b *testing.B) {
		dir := b.TempDir()
		scanMixed(b, dir)
		benchmarkTraversal(b, dir, 6)
	})
}

func benchmarkFindPositions(b *testing.B, dir string, n int) {
	f, err := os.Open(dir)
	scanCheck(b, err)
	items, err := f.ReadDir(-1)
	f.Close()
	scanCheck(b, err)
	for i, pos := range []int{0, n / 2, n - 1, -1} {
		b.Run([]string{"FindFirst", "FindMiddle", "FindLast", "FindAbsent"}[i], func(b *testing.B) {
			s := scanServer(b, dir)
			name := "absent"
			if pos >= 0 {
				name = items[pos].Name()
			}
			q := s.request(findChild, 0, name, 0)
			s.measure(b, func() {
				r := s.call(b, q)
				if pos < 0 && r[0] != 0 || pos >= 0 && (r[0] != findChild || int(binary.BigEndian.Uint32(r[1:])) != pos/pageSize*pageSize) {
					b.Fatal("wrong find offset")
				}
			})
		})
	}
}

func nfcCollision(t testing.TB, dir string) string {
	prefix := "x" + strings.Repeat("\u0300", 30)
	for _, pair := range [][2]string{{"é", "e\u0301"}, {prefix + "\u0300", prefix + "\u034f\u0300"}} {
		if norm.NFC.String(pair[0]) != norm.NFC.String(pair[1]) {
			continue
		}
		scanCheck(t, os.WriteFile(filepath.Join(dir, pair[0]), nil, 0600))
		f, err := os.OpenFile(filepath.Join(dir, pair[1]), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if os.IsExist(err) {
			continue
		}
		scanCheck(t, err)
		scanCheck(t, f.Close())
		return norm.NFC.String(pair[0])
	}
	t.Skip("filesystem aliases both NFC pairs")
	return ""
}

func BenchmarkFindChildNFC(b *testing.B) {
	dir := b.TempDir()
	name := nfcCollision(b, dir)
	s := scanServer(b, dir)
	s.measure(b, func() {
		if s.call(b, s.request(findChild, 0, name, 0))[0] != 0 {
			b.Fatal("ambiguous name accepted")
		}
	})
}

func BenchmarkFolderPages(b *testing.B) {
	dir := b.TempDir()
	const n = 10000
	scanFiles(b, dir, n)
	b.Run("All", func(b *testing.B) {
		s := scanServer(b, dir)
		s.measure(b, func() {
			for offset := 0; offset < n; offset += pageSize {
				if r := s.call(b, s.request(0, offset, "", 0)); r[0] != 2 || int(r[1]) != min(pageSize, n-offset) {
					b.Fatal("short page")
				}
			}
		})
	})
	b.Run("RepeatMiddle", func(b *testing.B) {
		s := scanServer(b, dir)
		q := s.request(0, 4992, "", 0)
		s.measure(b, func() {
			for range 3 {
				if s.call(b, q)[0] != 2 {
					b.Fatal("page failed")
				}
			}
		})
	})
	for _, mode := range []string{"Flip", "Repeat", "BuildAndChange", "Expired"} {
		b.Run("Sorted"+mode, func(b *testing.B) {
			s := scanServer(b, dir)
			build := func() string { return scanToken(b, s.call(b, s.request(sortedList, 0, "", 0))) }
			token := build()
			if mode == "Expired" {
				s.e.d.pairs.Lock()
				s.e.d.browser.indices[token].last = time.Now().Add(-indexIdle)
				s.e.d.pairs.Unlock()
			}
			s.measure(b, func() {
				var order byte
				var offset int
				switch mode {
				case "BuildAndChange":
					token = build()
					order = 1
				case "Flip":
					offset = 128
				}
				r := s.call(b, s.request(sortedList, offset, token, order))
				if mode == "Expired" {
					if len(r) != 2 || r[1] != sortExpired {
						b.Fatal("stale snapshot accepted")
					}
				} else if scanToken(b, r) != token {
					b.Fatal("snapshot replaced")
				}
			})
		})
	}
	b.Run("SortedEvict", func(b *testing.B) {
		small := b.TempDir()
		scanFiles(b, small, 10)
		s := scanServer(b, small)
		build := func() { scanToken(b, s.call(b, s.request(sortedList, 0, "", 0))) }
		for range 32 {
			build()
		}
		s.measure(b, build)
		stats, _ := s.e.Stats()
		if stats.Snapshots.Evicted != uint64(b.N) {
			b.Fatal("expected capacity eviction")
		}
	})
}

func (s scanPeer) blocked(t testing.TB, ctx context.Context) scanPipe {
	c := s.start(t, ctx, s.request(streamTree, 0, "", 0))
	var prefix [3]byte
	_, err := io.ReadFull(c, prefix[:])
	scanCheck(t, err)
	if prefix[0] != streamTree || binary.BigEndian.Uint16(prefix[1:]) > treeFrame {
		t.Fatal("no data frame")
	}
	return c
}

func BenchmarkScanStream(b *testing.B) {
	dir := b.TempDir()
	scanFiles(b, dir, 10000)
	for _, mode := range []string{"Repeat3", "Slow", "Disconnect", "Cancel", "Legacy"} {
		b.Run(mode, func(b *testing.B) {
			s := scanServer(b, dir)
			s.measure(b, func() {
				switch mode {
				case "Repeat3":
					for range 3 {
						s.stream(b, 10000, 0)
					}
				case "Slow":
					s.stream(b, 10000, time.Millisecond)
				case "Legacy":
					r := s.call(b, s.request(nameTree, 0, "", 0))
					if len(r) < 4 || r[1] != 0 || binary.BigEndian.Uint16(r[2:]) != 10000 {
						b.Fatal("legacy tree failed")
					}
				default:
					ctx, cancel := context.WithCancel(b.Context())
					c := s.blocked(b, ctx)
					if mode == "Cancel" {
						cancel()
					} else {
						c.Close()
					}
					err := <-c.done
					cancel()
					c.Close()
					if err == nil {
						b.Fatal("interruption ignored")
					}
				}
			})
		})
	}
}

func BenchmarkScanConcurrent(b *testing.B) {
	dirs := make([]string, 5)
	for i := range dirs {
		dirs[i] = b.TempDir()
		scanFiles(b, dirs[i], 1000)
	}
	for _, mode := range []string{"Same", "Different", "WithSort", "WithFind", "Slow"} {
		for _, n := range []int{1, 2, 3, 5} {
			b.Run(fmt.Sprintf("%s/%d", mode, n), func(b *testing.B) {
				s := scanServer(b, dirs[0])
				clients := []scanPeer{s}
				for i := 1; i < n; i++ {
					dir := dirs[0]
					if mode == "Different" {
						dir = dirs[i]
					}
					clients = append(clients, grantScan(b, s.e, dir))
				}
				s.measure(b, func() { concurrentScan(b, clients, mode) })
			})
		}
	}
}

func concurrentScan(t testing.TB, clients []scanPeer, mode string) {
	t.Helper()
	streams := min(len(clients), scanCapacity)
	if (mode == "WithSort" || mode == "WithFind") && len(clients) == 2 {
		streams = 1
	}
	held := make([]scanPipe, streams)
	for i, s := range clients[:streams] {
		held[i] = s.start(t, t.Context(), s.request(streamTree, 0, "", 0))
		defer held[i].Close()
	}
	for _, c := range held {
		if !replyByte(c, streamTree) {
			t.Fatal("missing stream ack")
		}
	}
	for _, s := range clients[streams:] {
		op, arg := byte(streamTree), ""
		switch mode {
		case "WithSort":
			op = sortedList
		case "WithFind":
			op, arg = findChild, "item000001"
		}
		r := s.call(t, s.request(op, 0, arg, 0))
		if r[0] != op || op == sortedList && r[1] != 0 || op == streamTree && (len(r) < 4 || r[len(r)-2] != 0 || r[len(r)-1] != 0) {
			t.Fatal("rejected despite idle filesystem")
		}
	}
	var delay time.Duration
	if mode == "Slow" {
		delay = time.Millisecond
	}
	results := make(chan bool, len(held))
	for _, c := range held {
		go func() {
			rows, err := c.frames(delay)
			results <- err == nil && rows == 1000
		}()
	}
	for range held {
		if !<-results {
			t.Fatal("incomplete concurrent stream")
		}
	}
}

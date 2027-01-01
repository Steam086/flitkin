package core

import (
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func BenchmarkDirectoryCompare(b *testing.B) {
	for _, n := range []int{1000, 10000, 100000} {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			dir := b.TempDir()
			scanFiles(b, dir, n)
			f, err := os.Open(dir)
			scanCheck(b, err)
			items, err := f.ReadDir(-1)
			f.Close()
			scanCheck(b, err)
			if n != 10000 {
				b.Run("FirstPage", func(b *testing.B) {
					s := scanServer(b, dir)
					s.measure(b, func() {
						if p := s.call(b, s.request(0, 0, "", 0)); p[1] != pageSize || p[2] != 1 {
							b.Fatal("bad first page")
						}
					})
				})
			}
			if n == 1000 {
				return
			}
			for _, mode := range []string{"Index", "Head", "Middle", "Last", "Negative", "Changed"} {
				b.Run("Find"+mode, func(b *testing.B) {
					s := scanServer(b, dir)
					s.stream(b, n, 0)
					pos := n / 2
					switch mode {
					case "Head":
						pos = 0
					case "Last":
						pos = n - 1
					}
					name := items[pos].Name()
					if mode == "Negative" {
						name = "absent"
					}
					q := s.request(findChild, 0, name, 0)
					if mode != "Index" {
						s.call(b, q)
					}
					if mode == "Changed" {
						path := filepath.Join(dir, "extra")
						scanCheck(b, os.WriteFile(path, nil, 0600))
						defer os.Remove(path)
					}
					s.measure(b, func() {
						r := s.call(b, q)
						if mode == "Negative" {
							if r[0] != 0 {
								b.Fatal("absent found")
							}
							return
						}
						if r[0] != findChild || mode != "Changed" && binary.BigEndian.Uint32(r[1:]) != uint32(pos/pageSize*pageSize) {
							b.Fatal("lookup")
						}
					})
				})
			}
			if n != 10000 {
				return
			}
			for _, mode := range []string{"WarmPage", "Reverse", "BrowseThenSort", "BrowseThenTree", "WarmAll", "ChangePage", "SortDescending", "SortField", "ParallelFind"} {
				b.Run(mode, func(b *testing.B) {
					s := scanServer(b, dir)
					var token string
					switch mode {
					case "Reverse", "ParallelFind":
					case "BrowseThenSort", "BrowseThenTree":
						s.call(b, s.request(0, 9984, "", 0))
					case "SortDescending", "SortField":
						token = scanToken(b, s.call(b, s.request(sortedList, 0, "", 0)))
					default:
						s.stream(b, n, 0)
					}
					if mode == "ChangePage" {
						path := filepath.Join(dir, "extra")
						scanCheck(b, os.WriteFile(path, nil, 0600))
						defer os.Remove(path)
					}
					var other scanPeer
					if mode == "ParallelFind" {
						other = grantScan(b, s.e, dir)
					}
					page := func(offset int) {
						if p := s.call(b, s.request(0, offset, "", 0)); p[0] != 2 || int(p[1]) != min(pageSize, n-offset) || (p[2] == 1) != (offset+pageSize < n) {
							b.Fatal("page")
						}
					}
					s.measure(b, func() {
						switch mode {
						case "WarmPage", "ChangePage":
							page(4992)
						case "WarmAll":
							for i := 0; i < n; i += pageSize {
								page(i)
							}
						case "Reverse":
							for i := 9984; i >= 0; i -= pageSize {
								page(i)
							}
						case "BrowseThenSort", "SortDescending", "SortField":
							var order byte
							if mode == "SortDescending" {
								order = 4
							} else if mode == "SortField" {
								order = 2
							}
							scanToken(b, s.call(b, s.request(sortedList, 0, token, order)))
						case "BrowseThenTree":
							s.stream(b, n, 0)
						case "ParallelFind":
							a := s.start(b, b.Context(), s.request(findChild, 0, "item000001", 0))
							defer a.Close()
							r := other.call(b, other.request(findChild, 0, "item000002", 0))
							p, err := io.ReadAll(a)
							scanCheck(b, err)
							scanCheck(b, <-a.done)
							if r[0] != findChild || p[0] != findChild {
								b.Fatal("lookup refused")
							}
						}
					})
				})
			}
		})
	}
	b.Run("LocalChange", func(b *testing.B) {
		dir := b.TempDir()
		for i := range 100 {
			p := filepath.Join(dir, fmt.Sprint(i))
			scanCheck(b, os.Mkdir(p, 0700))
			scanFiles(b, p, 100)
		}
		s := scanServer(b, dir)
		s.stream(b, 10100, 0)
		scanCheck(b, os.WriteFile(filepath.Join(dir, "50", "extra"), nil, 0600))
		s.measure(b, func() { s.stream(b, 10101, 0) })
	})
	b.Run("Child", func(b *testing.B) {
		dir := b.TempDir()
		child := filepath.Join(dir, "child")
		scanCheck(b, os.Mkdir(child, 0700))
		scanFiles(b, child, 10000)
		s := scanServer(b, dir)
		s.stream(b, 10001, 0)
		r := s.call(b, s.request(findChild, 0, "child", 0))
		s.id = string(r[9 : 9+int(r[8])])
		s.measure(b, func() { s.stream(b, 10000, 0) })
	})
}

func BenchmarkDirectoryClients(b *testing.B) {
	dirs := make([]string, 5)
	for i := range dirs {
		dirs[i] = b.TempDir()
		scanFiles(b, dirs[i], 1000)
	}
	for _, warm := range []bool{false, true} {
		for _, different := range []bool{false, true} {
			for _, n := range []int{1, 2, 3, 5} {
				b.Run(fmt.Sprintf("Warm%t/Different%t/%d", warm, different, n), func(b *testing.B) {
					clients := make([]scanPeer, n)
					clients[0] = scanServer(b, dirs[0])
					for i := 1; i < n; i++ {
						dir := dirs[0]
						if different {
							dir = dirs[i]
						}
						clients[i] = grantScan(b, clients[0].e, dir)
					}
					if warm {
						for i, s := range clients {
							if different || i == 0 {
								s.stream(b, 1000, 0)
							}
						}
					}
					dur := make([]time.Duration, n)
					clients[0].measure(b, func() {
						pipes := make([]scanPipe, n)
						starts := make([]time.Time, n)
						for i, s := range clients {
							starts[i] = time.Now()
							pipes[i] = s.start(b, b.Context(), s.request(streamTree, 0, "", 0))
							defer pipes[i].Close()
							if !replyByte(pipes[i], streamTree) {
								b.Fatal("missing ack")
							}
							if i >= maxStreams {
								if !replyByte(pipes[i], 255) || !replyByte(pipes[i], 255) {
									b.Fatal("missing rejection")
								}
								<-pipes[i].done
								dur[i] += time.Since(starts[i])
							}
						}
						done := make(chan bool, n)
						for i := range min(n, maxStreams) {
							go func() {
								rows, err := pipes[i].frames(0)
								dur[i] += time.Since(starts[i])
								done <- err == nil && rows == 1000
							}()
						}
						for range min(n, maxStreams) {
							if !<-done {
								b.Fatal("short stream")
							}
						}
					})
					for i, d := range dur {
						b.ReportMetric(float64(d)/float64(b.N)/1e6, fmt.Sprintf("client%d-ms", i+1))
					}
				})
			}
		}
	}
}

func BenchmarkDirectorySmallPage(b *testing.B) {
	for _, n := range []int{0, 10, 128} {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			dir := b.TempDir()
			scanFiles(b, dir, n)
			s := scanServer(b, dir)
			s.measure(b, func() {
				if p := s.call(b, s.request(0, 0, "", 0)); int(p[1]) != n || p[2] != 0 {
					b.Fatal("short page")
				}
			})
		})
	}
}

func BenchmarkDirectoryMixed(b *testing.B) {
	dir := b.TempDir()
	scanFiles(b, dir, 1000)
	for _, op := range []byte{sortedList, findChild} {
		for _, warm := range []bool{false, true} {
			for _, n := range []int{2, 3, 5} {
				b.Run(fmt.Sprintf("Op%d/Warm%t/%d", op, warm, n), func(b *testing.B) {
					clients := make([]scanPeer, n)
					clients[0] = scanServer(b, dir)
					for i := 1; i < n; i++ {
						clients[i] = grantScan(b, clients[0].e, dir)
					}
					if warm {
						clients[0].stream(b, 1000, 0)
					}
					arg := ""
					if op == findChild {
						arg = "item000000"
					}
					dur := make([]time.Duration, n)
					clients[0].measure(b, func() {
						streams := min(n-1, 2)
						pipes := make([]scanPipe, streams)
						started := make([]time.Time, streams)
						for i, s := range clients[:streams] {
							started[i] = time.Now()
							pipes[i] = s.start(b, b.Context(), s.request(streamTree, 0, "", 0))
							defer pipes[i].Close()
							if !replyByte(pipes[i], streamTree) {
								b.Fatal("ack")
							}
						}
						for i := streams; i < n; i++ {
							start := time.Now()
							r := clients[i].call(b, clients[i].request(op, 0, arg, 0))
							dur[i] += time.Since(start)
							if r[0] != op || op == sortedList && r[1] != 0 {
								b.Fatal("admission")
							}
						}
						done := make(chan bool, streams)
						for i := range streams {
							go func() {
								rows, err := pipes[i].frames(0)
								dur[i] += time.Since(started[i])
								done <- err == nil && rows == 1000
							}()
						}
						for range streams {
							if !<-done {
								b.Fatal("short stream")
							}
						}
					})
					for i, d := range dur {
						b.ReportMetric(float64(d)/float64(b.N)/1e6, fmt.Sprintf("client%d-ms", i+1))
					}
				})
			}
		}
	}
}

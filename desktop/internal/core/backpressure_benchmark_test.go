package core

import (
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func loopbackScan(t testing.TB, s scanPeer, small bool) scanPipe {
	t.Helper()
	l, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	scanCheck(t, err)
	defer l.Close()
	c, err := net.DialTCP("tcp4", nil, l.Addr().(*net.TCPAddr))
	scanCheck(t, err)
	a, err := l.AcceptTCP()
	scanCheck(t, err)
	if small {
		scanCheck(t, a.SetWriteBuffer(8192))
		scanCheck(t, c.SetReadBuffer(8192))
	}
	done := make(chan error, 1)
	go func() {
		done <- s.e.d.browse(t.Context(), negotiatedConn{a, testTree}, s.p, false)
		a.Close()
	}()
	c.SetDeadline(time.Now().Add(2 * time.Minute))
	if !expectStandby(c, frameAccept, tailBrowse) {
		t.Fatal("missing offer")
	}
	_, err = c.Write(s.request(streamTree, 0, "", 0))
	scanCheck(t, err)
	return scanPipe{c, done}
}

func firstFrame(t testing.TB, c scanPipe) int {
	t.Helper()
	var p [treeFrame]byte
	_, err := io.ReadFull(c, p[:2])
	scanCheck(t, err)
	n := int(binary.BigEndian.Uint16(p[:]))
	if n < 2 || n > len(p) {
		t.Fatal("expected data")
	}
	_, err = io.ReadFull(c, p[:n])
	scanCheck(t, err)
	return int(binary.BigEndian.Uint16(p[:]))
}

func BenchmarkBackpressure(b *testing.B) {
	dir := b.TempDir()
	scanFiles(b, dir, 10000)
	for _, wire := range []string{"Pipe", "TCP", "TCP8K"} {
		for _, delay := range []int{0, 1, 5, 20, 100} {
			if wire != "Pipe" && delay > 1 {
				continue
			}
			b.Run(fmt.Sprintf("%s/%dms", wire, delay), func(b *testing.B) {
				s := scanServer(b, dir)
				s.measure(b, func() {
					var c scanPipe
					if wire == "Pipe" {
						c = s.start(b, b.Context(), s.request(streamTree, 0, "", 0))
					} else {
						c = loopbackScan(b, s, wire == "TCP8K")
					}
					if drainScan(b, c, time.Duration(delay)*time.Millisecond) != 10000 {
						b.Fatal("short stream")
					}
				})
			})
		}
	}
	for _, mode := range []string{"ACK", "Frame", "Cancel", "Revoke", "Change", "Reconnect32"} {
		b.Run(mode, func(b *testing.B) {
			s := scanServer(b, dir)
			var elapsed time.Duration
			s.measure(b, func() {
				runs := 1
				if mode == "Reconnect32" {
					runs = 32
				}
				for range runs {
					ctx, cancel := context.WithCancel(b.Context())
					c := s.start(b, ctx, s.request(streamTree, 0, "", 0))
					if !replyByte(c, streamTree) {
						b.Fatal("ack")
					}
					n := 0
					if mode != "ACK" {
						n = firstFrame(b, c)
					}
					start := time.Now()
					switch mode {
					case "Change":
						path := filepath.Join(dir, "item009999")
						scanCheck(b, os.WriteFile(path, []byte("changed"), 0600))
						rows, err := c.frames(0)
						scanCheck(b, err)
						if rows+n != 10000 {
							b.Fatal("changed count")
						}
						c.Close()
						cancel()
						return
					case "Revoke":
						scanCheck(b, s.e.RevokeFolder(s.p.Pin, s.id))
					case "Cancel":
						cancel()
					default:
						c.Close()
					}
					if <-c.done == nil {
						b.Fatal("unexpected completion")
					}
					elapsed += time.Since(start)
					c.Close()
					cancel()
				}
			})
			if elapsed != 0 {
				b.ReportMetric(float64(elapsed)/1e6/float64(b.N), "abort-ms/op")
			}
		})
	}
	for _, op := range []byte{0, findChild, sortedList, streamTree} {
		b.Run(fmt.Sprintf("Paused/Op%d", op), func(b *testing.B) {
			s := scanServer(b, dir)
			for range 2 {
				slow := grantScan(b, s.e, dir)
				c := slow.blocked(b, b.Context())
				defer func() { c.Close(); <-c.done }()
			}
			arg := ""
			if op == findChild {
				arg = "item000000"
			}
			s.measure(b, func() {
				r := s.call(b, s.request(op, 0, arg, 0))
				if len(r) == 0 {
					b.Fatal("no reply")
				}
			})
		})
	}
}

func BenchmarkScheduler(b *testing.B) {
	var dirs [8]string
	for i := range dirs {
		dirs[i] = b.TempDir()
		scanFiles(b, dirs[i], 1000)
	}
	for _, different := range []bool{false, true} {
		for _, n := range []int{1, 2, 3, 5, 8} {
			b.Run(fmt.Sprintf("Different%t/%d", different, n), func(b *testing.B) {
				clients := make([]scanPeer, n)
				clients[0] = scanServer(b, dirs[0])
				for i := 1; i < n; i++ {
					dir := dirs[0]
					if different {
						dir = dirs[i]
					}
					clients[i] = grantScan(b, clients[0].e, dir)
				}
				dur := make([]time.Duration, n)
				clients[0].measure(b, func() {
					pipes := make([]scanPipe, n)
					start := make([]time.Time, n)
					for i, s := range clients {
						start[i] = time.Now()
						pipes[i] = s.start(b, b.Context(), s.request(streamTree, 0, "", 0))
						defer pipes[i].Close()
						if !replyByte(pipes[i], streamTree) {
							b.Fatal("ack")
						}
					}
					done := make(chan bool, n)
					for i, p := range pipes {
						go func() {
							delay := time.Duration(i%3) * time.Millisecond
							rows, err := p.frames(delay)
							if err == errManifest {
								<-p.done
							}
							dur[i] += time.Since(start[i])
							done <- rows == 1000 && err == nil || rows == 0 && err == errManifest
						}()
					}
					for range n {
						if !<-done {
							b.Fatal("incomplete stream")
						}
					}
				})
				st, _ := clients[0].e.Stats()
				a := st.Operations["stream_tree"]
				if a.Succeeded+a.Rejected != uint64(n*b.N) || a.Returned != 1000*a.Succeeded {
					b.Fatal("unaccounted client")
				}
				for i, d := range dur {
					b.ReportMetric(float64(d)/1e6/float64(b.N), fmt.Sprintf("client%d-ms", i+1))
				}
			})
		}
	}
}

func TestBackpressureResources(t *testing.T) {
	if os.Getenv("FLITKIN_SCAN_MEMORY") != "1" {
		t.Skip("opt-in heap and FD sampling")
	}
	sample := func() [3]int64 {
		var m runtime.MemStats
		runtime.ReadMemStats(&m)
		dir := "/dev/fd"
		if runtime.GOOS == "linux" {
			dir = "/proc/self/fd"
		}
		fd, err := os.ReadDir(dir)
		if err != nil {
			t.Error(err)
		}
		return [3]int64{int64(m.HeapAlloc), int64(len(fd)), int64(runtime.NumGoroutine())}
	}
	for _, shape := range []string{"Flat", "Deep", "Paused", "Reconnect"} {
		t.Run(shape, func(t *testing.T) {
			dir := t.TempDir()
			rows := 10000
			if shape == "Deep" {
				rows = scanBranch(t, dir, 40)
			} else {
				if shape == "Flat" {
					rows = 100000
				}
				scanFiles(t, dir, rows)
			}
			s := scanServer(t, dir)
			clients := []scanPeer{s}
			if shape == "Paused" {
				for range 7 {
					clients = append(clients, grantScan(t, s.e, dir))
				}
			}
			runtime.GC()
			base := sample()
			stop := make(chan struct{})
			result := make(chan [3]int64, 1)
			go func() {
				peak := base
				ticker := time.NewTicker(time.Millisecond)
				defer ticker.Stop()
				for {
					v := sample()
					for i := range v {
						peak[i] = max(peak[i], v[i])
					}
					select {
					case <-stop:
						result <- peak
						return
					case <-ticker.C:
					}
				}
			}()
			defer func() {
				if stop != nil {
					close(stop)
				}
			}()
			if shape == "Paused" {
				pipes := make([]scanPipe, len(clients))
				for i, p := range clients {
					pipes[i] = p.start(t, t.Context(), p.request(streamTree, 0, "", 0))
					if !replyByte(pipes[i], streamTree) {
						t.Fatal("ack")
					}
				}
				time.Sleep(250 * time.Millisecond)
				for _, p := range pipes {
					p.Close()
					<-p.done
				}
			} else if shape == "Reconnect" {
				for range 100 {
					p := s.blocked(t, t.Context())
					p.Close()
					<-p.done
				}
			} else {
				s.stream(t, rows, 0)
				s.stream(t, rows, 0)
			}
			close(stop)
			peak := <-result
			stop = nil
			runtime.GC()
			after := sample()
			st, _ := s.e.Stats()
			t.Logf("sample %s base=%v peak=%v after=%v build=%d active=%d rejected=%d", shape, base, peak, after, st.DirectoryCache.PeakBuildingBytes, st.DirectoryCache.Active, st.Operations["stream_tree"].Rejected)
			if st.Slots.Active != 0 || st.DirectoryCache.Active != 0 || st.DirectoryCache.BuildingBytes != 0 {
				t.Fatal("resource leak")
			}
		})
	}
}

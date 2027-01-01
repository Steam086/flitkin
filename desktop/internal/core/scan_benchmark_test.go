package core

import (
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"flitkin/internal/api"
)

var scanReport = func(*Engine) func(*testing.B) { return func(*testing.B) {} }

func scanCheck(t testing.TB, err error) {
	t.Helper()
	if err != nil {
		t.Fatalf("fixture or exchange failed: %T", err)
	}
}

func scanFiles(t testing.TB, dir string, n int) {
	t.Helper()
	for i := range n {
		scanCheck(t, os.WriteFile(filepath.Join(dir, fmt.Sprintf("item%06d", i)), nil, 0600))
	}
}

type scanPeer struct {
	e  *Engine
	p  device
	id string
}

func scanServer(t testing.TB, dir string) scanPeer {
	e := &Engine{d: &desktop{dir: t.TempDir()}, phones: make(map[string]*controller)}
	t.Cleanup(func() {
		e.d.pairs.Lock()
		defer e.d.pairs.Unlock()
		if closer, ok := any(&e.d.browser).(interface{ shutdown() }); ok {
			closer.shutdown()
		} else if timer := e.d.browser.expiry; timer != nil {
			timer.Stop()
		}
	})
	return grantScan(t, e, dir)
}

func grantScan(t testing.TB, e *Engine, dir string) scanPeer {
	t.Helper()
	p := device{Pin: fmt.Sprintf("%064x", len(e.phones)+1), IP: "192.0.2.1"}
	scanCheck(t, e.d.save(p))
	e.phones[p.Pin] = &controller{phone: p}
	scanCheck(t, e.GrantFolder(p.Pin, api.FolderGrant{Name: "fixture", Path: dir}))
	list, err := e.Folders(p.Pin)
	scanCheck(t, err)
	return scanPeer{e, p, sortPrefix + list[0].ID}
}

func (s scanPeer) request(op byte, offset int, arg string, order byte) []byte {
	q := binary.BigEndian.AppendUint32(append([]byte{op, byte(len(s.id))}, s.id...), uint32(offset))
	if op == sortedList {
		q = append(q, order)
	}
	if op == sortedList || op == findChild {
		q = append(append(q, byte(len(arg))), arg...)
	}
	return q
}

type scanPipe struct {
	net.Conn
	done <-chan error
}

func (s scanPeer) start(t testing.TB, ctx context.Context, q []byte) scanPipe {
	t.Helper()
	a, c := net.Pipe()
	done := make(chan error, 1)
	go func() {
		done <- s.e.d.browse(ctx, negotiatedConn{a, testTree}, s.p, false)
		a.Close()
	}()
	c.SetDeadline(time.Now().Add(2 * time.Minute))
	if !expectStandby(c, frameAccept, tailBrowse) {
		t.Fatal("missing browse offer")
	}
	_, err := c.Write(q)
	scanCheck(t, err)
	return scanPipe{c, done}
}

func (s scanPeer) call(t testing.TB, q []byte) []byte {
	t.Helper()
	c := s.start(t, t.Context(), q)
	defer c.Close()
	data, err := io.ReadAll(c)
	scanCheck(t, err)
	scanCheck(t, <-c.done)
	if len(data) == 0 {
		t.Fatal("missing response")
	}
	return data
}

func drainScan(t testing.TB, c scanPipe, delay time.Duration) int {
	t.Helper()
	defer c.Close()
	if !replyByte(c, streamTree) {
		t.Fatal("missing tree ack")
	}
	rows, err := c.frames(delay)
	scanCheck(t, err)
	return rows
}

func (c scanPipe) frames(delay time.Duration) (int, error) {
	var buf [treeFrame]byte
	rows := 0
	for {
		if _, err := io.ReadFull(c, buf[:2]); err != nil {
			return rows, err
		}
		n := int(binary.BigEndian.Uint16(buf[:]))
		if n == 0 {
			return rows, <-c.done
		}
		if n < 2 || n > len(buf) {
			return rows, errManifest
		}
		if delay > 0 {
			time.Sleep(delay)
		}
		if _, err := io.ReadFull(c, buf[:n]); err != nil {
			return rows, err
		}
		rows += int(binary.BigEndian.Uint16(buf[:]))
	}
}

func scanToken(t testing.TB, data []byte) string {
	t.Helper()
	if len(data) < 4 || data[0] != sortedList || data[1] != 0 {
		t.Fatal("missing snapshot")
	}
	return string(data[3 : 3+int(data[2])])
}

func (s scanPeer) measure(b *testing.B, run func()) {
	b.ReportAllocs()
	report := scanReport(s.e)
	for b.Loop() {
		run()
	}
	b.ReportMetric(float64(b.Elapsed())/1e6/float64(b.N), "ms/op")
	report(b)
}

func BenchmarkScanBaseline(b *testing.B) {
	dir := b.TempDir()
	const n = 10000
	scanFiles(b, dir, n)
	for _, tc := range []struct {
		name         string
		op           byte
		offset, work int
	}{
		{"BrowseFirst", 0, 0, 129}, {"BrowseMiddle", 0, 4992, 5121}, {"BrowseLast", 0, 9984, n},
		{"SortedNew", sortedList, 0, n}, {"SortedHit", sortedList, 128, 128},
		{"Stream", streamTree, 0, n}, {"FindChild", findChild, 0, n},
	} {
		b.Run(tc.name, func(b *testing.B) {
			s := scanServer(b, dir)
			var arg string
			if tc.op == findChild {
				arg = "item005000"
			}
			if tc.op == sortedList && tc.offset > 0 {
				arg = scanToken(b, s.call(b, s.request(sortedList, 0, "", 0)))
			}
			q := s.request(tc.op, tc.offset, arg, 0)
			s.measure(b, func() {
				if tc.op == streamTree {
					if drainScan(b, s.start(b, b.Context(), q), 0) != n {
						b.Fatal("short tree")
					}
					return
				}
				r := s.call(b, q)
				if r[0] == 0 || tc.op == sortedList && r[1] != 0 {
					b.Fatal("request failed")
				}
			})
			b.ReportMetric(float64(tc.work)*float64(b.N)/b.Elapsed().Seconds(), "work-entries/s")
		})
	}
}

func scanSizes() []int {
	sizes := []int{1000, 10000, 50000, 100000}
	if os.Getenv("FLITKIN_SEARCH_LARGE") == "1" {
		sizes = append(sizes, 500000)
	}
	return sizes
}

func BenchmarkTreeMemory(b *testing.B) {
	for _, n := range scanSizes() {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			b.ReportAllocs()
			var size int
			for b.Loop() {
				var err error
				size, err = syntheticTree(io.Discard, n)
				if err != nil {
					b.Fatal(err)
				}
			}
			b.ReportMetric(float64(size), "encoded-B/op")
			b.ReportMetric(float64(n*b.N)/b.Elapsed().Seconds(), "entries/s")
			b.ReportMetric(float64(b.Elapsed())/1e6/float64(b.N), "ms/op")
		})
	}
}

func scanMixed(t testing.TB, dir string) {
	for _, name := range []string{"年度报告", "english", "123", "e\u0301", strings.Repeat("a", 210), ".hidden", strings.Repeat("b", 221)} {
		scanCheck(t, os.WriteFile(filepath.Join(dir, name), nil, 0600))
	}
	scanCheck(t, os.Mkdir(filepath.Join(dir, "empty"), 0700))
	scanCheck(t, os.Symlink(dir, filepath.Join(dir, "loop")))
}

package core

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

func BenchmarkDirectoryBulk(b *testing.B) {
	if os.Getenv("FLITKIN_BULK_MATRIX") != "1" {
		b.Skip("opt-in APFS matrix")
	}
	for _, shape := range []string{"1000", "10000", "50000", "100000", "Long", "Unicode", "100x100", "1000x100", "Deep40", "LateChange", "MidChange", "Readers2", "Readers5"} {
		b.Run(shape, func(b *testing.B) {
			dir := b.TempDir()
			cacheVersion(b, dir, true)
			n, readers := 10000, 1
			switch shape {
			case "100x100", "1000x100":
				dirs := 100
				if shape == "1000x100" {
					dirs = 1000
				}
				for i := range dirs {
					child := filepath.Join(dir, fmt.Sprint(i))
					scanCheck(b, os.Mkdir(child, 0700))
					scanFiles(b, child, 100)
				}
				n = 101 * dirs
			case "Deep40":
				n = scanBranch(b, dir, 40)
			case "Long", "Unicode":
				prefix := strings.Repeat("a", 190)
				if shape == "Unicode" {
					prefix = "中文💡e\u0301"
				}
				for i := range n {
					scanCheck(b, os.WriteFile(filepath.Join(dir, fmt.Sprintf("%s%06d", prefix, i)), nil, 0600))
				}
			default:
				switch shape {
				case "1000":
					n = 1000
				case "50000":
					n = 50000
				case "100000":
					n = 100000
				case "Readers2":
					readers = 2
				case "Readers5":
					readers = 5
				}
				scanFiles(b, dir, n)
			}
			for _, kb := range []int{16, 32, 64, 128, 256} {
				b.Run(fmt.Sprint(kb), func(b *testing.B) {
					s := scanServer(b, dir)
					s.e.d.browser.cache.bulkWindow = kb << 10
					clients := []scanPeer{s}
					for len(clients) < readers {
						clients = append(clients, grantScan(b, s.e, dir))
					}
					s.stream(b, n, 0)
					f, err := os.Open(dir)
					scanCheck(b, err)
					names, err := f.Readdirnames(-1)
					scanCheck(b, err)
					f.Close()
					last := filepath.Join(dir, names[len(names)-1])
					if shape == "LateChange" {
						scanCheck(b, os.WriteFile(last, []byte("x"), 0600))
						defer os.Truncate(last, 0)
					}
					if shape == "MidChange" {
						defer os.Truncate(last, 0)
					}
					s.measure(b, func() {
						if readers == 1 && shape != "MidChange" {
							s.stream(b, n, 0)
							return
						}
						pipes := make([]scanPipe, readers)
						for i, p := range clients {
							pipes[i] = p.start(b, b.Context(), p.request(streamTree, 0, "", 0))
							defer pipes[i].Close()
							if !replyByte(pipes[i], streamTree) {
								b.Fatal("ack")
							}
						}
						if shape == "MidChange" {
							var header [2]byte
							_, err := io.ReadFull(pipes[0], header[:])
							scanCheck(b, err)
							scanCheck(b, os.WriteFile(last, []byte("x"), 0600))
							pipes[0].Conn = prefixConn{pipes[0].Conn, io.MultiReader(bytes.NewReader(header[:]), pipes[0].Conn)}
						}
						done := make(chan bool, readers)
						for _, c := range pipes {
							go func() { rows, err := c.frames(0); done <- rows == n && err == nil }()
						}
						for range readers {
							if !<-done {
								b.Fatal("stream")
							}
						}
					})
					st := s.stats(b).Operations["stream_tree"]
					if st.BulkCalls == 0 || strings.HasSuffix(shape, "Change") && st.CacheFallbacks == 0 {
						b.Fatal("expected verification")
					}
					b.ReportMetric(float64(st.BulkReadNS)/1e6, "attr-ms")
					b.ReportMetric(float64(st.BulkCompareNS)/1e6, "parse-ms")
					b.ReportMetric(float64(st.BulkPeak), "scratch-B")
				})
			}
		})
	}
}

type prefixConn struct {
	net.Conn
	reader io.Reader
}

func (c prefixConn) Read(p []byte) (int, error) { return c.reader.Read(p) }

func TestDirectoryVersionBulkRecord(t *testing.T) {
	dir := t.TempDir()
	cacheVersion(t, dir, true)
	scanFiles(t, dir, 1)
	info, err := os.Lstat(filepath.Join(dir, "item000000"))
	scanCheck(t, err)
	d := new(directoryData)
	d.append(directoryRow{info, info.Name()})
	f, err := os.Open(dir)
	scanCheck(t, err)
	defer f.Close()
	_, bulk := attrCalls()
	if bulk == nil {
		t.Skip("no getattrlistbulk")
	}
	attrs := unix.Attrlist{Bitmapcount: 5, Commonattr: verifyCommon, Fileattr: unix.ATTR_FILE_DATALENGTH}
	b := make([]byte, 16<<10)
	if n := bulk(int32(f.Fd()), &attrs, &b[0], uintptr(len(b)), unix.FSOPT_PACK_INVAL_ATTRS); n != 1 {
		t.Fatal("missing record")
	}
	b = b[:binary.NativeEndian.Uint32(b)]
	if n, ok := verifyBatch(b, 1, d, 0); !ok || n != 1 {
		t.Fatal("valid record")
	}
	for i := range len(b) {
		if _, ok := verifyBatch(b[:i], 1, d, 0); ok {
			t.Fatal("truncation", i)
		}
	}
	start := 28 + int(binary.NativeEndian.Uint32(b[28:]))
	for _, i := range []int{0, 4, 16, 24, 28, 32, 36, 40, 44, 52, 60, 64, 72, start, start + len(info.Name())} {
		bad := bytes.Clone(b)
		bad[i] ^= 1
		if _, ok := verifyBatch(bad, 1, d, 0); ok {
			t.Fatal("accepted corrupt field", i)
		}
	}
	if _, ok := verifyBatch(b, 2, d, 0); ok {
		t.Fatal("missing second record")
	}
}

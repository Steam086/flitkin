package core

import (
	"bytes"
	"crypto/tls"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"flitkin/internal/files"
)

type probeStream struct {
	net.Conn
	request bytes.Reader
}

func (c *probeStream) Read(p []byte) (int, error)     { return c.request.Read(p) }
func (c *probeStream) Write(p []byte) (int, error)    { return len(p), nil }
func (*probeStream) SetReadDeadline(time.Time) error  { return nil }
func (*probeStream) SetWriteDeadline(time.Time) error { return nil }

func BenchmarkStreamProbe(b *testing.B) {
	f, info := streamFixture(b)
	for _, size := range []int{0, 16 << 10, 64 << 10, streamBlock} {
		b.Run(fmt.Sprint(size), func(b *testing.B) {
			var request []byte
			if size != 0 {
				request = binary.BigEndian.AppendUint32(make([]byte, 8), uint32(size))
			}
			c := &probeStream{}
			for b.Loop() {
				c.request.Reset(request)
				if err := serveStream(b.Context(), c, f, info, false); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func streamFixture(b testing.TB) (*os.File, os.FileInfo) {
	b.Helper()
	f, err := os.Create(filepath.Join(b.TempDir(), "sample.bin"))
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { f.Close() })
	block := make([]byte, streamBlock)
	for i := range block {
		block[i] = byte(i % 251)
	}
	for range 64 {
		if _, err := f.Write(block); err != nil {
			b.Fatal(err)
		}
	}
	info, err := f.Stat()
	if err != nil {
		b.Fatal(err)
	}
	return f, info
}

func BenchmarkStreamStages(b *testing.B) {
	f, source := streamFixture(b)
	for _, size := range []int{16 << 10, 64 << 10, streamBlock} {
		for _, stride := range []int64{1, 157} {
			b.Run(fmt.Sprintf("ReadAt/%d/stride=%d", size, stride), func(b *testing.B) {
				buf := make([]byte, size)
				var off int64
				b.SetBytes(int64(size))
				for b.Loop() {
					if _, err := f.ReadAt(buf, off); err != nil {
						b.Fatal(err)
					}
					off = (off + stride*int64(size)) % source.Size()
				}
			})
		}
	}
	b.Run("Stat", func(b *testing.B) {
		for b.Loop() {
			if _, err := f.Stat(); err != nil {
				b.Fatal(err)
			}
		}
	})
	now, err := f.Stat()
	if err != nil {
		b.Fatal(err)
	}
	b.Run("SameSource", func(b *testing.B) {
		for b.Loop() {
			if !files.SameSource(source, now) {
				b.Fatal("source changed")
			}
		}
	})
	b.Run("GrantContext", func(b *testing.B) {
		ctx := b.Context()
		for b.Loop() {
			if ctx.Err() != nil {
				b.Fatal(ctx.Err())
			}
		}
	})
	a, z := streamTCP(b)
	defer a.Close()
	defer z.Close()
	b.Run("SetReadDeadline", func(b *testing.B) {
		for b.Loop() {
			if err := a.SetReadDeadline(time.Now().Add(6 * time.Minute)); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("SetWriteDeadline", func(b *testing.B) {
		for b.Loop() {
			if err := a.SetWriteDeadline(time.Now().Add(20 * time.Second)); err != nil {
				b.Fatal(err)
			}
		}
	})
}

func streamTCP(b *testing.B) (*net.TCPConn, *net.TCPConn) {
	b.Helper()
	l, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		b.Fatal(err)
	}
	defer l.Close()
	client, err := net.DialTCP("tcp4", nil, l.Addr().(*net.TCPAddr))
	if err != nil {
		b.Fatal(err)
	}
	server, err := l.AcceptTCP()
	if err != nil {
		client.Close()
		b.Fatal(err)
	}
	return client, server
}

type measuredStream struct {
	net.Conn
	writeTime time.Duration
	writes    int
}

func (c *measuredStream) Write(p []byte) (int, error) {
	start := time.Now()
	n, err := c.Conn.Write(p)
	c.writeTime += time.Since(start)
	c.writes++
	return n, err
}

func BenchmarkStreamTLS(b *testing.B) {
	for _, tc := range []struct {
		size int
		slow bool
	}{{16 << 10, false}, {64 << 10, false}, {streamBlock, false}, {streamBlock, true}} {
		b.Run(fmt.Sprintf("%d/slow=%t", tc.size, tc.slow), func(b *testing.B) {
			benchmarkStreamTLS(b, tc.size, tc.slow, nil)
		})
	}
}

func benchmarkStreamTLS(b *testing.B, size int, slow bool, snapshot func(client, server *net.TCPConn)) {
	fixture := newBatchFixture(b)
	file, source := streamFixture(b)
	a, z := streamTCP(b)
	defer a.Close()
	defer z.Close()
	if slow {
		if err := a.SetReadBuffer(32 << 10); err != nil {
			b.Fatal(err)
		}
		if err := z.SetWriteBuffer(32 << 10); err != nil {
			b.Fatal(err)
		}
	}
	raw := &measuredStream{Conn: z}
	server := tls.Server(raw, &tls.Config{MinVersion: tls.VersionTLS13,
		Certificates: []tls.Certificate{fixture.d.cert}, ClientAuth: tls.RequireAnyClientCert})
	conn := &measuredStream{Conn: server}
	done := make(chan error, 1)
	go func() {
		defer z.Close()
		if err := server.Handshake(); err != nil {
			done <- err
			return
		}
		if fingerprint(server.ConnectionState().PeerCertificates[0].Raw) != fixture.peer.Pin {
			done <- errUnknown
			return
		}
		raw.writes = 0
		done <- serveStream(b.Context(), conn, file, source, false)
	}()
	client, err := fixture.dial(a)
	if err != nil {
		b.Fatal(err)
	}
	buf := make([]byte, size+4)
	if _, err := io.ReadFull(client, buf[:17]); err != nil || buf[0] != streamFile {
		b.Fatal("stream header", err)
	}
	var req [12]byte
	binary.BigEndian.PutUint32(req[8:], uint32(size))
	var at int64
	b.SetBytes(int64(size))
	for b.Loop() {
		binary.BigEndian.PutUint64(req[:], uint64(at))
		if _, err := client.Write(req[:]); err != nil {
			b.Fatal(err)
		}
		if slow {
			time.Sleep(2 * time.Millisecond)
			if snapshot != nil {
				snapshot(a, z)
			}
		}
		if _, err := io.ReadFull(client, buf); err != nil || binary.BigEndian.Uint32(buf) != uint32(size) {
			b.Fatal("stream response", err)
		}
		at = (at + 157*int64(size)) % source.Size()
	}
	if err := client.CloseWrite(); err != nil {
		b.Fatal(err)
	}
	if err := <-done; err != nil {
		b.Fatal(err)
	}
	if conn.writes != b.N+1 {
		b.Fatal("unexpected number of application writes", conn.writes)
	}
	b.ReportMetric(float64(conn.writeTime.Nanoseconds())/float64(b.N), "ns/TLS-Write")
	b.ReportMetric(float64(raw.writes)/float64(b.N), "TCP-writes/op")
}

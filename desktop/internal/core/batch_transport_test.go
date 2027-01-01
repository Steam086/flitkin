package core

import (
	"bytes"
	"crypto/sha256"
	"crypto/tls"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"flitkin/internal/api"
	"flitkin/internal/files"
)

type batchFixture struct {
	tb     testing.TB
	d      *desktop
	peer   device
	dir    string
	sender tls.Certificate
}

func newBatchFixture(t testing.TB) batchFixture {
	d, err := loadDesktop(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cert, _, err := generate()
	if err != nil {
		t.Fatal(err)
	}
	p := device{Pin: fingerprint(cert.Certificate[0]), IP: "192.0.2.1", Name: "sender"}
	if err = d.save(p); err != nil {
		t.Fatal(err)
	}
	return batchFixture{t, d, p, t.TempDir(), cert}
}

func (f batchFixture) connect(extended bool) (*channel, <-chan error) {
	t := f.tb
	a, b := net.Pipe()
	a.SetDeadline(time.Now().Add(15 * time.Second))
	b.SetDeadline(time.Now().Add(15 * time.Second))
	server := tls.Server(b, &tls.Config{Certificates: []tls.Certificate{f.d.cert}, ClientAuth: tls.RequireAnyClientCert, NextProtos: []string{phoneDataALPN}})
	done := make(chan error, 1)
	go func() {
		defer b.Close()
		if err := server.Handshake(); err != nil {
			done <- err
			return
		}
		if fingerprint(server.ConnectionState().PeerCertificates[0].Raw) != f.peer.Pin {
			done <- errUnknown
			return
		}
		ch := acceptOpen(server, tailUpload)
		if ch == nil {
			done <- errUnknown
			return
		}
		if !extended {
			ch.selected = capTypedOffer
		}
		done <- f.d.receive(t.Context(), ch, f.peer, f.dir, func(transfer) {})
	}()
	client, err := f.dial(a)
	if err != nil {
		t.Fatal(err)
	}
	if client.negotiate(tailUpload, phoneDataALPN, false, nil) != nil || batchWire(client) != extended {
		t.Fatal("wrong TLS capability")
	}
	return client, done
}

func (f batchFixture) dial(a net.Conn) (*channel, error) {
	c := tls.Client(a, &tls.Config{Certificates: []tls.Certificate{f.sender}, NextProtos: []string{phoneDataALPN}, InsecureSkipVerify: true,
		VerifyConnection: func(s tls.ConnectionState) error {
			if len(s.PeerCertificates) != 1 || !bytes.Equal(s.PeerCertificates[0].Raw, f.d.cert.Certificate[0]) {
				return errUnknown
			}
			return nil
		}})
	return &channel{Conn: c}, c.Handshake()
}

func (f batchFixture) partial(t *testing.T, name string, data []byte) {
	t.Helper()
	c, done := f.connect(true)
	head, err := files.Metadata(name, api.ResumeMin)
	must(t, err)
	_, err = c.Write(append(fileOffer(head), make([]byte, 16)...))
	must(t, err)
	if !accepted(c) {
		t.Fatal("not accepted")
	}
	var offset int64
	must(t, binary.Read(c, binary.BigEndian, &offset))
	if offset != 0 {
		t.Fatalf("unexpected offset %d", offset)
	}
	_, err = c.Write(data)
	must(t, err)
	c.Close()
	if <-done == nil {
		t.Fatal("saved interrupted transfer")
	}
}

func TestInboxCheckpoints(t *testing.T) {
	f := newBatchFixture(t)
	data := bytes.Repeat([]byte{37}, api.ResumeMin)
	f.partial(t, "big.bin", data[:checkpoint+777])
	f.partial(t, "other.bin", data[:345])
	if entries, _ := os.ReadDir(f.dir); len(entries) != 0 {
		t.Fatal("partial exposed")
	}
	path := filepath.Join(t.TempDir(), "big.bin")
	for i, offset := range []int64{checkpoint + 777, checkpoint} {
		data[checkpoint+1] = 45
		must(t, os.WriteFile(path, data, 0600))
		c, done := f.connect(true)
		b := newOutgoing(1)
		b.stream = c
		first := int64(-1)
		r, err := f.d.send(t.Context(), f.peer, path, func(sent, total int64) {
			if first < 0 {
				first = sent
			}
		}, nil, b)
		if first != offset {
			t.Fatalf("offset %d, want %d", first, offset)
		}
		if i == 0 {
			if err == nil || api.Code(err) != "FILE_CHANGED" || <-done == nil {
				t.Fatalf("changed prefix: %v", err)
			}
			continue
		}
		must(t, err)
		must(t, <-done)
		got, err := os.ReadFile(filepath.Join(f.dir, r.name))
		must(t, err)
		if !bytes.Equal(data, got) {
			t.Fatal("wrong resumed body")
		}
	}
	entries, err := os.ReadDir(f.d.partsDir())
	must(t, err)
	if len(entries) != 1 {
		t.Fatal("lost other checkpoint")
	}
}

func TestInboxRetryAfterRestart(t *testing.T) {
	for _, cut := range []int{api.ResumeMin * 9 / 10, api.ResumeMin} {
		t.Run(fmt.Sprint(cut), func(t *testing.T) {
			f := newBatchFixture(t)
			data := bytes.Repeat([]byte{73}, api.ResumeMin)
			f.partial(t, "restart.bin", data[:cut])
			var err error
			f.d, err = loadDesktop(filepath.Dir(f.d.dir))
			must(t, err)
			path := filepath.Join(t.TempDir(), "restart.bin")
			must(t, os.WriteFile(path, data, 0600))
			c, done := f.connect(true)
			b := newOutgoing(1)
			b.stream = c
			first := int64(-1)
			r, err := f.d.send(t.Context(), f.peer, path, func(sent, _ int64) {
				if first < 0 {
					first = sent
				}
			}, nil, b)
			must(t, err)
			must(t, <-done)
			got, err := os.ReadFile(filepath.Join(f.dir, r.name))
			must(t, err)
			if first != int64(cut) || !bytes.Equal(data, got) {
				t.Fatalf("offset %d, want %d; saved %d bytes", first, cut, len(got))
			}
		})
	}
}

func TestReceiptQueriesAreReadOnly(t *testing.T) {
	f := newBatchFixture(t)
	body := []byte("once")
	hash := sha256.Sum256(body)
	token := [16]byte{5}
	head, err := files.Metadata("one", int64(len(body)))
	must(t, err)
	c, done := f.connect(true)
	_, err = c.Write(append(fileOffer(head), token[:]...))
	must(t, err)
	if !accepted(c) {
		t.Fatal("no ack")
	}
	_, err = c.Write(append(body, hash[:]...))
	must(t, err)
	c.Close()
	if <-done == nil {
		t.Fatal("receipt unexpectedly delivered")
	}
	for i := 0; i < 3; i++ {
		c, done = f.connect(true)
		msg := []byte{offerReceipt, 0, 0}
		msg = append(append(msg, token[:]...), hash[:]...)
		if i == 0 {
			msg[3]++
		}
		if i == 1 {
			msg[len(msg)-1]++
		}
		_, err = c.Write(msg)
		must(t, err)
		r, err := readReceipt(c, hash[:], receipt{}, time.Now())
		if i != 2 && !errors.Is(err, errReceipt) || i == 2 && (err != nil || r.name != "one") {
			t.Fatalf("%d: %+v %v", i, r, err)
		}
		c.Close()
		must(t, <-done)
	}
	entries, _ := os.ReadDir(f.dir)
	rows, err := f.d.history()
	must(t, err)
	if len(entries) != 1 || len(rows) != 1 {
		t.Fatal("replayed transfer")
	}
}

func BenchmarkLargeFile(b *testing.B) {
	if os.Getenv("FLITKIN_BENCH") != "1" {
		b.Skip("set FLITKIN_BENCH=1 for the 4 GiB test")
	}
	const size = int64(4) << 30
	f := newBatchFixture(b)
	path := filepath.Join(b.TempDir(), "large.bin")
	if err := os.WriteFile(path, nil, 0600); err != nil {
		b.Fatal(err)
	}
	if err := os.Truncate(path, size); err != nil {
		b.Fatal(err)
	}
	var setup, offer, body, finish time.Duration
	b.SetBytes(size)
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		start := time.Now()
		c, done := f.connect(true)
		ready := time.Now()
		job := newOutgoing(1)
		job.stream = c
		var accepted, sent time.Time
		r, err := f.d.send(b.Context(), f.peer, path, func(n, total int64) {
			if n == 0 {
				accepted = time.Now()
			}
			if n == total {
				sent = time.Now()
			}
		}, nil, job)
		if err != nil || r.size != size {
			b.Fatal(r, err)
		}
		if err = <-done; err != nil {
			b.Fatal(err)
		}
		setup += ready.Sub(start)
		offer += accepted.Sub(ready)
		body += sent.Sub(accepted)
		finish += time.Since(sent)
		b.StopTimer()
		if err = os.Remove(filepath.Join(f.dir, r.name)); err != nil {
			b.Fatal(err)
		}
		b.StartTimer()
	}
	for k, d := range map[string]time.Duration{"tls-ready": setup, "offer": offer, "body": body, "finalize-receipt": finish} {
		b.ReportMetric(float64(d)/float64(b.N)/1e6, "ms/"+k)
	}
}

func BenchmarkFileBatch(b *testing.B) {
	for _, size := range []int{4096, 1 << 20, 32 << 20} {
		for _, extended := range []bool{false, true} {
			b.Run(fmt.Sprintf("%dB/lease=%t", size, extended), func(b *testing.B) {
				f := newBatchFixture(b)
				count := 1000
				if size == 1<<20 {
					count = 100
				}
				if size > 1<<20 {
					count = 4
				}
				dir := b.TempDir()
				data := make([]byte, size)
				paths := make([]string, count)
				for i := range paths {
					paths[i] = filepath.Join(dir, fmt.Sprintf("%04d.bin", i))
					if err := os.WriteFile(paths[i], data, 0600); err != nil {
						b.Fatal(err)
					}
				}
				b.SetBytes(int64(count * size))
				b.ReportAllocs()
				b.ResetTimer()
				for range b.N {
					job := newOutgoing(count)
					for i, path := range paths {
						job.headers[i], _ = files.Metadata(filepath.Base(path), int64(size))
					}
					var done <-chan error
					for i, path := range paths {
						if job.stream == nil {
							job.stream, done = f.connect(extended)
						}
						job.index = i
						got, err := f.d.send(b.Context(), f.peer, path, nil, nil, job)
						if err != nil || got.size != int64(size) {
							b.Fatal(got, err)
						}
						if (job.stream != nil) != (extended && i+1 < count) {
							b.Fatal("unexpected connection lifetime")
						}
						if job.stream == nil {
							if err = <-done; err != nil {
								b.Fatal(err)
							}
						}
						if err = os.Remove(filepath.Join(f.dir, got.name)); err != nil {
							b.Fatal(err)
						}
					}
				}
				b.ReportMetric(float64(count*b.N)/b.Elapsed().Seconds(), "files/s")
			})
		}
	}
}

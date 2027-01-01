package core

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	fileops "flitkin/internal/files"
)

func TestReceiveFromPhone(t *testing.T) {
	for _, scenario := range []string{"empty", "rename", "interrupted", "digest", "lost receipt", "unsafe", "oversized", "revoked"} {
		t.Run(scenario, func(t *testing.T) {
			dir := t.TempDir()
			d, err := loadDesktop(t.TempDir())
			must(t, err)
			p := device{Pin: strings.Repeat("b", 64), Name: "手机", IP: "192.168.2.1"}
			must(t, d.save(p))
			original := filepath.Join(dir, "测试.bin")
			must(t, os.WriteFile(original, []byte("keep"), 0600))
			c, phone := net.Pipe()
			defer phone.Close()
			phone.SetDeadline(time.Now().Add(3 * time.Second))
			done := make(chan error, 1)
			go func() {
				defer c.Close()
				done <- d.receive(t.Context(), c, p, dir, func(transfer) {})
			}()
			if !expectStandby(phone, frameAccept, tailUpload) {
				t.Fatal("not ready")
			}
			data := bytes.Repeat([]byte("a"), 400001)
			if scenario == "empty" {
				data = nil
			}
			header, err := fileops.Metadata("测试.bin", int64(len(data)))
			must(t, err)
			if scenario == "unsafe" {
				copy(header[10:], "../")
			}
			if scenario == "oversized" {
				binary.BigEndian.PutUint64(header[2:], 1<<40)
				header = header[:10]
			}
			_, err = phone.Write(fileOffer(header))
			must(t, err)
			if scenario != "unsafe" && scenario != "oversized" {
				if !accepted(phone) {
					t.Fatal("header rejected")
				}
				if scenario == "interrupted" {
					phone.Write(data[:100])
					phone.Close()
				} else {
					if scenario == "revoked" {
						must(t, d.forget(p.Pin))
					}
					digest := sha256.Sum256(data)
					if scenario == "digest" {
						digest[0]++
					}
					_, err = phone.Write(append(data, digest[:]...))
					must(t, err)
					if scenario == "lost receipt" {
						phone.Close()
					}
					if scenario == "empty" || scenario == "rename" {
						if !accepted(phone) {
							t.Fatal("no receipt")
						}
						var fields [34]byte
						_, err = io.ReadFull(phone, fields[:])
						must(t, err)
						name := make([]byte, binary.BigEndian.Uint16(fields[32:]))
						_, err = io.ReadFull(phone, name)
						must(t, err)
						if !bytes.Equal(digest[:], fields[:32]) || string(name) != "测试 (1).bin" {
							t.Fatal("bad receipt")
						}
					}
				}
			}
			err = <-done
			ok := scenario == "empty" || scenario == "rename"
			active, arrivals := d.arrivals.snapshot()
			if active != nil {
				t.Fatal("stale progress")
			}
			if scenario == "unsafe" || scenario == "oversized" {
				if len(arrivals) != 0 {
					t.Fatal("unapproved offer appeared as a transfer")
				}
			} else if len(arrivals) != 1 || (arrivals[0].Problem == "") != (ok || scenario == "lost receipt") {
				t.Fatal("wrong local publication status", arrivals)
			}
			if (err == nil) != ok {
				t.Fatal("unexpected result", err)
			}
			rows, err := d.history()
			must(t, err)
			files, err := os.ReadDir(dir)
			must(t, err)
			if readText(original) != "keep" {
				t.Fatal("overwrote an existing file")
			}
			if ok || scenario == "lost receipt" {
				if len(rows) != 1 || len(files) != 2 || rows[0].Direction != received || rows[0].Pin != p.Pin ||
					rows[0].Name != "测试 (1).bin" || rows[0].Status != confirmed {
					t.Fatal(rows, files)
				}
				got, err := os.ReadFile(rows[0].Path)
				must(t, err)
				if !bytes.Equal(got, data) {
					t.Fatal("different bytes")
				}
			} else if len(files) != 1 || len(rows) != 0 {
				t.Fatal("partial publication or false success")
			}
		})
	}
}

func TestRevokeAndTraversal(t *testing.T) {
	d, err := loadDesktop(t.TempDir())
	must(t, err)
	p := device{Pin: strings.Repeat("a", 64), IP: "192.168.1.1"}
	must(t, d.save(p))
	must(t, d.forget(p.Pin))
	if d.updateRoute(t.Context(), p) == nil {
		t.Fatal("stale monitor resurrected removed pairing")
	}
	must(t, d.save(p))
	if !d.paired(p.Pin) {
		t.Fatal("cannot pair again")
	}
	must(t, d.forget(p.Pin))
	if d.paired(p.Pin) {
		t.Fatal("removed device remained paired")
	}
	if err := d.deleteRecord(transfer{id: "../" + p.Pin + ".json"}); err == nil || errors.Is(err, os.ErrNotExist) {
		t.Fatal("allowed traversal")
	}
}

type slowPayload struct {
	net.Conn
	deadline time.Time
}

func (c *slowPayload) SetReadDeadline(t time.Time) error {
	c.deadline = t
	return nil
}

func (c *slowPayload) Read(b []byte) (int, error) {
	if time.Until(c.deadline) < 44*time.Second {
		return 0, os.ErrDeadlineExceeded
	}
	c.deadline = time.Time{}
	return min(4096, len(b)), nil
}

func TestSlowPayloadRenewsReadDeadline(t *testing.T) {
	buf := make([]byte, 128<<10)
	_, err := io.ReadFull(payloadReader{&slowPayload{}}, buf)
	must(t, err)
}

func TestConcurrentDownloadsReserveSpace(t *testing.T) {
	dir := t.TempDir()
	free, err := fileops.DiskAvailable(dir)
	must(t, err)
	if free < 65<<20 {
		t.Skip("insufficient space for a test download")
	}
	var d desktop
	first, next := &incomingFile{}, &incomingFile{}
	first.remaining.Store(int64(free))
	d.incoming.Store(first, struct{}{})
	b := d.downloadBudget()
	b.free = free
	if d.reserveDownload(b, next, 1) == nil {
		t.Fatal("reused space promised to an active download")
	}
	if _, found := d.incoming.Load(next); found {
		t.Fatal("rejected download was registered")
	}
	d.incoming.Delete(first)
	b = d.downloadBudget()
	b.free = (64 << 20) + 1
	must(t, d.reserveDownload(b, next, 1))
	d.incoming.Delete(next)
	if d.reserveDownload(b, first, 1) == nil {
		t.Fatal("reused a stale snapshot after a concurrent file finished")
	}
}

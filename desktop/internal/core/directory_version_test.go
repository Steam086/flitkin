package core

import (
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"

	"flitkin/internal/api"
)

func TestDirectoryVersionVisibility(t *testing.T) {
	dir := t.TempDir()
	scanFiles(t, dir, 1)
	s := scanServer(t, dir)
	s.stream(t, 1, 0)
	path := filepath.Join(dir, "item000000")
	if err := os.Truncate(path, 64<<30+1); err != nil {
		t.Skip("sparse file unsupported")
	}
	s.stream(t, 0, 0)
	if h, _ := s.exact(t, "item000000"); h != "" {
		t.Fatal("oversize handle")
	}
	scanCheck(t, os.Truncate(path, 3))
	s.stream(t, 1, 0)
	if h, _ := s.exact(t, "item000000"); h == "" {
		t.Fatal("not visible again")
	}
}

func TestDirectoryVersionMidWalk(t *testing.T) {
	dir := t.TempDir()
	scanFiles(t, dir, 400)
	s := scanServer(t, dir)
	s.stream(t, 400, 0)
	names, _ := s.pageNames(t, 384)
	last := names[len(names)-1]
	p := s.blocked(t, t.Context())
	defer p.Close()
	scanCheck(t, os.WriteFile(filepath.Join(dir, last), []byte("new"), 0600))
	var h [2]byte
	_, err := io.ReadFull(p, h[:])
	scanCheck(t, err)
	n := int(binary.BigEndian.Uint16(h[:]))
	_, err = io.CopyN(io.Discard, p, int64(28*n))
	scanCheck(t, err)
	seen := false
	scanCheck(t, readTree(p, func(row api.RemoteMatch) error {
		if row.Path == "/"+last {
			seen = row.Size == 3
		}
		n++
		return nil
	}))
	scanCheck(t, <-p.done)
	if !seen || n != 400 {
		t.Fatal("stale or replayed prefix", n)
	}
	assertScanIdle(t, s)
}

func TestDirectoryVersionLargeWire(t *testing.T) {
	if os.Getenv("FLITKIN_SCAN_LARGE") != "1" {
		t.Skip("opt-in real directory streams")
	}
	for _, n := range []int{65537, 100000} {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			dir := t.TempDir()
			scanFiles(t, dir, n)
			f, err := os.Open(dir)
			scanCheck(t, err)
			items, err := f.Readdir(-1)
			scanCheck(t, err)
			f.Close()
			s := scanServer(t, dir)
			for range 2 {
				c := s.start(t, t.Context(), s.request(streamTree, 0, "", 0))
				defer c.Close()
				if !replyByte(c, streamTree) {
					t.Fatal("ack")
				}
				i := 0
				scanCheck(t, readTree(c, func(row api.RemoteMatch) error {
					if i >= len(items) || row.Path != "/"+items[i].Name() || row.Size != items[i].Size() || row.Modified != items[i].ModTime().UnixMilli() {
						return errManifest
					}
					i++
					return nil
				}))
				scanCheck(t, <-c.done)
				if i != n {
					t.Fatal("short tree", i)
				}
				assertScanIdle(t, s)
			}
		})
	}
}

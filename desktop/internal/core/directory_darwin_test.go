package core

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestDirectoryCacheHiddenFlag(t *testing.T) {
	dir := t.TempDir()
	cacheVersion(t, dir, true)
	scanFiles(t, dir, 1)
	path := filepath.Join(dir, "item000000")
	s := scanServer(t, dir)
	s.stream(t, 1, 0)
	h, _ := s.exact(t, "item000000")
	scanCheck(t, syscall.Chflags(path, 0x8000))
	rejectItem(t, s.e.d, s.p, "quiet", h, true)
	s.stream(t, 0, 0)
	if h, _ := s.exact(t, "item000000"); h != "" {
		t.Fatal("hidden item")
	}
	if st := s.stats(t).DirectoryCache; st.Directories != 0 || st.Fallbacks == 0 {
		t.Fatal(st)
	}
	scanCheck(t, syscall.Chflags(path, 0))
	if h, _ := s.exact(t, "item000000"); h == "" {
		t.Fatal("unhidden item missing")
	}
	scanCheck(t, os.Remove(path))
	scanCheck(t, syscall.Mkfifo(path, 0600))
	s.stream(t, 0, 0)
	if h, _ := s.exact(t, "item000000"); h != "" {
		t.Fatal("fifo accepted")
	}
}

func TestDirectoryCacheBulkBounds(t *testing.T) {
	for i := 0; i < 120; i++ {
		if ok, _ := verifyRecord(make([]byte, i), &directoryData{}, 0); ok {
			t.Fatal("malformed attributes accepted")
		}
	}
}

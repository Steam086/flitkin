package core

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestDirectoryTreeSameBatchChange(t *testing.T) {
	for _, mode := range []string{"live", "snapshot"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			for _, name := range []string{"a", "b"} {
				must(t, os.WriteFile(filepath.Join(dir, name), nil, 0600))
			}
			root, err := os.OpenRoot(dir)
			must(t, err)
			defer root.Close()
			var cache directoryCache
			defer cache.close()
			view := &directoryView{cache: &cache, path: dir}
			if mode == "snapshot" {
				prime := new(scanMetrics).begin(streamTree)
				prime.view = view
				must(t, walkSharedTree(t.Context(), root, "", prime, func(int, string, os.FileInfo) error { return nil }))
				prime.finish()
			}
			scan := new(scanMetrics).begin(streamTree)
			defer scan.finish()
			scan.view = view
			var count int
			var target string
			must(t, walkSharedTree(t.Context(), root, "", scan, func(_ int, name string, info os.FileInfo) error {
				count++
				if count == 1 {
					target = "a"
					if name == target {
						target = "b"
					}
					return os.WriteFile(filepath.Join(dir, target), []byte("new"), 0600)
				}
				if name != target || info.Size() != 3 {
					t.Fatalf("got %s (%d bytes), want %s (3 bytes)", name, info.Size(), target)
				}
				return nil
			}))
			if count != 2 || scan.CacheHits != 0 {
				t.Fatalf("unexpected rows=%d hits=%d", count, scan.CacheHits)
			}
		})
	}
}

func TestProviderDirectorySnapshot(t *testing.T) {
	dir := t.TempDir()
	var fs unix.Statfs_t
	must(t, unix.Statfs(dir, &fs))
	const ntfs3 = 0x7366746e
	verify := fs.Type == unix.EXT4_SUPER_MAGIC || fs.Type == unix.XFS_SUPER_MAGIC || fs.Type == ntfs3
	t.Logf("filesystem type %#x, full verification %t", fs.Type, verify)
	scanFiles(t, dir, 2*pageSize+1)
	root, err := os.OpenRoot(dir)
	must(t, err)
	defer root.Close()
	var cache directoryCache
	defer cache.close()
	view := &directoryView{cache: &cache, path: dir}
	type item struct {
		name string
		size int64
	}
	walk := func(op byte, change func()) ([]item, *scanRequest) {
		t.Helper()
		scan := new(scanMetrics).begin(op)
		defer scan.finish()
		scan.view = view
		var items []item
		must(t, walkSharedTree(t.Context(), root, "", scan, func(_ int, name string, info os.FileInfo) error {
			if len(items) == 0 && change != nil {
				change()
			}
			items = append(items, item{name, info.Size()})
			return nil
		}))
		return items, scan
	}
	want, _ := walk(streamTree, nil)
	if len(want) != 2*pageSize+1 {
		t.Fatal(len(want))
	}
	checkStable := func() {
		t.Helper()
		got, scan := walk(providerSearch, nil)
		if !slices.Equal(got, want) || (scan.CacheHits == 1) != verify || verify && scan.VerifiedRows != uint64(len(want)) {
			t.Fatalf("stable directory on %#x: hits=%d verified=%d rows=%d", fs.Type, scan.CacheHits, scan.VerifiedRows, len(got))
		}
	}
	checkStable()
	// Change a later batch after the first row has already been emitted.
	last := &want[len(want)-1]
	got, scan := walk(providerSearch, func() {
		must(t, os.WriteFile(filepath.Join(dir, last.name), []byte("new"), 0600))
		last.size = 3
	})
	if !slices.Equal(got, want) || scan.CacheHits != 0 || scan.CacheFallbacks != 1 || verify && scan.VerifiedRows != uint64(len(want)-1) {
		t.Fatalf("stale or replayed prefix: hits=%d fallbacks=%d verified=%d rows=%d", scan.CacheHits, scan.CacheFallbacks, scan.VerifiedRows, len(got))
	}
	checkStable()
	if fs.Type == ntfs3 {
		if got, scan := walk(streamTree, nil); !slices.Equal(got, want) || scan.CacheFallbacks != 1 || scan.CacheHits != 0 {
			t.Fatal("unexpected NTFS3 reuse outside provider search")
		}
	}
}

func TestDirectoryVerificationScope(t *testing.T) {
	for _, op := range scanOps {
		if canVerifyDirectory(0x7366746e, op.op) != (op.op == providerSearch) ||
			!canVerifyDirectory(unix.EXT4_SUPER_MAGIC, op.op) || !canVerifyDirectory(unix.XFS_SUPER_MAGIC, op.op) ||
			canVerifyDirectory(unix.FUSE_SUPER_MAGIC, op.op) {
			t.Fatalf("incorrect filesystem eligibility for %s", op.name)
		}
	}
}

func TestDirectoryCoarseClock(t *testing.T) {
	if sameDirectoryTick(time.Now().Add(-time.Hour)) || !sameDirectoryTick(time.Now().Add(time.Hour)) {
		t.Fatal("a future directory change must bypass snapshot reuse")
	}
}

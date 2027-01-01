package files

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestLocalFolderScopeAndRefresh(t *testing.T) {
	base := t.TempDir()
	cfg, path := filepath.Join(base, "state"), filepath.Join(base, "chosen")
	for _, dir := range []string{cfg, path, filepath.Join(path, "sub"), filepath.Join(path, ".hidden")} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	for _, bad := range []string{cfg, base, filepath.VolumeName(path) + string(os.PathSeparator)} {
		if _, err := SelectLocalFolder(bad, cfg); err == nil {
			t.Fatal("accepted", bad)
		}
	}
	root, err := SelectLocalFolder(path, cfg)
	if err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{"sub/Cafe\u0301.pdf", ".hidden/café.pdf", ".café.pdf"} {
		if err := os.WriteFile(filepath.Join(path, rel), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	list, err := root.List(t.Context(), cfg, ".")
	if err != nil || len(list) != 1 || !list[0].Directory {
		t.Fatal(list, err)
	}
	roots := []LocalFolder{root}
	idx, err := IndexLocal(t.Context(), cfg, roots, nil)
	if err != nil || idx.Partial {
		t.Fatal(err)
	}
	hits, more := idx.Find(t.Context(), "CAFÉ", 2)
	if more || len(hits) != 1 || hits[0].Root != root || filepath.Dir(hits[0].Relative) != "sub" {
		t.Fatal(hits, more)
	}
	if _, err := root.Resolve(cfg, hits[0].Relative, false); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(path, "sub", "new.pdf"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	next, err := IndexLocal(t.Context(), cfg, roots, idx)
	if err != nil {
		t.Fatal(err)
	}
	if hits, more := next.Find(t.Context(), ".pdf", 1); len(hits) != 1 || !more {
		t.Fatal(hits, more)
	}
	if old, _ := idx.Find(t.Context(), "new", 1); len(old) != 0 {
		t.Fatal("refresh mutated previous view")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := IndexLocal(ctx, cfg, roots, next); err != context.Canceled {
		t.Fatal(err)
	}
	if err := os.Rename(path, path+"-old"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := root.List(t.Context(), cfg, "."); err == nil {
		t.Fatal("followed replacement root")
	}
	invalid, err := IndexLocal(t.Context(), cfg, roots, next)
	if err != nil || !invalid.Partial {
		t.Fatal(err)
	}
	if hits, _ := invalid.Find(t.Context(), "pdf", 5); len(hits) != 0 {
		t.Fatal("stale names retained")
	}
}

func TestLocalFolderRejectsLinksAndEscapes(t *testing.T) {
	parent := t.TempDir()
	path := filepath.Join(parent, "folder")
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(parent, "outside"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	root, err := SelectLocalFolder(path, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(parent, filepath.Join(path, "link")); err != nil {
		t.Skip(err)
	}
	if err := os.Symlink(filepath.Join(parent, "outside"), filepath.Join(path, "file")); err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{"../outside", "link/outside", "file", filepath.Join(parent, "outside")} {
		if _, err := root.Resolve("", rel, false); err == nil {
			t.Fatal("accepted", rel)
		}
	}
	if list, err := root.List(t.Context(), "", "."); err != nil || len(list) != 0 {
		t.Fatal(list, err)
	}
	if _, err := root.List(t.Context(), "", "link"); err == nil {
		t.Fatal("listed linked directory")
	}
}

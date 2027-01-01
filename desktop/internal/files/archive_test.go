package files

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPackCancellationAndRollback(t *testing.T) {
	one, two := sampleFolder(t), sampleFolder(t)
	large := filepath.Join(two, "large")
	must(t, os.WriteFile(large, bytes.Repeat([]byte("a"), 2<<20), 0600))
	p, err := ScanSelection(t.Context(), []string{one, two}, false, false, ignoreProgress)
	must(t, err)
	session := t.TempDir()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	_, err = p.Build(ctx, session, StoreZip, false, func(v PackProgress) {
		if v.Read > 300000 {
			cancel()
		}
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	assertEmpty(t, session)
	must(t, os.WriteFile(large, nil, 0600))
	if _, err = p.Build(t.Context(), session, SmartZip, false, ignoreProgress); err == nil {
		t.Fatal("stale scan accepted")
	}
	assertEmpty(t, session)
	_, err = ScanSelection(ctx, []string{one}, false, false, ignoreProgress)
	if !errors.Is(err, context.Canceled) {
		t.Fatal("scan did not cancel")
	}
	w := zipOutput{ctx: t.Context(), progress: &PackProgress{Written: maxZipBytes}}
	if _, err = w.Write([]byte("x")); err == nil {
		t.Fatal("oversize ZIP accepted")
	}
}

func TestSessionOwnership(t *testing.T) {
	base := t.TempDir()
	live, err := NewPackSession(base)
	must(t, err)
	dead := filepath.Join(filepath.Dir(live), "session-2147483647-23")
	must(t, os.Mkdir(dead, 0700))
	must(t, os.WriteFile(filepath.Join(dead, "partial"), nil, 0600))
	_, err = NewPackSession(base)
	must(t, err)
	if _, err = os.Stat(live); err != nil {
		t.Fatal("live session removed")
	}
	if _, err = os.Stat(dead); !os.IsNotExist(err) {
		t.Fatal("stale session retained")
	}
}

func sampleFolder(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "研究项目")
	must(t, os.MkdirAll(filepath.Join(dir, "数据", "空目录"), 0700))
	must(t, os.MkdirAll(filepath.Join(dir, ".git"), 0700))
	for name, body := range map[string]string{
		"数据/结果.csv": "中文,内容", "数据/照片.jpg": "photo", "README.md": "text", "empty.txt": "",
		".git/config": "private", ".env": "private",
	} {
		must(t, os.WriteFile(filepath.Join(dir, name), []byte(body), 0600))
	}
	return dir
}

func assertEmpty(t *testing.T, dir string) {
	t.Helper()
	files, err := os.ReadDir(dir)
	must(t, err)
	if len(files) != 0 {
		t.Fatalf("leftovers %v", files)
	}
}

func TestArchiveTreeAndCompression(t *testing.T) {
	dir := sampleFolder(t)
	links := 0
	if os.Symlink(filepath.Dir(dir), filepath.Join(dir, "loop")) == nil {
		links++
	}
	if os.Symlink(filepath.Join(dir, "README.md"), filepath.Join(dir, "link")) == nil {
		links++
	}
	p, err := ScanSelection(t.Context(), []string{dir, dir}, false, false, ignoreProgress)
	must(t, err)
	if p.Confirm() || len(p.Folders) != 1 || p.Skipped != 2+links {
		t.Fatal("unexpected scan", p.Skipped)
	}
	for _, mode := range []PackMode{SmartZip, StoreZip, SmallZip} {
		var progress PackProgress
		files, err := p.Build(t.Context(), t.TempDir(), mode, false, func(v PackProgress) { progress = v })
		must(t, err)
		if len(files) != 1 || filepath.Base(files[0].Path) != "研究项目.zip" || progress.Done != 4 || progress.Read != progress.Size || progress.Archive == "" {
			t.Fatal(progress)
		}
		data, methods := readZip(t, files[0].Path)
		if _, ok := data["研究项目/数据/空目录/"]; !ok || len(data) != 7 || data["研究项目/数据/结果.csv"] != "中文,内容" || data["研究项目/README.md"] != "text" {
			t.Fatal(data)
		}
		if (methods["研究项目/README.md"] == zip.Store) != (mode == StoreZip) || (methods["研究项目/数据/照片.jpg"] == zip.Store) != (mode != SmallZip) {
			t.Fatal(methods)
		}
		ReleaseZips(files)
	}
	p, err = ScanSelection(t.Context(), []string{dir}, true, true, ignoreProgress)
	must(t, err)
	if p.Skipped != links || p.Folders[0].Files != 6 {
		t.Fatal("hidden opt-in followed links or skipped files")
	}
}

func readZip(t *testing.T, path string) (map[string]string, map[string]uint16) {
	t.Helper()
	z, err := zip.OpenReader(path)
	must(t, err)
	defer z.Close()
	files, methods := map[string]string{}, map[string]uint16{}
	for _, f := range z.File {
		if _, ok := files[f.Name]; ok || !filepath.IsLocal(filepath.FromSlash(f.Name)) || strings.Contains(f.Name, "\\") {
			t.Fatal("duplicate or unsafe path", f.Name)
		}
		if f.Method == zip.Store && f.Flags&8 != 0 {
			t.Fatal("STORED entry uses a data descriptor", f.Name)
		}
		r, err := f.Open()
		must(t, err)
		b, err := io.ReadAll(r)
		must(t, err)
		must(t, r.Close())
		files[f.Name], methods[f.Name] = string(b), f.Method
	}
	return files, methods
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func ignoreProgress(PackProgress) {}

func TestSelectionRejectsSameSizeReplacement(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "selected.txt")
	must(t, os.WriteFile(path, []byte("old"), 0600))
	plan, err := ScanSelection(t.Context(), []string{path}, false, false, ignoreProgress)
	must(t, err)
	replacement := filepath.Join(dir, "replacement")
	must(t, os.WriteFile(replacement, []byte("new"), 0600))
	stamp := plan.Loose[0].Info.ModTime()
	must(t, os.Chtimes(replacement, stamp, stamp))
	must(t, os.Rename(replacement, path))
	if _, err := PendingPaths(plan.Loose); err == nil {
		t.Fatal("accepted replacement in pending files")
	}
	if data, err := readCopyFile(path, plan.Loose[0].Info, 3, "large"); err == nil || data != nil {
		t.Fatal("copied replacement")
	}
}

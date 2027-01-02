package files

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestArchiveMutationDuringRead(t *testing.T) {
	for _, tc := range []struct {
		name string
		mode PackMode
	}{
		{"replace", SmartZip}, {"delete", SmallZip}, {"truncate", SmartZip},
		{"store-replace", StoreZip}, {"store-crc", StoreZip}, {"store-cancel", StoreZip},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if runtime.GOOS == "windows" && (tc.name == "delete" || strings.HasSuffix(tc.name, "replace")) {
				t.Skip("open files need not allow deletion on Windows")
			}
			dir, session := t.TempDir(), t.TempDir()
			path := filepath.Join(dir, "data.txt")
			data := make([]byte, 1<<20)
			must(t, os.WriteFile(path, data, 0600))
			p, err := ScanSelection(t.Context(), []string{dir}, false, false, ignoreProgress)
			must(t, err)
			stamp := p.Folders[0].entries[1].Info.ModTime()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			changed := false
			_, err = p.Build(ctx, session, tc.mode, false, func(v PackProgress) {
				if changed || v.Read == 0 || tc.mode == StoreZip && tc.name != "store-crc" && v.Read <= v.Size/2 {
					return
				}
				changed = true
				switch tc.name {
				case "replace", "store-replace":
					replacement := filepath.Join(dir, "new")
					must(t, os.WriteFile(replacement, data, 0600))
					must(t, os.Chtimes(replacement, stamp, stamp))
					must(t, os.Rename(replacement, path))
				case "delete":
					must(t, os.Remove(path))
				case "truncate":
					must(t, os.Truncate(path, 0))
				case "store-crc":
					// Change a byte already hashed, preserving the file ID, size and timestamp.
					f, err := os.OpenFile(path, os.O_WRONLY, 0)
					must(t, err)
					_, err = f.WriteAt([]byte{1}, 0)
					must(t, err)
					must(t, f.Close())
					must(t, os.Chtimes(path, stamp, stamp))
				case "store-cancel":
					cancel()
				}
			})
			if !changed || err == nil || tc.name == "store-cancel" && !errors.Is(err, context.Canceled) {
				t.Fatalf("mutation=%t error=%v", changed, err)
			}
			if tc.name == "store-crc" && !strings.Contains(err.Error(), "archive.inconsistent") {
				t.Fatalf("expected CRC mismatch: %v", err)
			}
			assertEmpty(t, session)
		})
	}
}

func TestArchiveMixedBuildIsolation(t *testing.T) {
	dir, session := sampleFolder(t), t.TempDir()
	loose := filepath.Join(t.TempDir(), "loose.txt")
	must(t, os.WriteFile(loose, []byte("loose"), 0600))
	p, err := ScanSelection(t.Context(), []string{loose, dir}, false, false, ignoreProgress)
	must(t, err)
	// A selection can leave room for an archive in the loose slice.
	p.Loose = append(make([]PendingFile, 0, 2), p.Loose...)
	type result struct {
		files []PendingFile
		err   error
	}
	done := make(chan result, 2)
	for _, mode := range []PackMode{SmartZip, StoreZip} {
		go func() {
			files, err := p.Build(t.Context(), session, mode, false, ignoreProgress)
			done <- result{files, err}
		}()
	}
	a, b := <-done, <-done
	must(t, a.err)
	must(t, b.err)
	if len(a.files) != 2 || len(b.files) != 2 || a.files[1].Path == b.files[1].Path {
		t.Fatal("mixed builds did not return independent archives")
	}
	ReleaseZips(a.files)
	_, err = PendingPaths(b.files)
	must(t, err)
	ReleaseZips(b.files)
	assertEmpty(t, session)
}

func TestArchiveZip64Count(t *testing.T) {
	if testing.Short() {
		t.Skip("large central directory")
	}
	dir := t.TempDir()
	info, err := Snapshot(dir)
	must(t, err)
	a := ArchiveSpec{root: dir, Name: "many.zip"}
	for i := range 1 << 16 {
		a.add(zipSource{Path: ".", Name: fmt.Sprintf("dir-%d/", i), Info: info})
	}
	p := PackPlan{Folders: []ArchiveSpec{a}}
	out, err := p.Build(t.Context(), t.TempDir(), SmartZip, false, ignoreProgress)
	must(t, err)
	defer ReleaseZips(out)
	z, err := zip.OpenReader(out[0].Path)
	must(t, err)
	defer z.Close()
	if len(z.File) != 1<<16 || z.File[65535].Name != "dir-65535/" {
		t.Fatalf("ZIP64 entries: %d", len(z.File))
	}
}

func TestArchiveInteroperability(t *testing.T) {
	stamp := time.Date(2024, 5, 6, 7, 8, 10, 0, time.UTC)
	data := bytes.Repeat([]byte("test 中文\x00\xff\n"), 30000)
	var paths []string
	bodies := [][]byte{data, append(bytes.Clone(data), 'b')}
	for i, name := range []string{"alpha", "beta"} {
		dir := filepath.Join(t.TempDir(), name)
		must(t, os.Mkdir(dir, 0700))
		paths = append(paths, dir)
		for _, file := range []string{"cafe\u0301.txt", "图.png", "empty"} {
			path := filepath.Join(dir, file)
			body := bodies[i]
			if file == "empty" {
				body = nil
			}
			must(t, os.WriteFile(path, body, 0600))
			must(t, os.Chtimes(path, stamp, stamp))
		}
	}
	p, err := ScanSelection(t.Context(), paths, false, false, ignoreProgress)
	must(t, err)
	for _, mode := range []PackMode{SmartZip, StoreZip, SmallZip} {
		out, err := p.Build(t.Context(), t.TempDir(), mode, false, ignoreProgress)
		must(t, err)
		if len(out) != len(paths) {
			t.Fatal(len(out))
		}
		for i, archive := range out {
			z, err := zip.OpenReader(archive.Path)
			must(t, err)
			prefix := filepath.Base(paths[i]) + "/"
			want := bodies[i]
			expected := map[string][]byte{prefix: nil, prefix + "café.txt": want, prefix + "图.png": want, prefix + "empty": nil}
			for _, f := range z.File {
				body, ok := expected[f.Name]
				if !ok || f.NonUTF8 || f.CRC32 != crc32.ChecksumIEEE(body) || f.UncompressedSize64 != uint64(len(body)) {
					t.Fatalf("bad entry %q", f.Name)
				}
				delete(expected, f.Name)
				if !f.FileInfo().IsDir() && !f.Modified.Equal(stamp) {
					t.Fatalf("%s: %s", f.Name, f.Modified)
				}
				r, err := f.Open()
				must(t, err)
				got, err := io.ReadAll(r)
				must(t, err)
				must(t, r.Close())
				if !bytes.Equal(got, body) {
					t.Fatal(f.Name)
				}
			}
			must(t, z.Close())
			if len(expected) != 0 {
				t.Fatal("missing entries")
			}
			if unzip, err := exec.LookPath("unzip"); err == nil {
				if log, err := exec.CommandContext(t.Context(), unzip, "-tqq", archive.Path).CombinedOutput(); err != nil {
					t.Fatalf("unzip: %v: %s", err, log)
				}
			}
		}
		ReleaseZips(out)
	}
}

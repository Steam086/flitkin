package files

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestReadMetadataBoundsAndLinkPolicy(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config")
	if _, err := ReadMetadata(path, 4); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("missing record lost its type")
	}
	if _, err := ReadMetadata(dir, 4096); !errors.Is(err, fs.ErrInvalid) {
		t.Fatal("directory accepted")
	}
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if b, err := ReadMetadata(path, 0); err != nil || len(b) != 0 {
		t.Fatalf("zero-length record: %v", err)
	}
	if err := os.WriteFile(path, []byte("test"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, limit := range []int64{-1, 0, 3} {
		if b, err := ReadMetadata(path, limit); !errors.Is(err, fs.ErrInvalid) || b != nil {
			t.Errorf("limit %d returned partial data", limit)
		}
	}
	if b, err := ReadMetadata(path, 4); err != nil || string(b) != "test" {
		t.Fatal("rejected exact limit")
	}
	alias := filepath.Join(dir, "alias")
	if os.Symlink(path, alias) == nil {
		if b, err := ReadMetadata(alias, 4); err != nil || string(b) != "test" {
			t.Fatal("lost legacy symlink compatibility")
		}
		if b, err := ReadPrivateRecord(alias, 4); b != nil || !errors.Is(err, fs.ErrInvalid) {
			t.Fatal("accepted a symlink as a private record")
		}
	}
}

func TestReadMetadataRejectsReplacementAndDisappearance(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "primary")
	for _, stage := range []string{"before open", "after read", "deleted"} {
		t.Run(stage, func(t *testing.T) {
			if err := os.WriteFile(path, []byte("old"), 0600); err != nil {
				t.Fatal(err)
			}
			replacement := filepath.Join(dir, "next")
			if err := os.WriteFile(replacement, []byte("new"), 0600); err != nil {
				t.Fatal(err)
			}
			lookups := 0
			b, err := readMetadata(path, 3, func(name string) (os.FileInfo, error) {
				lookups++
				info, err := statMetadata(name)
				if runtime.GOOS == "windows" && stage == "after read" && lookups == 2 {
					// An open reader blocks replacement on Windows. Simulate the changed lookup.
					return statMetadata(replacement)
				}
				if stage == "deleted" && lookups == 1 {
					if err := os.Remove(name); err != nil {
						t.Fatal(err)
					}
				} else if (stage == "before open" && lookups == 1) || (stage == "after read" && lookups == 2) {
					if err := os.Rename(replacement, name); err != nil {
						t.Fatal(err)
					}
					if lookups == 2 {
						return statMetadata(name)
					}
				}
				return info, err
			})
			if stage == "after read" && lookups != 2 {
				t.Fatal("final identity check was not reached", err)
			}
			if err == nil || errors.Is(err, fs.ErrNotExist) || b != nil {
				t.Fatal("replaced record treated as fresh or absent")
			}
		})
	}
}

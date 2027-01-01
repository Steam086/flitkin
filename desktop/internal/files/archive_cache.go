package files

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"flitkin/internal/i18n"
)

func NewPackSession(base string) (string, error) {
	dir := filepath.Join(base, "FlitKin", "archives-v1")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	children, err := os.ReadDir(dir)
	if err != nil {
		return "", err
	}
	for _, d := range children {
		if !d.IsDir() {
			continue
		}
		parts := strings.Split(d.Name(), "-")
		if len(parts) != 3 || parts[0] != "session" {
			continue
		}
		pid, e := strconv.Atoi(parts[1])
		_, n := strconv.ParseUint(parts[2], 10, 32)
		if e == nil && n == nil && pid > 0 && sessionExited(pid) {
			os.RemoveAll(filepath.Join(dir, d.Name()))
		}
	}
	return os.MkdirTemp(dir, fmt.Sprintf("session-%d-", os.Getpid()))
}

// Only a packer-issued handle authorizes deletion.
type PackedZip struct {
	dir, Source string
	Count       int
	Original    int64
}

func (z *PackedZip) Remove() {
	if z != nil {
		os.RemoveAll(z.dir)
	}
}

func ReleaseZips(files []PendingFile) {
	for _, f := range files {
		f.Packed.Remove()
	}
}

type PendingFile struct {
	Path        string
	Info        os.FileInfo
	Unconfirmed bool
	Packed      *PackedZip
}

func (f PendingFile) Origin() string {
	if f.Packed != nil && f.Packed.Source != "" {
		return f.Packed.Source
	}
	return f.Path
}

func PendingPaths(batch []PendingFile) ([]string, error) {
	paths := make([]string, len(batch))
	for i, f := range batch {
		now, err := Snapshot(f.Path)
		if err != nil || !SameSource(f.Info, now) {
			return nil, i18n.Error("archive.moved", i+1)
		}
		paths[i] = f.Path
	}
	return paths, nil
}

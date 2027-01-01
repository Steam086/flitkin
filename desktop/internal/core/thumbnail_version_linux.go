package core

import (
	"os"
	"syscall"
)

type mediaVersion struct {
	dev, ino          uint64
	size              int64
	modified, changed syscall.Timespec
}

func mediaFileVersion(f *os.File) mediaVersion {
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return mediaVersion{}
	}
	s := info.Sys().(*syscall.Stat_t)
	return mediaVersion{uint64(s.Dev), s.Ino, s.Size, s.Mtim, s.Ctim}
}

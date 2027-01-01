package core

import (
	"context"
	"os"
	"path/filepath"
	"syscall"
)

type mediaVersion struct {
	dev                        int32
	ino                        uint64
	size                       int64
	modified, changed, created syscall.Timespec
	generation                 uint32
}

func mediaFileVersion(f *os.File) mediaVersion {
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || !thumbnailAvailable(info) {
		return mediaVersion{}
	}
	s := info.Sys().(*syscall.Stat_t)
	return mediaVersion{s.Dev, s.Ino, s.Size, s.Mtimespec, s.Ctimespec, s.Birthtimespec, s.Gen}
}

func thumbnailAvailable(info os.FileInfo) bool {
	const sfDataless = 0x40000000 // SF_DATALESS in sys/stat.h
	return info.Sys().(*syscall.Stat_t).Flags&sfDataless == 0
}

func nativeThumbnails(ctx context.Context, sources []thumbnailSource, variant mediaVariant) *thumbnailDecoder {
	exe, err := os.Executable()
	dir := filepath.Dir(exe)
	app := filepath.Dir(filepath.Dir(dir))
	if err != nil || filepath.Ext(app) != ".app" || dir != filepath.Join(app, "Contents", "MacOS") {
		return nil
	}
	return startThumbnails(ctx, filepath.Join(dir, "FlitKinThumbnail"), sources, variant)
}

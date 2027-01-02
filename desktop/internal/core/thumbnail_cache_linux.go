package core

import (
	"bytes"
	"context"
	"crypto/md5"
	"encoding/binary"
	"fmt"
	"image"
	"image/png"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
	"time"

	"golang.org/x/image/draw"
	"golang.org/x/sys/unix"
)

// Use the descriptor's path only as a freedesktop cache key, never to reopen the video.
func (d *thumbnailDecoder) cachedLinuxCover(ctx context.Context, f *os.File, key movieKey) bool {
	if ctx.Err() != nil {
		return false
	}
	cache, err := os.UserCacheDir()
	if err != nil || !filepath.IsAbs(cache) {
		return false
	}
	path, err := os.Readlink("/proc/self/fd/" + strconv.Itoa(int(f.Fd())))
	if err != nil || !filepath.IsAbs(path) {
		return false
	}
	var st syscall.Stat_t
	if syscall.Lstat(path, &st) != nil || uint64(st.Dev) != key.dev || st.Ino != key.ino {
		return false
	}
	uri := (&url.URL{Scheme: "file", Path: path}).String()
	// Freedesktop filename, not a trust check. Skip it in FIPS-only mode.
	hash := md5.New()
	if _, err := hash.Write([]byte(uri)); err != nil {
		return false
	}
	name := fmt.Sprintf("%x.png", hash.Sum(nil))
	sizes := []string{"large", "x-large", "xx-large", "normal"}
	if d.variant == mediaPreview {
		sizes = []string{"xx-large", "x-large", "large", "normal"}
	}
	for _, size := range sizes {
		if ctx.Err() != nil {
			return false
		}
		img := readCachedPNG(filepath.Join(cache, "thumbnails", size, name), uri, key)
		if img == nil || ctx.Err() != nil {
			continue
		}
		if d.useMovieCover(ctx, cachedCoverPixels(img, d.variant.limit().edge)) {
			return true
		}
	}
	return false
}

func cachedCoverPixels(img image.Image, edge int) *image.RGBA {
	if rgba, ok := img.(*image.RGBA); ok && max(rgba.Rect.Dx(), rgba.Rect.Dy()) <= edge && rgba.Opaque() {
		return rgba
	}
	return scaleThumbnailWith(img, edge, draw.ApproxBiLinear)
}

func readCachedPNG(path, uri string, key movieKey) image.Image {
	const limit = 5 << 20
	fd, err := unix.Openat2(unix.AT_FDCWD, path, &unix.OpenHow{
		Flags:   unix.O_RDONLY | unix.O_NONBLOCK | unix.O_CLOEXEC | unix.O_NOCTTY,
		Resolve: unix.RESOLVE_NO_SYMLINKS,
	})
	if err != nil {
		return nil
	}
	file := os.NewFile(uintptr(fd), path)
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0022 != 0 || info.Size() <= 0 || info.Size() > limit {
		return nil
	}
	stat := info.Sys().(*syscall.Stat_t)
	if stat.Uid != uint32(os.Geteuid()) || stat.Nlink != 1 || info.ModTime().Before(time.Unix(key.ctime.Sec, key.ctime.Nsec)) {
		return nil
	}
	// Require EOF at the checked size, including when the file grows during the read.
	data := make([]byte, info.Size()+1)
	n, err := io.ReadFull(file, data)
	if err != io.ErrUnexpectedEOF || int64(n) != info.Size() {
		return nil
	}
	data = data[:n]
	cfg, err := png.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width > 1024 || cfg.Height > 1024 || !matchesThumbnail(data, uri, key) {
		return nil
	}
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		return nil
	}
	return img
}

// The PNG decoder checks chunk CRCs but doesn't expose the thumbnail attributes.
func matchesThumbnail(data []byte, uri string, key movieKey) bool {
	var foundURI, foundTime bool
	for i := 8; i+12 <= len(data); {
		n := int(binary.BigEndian.Uint32(data[i:]))
		if n < 0 || n > len(data)-i-12 {
			return false
		}
		kind := string(data[i+4 : i+8])
		text := data[i+8 : i+8+n]
		i += n + 12
		if kind == "IEND" {
			return foundURI && foundTime
		}
		if kind != "tEXt" {
			continue
		}
		name, value, _ := bytes.Cut(text, []byte{0})
		switch string(name) {
		case "Thumb::URI":
			if string(value) != uri {
				return false
			}
			foundURI = true
		case "Thumb::MTime":
			if string(value) != strconv.FormatInt(key.mtime.Sec, 10) {
				return false
			}
			foundTime = true
		case "Thumb::Size":
			if string(value) != strconv.FormatInt(key.size, 10) {
				return false
			}
		}
	}
	return false
}

package core

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"
)

type movieKey struct {
	dev, ino uint64
	size     int64
	mtime    syscall.Timespec
	ctime    syscall.Timespec
	format   string
}

type movieCover struct {
	key    movieKey
	result mediaResult
}

var videoCovers = struct {
	gate chan struct{}
	ring [64]movieCover
	next int
}{gate: make(chan struct{}, 1)}

func coverKey(f *os.File, format string) (movieKey, bool) {
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() < 12 || info.Size() > 64<<30 {
		return movieKey{}, false
	}
	s := info.Sys().(*syscall.Stat_t)
	return movieKey{uint64(s.Dev), s.Ino, s.Size, s.Mtim, s.Ctim, format}, true
}

func movieHeader(f *os.File, format string) bool {
	var h [12]byte
	if _, err := f.ReadAt(h[:], 0); err != nil {
		return false
	}
	switch format {
	case "mov":
		switch string(h[4:8]) {
		case "ftyp", "moov", "wide", "free", "mdat", "skip":
			return true
		}
	case "matroska":
		return string(h[:4]) == "\x1a\x45\xdf\xa3"
	case "avi":
		return string(h[:4]) == "RIFF" && string(h[8:]) == "AVI "
	case "mpegts":
		return h[0] == 0x47 || h[4] == 0x47
	case "mpeg":
		return string(h[:4]) == "\x00\x00\x01\xba"
	}
	return false
}

func (d *thumbnailDecoder) videoFrame(ctx context.Context, src thumbnailSource, format string) {
	select {
	case videoCovers.gate <- struct{}{}:
		defer func() { <-videoCovers.gate }()
	case <-ctx.Done():
		return
	}
	key, ok := coverKey(src.file, format)
	if !ok || ctx.Err() != nil {
		return
	}
	if d.variant == mediaThumb {
		for i := range videoCovers.ring {
			if item := &videoCovers.ring[i]; item.key == key {
				d.result = item.result
				d.result.jpeg = bytes.Clone(d.result.jpeg)
				return
			}
		}
	}
	if !movieHeader(src.file, format) {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	probe, stop := context.WithTimeout(ctx, 500*time.Millisecond)
	info, artwork := movieInfo(probe, src.file, format)
	d.result.mediaInfo = info
	stop()
	// A slow seek must leave time to encode an earlier candidate.
	deadline, _ := ctx.Deadline()
	frames, finish := context.WithDeadline(ctx, deadline.Add(-100*time.Millisecond))
	defer finish()
	if artwork >= 0 {
		cover, done := context.WithTimeout(frames, 400*time.Millisecond)
		img := d.linuxFrame(cover, src.file, format, 0, false, artwork)
		done()
		d.useMovieCover(ctx, img)
	}
	if d.result.status != mediaOK && !d.cachedLinuxCover(frames, src.file, key) {
		img := d.linuxMovie(frames, src.file, format, info.duration)
		d.encode(ctx, img)
	}
	if ctx.Err() != nil {
		d.result = mediaResult{status: mediaDecodeFailed}
		return
	}
	if after, valid := coverKey(src.file, format); !valid || after != key {
		d.result = mediaResult{status: mediaStale}
		return
	}
	if d.result.status == mediaOK && d.variant == mediaThumb {
		cached := d.result
		cached.jpeg = bytes.Clone(cached.jpeg)
		videoCovers.ring[videoCovers.next] = movieCover{key, cached}
		videoCovers.next = (videoCovers.next + 1) % len(videoCovers.ring)
	}
}

const movieCodecs = "h264,hevc,av1,libdav1d,libaom-av1,libopenh264,vp9,vp8,mpeg4,mpeg2video,mjpeg,h263"

func sandboxArgs(tool, codecs string) []string {
	args := []string{
		"-n", "10", "/usr/bin/prlimit", "--as=1073741824", "--cpu=2", "--core=0", "--fsize=0", "--nofile=64",
		"--", "/usr/bin/bwrap", "--unshare-all", "--unshare-user", "--disable-userns", "--die-with-parent",
		"--new-session", "--clearenv", "--cap-drop", "ALL",
		"--ro-bind", tool, tool,
		"--ro-bind-try", "/usr/lib64", "/usr/lib64", "--ro-bind-try", "/usr/lib", "/usr/lib",
		"--symlink", "usr/lib64", "/lib64", "--symlink", "usr/lib", "/lib",
	}
	// Debian's BLAS and LAPACK links leave /usr/lib. Recreate only the links back into it.
	arch := map[string]string{"amd64": "x86_64", "arm64": "aarch64"}[runtime.GOARCH]
	for _, lib := range []string{"libblas.so.3", "liblapack.so.3"} {
		link := "/etc/alternatives/" + lib + "-" + arch + "-linux-gnu"
		if target, err := os.Readlink(link); err == nil && strings.HasPrefix(filepath.Clean(target), "/usr/lib/") {
			args = append(args, "--symlink", target, link)
		}
	}
	return append(args,
		"--ro-bind-try", "/etc/ld.so.cache", "/etc/ld.so.cache", "--remount-ro", "/", "--chdir", "/",
		"--", tool, "-loglevel", "error", "-max_alloc", "134217728",
		"-protocol_whitelist", "fd", "-codec_whitelist", codecs,
		"-max_streams", "32", "-probesize", "2097152", "-analyzeduration", "1000000",
	)
}

func movieInfo(ctx context.Context, f *os.File, format string) (mediaInfo, int) {
	if _, err := f.Seek(0, io.SeekStart); err != nil || ctx.Err() != nil {
		return mediaInfo{}, -1
	}
	// ffprobe opens every stream even with -select_streams. Allow audio only for header-only probes.
	codecs := movieCodecs
	headerOnly := format == "mov" || format == "matroska" || format == "avi"
	if headerOnly {
		codecs += ",png,aac,opus,vorbis,mp3,mp3float,ac3,eac3,flac"
	}
	args := sandboxArgs("/usr/bin/ffprobe", codecs)
	if headerOnly {
		args = append(args, "-nofind_stream_info")
	}
	args = append(args, "-cpucount", "1", "-threads", "1", "-max_pixels", "36000000",
		"-select_streams", "v", "-show_entries", "stream=index,codec_name,width,height,duration:"+
			"stream_disposition=attached_pic,timed_thumbnails,still_image:stream_side_data=rotation:format=duration",
		"-of", "json", "-f", format, "-i", "fd:")
	cmd := exec.CommandContext(ctx, "/usr/bin/nice", args...)
	cmd.Dir, cmd.Env, cmd.Stdin = "/", []string{}, f
	r, err := cmd.StdoutPipe()
	if err != nil {
		return mediaInfo{}, -1
	}
	cmd.Cancel = func() error { r.Close(); return cmd.Process.Kill() }
	if cmd.Start() != nil {
		r.Close()
		return mediaInfo{}, -1
	}
	data, err := io.ReadAll(io.LimitReader(r, 32<<10))
	r.Close()
	if cmd.Wait() != nil || err != nil || len(data) >= 32<<10 || ctx.Err() != nil {
		return mediaInfo{}, -1
	}
	return movieStreams(data)
}

func movieStreams(data []byte) (mediaInfo, int) {
	var probe struct {
		Streams []struct {
			Index, Width, Height int
			Codec                string `json:"codec_name"`
			Duration             string
			Disposition          struct {
				Attached int `json:"attached_pic"`
				Timed    int `json:"timed_thumbnails"`
				Still    int `json:"still_image"`
			}
			SideData []struct{ Rotation int } `json:"side_data_list"`
		}
		Format struct{ Duration string }
	}
	if json.Unmarshal(data, &probe) != nil || len(probe.Streams) > 32 {
		return mediaInfo{}, -1
	}
	var info mediaInfo
	artwork := -1
	video := false
	duration := ""
	for _, s := range probe.Streams {
		if s.Disposition.Timed != 0 || s.Disposition.Still != 0 {
			continue
		}
		if s.Disposition.Attached != 0 {
			if artwork < 0 && s.Index >= 0 && s.Index < 32 && (s.Codec == "mjpeg" || s.Codec == "png") {
				artwork = s.Index
			}
			continue
		}
		if video {
			continue
		}
		video = true
		duration = s.Duration
		w, h := s.Width, s.Height
		if w > 0 && h > 0 && w <= 32768 && h <= 32768 && w*h <= 36_000_000 {
			for _, side := range s.SideData {
				if side.Rotation%180 != 0 {
					w, h = h, w
					break
				}
			}
			info.width, info.height = uint16(w), uint16(h)
		}
	}
	for _, value := range []string{duration, probe.Format.Duration} {
		if s, err := strconv.ParseFloat(value, 64); err == nil && s > 0 && s < 9e12 {
			info.duration = uint64(s*1000 + 0.5)
		}
	}
	if !video {
		artwork = -1
	}
	return info, artwork
}

func (d *thumbnailDecoder) linuxMovie(ctx context.Context, f *os.File, format string, duration uint64) *image.RGBA {
	// Short clips may have only one keyframe, right in the fade-in.
	keyOnly := duration == 0 || duration > 12_000
	return selectMovieFrame(ctx, duration, func(ms uint64) *image.RGBA {
		img := d.linuxFrame(ctx, f, format, ms, keyOnly && ms != 0, -1)
		if img == nil {
			keyOnly = false
		}
		return img
	})
}

func movieCommand(ctx context.Context, format string, ms uint64, keyOnly bool, edge, artwork int) *exec.Cmd {
	codecs, stream := movieCodecs, "0:V:0"
	if artwork >= 0 {
		codecs, stream = "mjpeg,png", "0:"+strconv.Itoa(artwork)
	}
	args := append(sandboxArgs("/usr/bin/ffmpeg", codecs), "-nostdin",
		"-cpucount", "1", "-filter_threads", "1", "-threads", "1", "-max_pixels", "36000000")
	if keyOnly {
		args = append(args, "-skip_frame", "nokey", "-noaccurate_seek")
	}
	if ms > 0 {
		args = append(args, "-ss", strconv.FormatUint(ms, 10)+"ms")
	}
	args = append(args, "-an", "-sn", "-dn", "-f", format, "-i", "fd:", "-map", stream,
		"-frames:v", "1", "-map_metadata", "-1", "-map_chapters", "-1",
		"-vf", fmt.Sprintf("scale=w='min(%d,iw)':h='min(%d,ih)':force_original_aspect_ratio=decrease:flags=fast_bilinear", edge, edge),
		"-threads", "1", "-pix_fmt", "rgba", "-c:v", "pam", "-f", "image2pipe", "pipe:1")
	cmd := exec.CommandContext(ctx, "/usr/bin/nice", args...)
	cmd.Dir = "/"
	cmd.Env = []string{}
	return cmd
}

func (d *thumbnailDecoder) linuxFrame(ctx context.Context, f *os.File, format string, ms uint64, keyOnly bool, artwork int) *image.RGBA {
	if _, err := f.Seek(0, io.SeekStart); err != nil || ctx.Err() != nil {
		return nil
	}
	edge := d.variant.limit().edge
	cmd := movieCommand(ctx, format, ms, keyOnly, edge, artwork)
	cmd.Stdin = f
	r, err := cmd.StdoutPipe()
	if err != nil {
		return nil
	}
	cmd.Cancel = func() error {
		r.Close()
		return cmd.Process.Kill()
	}
	if cmd.Start() != nil {
		r.Close()
		return nil
	}
	if d.rgba.Pix == nil {
		d.rgba.Pix = make([]byte, 4*edge*edge+96)
	}
	n, err := io.ReadFull(r, d.rgba.Pix)
	if err != io.ErrUnexpectedEOF && err != io.EOF {
		r.Close()
		cmd.Process.Kill()
		cmd.Wait()
		return nil
	}
	if cmd.Wait() != nil || ctx.Err() != nil {
		return nil
	}
	return moviePixels(d.rgba.Pix[:n], edge)
}

func moviePixels(data []byte, edge int) *image.RGBA {
	header, pixels, ok := bytes.Cut(data, []byte("ENDHDR\n"))
	if !ok || len(header) > 80 {
		return nil
	}
	var w, h int
	const pattern = "P7\nWIDTH %d\nHEIGHT %d\nDEPTH 4\nMAXVAL 255\nTUPLTYPE RGB_ALPHA\n"
	if _, err := fmt.Sscanf(string(header), pattern, &w, &h); err != nil ||
		w < 1 || h < 1 || w > edge || h > edge ||
		len(pixels) != 4*w*h || string(header) != fmt.Sprintf(pattern, w, h) {
		return nil
	}
	return &image.RGBA{Pix: pixels, Stride: 4 * w, Rect: image.Rect(0, 0, w, h)}
}

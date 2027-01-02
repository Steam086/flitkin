package core

import (
	"bytes"
	"context"
	"crypto/md5"
	"encoding/binary"
	"fmt"
	"hash/crc32"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"flitkin/internal/api"
)

func TestThumbnailMoviePixels(t *testing.T) {
	const valid = "P7\nWIDTH 2\nHEIGHT 1\nDEPTH 4\nMAXVAL 255\nTUPLTYPE RGB_ALPHA\nENDHDR\n12345678"
	if img := moviePixels([]byte(valid), thumbnailEdge); img == nil || img.Bounds().Dx() != 2 ||
		img.Bounds().Dy() != 1 || string(img.Pix) != "12345678" {
		t.Fatal("invalid RGBA frame")
	}
	for _, data := range [][]byte{
		nil, []byte(valid[:len(valid)-1]), []byte(valid + "extra"),
		bytes.ReplaceAll([]byte(valid), []byte("WIDTH 2"), []byte("WIDTH 321")),
		bytes.ReplaceAll([]byte(valid), []byte("DEPTH 4"), []byte("DEPTH 3")),
		bytes.ReplaceAll([]byte(valid), []byte("MAXVAL 255"), []byte("MAXVAL 1")),
		bytes.ReplaceAll([]byte(valid), []byte("ENDHDR"), []byte("comment\nENDHDR")),
	} {
		if moviePixels(data, thumbnailEdge) != nil {
			t.Fatal("accepted malformed frame")
		}
	}
}

func TestThumbnailMovieRejectsNonMediaAndCancelledWait(t *testing.T) {
	path := filepath.Join(t.TempDir(), "fake.mp4")
	must(t, os.WriteFile(path, []byte("#EXTM3U\nother.mp4\n"), 0600))
	f, err := os.Open(path)
	must(t, err)
	defer f.Close()
	for _, format := range []string{"mov", "matroska", "avi", "mpeg", "mpegts", ""} {
		if movieHeader(f, format) {
			t.Fatal("unexpectedly accepted playlist", format)
		}
	}
	d := &thumbnailDecoder{}
	src := thumbnailSource{f, "mp4"}
	if len(d.extract(t.Context(), src).jpeg) != 0 {
		t.Fatal("expected icon")
	}
	videoCovers.gate <- struct{}{}
	defer func() { <-videoCovers.gate }()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Millisecond)
	defer cancel()
	if len(d.extract(ctx, src).jpeg) != 0 || ctx.Err() == nil {
		t.Fatal("cancelled decode did not leave the queue")
	}
}

func requireLinuxVideo(t testing.TB) {
	t.Helper()
	if testing.Short() || os.Getenv("FLITKIN_TEST_LINUX_VIDEO") != "1" {
		t.Skip("set FLITKIN_TEST_LINUX_VIDEO=1 on Linux with ffmpeg, libx264 and bubblewrap")
	}
}

func TestThumbnailLinuxSandboxTools(t *testing.T) {
	requireLinuxVideo(t)
	for _, tool := range []string{"/usr/bin/ffmpeg", "/usr/bin/ffprobe"} {
		t.Run(filepath.Base(tool), func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			args := append(sandboxArgs(tool, movieCodecs), "-version")
			cmd := exec.CommandContext(ctx, "/usr/bin/nice", args...)
			cmd.Dir, cmd.Env = "/", []string{}
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("could not start sandboxed %s: %v\n%s", tool, err, out)
			}
		})
	}
}

func makeLinuxMovie(t testing.TB, path, source string) {
	t.Helper()
	requireLinuxVideo(t)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/usr/bin/ffmpeg", "-nostdin", "-loglevel", "error",
		"-f", "lavfi", "-i", source, "-c:v", "libx264", "-preset", "ultrafast",
		"-threads", "2", "-g", "10", "-metadata", "comment=PRIVATE_ARTIST", path)
	cmd.Env = []string{}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("could not create synthetic movie: %v\n%s", err, out)
	}
}

func TestThumbnailLinuxDescriptorAndCache(t *testing.T) {
	path := filepath.Join(t.TempDir(), "short portrait.MP4")
	makeLinuxMovie(t, path, "testsrc2=size=360x640:rate=10:duration=0.2")
	f, err := os.Open(path)
	must(t, err)
	defer f.Close()
	must(t, os.Remove(path))
	d := &thumbnailDecoder{}
	src := thumbnailSource{f, "mp4"}
	frame := d.extract(t.Context(), src).jpeg
	checkPhoto(t, frame, 180, 320)
	cached := bytes.Clone(frame)
	clear(frame)
	_, err = f.Seek(7, io.SeekStart)
	must(t, err)
	if got := d.extract(t.Context(), src).jpeg; !bytes.Equal(got, cached) {
		t.Fatal("cache shared the caller's scratch buffer")
	}
	offset, err := f.Seek(0, io.SeekCurrent)
	must(t, err)
	if offset != 7 {
		t.Fatal("cached movie was decoded again")
	}
	hd := (&thumbnailDecoder{variant: mediaPreview}).extract(t.Context(), src)
	if hd.status != mediaOK || hd.w != 360 || hd.h != 640 {
		t.Fatal("incorrect HD cover", hd.status, hd.w, hd.h)
	}
	if _, err := os.Stat("/usr/bin/ffprobe"); err == nil && (hd.duration != 200 || hd.width != 360 || hd.height != 640) {
		t.Fatal("lost video metadata", hd.mediaInfo)
	}
	cancelled, stop := context.WithCancel(t.Context())
	stop()
	if len(d.extract(cancelled, src).jpeg) != 0 || len(d.extract(t.Context(), thumbnailSource{f, "mkv"}).jpeg) != 0 {
		t.Fatal("served cache to cancelled or mislabeled request")
	}
}

func TestThumbnailLinuxSkipsBlackAndWhiteIntro(t *testing.T) {
	for _, duration := range []string{"0.9", "8"} {
		t.Run(duration, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "intro.mp4")
			makeLinuxMovie(t, path, "color=black:size=320x180:rate=10:duration="+duration+
				",drawbox=x=130:y=70:w=60:h=40:color=white:t=fill"+
				",drawbox=color=white:t=fill:enable='gte(t,"+duration+"*0.4)'"+
				",drawbox=color=gray:t=fill:enable='gte(t,"+duration+"*0.6)'")
			f, err := os.Open(path)
			must(t, err)
			defer f.Close()
			for _, variant := range []mediaVariant{mediaThumb, mediaPreview} {
				frame := (&thumbnailDecoder{variant: variant}).extract(t.Context(), thumbnailSource{f, "mp4"})
				checkMidtoneCover(t, frame.jpeg)
			}
		})
	}
}

func TestThumbnailLinuxVideoWithAudio(t *testing.T) {
	if _, err := os.Stat("/usr/bin/ffprobe"); err != nil {
		t.Skip("requires ffprobe for video metadata")
	}
	path := filepath.Join(t.TempDir(), "stereo.mp4")
	makeLinuxMovie(t, path, "testsrc2=size=320x180:rate=10:duration=2[out0];anullsrc=r=48000:cl=stereo:d=2[out1]")
	f, err := os.Open(path)
	must(t, err)
	defer f.Close()
	src := thumbnailSource{f, "mp4"}
	for _, variant := range []mediaVariant{mediaThumb, mediaPreview} {
		frame := (&thumbnailDecoder{variant: variant}).extract(t.Context(), src)
		if frame.status != mediaOK || frame.width != 320 || frame.height != 180 || frame.duration != 2000 {
			t.Fatal("missing poster metadata with audio", variant, frame.status, frame.mediaInfo)
		}
	}
}

func TestThumbnailLinuxMixedBatch(t *testing.T) {
	e, p, _ := tailFixture(t)
	must(t, e.SetRoute(p.Pin, "auto"))
	dir := t.TempDir()
	video := filepath.Join(dir, "movie.mp4")
	makeLinuxMovie(t, video, "testsrc2=size=1280x720:rate=10:duration=4")
	makeThumbnailImage(t, filepath.Join(dir, "still.jpg"), 640, 360)
	must(t, os.WriteFile(filepath.Join(dir, "bad.mkv"), []byte("not a movie!"), 0600))
	must(t, e.GrantFolder(p.Pin, api.FolderGrant{Path: dir, Name: "movies"}))
	roots, _ := visible(t, e.d, p, "quiet", "", 0)
	root := roots[0].id
	items, _ := visible(t, e.d, p, "quiet", root, 0)
	id := map[string]string{}
	for _, item := range items {
		id[item.name] = item.id
	}
	for range 2 {
		c, done := thumbnailRequest(t, e.d, p, false, root, id["movie.mp4"], id["bad.mkv"], id["still.jpg"])
		thumbnailReply(t, c, 3)
		checkPhoto(t, readThumbnail(t, c), 320, 180)
		if len(readThumbnail(t, c)) != 0 {
			t.Fatal("invalid media returned a cover")
		}
		checkPhoto(t, readThumbnail(t, c), 320, 180)
		must(t, <-done)
	}
	info, err := os.Stat(video)
	must(t, err)
	f, err := os.OpenFile(video, os.O_WRONLY, 0)
	must(t, err)
	_, err = f.WriteAt([]byte("fake"), 4)
	must(t, err)
	must(t, f.Close())
	must(t, os.Chtimes(video, info.ModTime(), info.ModTime()))
	c, done := thumbnailRequest(t, e.d, p, false, root, id["movie.mp4"])
	thumbnailReply(t, c, 1)
	if len(readThumbnail(t, c)) != 0 {
		t.Fatal("stale cached video cover")
	}
	must(t, <-done)
	must(t, e.RevokeFolder(p.Pin, root))
	c, _ = thumbnailRequest(t, e.d, p, false, root, id["movie.mp4"])
	if !replyByte(c, 0) {
		t.Fatal("revoked movie was still accessible")
	}
}

func BenchmarkThumbnailLinux(b *testing.B) {
	path := filepath.Join(b.TempDir(), "video.mp4")
	makeLinuxMovie(b, path, "testsrc2=size=1920x1080:rate=10:duration=4")
	f, err := os.Open(path)
	if err != nil {
		b.Fatal(err)
	}
	defer f.Close()
	d := &thumbnailDecoder{}
	src := thumbnailSource{f, "mp4"}
	frame := d.extract(b.Context(), src)
	warm := bytes.Clone(frame.jpeg)
	if len(warm) == 0 {
		b.Fatal("no image from Linux decoder")
	}
	b.Run("extract", func(b *testing.B) {
		for b.Loop() {
			img := d.linuxMovie(b.Context(), f, "mov", frame.duration)
			d.result = mediaResult{}
			if d.encode(b.Context(), img); !bytes.Equal(d.result.jpeg, warm) {
				b.Fatal("missing or inconsistent cover")
			}
		}
		b.ReportMetric(float64(len(warm)), "JPEG-B/op")
	})
	b.Run("cache", func(b *testing.B) {
		for b.Loop() {
			if frame := d.extract(b.Context(), src).jpeg; !bytes.Equal(frame, warm) {
				b.Fatal("cache mismatch")
			}
		}
	})
}

func putLinuxCover(t testing.TB, path string, size int) string {
	t.Helper()
	info, err := os.Stat(path)
	scanCheck(t, err)
	uri := (&url.URL{Scheme: "file", Path: path}).String()
	cache := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cache)
	dir := filepath.Join(cache, "thumbnails", "large")
	scanCheck(t, os.MkdirAll(dir, 0700))
	name := filepath.Join(dir, fmt.Sprintf("%x.png", md5.Sum([]byte(uri))))
	makeThumbnailImage(t, name, size, size)
	data, err := os.ReadFile(name)
	scanCheck(t, err)
	var chunks bytes.Buffer
	for _, text := range []string{
		"Thumb::URI\x00" + uri,
		fmt.Sprintf("Thumb::MTime\x00%d", info.ModTime().Unix()),
		fmt.Sprintf("Thumb::Size\x00%d", info.Size()),
	} {
		chunk := []byte("tEXt" + text)
		scanCheck(t, binary.Write(&chunks, binary.BigEndian, uint32(len(text))))
		chunks.Write(chunk)
		scanCheck(t, binary.Write(&chunks, binary.BigEndian, crc32.ChecksumIEEE(chunk)))
	}
	png := bytes.Join([][]byte{data[:33], chunks.Bytes(), data[33:]}, nil)
	scanCheck(t, os.WriteFile(name, png, 0600))
	return name
}

func TestThumbnailLinuxExistingCover(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sample clip.mp4")
	must(t, os.WriteFile(path, []byte("\x00\x00\x00\x14ftypisom"), 0600))
	f, err := os.Open(path)
	must(t, err)
	defer f.Close()
	key, ok := coverKey(f, "mov")
	if !ok {
		t.Fatal("missing version")
	}
	cache := putLinuxCover(t, path, 256)
	d := &thumbnailDecoder{}
	result := d.extract(t.Context(), thumbnailSource{f, "mp4"})
	checkPhoto(t, result.jpeg, 256, 256)
	if result.width != 0 || result.height != 0 {
		t.Fatal("cache dimensions used for video")
	}
	if (&thumbnailDecoder{variant: mediaPreview}).cachedLinuxCover(t.Context(), f, key) {
		t.Fatal("accepted small preview")
	}
	data, err := os.ReadFile(cache)
	must(t, err)
	uri := (&url.URL{Scheme: "file", Path: path}).String()
	if matchesThumbnail(data, uri+"2", key) {
		t.Fatal("wrong URI")
	}
	old := key
	old.mtime.Sec--
	if matchesThumbnail(data, uri, old) {
		t.Fatal("wrong mtime")
	}
	old = key
	old.size++
	if matchesThumbnail(data, uri, old) {
		t.Fatal("wrong size")
	}
	must(t, os.Rename(cache, cache+".real"))
	must(t, os.Symlink(cache+".real", cache))
	if d.cachedLinuxCover(t.Context(), f, key) {
		t.Fatal("followed symlink")
	}
	must(t, os.Remove(cache))
	must(t, os.Rename(cache+".real", cache))
	before := time.Unix(key.ctime.Sec-1, 0)
	must(t, os.Chtimes(cache, before, before))
	if d.cachedLinuxCover(t.Context(), f, key) {
		t.Fatal("reused stale thumbnail")
	}
}

func TestThumbnailLinuxCoverStreams(t *testing.T) {
	info, art := movieStreams([]byte(`{"streams":[
        {"index":0,"codec_name":"png","width":200,"height":200,"disposition":{"attached_pic":1}},
        {"index":1,"codec_name":"mjpeg","disposition":{"timed_thumbnails":1}},
        {"index":2,"codec_name":"h264","width":640,"height":360,"duration":"1.5","side_data_list":[{"rotation":-90}]},
        {"index":3,"codec_name":"h264","width":320,"height":180}],"format":{"duration":"2"}}`))
	if art != 0 || info != (mediaInfo{360, 640, 2000}) {
		t.Fatal(art, info)
	}
	if _, art := movieStreams([]byte(`{"streams":[{"index":1,"codec_name":"mjpeg","disposition":{"attached_pic":1}}]}`)); art != -1 {
		t.Fatal("accepted artwork without video")
	}
}

func TestThumbnailLinuxEmbeddedCover(t *testing.T) {
	dir := t.TempDir()
	src, art, movie := filepath.Join(dir, "clip.mp4"), filepath.Join(dir, "cover.jpg"), filepath.Join(dir, "movie.mp4")
	makeLinuxMovie(t, src, "color=gray:size=640x360:rate=10:duration=2")
	makeThumbnailImage(t, art, 240, 240)
	cmd := exec.CommandContext(t.Context(), "/usr/bin/ffmpeg", "-nostdin", "-loglevel", "error",
		"-i", src, "-i", art, "-map", "0:v", "-map", "1:v", "-c", "copy", "-disposition:v:1", "attached_pic", movie)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("attach cover: %v: %s", err, out)
	}
	putLinuxCover(t, movie, 256)
	f, err := os.Open(movie)
	must(t, err)
	defer f.Close()
	for _, variant := range []mediaVariant{mediaThumb, mediaPreview} {
		got := (&thumbnailDecoder{variant: variant}).extract(t.Context(), thumbnailSource{f, "mp4"})
		if got.width != 640 || got.height != 360 || got.duration != 2000 {
			t.Fatal(got.mediaInfo)
		}
		if variant == mediaThumb {
			checkPhoto(t, got.jpeg, 240, 240)
		} else {
			checkPhoto(t, got.jpeg, 640, 360)
			checkMidtoneCover(t, got.jpeg)
		}
	}
}

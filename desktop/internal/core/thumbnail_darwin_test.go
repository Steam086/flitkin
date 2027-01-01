package core

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"syscall"
	"testing"
	"time"
)

func nativeThumbnailFixtures(t testing.TB, width, height int) (string, thumbnailSource, thumbnailSource) {
	t.Helper()
	if testing.Short() || runtime.GOARCH != "arm64" {
		t.Skip("Apple Silicon integration test")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	dir := t.TempDir()
	helper := filepath.Join(dir, "FlitKinThumbnail")
	movie := filepath.Join(dir, "synthetic.mp4")
	photo := filepath.Join(dir, "synthetic.jpg")
	makeThumbnailImage(t, photo, width, height)
	for _, args := range [][]string{
		{"swiftc", "-target", "arm64-apple-macosx13.0", "-O", "-framework", "AppKit", "../../mac/Thumbnail.swift", "-o", helper},
		{"swift", "testdata/thumbnail_movie.swift", movie},
	} {
		if out, err := exec.CommandContext(ctx, "xcrun", args...).CombinedOutput(); err != nil {
			t.Fatalf("%s: %v\n%s", args[0], err, out)
		}
	}
	open := func(path string) thumbnailSource {
		f, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { f.Close() })
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		return thumbnailSource{f, filepath.Ext(path)[1:]}
	}
	return helper, open(photo), open(movie)
}

func TestThumbnailNative(t *testing.T) {
	helper, photo, movie := nativeThumbnailFixtures(t, 240, 480)
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	sources := []thumbnailSource{photo, {photo.file, "mp4"}, {}, movie, photo}
	decoder := startThumbnails(ctx, helper, sources, mediaThumb)
	if decoder == nil {
		t.Fatal("helper failed to start")
	}
	defer decoder.close()
	checkPhoto(t, decoder.extract(ctx, photo).jpeg, 160, 320)
	for _, src := range sources[1:3] {
		if got := decoder.extract(ctx, src).jpeg; len(got) != 0 {
			t.Fatal("invalid thumbnail was not skipped")
		}
	}
	thumb := decoder.extract(ctx, movie)
	checkPhoto(t, thumb.jpeg, 320, 180)
	checkMidtoneCover(t, thumb.jpeg)
	checkPhoto(t, decoder.extract(ctx, photo).jpeg, 160, 320)

	hd := startThumbnails(ctx, helper, []thumbnailSource{photo, movie}, mediaPreview)
	if hd == nil {
		t.Fatal("preview helper failed")
	}
	defer hd.close()
	image := hd.extract(ctx, photo)
	if image.width != 240 || image.height != 480 || image.duration != 0 {
		t.Fatal(image.mediaInfo)
	}
	checkPhoto(t, image.jpeg, 240, 480)
	cover := hd.extract(ctx, movie)
	if cover.duration != 1000 || cover.width != 640 || cover.height != 360 || cover.status != mediaOK {
		t.Fatal(cover.mediaInfo)
	}
	checkPhoto(t, cover.jpeg, 640, 360)
	checkMidtoneCover(t, cover.jpeg)

	for _, ext := range []string{"heic", "avif"} {
		t.Run(ext, func(t *testing.T) {
			dir := t.TempDir()
			input := filepath.Join(dir, "original.jpg")
			path := filepath.Join(dir, "encoded."+ext)
			makeThumbnailImage(t, input, 1600, 800)
			if out, err := exec.CommandContext(ctx, "/usr/bin/sips", "-s", "format", ext, input, "--out", path).CombinedOutput(); err != nil {
				t.Skipf("host cannot encode %s: %v: %s", ext, err, out)
			}
			f, err := os.Open(path)
			must(t, err)
			defer f.Close()
			src := thumbnailSource{f, ext}
			d := startThumbnails(ctx, helper, []thumbnailSource{src}, mediaDetail)
			if d == nil {
				t.Fatal("missing detail helper")
			}
			defer d.close()
			result := d.extract(ctx, src)
			if result.status != mediaOK || result.width != 1600 || result.height != 800 ||
				result.w != 1600 || result.h != 800 || len(result.jpeg) > mediaDetail.limit().bytes {
				t.Fatalf("invalid %s preview: status=%d, source=%v, output=%dx%d", ext, result.status, result.mediaInfo, result.w, result.h)
			}
		})
	}

	abandoned, stop := context.WithCancel(ctx)
	pending := startThumbnails(abandoned, helper, []thumbnailSource{movie}, mediaThumb)
	stop()
	if pending == nil {
		t.Fatal("second helper failed to start")
	}
	defer pending.close()
	if got := pending.extract(abandoned, movie).jpeg; len(got) != 0 {
		t.Fatal("published a frame after cancellation")
	}
}

func TestMovieEmbeddedCover(t *testing.T) {
	helper, photo, _ := nativeThumbnailFixtures(t, 120, 240)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	dir := t.TempDir()
	art, movie := filepath.Join(dir, "cover.jpg"), filepath.Join(dir, "clip.mp4")
	makeThumbnailImage(t, art, 240, 240)
	if out, err := exec.CommandContext(ctx, "xcrun", "swift", "testdata/thumbnail_movie.swift", movie, art).CombinedOutput(); err != nil {
		t.Fatalf("create movie: %v: %s", err, out)
	}
	f, err := os.Open(movie)
	must(t, err)
	defer f.Close()
	must(t, os.Remove(movie))
	src := thumbnailSource{f, "mp4"}
	for _, variant := range []mediaVariant{mediaThumb, mediaPreview} {
		d := startThumbnails(ctx, helper, []thumbnailSource{src, photo}, variant)
		if d == nil {
			t.Fatal("missing helper")
		}
		defer d.close()
		cover := d.extract(ctx, src)
		if cover.width != 640 || cover.height != 360 || cover.duration != 1000 {
			t.Fatal(cover.mediaInfo)
		}
		if variant == mediaThumb {
			checkPhoto(t, cover.jpeg, 240, 240)
		} else {
			checkPhoto(t, cover.jpeg, 640, 360)
			checkMidtoneCover(t, cover.jpeg)
		}
		checkPhoto(t, d.extract(ctx, photo).jpeg, 120, 240)
	}
}

func TestThumbnailSkipsCloudPlaceholder(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "placeholder")
	must(t, err)
	defer f.Close()
	info, err := f.Stat()
	must(t, err)
	info.Sys().(*syscall.Stat_t).Flags |= 0x40000000
	if thumbnailAvailable(info) {
		t.Fatal("automatic thumbnail would fetch a cloud-only file")
	}
}

func BenchmarkThumbnailNative(b *testing.B) {
	helper, photo, movie := nativeThumbnailFixtures(b, 1920, 1080)
	for _, src := range []thumbnailSource{photo, movie} {
		b.Run(src.ext, func(b *testing.B) {
			info, err := src.file.Stat()
			if err != nil {
				b.Fatal(err)
			}
			batch := make([]thumbnailSource, thumbnailCount)
			for i := range batch {
				batch[i] = src
			}
			var first time.Duration
			var wire int
			for b.Loop() {
				start := time.Now()
				d := startThumbnails(b.Context(), helper, batch, mediaThumb)
				if d == nil {
					b.Fatal("helper failed to start")
				}
				for i, v := range batch {
					data := d.extract(b.Context(), v).jpeg
					if len(data) == 0 {
						d.close()
						b.Fatal("missing thumbnail")
					}
					if i == 0 {
						first += time.Since(start)
					}
					wire += 4 + len(data)
				}
				d.close()
			}
			b.ReportMetric(float64(first.Microseconds())/float64(b.N)/1000, "ms/first")
			b.ReportMetric(float64(wire)/float64(b.N), "frame-B/batch")
			b.ReportMetric(float64(info.Size()*int64(len(batch))), "source-B/batch")
		})
	}
}

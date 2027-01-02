package core

import (
	"bytes"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/image/draw"
)

func linuxCoverFixture(t testing.TB, size int) (*os.File, movieKey, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "clip.mp4")
	scanCheck(t, os.WriteFile(path, []byte("\x00\x00\x00\x14ftypisom"), 0600))
	f, err := os.Open(path)
	scanCheck(t, err)
	t.Cleanup(func() { f.Close() })
	key, ok := coverKey(f, "mov")
	if !ok {
		t.Fatal("missing video identity")
	}
	return f, key, putLinuxCover(t, path, size)
}

func BenchmarkLinuxCachedCover(b *testing.B) {
	f, key, _ := linuxCoverFixture(b, 256)
	var d thumbnailDecoder
	b.ReportAllocs()
	for b.Loop() {
		if !d.cachedLinuxCover(b.Context(), f, key) || d.result.w != 256 || d.result.h != 256 {
			b.Fatal("missing cached cover")
		}
	}
}

func TestLinuxCacheCoverPixels(t *testing.T) {
	f, key, cache := linuxCoverFixture(t, 256)
	data, err := os.ReadFile(cache)
	must(t, err)
	img, err := png.Decode(bytes.NewReader(data))
	must(t, err)
	rgba := img.(*image.RGBA)
	if cachedCoverPixels(img, thumbnailEdge) != rgba {
		t.Fatal("copied a fitting opaque cover")
	}
	var want, got thumbnailDecoder
	want.encode(t.Context(), scaleThumbnailWith(img, thumbnailEdge, draw.ApproxBiLinear))
	if !got.cachedLinuxCover(t.Context(), f, key) || !bytes.Equal(got.result.jpeg, want.result.jpeg) {
		t.Fatal("cached JPEG differs from compositing over white")
	}
	for _, edge := range []int{128, thumbnailEdge} {
		if edge == thumbnailEdge {
			clear(rgba.Pix[:4])
		}
		ref := scaleThumbnailWith(img, edge, draw.ApproxBiLinear)
		out := cachedCoverPixels(img, edge)
		if out == rgba || out.Rect != ref.Rect || !bytes.Equal(out.Pix, ref.Pix) {
			t.Fatalf("incorrect scaled or transparent cover at edge %d", edge)
		}
	}
}

func TestLinuxCacheCoverRejection(t *testing.T) {
	f, key, cache := linuxCoverFixture(t, 256)
	data, err := os.ReadFile(cache)
	must(t, err)
	if !new(thumbnailDecoder).cachedLinuxCover(t.Context(), f, key) {
		t.Fatal("missing initial cover")
	}
	for _, tc := range []struct {
		name   string
		change func() error
	}{
		{"empty", func() error { return os.Truncate(cache, 0) }},
		{"oversize", func() error { return os.Truncate(cache, 5<<20+1) }},
		{"truncated", func() error { return os.Truncate(cache, int64(len(data)-1)) }},
		{"crc", func() error {
			bad := bytes.Clone(data)
			bad[len(bad)-1] ^= 1
			return os.WriteFile(cache, bad, 0600)
		}},
		{"writable", func() error { return os.Chmod(cache, 0660) }},
		{"linked", func() error { return os.Link(cache, cache+".link") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			must(t, os.WriteFile(cache, data, 0600))
			must(t, os.Chmod(cache, 0600))
			must(t, tc.change())
			if new(thumbnailDecoder).cachedLinuxCover(t.Context(), f, key) {
				t.Fatal("invalid cache entry prevented frame fallback")
			}
		})
	}
}

func TestLinuxCacheConcurrentPreview(t *testing.T) {
	f, key, _ := linuxCoverFixture(t, 1024)
	results := make(chan mediaResult, 2)
	for range cap(results) {
		go func() {
			d := thumbnailDecoder{variant: mediaPreview}
			d.cachedLinuxCover(t.Context(), f, key)
			results <- d.result
		}()
	}
	a, b := <-results, <-results
	if a.status != mediaOK || b.status != mediaOK || a.w != 1024 || a.h != 1024 || len(a.jpeg) == 0 || !bytes.Equal(a.jpeg, b.jpeg) {
		t.Fatal("concurrent previews differ or have the wrong dimensions")
	}
}

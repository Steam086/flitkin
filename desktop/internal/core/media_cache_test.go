//go:build darwin || linux || windows

package core

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"

	"flitkin/internal/api"
)

func TestMediaCacheWithinOneClockTick(t *testing.T) {
	synctest.Test(t, TestMediaCacheRebindsAndRechecksEachItem)
}

func BenchmarkMediaCacheHit(b *testing.B) {
	for _, n := range []int{thumbnailCount, mediaCacheEntries} {
		b.Run(fmt.Sprintf("entries=%d", n), func(b *testing.B) {
			var cache mediaCache
			keys := make([]mediaKey, n)
			frame := mediaResult{jpeg: make([]byte, 8<<10)}
			for i := range keys {
				keys[i] = mediaKey{pin: "peer", grant: "photos", ext: "jpg", version: mediaVersion{size: int64(i + 1)}}
				cache.put(keys[i], frame)
			}
			b.ReportAllocs()
			i := 0
			for b.Loop() {
				if _, ok := cache.get(keys[i]); !ok {
					b.Fatal("lost cached thumbnail")
				}
				i = (i + 1) % n
			}
		})
	}
}

func TestMediaCachePrunePreservesOtherPeerRecency(t *testing.T) {
	var cache mediaCache
	keys := make([]mediaKey, mediaCacheEntries+2)
	frame := mediaResult{jpeg: []byte{1}}
	for i := range keys {
		keys[i] = mediaKey{pin: "remaining", version: mediaVersion{size: int64(i + 1)}}
	}
	keys[2].pin = "revoked"
	for _, k := range keys[:mediaCacheEntries] {
		cache.put(k, frame)
	}
	cache.get(keys[0])
	cache.prune("revoked")
	for _, k := range keys[mediaCacheEntries:] {
		cache.put(k, frame)
	}
	for i, k := range keys {
		if _, hit := cache.get(k); hit != (i != 1 && i != 2) {
			t.Fatalf("entry %d hit=%v", i, hit)
		}
	}
	if cache.size != mediaCacheEntries {
		t.Fatalf("wrong byte count %d", cache.size)
	}
}

func TestMediaCacheRebindsAndRechecksEachItem(t *testing.T) {
	e, p, _ := tailFixture(t)
	must(t, e.SetRoute(p.Pin, "auto"))
	dir := t.TempDir()
	a, b := filepath.Join(dir, "a.jpg"), filepath.Join(dir, "b.jpg")
	makeThumbnailImage(t, a, 400, 200)
	makeThumbnailImage(t, b, 320, 640)
	must(t, e.GrantFolder(p.Pin, api.FolderGrant{Path: dir, Name: "photos", Tail: true}))
	roots, _ := visible(t, e.d, p, "tail", "", 0)
	root := roots[0].id
	ids := map[string]string{}
	list := func() {
		items, _ := visible(t, e.d, p, "tail", root, 0)
		for _, item := range items {
			ids[item.name] = item.id
		}
	}
	read := func(variant mediaVariant, names ...string) []api.Artwork {
		t.Helper()
		var handles []string
		for _, name := range names {
			handles = append(handles, ids[name])
		}
		c := mediaRequest(t, e.d, p, root, variant, handles...)
		if !bytes.Equal(readBlock(t, c, 2), []byte{mediaBatch, byte(len(names))}) {
			t.Fatal("invalid batch header")
		}
		frames := make([]api.Artwork, len(names))
		for i := range frames {
			var err error
			frames[i], err = readArtwork(c, mediaBatch, variant, false)
			must(t, err)
		}
		expectClosed(t, c)
		return frames
	}
	list()
	first := read(mediaThumb, "a.jpg")[0]
	list()
	mixed := read(mediaThumb, "a.jpg", "b.jpg")
	if !bytes.Equal(first.JPEG, mixed[0].JPEG) {
		t.Fatal("changed thumbnail")
	}
	checkPhoto(t, mixed[0].JPEG, 320, 160)
	checkPhoto(t, mixed[1].JPEG, 160, 320)
	checkPhoto(t, read(mediaPreview, "a.jpg")[0].JPEG, 400, 200)
	checkPhoto(t, read(mediaPreview, "a.jpg")[0].JPEG, 400, 200)
	stats, err := e.Stats()
	must(t, err)
	if m := stats.Media; m.Hits != 2 || m.Lookups != 5 || m.Items != 5 || m.CacheBytes == 0 ||
		m.Duration.Samples != 4 || m.FirstFrame.Samples != 4 || m.FirstFrame.TotalNS > m.Duration.TotalNS {
		t.Fatalf("unexpected cache or timing counters: %+v", m)
	}
	info, err := os.Stat(a)
	must(t, err)
	must(t, os.WriteFile(a, make([]byte, info.Size()), 0600))
	must(t, os.Chtimes(a, info.ModTime(), info.ModTime()))
	if got := read(mediaThumb, "a.jpg")[0]; len(got.JPEG) != 0 {
		t.Fatal("cached bytes survived a same-size rewrite with restored mtime")
	}
	must(t, os.Remove(b))
	if !read(mediaThumb, "b.jpg")[0].Stale {
		t.Fatal("removed file retained a thumbnail")
	}
	must(t, e.RevokeFolder(p.Pin, root))
	stats, err = e.Stats()
	must(t, err)
	if stats.Media.CacheBytes != 0 {
		t.Fatal("cached bytes after revocation")
	}
	if !replyByte(mediaRequest(t, e.d, p, root, mediaThumb, ids["a.jpg"]), 0) {
		t.Fatal("revoked grant served a frame")
	}
}

func TestMediaCacheBoundsOwnershipAndScope(t *testing.T) {
	const entries, budget = 1024, 16 << 20
	var cache mediaCache
	key := mediaKey{pin: "peer", grant: "photos", ext: "mp4", version: mediaVersion{size: 1}}
	frame := mediaResult{mediaInfo: mediaInfo{duration: 23000}, jpeg: []byte{1, 2, 3, 4}}
	cache.put(key, frame)
	frame.jpeg[0] = 9
	for _, field := range []string{"pin", "grant", "ext", "tail", "variant", "version"} {
		other := key
		switch field {
		case "pin":
			other.pin = "other"
		case "grant":
			other.grant = "other"
		case "ext":
			other.ext = "jpg"
		case "tail":
			other.tail = true
		case "variant":
			other.variant = mediaPreview
		case "version":
			other.version.size++
		}
		if _, ok := cache.get(other); ok {
			t.Fatal("hit across", field)
		}
	}
	for i := 2; i <= entries; i++ {
		other := key
		other.version.size = int64(i)
		cache.put(other, frame)
	}
	if got, ok := cache.get(key); !ok || got.jpeg[0] != 1 || got.duration != 23000 {
		t.Fatal("cached frame changed with decoder scratch space")
	}
	other := key
	other.version.size = entries + 1
	cache.put(other, frame)
	if _, ok := cache.get(key); !ok || len(cache.entries) != entries {
		t.Fatal("entry count or recency")
	}
	large := mediaResult{jpeg: make([]byte, mediaPreview.limit().bytes)}
	for i := range budget/len(large.jpeg) + 1 {
		cache.put(mediaKey{pin: "peer", variant: mediaPreview, version: mediaVersion{size: int64(i + 1)}}, large)
	}
	if cache.size != budget || len(cache.entries) != budget/len(large.jpeg) {
		t.Fatal("byte limit")
	}
	cache.prune("peer")
	if cache.size != 0 || len(cache.entries) != 0 {
		t.Fatal("retained revoked frames")
	}
}

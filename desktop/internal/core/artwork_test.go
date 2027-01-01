package core

import (
	"bytes"
	"encoding/binary"
	"image/jpeg"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"flitkin/internal/api"
)

func TestDesktopMediaNegotiation(t *testing.T) {
	for _, op := range []byte{tailStandby, tailBrowse} {
		if allowedCaps(op, false, true) != testMedia|requiredCaps(op) {
			t.Fatal(op)
		}
	}
}

func TestArtworkByNegotiatedCapabilities(t *testing.T) {
	e, p, _ := tailFixture(t)
	dir := t.TempDir()
	makeThumbnailImage(t, filepath.Join(dir, "sample.jpg"), 640, 320)
	must(t, e.GrantFolder(p.Pin, api.FolderGrant{Path: dir, Name: "Photos", Tail: true}))
	roots, _ := visible(t, e.d, p, "tail", "", 0)
	entries, _ := visible(t, e.d, p, "tail", roots[0].id, 0)
	item := api.FolderItem{ID: entries[0].id, Name: "sample.jpg", Size: entries[0].size, Modified: entries[0].modified}
	q := api.ArtworkRequest{Tail: true, Parent: roots[0].id, Items: []api.FolderItem{item}}
	fetch := func(protocol uint64) ([]api.Artwork, error) {
		server, client := net.Pipe()
		must(t, client.SetDeadline(time.Now().Add(time.Second)))
		done := make(chan struct{})
		defer func() {
			client.Close()
			<-done
		}()
		go func() {
			defer close(done)
			defer server.Close()
			e.d.browse(t.Context(), negotiatedConn{server, protocol}, p, true)
		}()
		if !expectStandby(client, frameAccept, tailBrowse) {
			t.Fatal("missing offer")
		}
		return requestArtwork(t.Context(), negotiatedConn{client, protocol}, q)
	}
	for _, proto := range []uint64{testMedia, testScreen, testTree, 0} {
		modern := mediaWire(negotiatedConn{nil, proto})
		for _, size := range []api.ArtworkSize{api.Thumbnail, api.Preview, api.Detail} {
			q.Size = size
			art, err := fetch(proto)
			if !modern && size != api.Thumbnail {
				if api.Code(err) != "UNSUPPORTED_CAPABILITY" {
					t.Fatal(proto, size, err)
				}
				continue
			}
			must(t, err)
			if len(art) != 1 || modern && (art[0].Width != 640 || art[0].Height != 320) {
				t.Fatal("lost image dimensions", proto, size)
			}
			width := min(640, mediaVariant(size).limit().edge)
			cfg, err := jpeg.DecodeConfig(bytes.NewReader(art[0].JPEG))
			must(t, err)
			if cfg.Width != width || cfg.Height != width/2 || bytes.Contains(art[0].JPEG, []byte("PRIVATE_ARTIST")) {
				t.Fatal("wrong dimensions or leaked metadata", proto, size)
			}
		}
	}
	must(t, os.Truncate(filepath.Join(dir, "sample.jpg"), 1))
	art, err := fetch(testMedia)
	must(t, err)
	if !art[0].Stale || len(art[0].JPEG) != 0 {
		t.Fatal("returned stale photo")
	}
	must(t, e.RevokeFolder(p.Pin, roots[0].id))
	if _, err := fetch(testMedia); api.Code(err) != "ACCESS_LOST" {
		t.Fatal("expected access lost", err)
	}
}

func TestArtworkRejectsBadFramesAndRequests(t *testing.T) {
	good := api.FolderItem{ID: "FKT1abc", Name: "movie.mp4", Size: 1034}
	for _, q := range []api.ArtworkRequest{
		{Parent: "root"},
		{Parent: "..", Items: []api.FolderItem{good}},
		{Parent: "root", Items: []api.FolderItem{good, good}},
		{Parent: "root", Items: []api.FolderItem{good}, Size: api.Detail},
		{Parent: "root", Items: []api.FolderItem{good}, Size: 255},
		{Parent: "root", Items: []api.FolderItem{{ID: "unknown", Name: "a.png", Size: 1}}},
		{Parent: "root", Items: []api.FolderItem{{ID: "FKT1A", Name: "a.pdf", Size: 1}}},
	} {
		if validArtwork(q) {
			t.Fatal(q)
		}
	}
	var jpeg bytes.Buffer
	image := mediaResult{status: mediaOK, mediaInfo: mediaInfo{1920, 1080, 61500}, w: 3, h: 4, jpeg: []byte("bad data")}
	must(t, image.writeTo(&jpeg, mediaBatch, mediaVideo))
	for _, change := range []func([]byte){
		func(b []byte) {}, func(b []byte) { b[0] = 255 }, func(b []byte) { b[1] = mediaImage },
		func(b []byte) { b[0] = mediaBusy }, func(b []byte) { b[10] = 255 },
		func(b []byte) { binary.BigEndian.PutUint32(b[19:], ^uint32(0)) },
		func(b []byte) { binary.BigEndian.PutUint32(b[19:], 0) },
	} {
		buf := bytes.Clone(jpeg.Bytes())
		change(buf)
		if _, err := readArtwork(bytes.NewReader(buf), mediaBatch, mediaThumb, true); err == nil {
			t.Fatal("accepted invalid frame")
		}
	}
}

func TestUnknownMediaFailureKeepsNextItem(t *testing.T) {
	var b bytes.Buffer
	for _, status := range []byte{99, mediaBusy} {
		must(t, (mediaResult{status: status}).writeTo(&b, mediaBatch, mediaImage))
	}
	if b.Len() != 46 {
		t.Fatal(b.Len())
	}
	bad := bytes.Clone(b.Bytes())
	bad[22] = 1
	if _, err := readArtwork(bytes.NewReader(bad), mediaBatch, mediaThumb, false); err == nil {
		t.Fatal("unknown status with body")
	}
	for _, busy := range []bool{false, true} {
		a, err := readArtwork(&b, mediaBatch, mediaThumb, false)
		must(t, err)
		if a.Busy != busy || a.Stale || a.JPEG != nil {
			t.Fatal(a)
		}
	}
}

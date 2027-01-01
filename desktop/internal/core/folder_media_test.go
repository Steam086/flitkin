package core

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"flitkin/internal/api"
)

func mediaRequest(t *testing.T, d *desktop, p device, parent string, variant mediaVariant, ids ...string) net.Conn {
	t.Helper()
	server, client := net.Pipe()
	t.Cleanup(func() { client.Close() })
	client.SetDeadline(time.Now().Add(5 * time.Second))
	go func() {
		defer server.Close()
		d.browse(t.Context(), negotiatedConn{server, testMedia}, p, true)
	}()
	if !expectStandby(client, frameAccept, tailBrowse) {
		t.Fatal("missing browse offer")
	}
	wire := binary.BigEndian.AppendUint32(append([]byte{mediaBatch, byte(len(parent))}, parent...), 0)
	wire = append(wire, byte(variant), byte(len(ids)))
	for _, id := range ids {
		wire = append(append(wire, byte(len(id))), id...)
	}
	_, err := client.Write(wire)
	must(t, err)
	return client
}

func TestFolderMediaProtocol(t *testing.T) {
	e, p, _ := tailFixture(t)
	must(t, e.SetRoute(p.Pin, "auto"))
	dir := t.TempDir()
	file := filepath.Join(dir, "large.jpg")
	makeThumbnailImage(t, file, 2400, 1200)
	still, err := os.Create(filepath.Join(dir, "still.gif"))
	must(t, err)
	must(t, gif.Encode(still, image.NewPaletted(image.Rect(0, 0, 360, 240), color.Palette{color.White, color.Black}), nil))
	must(t, still.Close())
	must(t, os.WriteFile(filepath.Join(dir, "corrupt.jpg"), []byte("not a jpeg image"), 0600))
	must(t, e.GrantFolder(p.Pin, api.FolderGrant{Path: dir, Name: "pictures", Tail: true}))
	roots, _ := visible(t, e.d, p, "tail", "", 0)
	root := roots[0].id
	items, _ := visible(t, e.d, p, "tail", root, 0)
	ids := map[string]string{}
	for _, item := range items {
		ids[item.name] = item.id
	}
	id := ids["large.jpg"]
	be := binary.BigEndian
	for _, variant := range []mediaVariant{mediaThumb, mediaPreview, mediaDetail} {
		c := mediaRequest(t, e.d, p, root, variant, id)
		header := readBlock(t, c, 25)
		edge := uint16(variant.limit().edge)
		if !bytes.Equal(header[:4], []byte{mediaBatch, 1, mediaOK, mediaImage}) ||
			be.Uint16(header[4:]) != 2400 || be.Uint16(header[6:]) != 1200 ||
			be.Uint16(header[8:]) != edge || be.Uint16(header[10:]) != edge/2 || be.Uint64(header[12:]) != 0 {
			t.Fatalf("unexpected media header: %x", header)
		}
		n := int(be.Uint32(header[21:]))
		if header[20] != 1 || n < 4 || n > variant.limit().bytes {
			t.Fatal(n)
		}
		data := readBlock(t, c, n)
		cfg, err := jpeg.DecodeConfig(bytes.NewReader(data))
		must(t, err)
		if cfg.Width != int(edge) || cfg.Height != int(edge)/2 || bytes.Contains(data, []byte("PRIVATE_ARTIST")) {
			t.Fatal("wrong size or metadata leaked")
		}
		expectClosed(t, c)
	}

	c := mediaRequest(t, e.d, p, root, mediaPreview, ids["corrupt.jpg"], ids["still.gif"])
	if !bytes.Equal(readBlock(t, c, 2), []byte{mediaBatch, 2}) {
		t.Fatal("missing ordered batch")
	}
	if raw := readBlock(t, c, 23); raw[0] != mediaDecodeFailed || be.Uint32(raw[19:]) != 0 {
		t.Fatal(raw)
	}
	if raw := readBlock(t, c, 19); raw[0] != mediaOK || raw[1] != mediaImage {
		t.Fatal(raw)
	}
	checkPhoto(t, readThumbnail(t, c), 360, 240)
	expectClosed(t, c)
	expectClosed(t, mediaRequest(t, e.d, p, root, mediaDetail, id, ids["still.gif"]))
	if !replyByte(mediaRequest(t, e.d, p, root, mediaPreview, id, "unknown"), 0) {
		t.Fatal("foreign handle accepted")
	}

	checkStatus := func(status byte) {
		t.Helper()
		c := mediaRequest(t, e.d, p, root, mediaPreview, id)
		header := readBlock(t, c, 25)
		if !bytes.Equal(header[:4], []byte{mediaBatch, 1, status, mediaImage}) ||
			!bytes.Equal(header[4:], make([]byte, 21)) {
			t.Fatalf("unexpected error header: %x", header)
		}
		expectClosed(t, c)
	}
	func() {
		for range cap(thumbnailSlots) {
			thumbnailSlots <- struct{}{}
			defer func() { <-thumbnailSlots }()
		}
		checkStatus(mediaBusy)
	}()
	must(t, os.Truncate(file, 0))
	checkStatus(mediaStale)
	must(t, e.RevokeFolder(p.Pin, root))
	if !replyByte(mediaRequest(t, e.d, p, root, mediaPreview, id), 0) {
		t.Fatal("revoked handle accepted")
	}
}

func TestMediaRequiresNegotiation(t *testing.T) {
	e, p, _ := tailFixture(t)
	for _, proto := range []uint64{0, capBatch, testTree} {
		server, client := net.Pipe()
		client.SetDeadline(time.Now().Add(time.Second))
		go func() {
			defer server.Close()
			e.d.browse(t.Context(), negotiatedConn{server, proto}, p, true)
		}()
		if !expectStandby(client, frameAccept, tailBrowse) {
			t.Fatal("missing offer")
		}
		_, err := client.Write([]byte{mediaBatch, 1})
		must(t, err)
		expectClosed(t, client)
		client.Close()
	}
}

func TestMediaDurationWithoutCover(t *testing.T) {
	var header [28]byte
	binary.BigEndian.PutUint64(header[16:], 93800)
	binary.BigEndian.PutUint32(header[24:], uint32(mediaDecodeFailed))
	d := thumbnailDecoder{pixels: io.NopCloser(bytes.NewReader(header[:]))}
	if d.next(t.Context(), false) != nil || d.result.duration != 93800 || d.result.status != mediaDecodeFailed {
		t.Fatal(d.result)
	}
	var wire bytes.Buffer
	must(t, d.result.writeTo(&wire, mediaBatch, mediaVideo))
	if wire.Len() != 23 || binary.BigEndian.Uint64(wire.Bytes()[10:]) != 93800 {
		t.Fatal(wire.Bytes())
	}
}

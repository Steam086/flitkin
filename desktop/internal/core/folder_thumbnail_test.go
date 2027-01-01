package core

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"io"
	"math/rand/v2"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"flitkin/internal/api"
)

func TestThumbnailBatchBounds(t *testing.T) {
	for _, payload := range [][]byte{
		{}, {0}, {13}, {1, 0}, {1, 65}, {1, 2, 'a'}, {1, 2, '/', 'x'},
		{1, 1, 0xff}, {2, 1, 'a', 1, 'a'}, {2, 1, 'a'},
	} {
		if v := readThumbnailIDs(bytes.NewReader(payload)); v != nil {
			t.Fatalf("accepted %x as %v", payload, v)
		}
	}
	raw := []byte{12}
	var want []string
	for i := range 12 {
		id := strings.Repeat(string(rune('A'+i)), 62) + "1z"
		want = append(want, id)
		raw = append(append(raw, byte(len(id))), id...)
	}
	if got := readThumbnailIDs(bytes.NewReader(raw)); !slices.Equal(got, want) {
		t.Fatal("valid full batch was not preserved")
	}
}

func thumbnailRequest(t *testing.T, d *desktop, p device, tail bool, parent string, ids ...string) (net.Conn, <-chan error) {
	t.Helper()
	server, client := net.Pipe()
	t.Cleanup(func() { client.Close() })
	client.SetDeadline(time.Now().Add(5 * time.Second))
	done := make(chan error, 1)
	go func() {
		defer server.Close()
		if tail {
			done <- d.browse(t.Context(), server, p, true)
		} else {
			done <- d.quietOffer(t.Context(), server, p, "", nil)
		}
	}()
	if !tail {
		_, err := client.Write(standbyBytes(frameOffer, tailBrowse))
		must(t, err)
	}
	if !expectStandby(client, frameAccept, tailBrowse) {
		t.Fatal("missing browse offer")
	}
	frame := binary.BigEndian.AppendUint32(append([]byte{7, byte(len(parent))}, parent...), 0)
	frame = append(frame, byte(len(ids)))
	for _, id := range ids {
		frame = append(append(frame, byte(len(id))), id...)
	}
	_, err := client.Write(frame)
	must(t, err)
	return client, done
}

func thumbnailReply(t *testing.T, c net.Conn, count int) {
	t.Helper()
	if got := readBlock(t, c, 2); !bytes.Equal(got, []byte{7, byte(count)}) {
		t.Fatalf("unexpected batch header %v", got)
	}
}

func readThumbnail(t *testing.T, c net.Conn) []byte {
	t.Helper()
	n := binary.BigEndian.Uint32(readBlock(t, c, 4))
	if n > 65536 {
		t.Fatalf("too many thumbnail bytes: %d", n)
	}
	return readBlock(t, c, int(n))
}

func makeThumbnailImage(t testing.TB, path string, w, h int) {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	rng := rand.New(rand.NewPCG(1234, 5678))
	for y := range h {
		for x := range w {
			v := uint8(rng.IntN(48))
			img.SetRGBA(x, y, color.RGBA{uint8(x*208/w) + v, uint8(y*208/h) + v, uint8((x+y)*208/(w+h)) + v, 255})
		}
	}
	var b bytes.Buffer
	if strings.HasSuffix(path, ".png") {
		if err := png.Encode(&b, img); err != nil {
			t.Fatal(err)
		}
	} else {
		if err := jpeg.Encode(&b, img, &jpeg.Options{Quality: 86}); err != nil {
			t.Fatal(err)
		}
		input := b.Bytes()
		comment := []byte("PRIVATE_ARTIST")
		withComment := binary.BigEndian.AppendUint16([]byte{0xff, 0xd8, 0xff, 0xfe}, uint16(len(comment)+2))
		withComment = append(withComment, comment...)
		withComment = append(withComment, input[2:]...)
		b.Reset()
		b.Write(withComment)
	}
	if err := os.WriteFile(path, b.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
}

func checkPhoto(t *testing.T, data []byte, w, h int) {
	t.Helper()
	if len(data) > 65536 || bytes.Contains(data, []byte("PRIVATE_ARTIST")) {
		t.Fatal("oversized image or source metadata")
	}
	img, err := jpeg.Decode(bytes.NewReader(data))
	must(t, err)
	if img.Bounds().Dx() != w || img.Bounds().Dy() != h {
		t.Fatalf("wrong size %v, want %dx%d", img.Bounds(), w, h)
	}
}

func checkMidtoneCover(t *testing.T, data []byte) {
	t.Helper()
	img, err := jpeg.Decode(bytes.NewReader(data))
	must(t, err)
	if y := color.GrayModel.Convert(img.At(10, 10)).(color.Gray).Y; y < 100 || y > 155 {
		t.Fatalf("kept the black or white intro instead of the gray scene: luma %d", y)
	}
}

func TestThumbnailsAreOrderedBoundedAndRevocable(t *testing.T) {
	e, p, _ := tailFixture(t)
	must(t, e.SetRoute(p.Pin, "auto"))
	dir := t.TempDir()
	makeThumbnailImage(t, filepath.Join(dir, "red.JPG"), 640, 360)
	makeThumbnailImage(t, filepath.Join(dir, "portrait.png"), 120, 240)
	makeThumbnailImage(t, filepath.Join(dir, "panorama.png"), 24577, 1)
	must(t, os.WriteFile(filepath.Join(dir, "unavailable.jpeg"), []byte("not an image"), 0600))
	must(t, os.WriteFile(filepath.Join(dir, "note.txt"), []byte("only a note"), 0600))
	must(t, e.GrantFolder(p.Pin, api.FolderGrant{Path: dir, Name: "photos", Tail: true}))
	roots, _ := visible(t, e.d, p, "tail", "", 0)
	root := roots[0].id
	items, _ := visible(t, e.d, p, "quiet", root, 0)
	id := map[string]string{}
	for _, item := range items {
		if !strings.HasPrefix(item.id, "FKT1") || len(item.id) < 30 || len(item.id) > 64 {
			t.Fatal("wrong capability handle", item)
		}
		id[item.name] = item.id
	}
	if len(id) != 5 || strings.HasPrefix(root, "FKT1") {
		t.Fatal("wrong root or file list")
	}
	for _, viaTail := range []bool{false, false, true} {
		c, done := thumbnailRequest(t, e.d, p, viaTail, root, id["portrait.png"], id["unavailable.jpeg"], id["red.JPG"], id["note.txt"], id["panorama.png"])
		thumbnailReply(t, c, 5)
		checkPhoto(t, readThumbnail(t, c), 120, 240)
		if len(readThumbnail(t, c)) != 0 {
			t.Fatal("rendered an invalid image")
		}
		checkPhoto(t, readThumbnail(t, c), 320, 180)
		if len(readThumbnail(t, c)) != 0 || len(readThumbnail(t, c)) != 0 {
			t.Fatal("rendered unsupported file")
		}
		must(t, <-done)
		expectClosed(t, c)
	}
	log, err := e.FolderActivity(p.Pin, false)
	must(t, err)
	if len(log) != 3 || log[0].Action != "fk:action.thumbnail" || log[0].Name != "photos" || log[0].Route != "Tailscale" {
		t.Fatal(log)
	}

	c, done := thumbnailRequest(t, e.d, p, false, root, id["red.JPG"], id["portrait.png"])
	thumbnailReply(t, c, 2)
	c.Close()
	select {
	case err := <-done:
		must(t, err)
	case <-time.After(time.Second):
		t.Fatal("disconnected thumbnail job still running")
	}

	must(t, os.Truncate(filepath.Join(dir, "red.JPG"), 0))
	c, done = thumbnailRequest(t, e.d, p, false, root, id["red.JPG"])
	thumbnailReply(t, c, 1)
	if len(readThumbnail(t, c)) != 0 {
		t.Fatal("changed file returned a thumbnail")
	}
	must(t, <-done)

	c, done = thumbnailRequest(t, e.d, p, true, root, id["portrait.png"])
	thumbnailReply(t, c, 1)
	must(t, e.RevokeFolder(p.Pin, root))
	expectClosed(t, c)
	must(t, <-done)
	c, _ = thumbnailRequest(t, e.d, p, true, root, id["portrait.png"])
	if !replyByte(c, 0) {
		t.Fatal("reused revoked thumbnail handle")
	}
}

func TestThumbnailBatchIsConfinedToListedChildren(t *testing.T) {
	e, p, _ := tailFixture(t)
	must(t, e.SetRoute(p.Pin, "auto"))
	dir := t.TempDir()
	nested := filepath.Join(dir, "subdir")
	must(t, os.Mkdir(nested, 0700))
	makeThumbnailImage(t, filepath.Join(nested, "a.jpg"), 640, 360)
	makeThumbnailImage(t, filepath.Join(dir, "a.jpg"), 320, 320)
	must(t, e.GrantFolder(p.Pin, api.FolderGrant{Path: dir, Name: "local"}))
	must(t, e.GrantFolder(p.Pin, api.FolderGrant{Path: t.TempDir(), Name: "second"}))
	must(t, e.GrantFolder(p.Pin, api.FolderGrant{Path: t.TempDir(), Name: "drop", Access: api.DropOnly}))
	roots, _ := visible(t, e.d, p, "quiet", "", 0)
	root := roots[0].id
	children, _ := visible(t, e.d, p, "quiet", root, 0)
	var dirID, fileID string
	for _, child := range children {
		if child.size < 0 {
			dirID = child.id
		} else {
			fileID = child.id
		}
	}
	if strings.HasPrefix(dirID, "FKT1") || dirID == "" {
		t.Fatal("marked a directory as a media handle")
	}
	sub, _ := visible(t, e.d, p, "quiet", dirID, 0)
	leaf := sub[0].id
	c, done := thumbnailRequest(t, e.d, p, false, dirID, leaf)
	thumbnailReply(t, c, 1)
	checkPhoto(t, readThumbnail(t, c), 320, 180)
	must(t, <-done)
	for _, req := range []struct {
		tail bool
		root string
		ids  []string
	}{
		{true, root, []string{fileID}}, {false, root, []string{dirID}},
		{false, root, []string{fileID, leaf}}, {false, dirID, []string{fileID}},
		{false, fileID, []string{leaf}}, {false, root, []string{"unknown"}},
		{false, roots[1].id, []string{fileID}}, {false, roots[2].id, []string{leaf}},
	} {
		c, _ = thumbnailRequest(t, e.d, p, req.tail, req.root, req.ids...)
		if !replyByte(c, 0) {
			t.Fatal("accepted unauthorized selection", req)
		}
	}
	c, _ = thumbnailRequest(t, e.d, p, false, root, fileID, fileID)
	expectClosed(t, c)
}

func TestThumbnailDecodeDoesNotFollowMovedDirectory(t *testing.T) {
	e, p, _ := tailFixture(t)
	must(t, e.SetRoute(p.Pin, "auto"))
	dir := t.TempDir()
	photo := filepath.Join(dir, "pic.jpg")
	makeThumbnailImage(t, photo, 180, 320)
	must(t, e.GrantFolder(p.Pin, api.FolderGrant{Path: dir, Name: "local"}))
	roots, _ := visible(t, e.d, p, "quiet", "", 0)
	items, _ := visible(t, e.d, p, "quiet", roots[0].id, 0)
	peer, err := e.d.folderPeer(p.Pin)
	must(t, err)
	g := peer.shared()[0]
	parent := folderEntry{id: g.ID, grant: g.ID}
	root, err := openFolder(g, parent)
	must(t, err)
	defer root.Close()
	entry := e.d.thumbnailEntries(p.Pin, parent, []string{items[0].id})[0]
	file, err := entry.open(root, thumbnailAvailable)
	must(t, err)
	defer file.Close()
	if !entry.stillShared(g, parent, file) {
		t.Fatal("unmodified file rejected")
	}
	if runtime.GOOS == "windows" {
		// An open child pins its parent directory on Windows.
		must(t, file.Close())
		must(t, root.Close())
	}
	must(t, os.Rename(dir, dir+"-moved"))
	defer os.Rename(dir+"-moved", dir)
	if runtime.GOOS == "windows" {
		file, err = os.Open(filepath.Join(dir+"-moved", filepath.Base(photo)))
		must(t, err)
		defer file.Close()
		info, err := file.Stat()
		must(t, err)
		if !entry.matches(info) {
			t.Fatal("moved file lost its identity")
		}
	}
	must(t, os.Symlink(dir+"-moved", dir))
	defer os.Remove(dir)
	if entry.stillShared(g, parent, file) {
		t.Fatal("moved source was still shared")
	}
}

func TestThumbnailHelperFrameBounds(t *testing.T) {
	for _, frame := range [][]byte{
		{}, {0, 0, 0, 1}, {0, 0, 0, 0, 0, 0, 0, 0},
		{0, 0, 1, 65, 0, 0, 0, 1}, {0xff, 0xff, 0xff, 0xff, 1, 0, 0, 0},
		{0, 0, 0, 1, 0, 0, 0, 1, 1, 2, 3},
	} {
		d := thumbnailDecoder{pixels: io.NopCloser(bytes.NewReader(frame))}
		if img := d.next(t.Context(), false); img != nil {
			t.Fatalf("accepted malformed helper frame %x", frame)
		}
	}
}

func TestMovieCoverRequestsBeforeSeeks(t *testing.T) {
	for _, tc := range []struct {
		name             string
		embedded, system byte
		want             string
	}{
		{"embedded", 120, 130, "-2\n-1\n"},
		{"system", 0, 130, "-2\n-3\n-1\n"},
		{"blank", 0, 255, "-2\n-3\n1000\n-1\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var responses, requests bytes.Buffer
			write := func(status, size uint32, value byte) {
				must(t, binary.Write(&responses, binary.BigEndian, [7]uint32{size, size, 640, 360, 0, 4000, status}))
				responses.Write(bytes.Repeat([]byte{value, value, value, 255}, int(size*size)))
			}
			write(254, 0, 0)
			write(0, 128, tc.embedded)
			write(0, 128, tc.system)
			write(0, 128, 140)
			d := thumbnailDecoder{pixels: io.NopCloser(&responses), seeks: struct {
				io.Writer
				io.Closer
			}{&requests, io.NopCloser(nil)}}
			got := d.extract(t.Context(), thumbnailSource{os.Stdin, "mp4"})
			if requests.String() != tc.want || got.status != mediaOK || got.width != 640 || got.height != 360 || got.duration != 4000 {
				t.Fatalf("commands %q, status %d, metadata %v", requests.String(), got.status, got.mediaInfo)
			}
			checkPhoto(t, got.jpeg, 128, 128)
		})
	}
}

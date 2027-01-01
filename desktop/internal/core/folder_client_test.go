package core

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"io"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"

	"flitkin/internal/api"
)

func TestFolderClientRejectsInvalidPages(t *testing.T) {
	for _, head := range [][]byte{{129, 0}, {1, 1}, {0, 2}, {1, 0, 65}} {
		if readFolderPage(bytes.NewReader(head), &api.FolderPage{}) == nil {
			t.Fatal(head)
		}
	}
	for _, bad := range []struct {
		id, name string
		size     int64
	}{
		{"ok", "duplicate", 1}, {"../", "image", 1}, {"id", "../escape", 1}, {"id", ".hidden", 1}, {"id", "huge", 64<<30 + 1}, {"id", "negative", -2},
	} {
		b := bytes.NewBuffer([]byte{2, 0})
		appendItem(b, "ok", "first", false, 0, 0)
		appendItem(b, bad.id, bad.name, false, bad.size, 0)
		if readFolderPage(b, &api.FolderPage{}) == nil {
			t.Fatal(bad)
		}
	}
}

func TestFolderPreviewRequiresExactManifestAndDigest(t *testing.T) {
	for _, name := range []string{"other.jpg", "first.jpg"} {
		server, client := net.Pipe()
		client.SetDeadline(time.Now().Add(2 * time.Second))
		go func() {
			defer server.Close()
			if !accepted(server) {
				return
			}
			h := binary.BigEndian.AppendUint64(binary.BigEndian.AppendUint16(nil, uint16(len(name))), 1)
			if _, err := server.Write(append(h, name...)); err != nil || !accepted(server) {
				return
			}
			bad := sha256.Sum256([]byte{1})
			server.Write(append([]byte{0}, bad[:]...))
		}()
		item := api.FolderItem{Name: "first.jpg", Size: 1}
		data, err := receivePreview(context.Background(), client, item)
		client.Close()
		if err == nil || len(data) > 0 || err == io.EOF {
			t.Fatal(err)
		}
	}
	if api.Previewable("large.jpg", api.PreviewLimit+1) || api.Previewable("page.html", 1) || !api.Previewable("page.PDF", api.PreviewLimit) {
		t.Fatal("preview policy")
	}
}

func TestFolderAccessBoundedPerPeer(t *testing.T) {
	e, p, _ := tailFixture(t)
	other := strings.Repeat("b", 64)
	e.d.noteAccess(other, false, "fk:action.browse", "other", "")
	for i := range 102 {
		e.d.noteAccess(p.Pin, true, "fk:action.download", "dir", strconv.Itoa(i))
	}
	rows, err := e.FolderActivity(p.Pin, false)
	must(t, err)
	if len(rows) != 100 || !strings.HasSuffix(rows[0].Name, "101") || !strings.HasSuffix(rows[99].Name, "2") {
		t.Fatal(rows)
	}
	_, err = e.FolderActivity(p.Pin, true)
	must(t, err)
	rows, err = e.FolderActivity(p.Pin, false)
	must(t, err)
	if len(rows) != 0 {
		t.Fatal(rows)
	}
	rows, err = e.FolderActivity(other, false)
	must(t, err)
	if len(rows) != 1 {
		t.Fatal(rows)
	}
	if _, err = e.FolderActivity("../outside", true); err == nil {
		t.Fatal("unvalidated pin")
	}
}

func TestExplicitRootAccess(t *testing.T) {
	for _, resume := range []bool{false, true} {
		b := bytes.NewBuffer([]byte{3, 0})
		for i, access := range []byte{1, 99, 3} {
			appendItem(b, strconv.Itoa(i), "root", true, 0, 0)
			b.WriteByte(access)
		}
		var page api.FolderPage
		must(t, readRoots(b, &page, resume))
		if len(page.Items) != 2 || page.Items[1].Access() != api.DropOnly || page.Items[0].Resume != resume || page.Items[1].Modified != 0 {
			t.Fatal(page)
		}
	}
}

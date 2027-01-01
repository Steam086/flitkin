package core

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"flitkin/internal/api"
	"flitkin/internal/files"
)

func openPut(t *testing.T, d *desktop, p device, id string, meta []byte) (net.Conn, <-chan error) {
	t.Helper()
	server, client := net.Pipe()
	t.Cleanup(func() { client.Close() })
	client.SetDeadline(time.Now().Add(10 * time.Second))
	done := make(chan error, 1)
	go func() { defer server.Close(); done <- d.browse(t.Context(), server, p, true) }()
	if !expectStandby(client, frameAccept, tailBrowse) {
		t.Fatal("missing offer")
	}
	_, err := client.Write(binary.BigEndian.AppendUint32(append([]byte{putFile, byte(len(id))}, id...), 0))
	must(t, err)
	if !replyByte(client, putFile) {
		t.Fatal("missing upload acknowledgement")
	}
	_, err = client.Write(fileOffer(meta))
	must(t, err)
	return client, done
}

func TestFolderLegacyGrantsAndDropIsolation(t *testing.T) {
	e, p, _ := tailFixture(t)
	dir := t.TempDir()
	child := filepath.Join(dir, "child")
	must(t, os.Mkdir(child, 0700))
	must(t, e.GrantFolder(p.Pin, api.FolderGrant{Path: dir, Name: "read", Tail: true}))
	if e.GrantFolder(p.Pin, api.FolderGrant{Path: child, Name: "drop", Access: api.DropOnly, Tail: true}) == nil {
		t.Fatal("readable ancestor of drop box")
	}
	must(t, e.GrantFolder(p.Pin, api.FolderGrant{Path: t.TempDir(), Name: "drop", Access: api.DropOnly, Tail: true}))
	raw, err := os.ReadFile(filepath.Join(e.d.dir, p.Pin+".json"))
	must(t, err)
	var old struct{ Folders []struct{ Name, Path string } }
	must(t, json.Unmarshal(raw, &old))
	if len(old.Folders) != 1 || old.Folders[0].Name != "read" {
		t.Fatal("legacy backend exposed deposit", old)
	}
	var grant api.FolderGrant
	must(t, json.Unmarshal([]byte(`{"Path":"dir","Name":"legacy"}`), &grant))
	if grant.Access != "" || (api.FolderItem{}).Access() != "" {
		t.Fatal("legacy authorization upgraded")
	}
	must(t, e.SetTrusted(p.Pin, false))
	must(t, e.SetTrusted(p.Pin, true))
	if list, err := e.Folders(p.Pin); err != nil || len(list) != 0 {
		t.Fatal(list, err)
	}
}

func TestFolderPartLifetime(t *testing.T) {
	e, p, _ := tailFixture(t)
	slot := p.Pin + "-put"
	f, err := e.d.openPart(slot, "old", api.ResumeMin)
	must(t, err)
	must(t, f.Close())
	old := time.Now().Add(-partLife - time.Minute)
	must(t, os.Chtimes(f.Name(), old, old))
	e.d.partialLocks.Store(slot, true)
	e.d.expireParts()
	if _, err = os.Stat(f.Name()); err != nil {
		t.Fatal("removed active part")
	}
	e.d.partialLocks.Delete(slot)
	e.d.expireParts()
	if _, err = os.Stat(f.Name()); !os.IsNotExist(err) {
		t.Fatal("expired cache retained")
	}
}

func TestFolderResumeAndIntegrity(t *testing.T) {
	e, p, _ := tailFixture(t)
	dir := t.TempDir()
	must(t, e.GrantFolder(p.Pin, api.FolderGrant{Path: dir, Name: "target", Tail: true, Access: api.AddFiles}))
	roots, err := e.Folders(p.Pin)
	must(t, err)
	id := roots[0].ID
	data := bytes.Repeat([]byte("0123456789abcdef"), api.ResumeMin/16)
	meta, err := files.Metadata("resume.bin", int64(len(data)))
	must(t, err)
	start := func(offset uint64) (net.Conn, <-chan error) {
		t.Helper()
		c, done := openPut(t, e.d, p, id, meta)
		if !accepted(c) || binary.BigEndian.Uint64(readBlock(t, c, 8)) != offset {
			t.Fatal("wrong resume offset")
		}
		return c, done
	}
	partial := func() {
		c, done := start(0)
		_, err = c.Write(data[:500001])
		must(t, err)
		c.Close()
		if <-done == nil {
			t.Fatal("truncated upload accepted")
		}
		if entries, _ := os.ReadDir(dir); len(entries) != 0 {
			t.Fatal(entries)
		}
	}
	partial()
	c, done := start(500001)
	_, err = c.Write(data[500001:])
	must(t, err)
	_, err = c.Write(make([]byte, 32))
	must(t, err)
	if <-done == nil {
		t.Fatal("bad digest published")
	}
	c.Close()
	partial()
	c, done = start(500001)
	_, err = c.Write(data[500001:])
	must(t, err)
	hash := sha256.Sum256(data)
	_, err = c.Write(hash[:])
	must(t, err)
	if !accepted(c) || !bytes.Equal(readBlock(t, c, 32), hash[:]) {
		t.Fatal("receipt")
	}
	if string(readBlock(t, c, int(binary.BigEndian.Uint16(readBlock(t, c, 2))))) != "resume.bin" {
		t.Fatal("name")
	}
	must(t, <-done)
	got, err := os.ReadFile(filepath.Join(dir, "resume.bin"))
	must(t, err)
	if !bytes.Equal(got, data) {
		t.Fatal("wrong content")
	}
	if entries, _ := os.ReadDir(e.d.partsDir()); len(entries) != 0 {
		t.Fatal("completed cache not removed")
	}
	c, done = start(0)
	_, err = c.Write(data[:1024])
	must(t, err)
	must(t, e.RevokeFolder(p.Pin, id))
	if <-done == nil {
		t.Fatal("revoked transfer committed")
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 1 {
		t.Fatal("revocation left a published copy")
	}
}

func TestFolderWriteRejectsInvalidMetadataAndSymlink(t *testing.T) {
	e, p, _ := tailFixture(t)
	dir := t.TempDir()
	outside := t.TempDir()
	if e.GrantFolder(p.Pin, api.FolderGrant{Path: dir, Name: "test", Tail: true, Access: "admin"}) == nil {
		t.Fatal("unknown permission")
	}
	must(t, e.GrantFolder(p.Pin, api.FolderGrant{Path: dir, Name: "test", Tail: true, Access: api.AddFiles}))
	roots, _ := e.Folders(p.Pin)
	id := roots[0].ID
	for _, name := range []string{"../escape", ".secret", "a/b", "file\\path"} {
		raw := binary.BigEndian.AppendUint64(binary.BigEndian.AppendUint16(nil, uint16(len(name))), 0)
		c, done := openPut(t, e.d, p, id, append(raw, name...))
		if <-done == nil {
			t.Fatal(name)
		}
		c.Close()
	}
	must(t, os.Symlink(filepath.Join(outside, "x"), filepath.Join(dir, "file")))
	header, err := files.Metadata("file", 0)
	must(t, err)
	c, done := openPut(t, e.d, p, id, header)
	readBlock(t, c, 9)
	hash := sha256.Sum256(nil)
	_, err = c.Write(hash[:])
	must(t, err)
	_, err = io.ReadAll(c)
	must(t, err)
	must(t, <-done)
	if _, err = os.Stat(filepath.Join(outside, "x")); !os.IsNotExist(err) {
		t.Fatal("escaped root")
	}
	if _, err = os.Stat(filepath.Join(dir, "file (1)")); err != nil {
		t.Fatal(err)
	}
}

func TestReplacementNeverReusesOtherPartial(t *testing.T) {
	e, p, _ := tailFixture(t)
	for _, key := range []string{"a", "b", "a"} {
		f, err := e.d.openPart(p.Pin+"-get", key, api.ResumeMin)
		must(t, err)
		st, err := f.Stat()
		must(t, err)
		if st.Size() != 0 {
			t.Fatal("reused replaced partial")
		}
		_, err = f.Write([]byte("prefix"))
		must(t, err)
		must(t, f.Close())
	}
}

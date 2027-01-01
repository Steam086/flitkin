package core

import (
	"crypto/sha256"
	"errors"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"flitkin/internal/api"
	"flitkin/internal/files"
)

func TestInboxDirectoryMovedDuringReceive(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("renaming an open directory requires delete sharing")
	}
	base := t.TempDir()
	inbox, moved := filepath.Join(base, "inbox"), filepath.Join(base, "moved")
	d, err := loadDesktop(t.TempDir())
	must(t, err)
	p := device{Pin: strings.Repeat("c", 64), Name: "Phone", IP: "127.0.0.1"}
	must(t, d.save(p))
	server, phone := net.Pipe()
	defer phone.Close()
	must(t, phone.SetDeadline(time.Now().Add(3*time.Second)))
	done := make(chan error, 1)
	go func() {
		defer server.Close()
		done <- d.receive(t.Context(), server, p, inbox, func(transfer) { t.Error("unverified download was saved") })
	}()
	if !expectStandby(phone, frameAccept, tailUpload) {
		t.Fatal("not ready")
	}
	body := []byte("content")
	header, err := files.Metadata("memo.txt", int64(len(body)))
	must(t, err)
	_, err = phone.Write(fileOffer(header))
	must(t, err)
	if !accepted(phone) {
		t.Fatal("header rejected")
	}
	must(t, os.Rename(inbox, moved))
	must(t, os.Mkdir(inbox, 0700))
	digest := sha256.Sum256(body)
	_, err = phone.Write(append(body, digest[:]...))
	must(t, err)
	if err = <-done; !errors.Is(err, errPath) {
		t.Fatalf("moved inbox: %v", err)
	}
	for _, dir := range []string{inbox, moved} {
		entries, err := os.ReadDir(dir)
		must(t, err)
		if len(entries) != 0 {
			t.Fatal("published or leaked a temporary file after a move")
		}
	}
}

func TestPublishDownloadRequiresOriginalAndBoundsCollisionName(t *testing.T) {
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	must(t, err)
	defer root.Close()
	target := folderTarget{dir: dir, root: root}
	const tmp = ".staged"
	must(t, root.WriteFile(tmp, []byte("new"), 0600))
	checked, err := root.Stat(tmp)
	must(t, err)
	must(t, root.Rename(tmp, ".saved"))
	must(t, root.WriteFile(tmp, []byte("alt"), 0600))
	if _, err := publishDownload(target, tmp, "memo.txt", checked); !errors.Is(err, errManifest) {
		t.Fatalf("substitute file: %v", err)
	}
	name := strings.Repeat("📎", 54) + ".txt"
	must(t, root.WriteFile(name, []byte("old"), 0600))
	published, err := publishDownload(target, ".saved", name, checked)
	must(t, err)
	if base := filepath.Base(published); files.ValidateName(base, 220) != nil || !strings.HasSuffix(base, " (1).txt") {
		t.Fatal("invalid collision name")
	}
	old, err := root.ReadFile(name)
	must(t, err)
	fresh, err := os.ReadFile(published)
	must(t, err)
	if string(old) != "old" || string(fresh) != "new" {
		t.Fatal("collision changed a file")
	}
}

func TestFolderIsolationUsesDirectoryIdentity(t *testing.T) {
	root := t.TempDir()
	container := filepath.Join(root, "Container")
	private := filepath.Join(container, "private")
	sibling := filepath.Join(root, "other")
	must(t, os.MkdirAll(private, 0700))
	must(t, os.Mkdir(sibling, 0700))
	if files.Overlaps(sibling, private) || files.Overlaps(private, sibling) || files.Overlaps(sibling, "") {
		t.Fatal("unrelated directories should remain usable")
	}
	if !files.Overlaps(sibling, filepath.Join(root, "missing")) {
		t.Fatal("failed to check an inaccessible directory")
	}
	check := func(alias string) {
		t.Helper()
		if !files.Overlaps(alias, private) || !files.Overlaps(private, alias) || !files.Overlaps(alias, container) {
			t.Error("directory identity mismatch")
		}
	}
	check(container)
	if alternate := filepath.Join(root, "container"); filesAreEqual(container, alternate) {
		check(alternate)
	}
	if alias := filepath.Join(root, "alias"); os.Symlink(container, alias) == nil {
		check(alias)
	}
}

func filesAreEqual(a, b string) bool {
	first, firstErr := os.Stat(a)
	second, secondErr := os.Stat(b)
	return firstErr == nil && secondErr == nil && os.SameFile(first, second)
}

func TestEmptyDownloadPlanRejected(t *testing.T) {
	for _, plan := range []*api.DownloadTree{nil, {}, {Directories: []string{"reports"}, Bytes: -1}} {
		if _, err := newDownloadTree(t.Context(), t.TempDir(), plan); !errors.Is(err, errManifest) {
			t.Fatalf("bad plan: %v", err)
		}
	}
}

func TestPairRecordsArePrivateRegularAndBounded(t *testing.T) {
	d, err := loadDesktop(t.TempDir())
	must(t, err)
	peer := device{Pin: strings.Repeat("d", 64), Name: "Test", IP: "127.0.0.1"}
	must(t, d.save(peer))
	path := filepath.Join(d.dir, peer.Pin+".json")
	oversized := peer
	oversized.Name = strings.Repeat("x", maxPairRecord)
	if !errors.Is(d.save(oversized), errPairRecord) || !d.paired(peer.Pin) {
		t.Fatal("oversized record replaced the working pairing")
	}
	checkInvalid := func() {
		t.Helper()
		_, err := d.readPair(peer.Pin)
		if !errors.Is(err, errPairRecord) || strings.Contains(err.Error(), peer.Pin) ||
			strings.Contains(err.Error(), d.dir) || d.paired(peer.Pin) {
			t.Fatal("invalid or identifying pairing accepted")
		}
	}
	must(t, os.WriteFile(path, []byte("{"), 0600))
	checkInvalid()
	must(t, os.Truncate(path, maxPairRecord+1))
	checkInvalid()
	if d.save(peer) == nil {
		t.Fatal("overwrote oversized record")
	}
	must(t, os.Remove(path))
	must(t, d.save(peer))
	other := filepath.Join(d.dir, "other")
	must(t, os.Rename(path, other))
	if os.Symlink(other, path) == nil {
		checkInvalid()
	}
}

package core

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"flitkin/internal/api"
	"flitkin/internal/files"
	"golang.org/x/text/unicode/norm"
)

func cacheVersion(t testing.TB, dir string, strong bool) directoryVersion {
	t.Helper()
	f, err := os.Open(dir)
	scanCheck(t, err)
	defer f.Close()
	v := directoryStamp(f)
	if v.info == nil || strong && !v.strong {
		t.Skip("requires a validated directory version on this volume")
	}
	return v
}

func (s scanPeer) exact(t testing.TB, name string) (string, int) {
	t.Helper()
	p := s.call(t, s.request(findChild, 0, name, 0))
	if bytes.Equal(p, []byte{0}) {
		return "", -1
	}
	if len(p) < 9 || p[0] != findChild || p[6] != 1 {
		t.Fatal("invalid find reply")
	}
	return string(p[9 : 9+int(p[8])]), int(binary.BigEndian.Uint32(p[1:]))
}

func (s scanPeer) pageNames(t *testing.T, offset int) ([]string, bool) {
	t.Helper()
	r := s.call(t, s.request(0, offset, "", 0))
	if r[0] != 2 {
		t.Fatal("page denied")
	}
	names := make([]string, int(r[1]))
	more := r[2] != 0
	r = r[3:]
	for i := range names {
		r = r[1+int(r[0]):]
		names[i] = string(r[1 : 1+int(r[0])])
		r = r[1+int(r[0])+16:]
	}
	if len(r) != 0 {
		t.Fatal("trailing bytes")
	}
	return names, more
}

func TestDirectoryCachePages(t *testing.T) {
	for _, n := range []int{0, 127, 128, 129, 255, 256, 257, 300} {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			dir := t.TempDir()
			scanFiles(t, dir, n)
			scanCheck(t, os.WriteFile(filepath.Join(dir, ".hidden"), nil, 0600))
			scanCheck(t, os.WriteFile(filepath.Join(dir, strings.Repeat("x", 221)), nil, 0600))
			f, err := os.Open(dir)
			scanCheck(t, err)
			actual, err := f.Readdirnames(-1)
			f.Close()
			scanCheck(t, err)
			actual = slices.DeleteFunc(actual, func(name string) bool { return !strings.HasPrefix(name, "item") })
			s := scanServer(t, dir)
			other := grantScan(t, s.e, dir)
			check := func(client scanPeer, offset int) {
				names, more := client.pageNames(t, offset)
				if more != (offset+pageSize < n) || !slices.Equal(names, actual[min(n, offset):min(n, offset+pageSize)]) {
					t.Fatalf("bad page at %d: %d %t", offset, len(names), more)
				}
			}
			check(s, 0)
			if n > 128 && s.stats(t).DirectoryCache.Directories != 0 {
				t.Fatal("partial page published")
			}
			check(s, 128)
			for _, offset := range []int{256, 128, 0, 128, 512, 0} {
				check(other, offset)
			}
			cacheVersion(t, dir, false)
			a := s.stats(t).Operations["browse"]
			if a.CacheHits < 6 || a.FullDirs != 1 || a.TargetLstats == 0 && n > 0 || s.stats(t).Handles.Created != a.Returned {
				t.Fatal(a)
			}
		})
	}
}

func TestDirectoryCacheCrossOperation(t *testing.T) {
	dir := t.TempDir()
	cacheVersion(t, dir, true)
	child := filepath.Join(dir, "child")
	scanCheck(t, os.Mkdir(child, 0700))
	scanFiles(t, child, 300)
	a := scanServer(t, dir)
	b := grantScan(t, a.e, dir)
	a.stream(t, 301, 0)
	if st := a.stats(t); st.DirectoryCache.Directories != 2 || st.Handles.Created != 0 || st.DirectoryCache.NameIndices != 0 {
		t.Fatal(st.DirectoryCache)
	}
	sub := a
	sub.id, _ = a.exact(t, "child")
	sub.stream(t, 300, 0)
	other := b
	other.id, _ = b.exact(t, "child")
	if other.id == sub.id {
		t.Fatal("reused capability")
	}
	names, _ := other.pageNames(t, 128)
	handle, offset := other.exact(t, names[0])
	if handle == "" || offset != 128 {
		t.Fatal("wrong target")
	}
	token := scanToken(t, other.call(t, other.request(sortedList, 0, "", 0)))
	if p := sub.call(t, sub.request(sortedList, 0, token, 0)); !bytes.Equal(p, []byte{sortedList, sortExpired}) {
		t.Fatal("token escaped")
	}
	stolen := a
	stolen.id = handle
	if r := stolen.call(t, stolen.request(1, 0, "", 0)); r[0] != 0 {
		t.Fatal("foreign handle accepted")
	}
	if r := a.call(t, a.request(nameTree, 0, "", 0)); r[0] != 9 || binary.BigEndian.Uint16(r[2:]) != 301 {
		t.Fatal("legacy")
	}
	st := a.stats(t)
	for _, name := range []string{"browse", "sorted", "stream_tree", "name_tree", "find_child"} {
		op := st.Operations[name]
		if op.CacheHits == 0 || name != "stream_tree" && op.ReadDirs != 0 {
			t.Fatal(name, op)
		}
	}
	if st.DirectoryCache.NameIndices != 2 || st.Operations["find_child"].TargetLstats != 3 || st.Operations["sorted"].BulkRows != 300 {
		t.Fatal(st.DirectoryCache)
	}
	c := scanServer(t, child)
	c.pageNames(t, 128)
	scanToken(t, c.call(t, c.request(sortedList, 0, "", 8)))
	op := c.stats(t).Operations["sorted"]
	if op.CacheHits != 1 || op.ReadDirs != 0 || op.Lstats != op.CheckLstats {
		t.Fatal(op)
	}
}

func TestDirectorySnapshotReplacements(t *testing.T) {
	for _, mode := range []string{"delete", "rename", "replace", "directory", "symlink", "size", "mtime", "content"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			p := filepath.Join(dir, "item")
			scanCheck(t, os.WriteFile(p, []byte("test"), 0600))
			before, err := os.Stat(p)
			scanCheck(t, err)
			s := scanServer(t, dir)
			s.stream(t, 1, 0)
			old, _ := s.exact(t, "item")
			parent, err := os.Stat(dir)
			scanCheck(t, err)
			switch mode {
			case "delete":
				scanCheck(t, os.Remove(p))
			case "rename":
				scanCheck(t, os.Rename(p, p+"new"))
			case "replace":
				scanCheck(t, os.Rename(p, filepath.Join(dir, ".old")))
				scanCheck(t, os.WriteFile(p, []byte("evil"), 0600))
				scanCheck(t, os.Chtimes(p, before.ModTime(), before.ModTime()))
			case "directory":
				scanCheck(t, os.Remove(p))
				scanCheck(t, os.Mkdir(p, 0700))
			case "symlink":
				scanCheck(t, os.Remove(p))
				outside := filepath.Join(t.TempDir(), "other")
				scanCheck(t, os.WriteFile(outside, []byte("test"), 0600))
				scanCheck(t, os.Symlink(outside, p))
			case "size":
				scanCheck(t, os.WriteFile(p, []byte("updated"), 0600))
			case "content":
				scanCheck(t, os.WriteFile(p, []byte("data"), 0600))
				fallthrough
			case "mtime":
				scanCheck(t, os.Chtimes(p, time.Unix(10, 0), time.Unix(10, 0)))
			}
			scanCheck(t, os.Chtimes(dir, parent.ModTime(), parent.ModTime()))
			rejectItem(t, s.e.d, s.p, "quiet", old, true)
			fresh, _ := s.exact(t, "item")
			missing := mode == "delete" || mode == "rename" || mode == "symlink"
			if (fresh == "") != missing || fresh == old {
				t.Fatal("stale target")
			}
			page, _ := visible(t, s.e.d, s.p, "quiet", s.id, 0)
			if missing && mode != "rename" && len(page) != 0 || mode == "size" && page[0].size != 7 || mode == "directory" && page[0].size != -1 || mode == "mtime" && page[0].modified != 10000 {
				t.Fatal(page)
			}
		})
	}
}

func TestDirectoryCacheRefresh(t *testing.T) {
	dir := t.TempDir()
	scanFiles(t, dir, 300)
	s := scanServer(t, dir)
	s.stream(t, 300, 0)
	names, _ := s.pageNames(t, 256)
	parent, err := os.Stat(dir)
	scanCheck(t, err)
	target := filepath.Join(dir, names[len(names)-1])
	scanCheck(t, os.WriteFile(target, []byte("updated"), 0600))
	now, err := os.Stat(dir)
	scanCheck(t, err)
	if !parent.ModTime().Equal(now.ModTime()) {
		t.Skip("parent modification time changed")
	}
	wire := s.start(t, t.Context(), s.request(streamTree, 0, "", 0))
	defer wire.Close()
	if !replyByte(wire, streamTree) {
		t.Fatal("ack")
	}
	rows, found := 0, false
	scanCheck(t, readTree(wire, func(m api.RemoteMatch) error {
		rows++
		if m.Path == "/"+filepath.Base(target) {
			found = m.Size == 7
		}
		return nil
	}))
	scanCheck(t, <-wire.done)
	if rows != 300 || !found {
		t.Fatal("stale refresh", rows)
	}
	s.stream(t, 300, 0)
	scanCheck(t, os.WriteFile(target, []byte("new"), 0600))
	sorted := s.call(t, s.request(sortedList, 0, "", 5))
	token := scanToken(t, sorted)
	page := sorted[3+len(token)+4:]
	off := 4 + int(page[3])
	if int64(binary.BigEndian.Uint64(page[off+1+int(page[off]):])) != 3 {
		t.Fatal("stale sort")
	}
}

func TestDirectoryCacheMoveAndRoot(t *testing.T) {
	for _, mode := range []string{"move", "recreate", "file", "link", "root", "ancestor"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			parent := filepath.Join(dir, "parent")
			child := filepath.Join(parent, "child")
			scanCheck(t, os.MkdirAll(child, 0700))
			scanFiles(t, child, 1)
			s := scanServer(t, dir)
			s.stream(t, 3, 0)
			sub := s
			sub.id, _ = s.exact(t, "parent")
			sub.id, _ = sub.exact(t, "child")
			switch mode {
			case "root":
				scanCheck(t, os.Rename(dir, dir+"-old"))
				defer os.RemoveAll(dir + "-old")
				scanCheck(t, os.Mkdir(dir, 0700))
				rejectItem(t, s.e.d, s.p, "quiet", s.id, false)
			case "ancestor":
				scanCheck(t, os.Rename(parent, parent+"-old"))
				scanCheck(t, os.Mkdir(parent, 0700))
				scanCheck(t, os.Rename(filepath.Join(parent+"-old", "child"), child))
				sub.stream(t, 1, 0)
				if sub.stats(t).Operations["stream_tree"].FullDirs != 4 {
					t.Fatal("old ancestor reused")
				}
				return
			default:
				scanCheck(t, os.Rename(child, filepath.Join(dir, "moved")))
				switch mode {
				case "recreate":
					scanCheck(t, os.Mkdir(child, 0700))
				case "link":
					scanCheck(t, os.Symlink(t.TempDir(), child))
				case "file":
					scanCheck(t, os.WriteFile(child, nil, 0600))
				}
			}
			rejectItem(t, s.e.d, s.p, "quiet", sub.id, false)
		})
	}
}

func TestDirectoryCacheNFC(t *testing.T) {
	dir := t.TempDir()
	name := nfcCollision(t, dir)
	f, err := os.Open(dir)
	scanCheck(t, err)
	names, err := f.Readdirnames(-1)
	f.Close()
	scanCheck(t, err)
	var pair []string
	for _, raw := range names {
		if norm.NFC.String(raw) == name {
			pair = append(pair, raw)
		}
	}
	if len(pair) != 2 {
		t.Fatal("collision fixture")
	}
	second := filepath.Join(dir, pair[1])
	scanCheck(t, os.Remove(second))
	s := scanServer(t, dir)
	if h, _ := s.exact(t, name); h == "" {
		t.Fatal("NFC not found")
	}
	if h, _ := s.exact(t, name); h == "" {
		t.Fatal("index lost raw name")
	}
	if h, _ := s.exact(t, "absent"); h != "" {
		t.Fatal("unexpected match")
	}
	scanCheck(t, os.WriteFile(second, nil, 0600))
	if h, _ := s.exact(t, name); h != "" {
		t.Fatal("new collision")
	}
	s.pageNames(t, 0)
	if h, _ := s.exact(t, name); h != "" {
		t.Fatal("cached collision")
	}
	scanCheck(t, os.WriteFile(filepath.Join(dir, "absent"), nil, 0600))
	if h, _ := s.exact(t, "absent"); h == "" {
		t.Fatal("negative hit persisted")
	}
	if h, _ := s.exact(t, "Absent"); h != "" {
		t.Fatal("lookup folded case")
	}
	if _, err := readChildName(bytes.NewBuffer(append([]byte{221}, bytes.Repeat([]byte{'x'}, 221)...))); err == nil {
		t.Fatal("overlong")
	}
}

func TestDirectoryCacheMutation(t *testing.T) {
	dir := t.TempDir()
	scanFiles(t, dir, 300)
	s := scanServer(t, dir)
	other := grantScan(t, s.e, dir)
	g, _ := s.e.Folders(s.p.Pin)
	next := g[0]
	next.Access = api.AddFiles
	scanCheck(t, s.e.UpdateFolder(s.p.Pin, g[0], next))
	token := scanToken(t, other.call(t, other.request(sortedList, 0, "", 0)))
	other.exact(t, "item000100")
	q := append(s.request(makeDir, 0, "", 0), 3, 'd', 'i', 'r')
	if r := s.call(t, q); r[0] != makeDir {
		t.Fatal("mkdir")
	}
	st := s.stats(t)
	if st.DirectoryCache.Directories != 0 || st.DirectoryCache.NameIndices != 0 || st.Snapshots.Active != 0 || st.DirectoryCache.Bytes != 0 {
		t.Fatal(st.DirectoryCache)
	}
	if r := other.call(t, other.request(sortedList, 0, token, 0)); r[1] != sortExpired {
		t.Fatal("stale token")
	}
	s.stream(t, 301, 0)
	page, _ := s.pageNames(t, 128)
	scanCheck(t, os.Remove(filepath.Join(dir, page[0])))
	page2, _ := s.pageNames(t, 128)
	if slices.Equal(page, page2) {
		t.Fatal("stale page")
	}
	if _, offset := s.exact(t, page2[0]); offset != 128 {
		t.Fatal("new offset", offset)
	}
}

func TestCacheInvalidationRevocation(t *testing.T) {
	for _, warm := range []bool{false, true} {
		dir := t.TempDir()
		scanFiles(t, dir, 300)
		s := scanServer(t, dir)
		if warm {
			s.stream(t, 300, 0)
		}
		blocked := s.blocked(t, t.Context())
		scanCheck(t, s.e.RevokeFolder(s.p.Pin, s.id))
		select {
		case <-time.After(2 * time.Second):
			t.Fatal("revoked scan hung")
		case <-blocked.done:
		}
		blocked.Close()
		st := s.stats(t)
		if st.DirectoryCache.Directories != 0 || st.DirectoryCache.Active != 0 || st.Slots.Active != 0 || st.Handles.Retained != 0 {
			t.Fatal(st)
		}
		if s.call(t, s.request(streamTree, 0, "", 0))[0] != 0 {
			t.Fatal("revoked request")
		}
	}
}

func TestDirectoryCacheIsolation(t *testing.T) {
	dir := t.TempDir()
	scanFiles(t, dir, 3)
	a := scanServer(t, dir)
	b := grantScan(t, a.e, dir)
	a.stream(t, 3, 0)
	h, _ := b.exact(t, "item000000")
	p2, err := b.e.d.readPair(b.p.Pin)
	scanCheck(t, err)
	p2.Policy = "auto"
	scanCheck(t, b.e.d.save(p2))
	rejectItem(t, b.e.d, b.p, "tail", b.id, false)
	g, _ := b.e.Folders(b.p.Pin)
	drop := g[0]
	drop.Access = api.DropOnly
	scanCheck(t, b.e.UpdateFolder(b.p.Pin, g[0], drop))
	a.stream(t, 3, 0)
	if b.call(t, b.request(streamTree, 0, "", 0))[0] != 0 {
		t.Fatal("drop only")
	}
	rejectItem(t, b.e.d, b.p, "quiet", h, true)
	d := a.e.d
	p, err := d.readPair(a.p.Pin)
	scanCheck(t, err)
	(*p.Folders)[0].Until = time.Now().Add(-time.Second).UnixMilli()
	scanCheck(t, d.save(p))
	if a.call(t, a.request(streamTree, 0, "", 0))[0] != 0 {
		t.Fatal("expired")
	}
	scanCheck(t, d.forget(b.p.Pin))
	c := b.start(t, t.Context(), b.request(0, 0, "", 0))
	defer c.Close()
	if err := <-c.done; !errors.Is(err, errUnknown) {
		t.Fatal("forgotten")
	}
	if _, err := io.ReadAll(c); err != nil {
		t.Fatal(err)
	}
}

func TestCacheInvalidationUpload(t *testing.T) {
	e, p, _ := tailFixture(t)
	dir := t.TempDir()
	scanCheck(t, e.GrantFolder(p.Pin, api.FolderGrant{Name: "target", Path: dir, Tail: true, Access: api.AddFiles}))
	roots, _ := e.Folders(p.Pin)
	id := roots[0].ID
	if status, _, _, _, _ := sortedRequest(t, e.d, p, true, id, "", 0, 0); status != 0 {
		t.Fatal("initial sort")
	}
	meta, err := files.Metadata("item", 3)
	scanCheck(t, err)
	c, done := openPut(t, e.d, p, id, meta)
	if !accepted(c) {
		t.Fatal("put")
	}
	readBlock(t, c, 8)
	digest := sha256.Sum256([]byte("abc"))
	_, err = c.Write(append([]byte("abc"), digest[:]...))
	scanCheck(t, err)
	if !accepted(c) {
		t.Fatal("receipt")
	}
	readBlock(t, c, 32)
	readBlock(t, c, int(binary.BigEndian.Uint16(readBlock(t, c, 2))))
	scanCheck(t, <-done)
	st, _ := e.Stats()
	if st.Snapshots.Active != 0 || st.DirectoryCache.Directories != 0 {
		t.Fatal(st.DirectoryCache)
	}
	page, _ := visible(t, e.d, p, "tail", id, 0)
	if len(page) != 1 || page[0].name != "item" {
		t.Fatal(page)
	}
}

func TestDirectoryTenThousand(t *testing.T) {
	dir := t.TempDir()
	cacheVersion(t, dir, false)
	scanFiles(t, dir, 10000)
	s := scanServer(t, dir)
	seen := map[string]bool{}
	for i := 0; i < 10000; i += pageSize {
		page, more := s.pageNames(t, i)
		if more != (i+pageSize < 10000) {
			t.Fatal("incorrect more flag")
		}
		for _, name := range page {
			if seen[name] {
				t.Fatal("duplicate")
			}
			seen[name] = true
		}
	}
	a := s.stats(t).Operations["browse"]
	if len(seen) != 10000 || a.Lstats-a.CheckLstats > 25000 || a.CacheHits != 77 || a.ReadDirs != 82 || a.FullDirs != 1 || a.PartialDirs != 1 {
		t.Fatal(a)
	}
}

func TestDirectoryCacheMapAndLimit(t *testing.T) {
	dir := t.TempDir()
	cacheVersion(t, dir, true)
	scanFiles(t, dir, 300)
	s := scanServer(t, dir)
	c := &s.e.d.browser.cache
	s.stream(t, 300, 0)
	h, _ := s.exact(t, "item000001")
	if h == "" {
		t.Fatal("missing initial lookup")
	}
	c.mu.Lock()
	for _, snap := range c.entries {
		snap.names["item000001"] = 10000
	}
	c.mu.Unlock()
	if h, _ := s.exact(t, "item000001"); h == "" {
		t.Fatal("stale index was not repaired")
	}
	if c.stats().Fallbacks != 1 {
		t.Fatal(c.stats())
	}
	s2 := scanServer(t, dir)
	c2 := &s2.e.d.browser.cache
	c2.limit = c.stats().Bytes + 2048
	s2.stream(t, 300, 0)
	if h, _ := s2.exact(t, "item000005"); h == "" || c2.stats().NameIndices != 0 || s2.stats(t).Operations["find_child"].TargetLstats != 1 {
		t.Fatal(c2.stats())
	}
}

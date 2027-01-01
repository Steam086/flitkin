package core

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"flitkin/internal/api"
	"golang.org/x/text/cases"
)

func TestSearchIndexScopeAndRanking(t *testing.T) {
	var cache searchCache
	root := api.FolderItem{ID: "id", Name: "共享", Size: -1, RootAccess: 1, Resume: true}
	route, pin := "fk:route.lan", "desktop"
	var scans, checks int
	var failure error
	rows := make([]api.RemoteMatch, treeLimit+1)
	for n := range rows {
		rows[n].Path = fmt.Sprintf("/a---b---c%04d", n)
	}
	rows = append(rows, api.RemoteMatch{Path: "/abc"}, api.RemoteMatch{Path: "/年度报告Café.pdf", Size: 42})
	run := func(path, query string) (api.FolderPage, error) {
		r := remoteResolver{pin: pin, cache: &cache, remaining: directoryLimit, pages: map[string]api.FolderPage{}}
		r.browse = func(b api.BrowseRequest) (api.FolderPage, error) {
			if b.Parent != "" {
				t.Fatal("unexpected pagination")
			}
			checks++
			return api.FolderPage{Route: route, Items: []api.FolderItem{root}}, failure
		}
		r.bulk = func(id string) (api.FolderPage, error) {
			if id != root.ID || root.Access() == api.DropOnly {
				t.Fatal("unreadable grant")
			}
			scans++
			return api.FolderPage{Route: route, Matches: rows}, nil
		}
		plan, err := r.resolve(api.RemoteRequest{Op: "search", Paths: []string{path}, Query: query})
		return plan.page, err
	}
	p, err := run("/", "?ABC")
	must(t, err)
	if !p.More || len(p.Matches) != maxMatches || p.Matches[0].Path != "/共享/abc" {
		t.Fatal("top match lost")
	}
	p, err = run("/", "abc")
	must(t, err)
	if p.More || len(p.Matches) != 1 {
		t.Fatal("literal search changed", p)
	}
	p, err = run("/", "?年报CAFE\u0301")
	must(t, err)
	if len(p.Matches) != 1 || p.Matches[0].Size != 42 || checks != 3 || scans != 1 {
		t.Fatal(p, checks, scans)
	}
	failure = errAccess
	if _, err := run("/", "abc"); err != errAccess {
		t.Fatal("returned offline names", err)
	}
	failure = nil
	if _, err := run("/", "? "); api.Code(err) != "INVALID_ARGUMENT" || checks != 4 {
		t.Fatal(err, checks)
	}
	for _, change := range []func(){
		func() { route = "Tailscale" },
		func() { pin = "other" },
		func() { root.ID = "replacement" },
		func() { cache.mu.Lock(); cache.entries[0].view.until = time.Now().Add(-time.Second); cache.mu.Unlock() },
		func() { cache.invalidate(pin) },
	} {
		before := scans
		change()
		p, err = run("/", "abc")
		must(t, err)
		if len(p.Matches) != 1 || p.Matches[0].GrantID != root.ID || scans != before+1 {
			t.Fatal("snapshot escaped scope", p, scans)
		}
	}
	p, err = run("/共享", "共享")
	must(t, err)
	if len(p.Matches) != 0 || len(p.Trail) != 1 || scans != 7 {
		t.Fatal("searched ancestors", p, scans)
	}
	root.RootAccess = 3
	if _, err := run("/共享", "abc"); err != errAccess {
		t.Fatal(err)
	}
	p, err = run("/", "abc")
	must(t, err)
	if len(p.Matches) != 0 {
		t.Fatal("drop-only leak")
	}
}

func TestNameTreeVisibilityAndFraming(t *testing.T) {
	dir := t.TempDir()
	must(t, os.Mkdir(filepath.Join(dir, "子目录"), 0700))
	must(t, os.WriteFile(filepath.Join(dir, "子目录", "报告"), []byte("ok"), 0600))
	must(t, os.WriteFile(filepath.Join(dir, ".hidden"), nil, 0600))
	_ = os.Symlink(dir, filepath.Join(dir, "loop"))
	root, err := os.OpenRoot(dir)
	must(t, err)
	defer root.Close()
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	wire, err := encodeNameTree(t.Context(), a, root, "", &scanRequest{})
	must(t, err)
	if wire[0] != nameTree {
		t.Fatal(wire)
	}
	rows, err := readNameTree(bytes.NewReader(wire[1:]))
	must(t, err)
	if len(rows) != 2 || rows[0].Size != -1 || rows[1].Path != "/子目录/报告" || rows[1].Size != 2 {
		t.Fatal(rows)
	}
	for n := 1; n < len(wire); n++ {
		if v, err := readNameTree(bytes.NewReader(wire[1:n])); err == nil || v != nil {
			t.Fatal("partial tree", n)
		}
	}
	if _, err := readNameTree(bytes.NewReader([]byte{sortLimit})); api.Code(err) != "LIST_LIMIT" {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		parent byte
		name   string
		size   int64
	}{
		{0, "..", 0}, {0, "a/b", 0}, {0, "a", 0}, {0, "b", -2}, {0, "b", 64<<30 + 1}, {1, "b", 0}, {2, "b", 0},
	} {
		buf := bytes.NewBuffer([]byte{0, 0, 2, 0, 0, 1, 'a'})
		buf.Write(make([]byte, 16))
		buf.Write([]byte{0, tc.parent, byte(len(tc.name))})
		buf.WriteString(tc.name)
		binary.Write(buf, binary.BigEndian, tc.size)
		buf.Write(make([]byte, 8))
		if v, err := readNameTree(buf); err == nil || v != nil {
			t.Fatal(tc)
		}
	}
}

func TestSearchInvalidationDuringScan(t *testing.T) {
	var cache searchCache
	entered, release := make(chan struct{}), make(chan struct{})
	old := searchFixture(&cache, "peer", func(_ string, emit func(api.RemoteMatch) error) error {
		close(entered)
		<-release
		return emit(api.RemoteMatch{Path: "/old"})
	})
	q := api.RemoteRequest{Op: "search", Paths: []string{"/Docs"}, Query: "?e"}
	done := make(chan error, 1)
	go func() { _, err := old.resolve(q); done <- err }()
	<-entered
	cache.invalidate("peer")
	fresh := searchFixture(&cache, "peer", func(_ string, emit func(api.RemoteMatch) error) error {
		return emit(api.RemoteMatch{Path: "/new"})
	})
	_, err := fresh.resolve(q)
	must(t, err)
	close(release)
	if <-done == nil {
		t.Fatal("retired scan returned results")
	}
	if len(cache.entries) != 1 || cache.entries[0].view.row(0).raw != "new" {
		t.Fatal("a retired scan replaced the refreshed index")
	}
	cache.close()
	if len(cache.entries) != 0 {
		t.Fatal("cache survived shutdown")
	}
	if _, err := fresh.resolve(q); err == nil {
		t.Fatal("started scan after shutdown")
	}
}

func TestSearchLegacyCacheOnlyCompleteWalks(t *testing.T) {
	var cache searchCache
	scans := 0
	run := func(query string) api.FolderPage {
		r := remoteResolver{cache: &cache, remaining: treeLimit, pages: map[string]api.FolderPage{}}
		r.browse = func(q api.BrowseRequest) (api.FolderPage, error) {
			page := api.FolderPage{Route: "fk:route.lan"}
			switch q.Parent {
			case "":
				page.Items = []api.FolderItem{{ID: "share", Name: "文档", Size: -1}}
			case "share":
				if q.Offset == 0 {
					scans++
				}
				start := int(q.Offset)
				for n := start; n < min(start+pageSize, maxMatches+1); n++ {
					name := fmt.Sprintf("data-%d.txt", n)
					page.Items = append(page.Items, api.FolderItem{ID: name, Name: name})
				}
				page.More = start+pageSize <= maxMatches
				if !page.More {
					page.Items = append(page.Items, api.FolderItem{ID: "sub", Name: "z-dir", Size: -1})
				}
			case "sub":
				page.Items = []api.FolderItem{{ID: "file", Name: "late.pdf"}}
			default:
				t.Fatal(q)
			}
			return page, nil
		}
		out, err := r.resolve(api.RemoteRequest{Op: "search", Query: query, Paths: []string{"/"}})
		must(t, err)
		return out.page
	}
	if !run("txt").More || len(run("?lpd").Matches) != 1 || len(run("pdf").Matches) != 1 || scans != 2 {
		t.Fatal("partial cache or missed reuse", scans)
	}
}

func BenchmarkSearchIndex(b *testing.B) {
	var idx searchIndex
	fold := cases.Fold()
	for n := range directoryLimit {
		name := fmt.Sprintf("/资料/Project-%05d-年度报告-final.pdf", n)
		if err := idx.add(api.RemoteMatch{Path: name}, fold); err != nil {
			b.Fatal(err)
		}
	}
	for _, q := range []string{"9999", "?9999", "?pj年报", "?pdf"} {
		b.Run(q, func(b *testing.B) {
			needle, fuzzy := strings.CutPrefix(q, "?")
			b.ReportAllocs()
			for b.Loop() {
				var p api.FolderPage
				idx.match(needle, fuzzy, &p)
				if len(p.Matches) == 0 {
					b.Fatal(q)
				}
			}
		})
	}
}

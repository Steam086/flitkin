package gui

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"flitkin/internal/api"
	"flitkin/internal/i18n"
	"github.com/egoist/mygo/ui"
)

type queryService struct {
	*libraryService
	events chan api.SearchUpdate
}

func TestSearchQueryByteLimits(t *testing.T) {
	for _, prefix := range []string{strings.Repeat("x", 219), strings.Repeat("报", 72) + "abc"} {
		for _, extra := range []string{"", "x", "xx"} {
			word := prefix + extra
			s := newPanel(t.Context(), &libraryService{})
			s.liveSearch = true
			view := &libraryView{query: word, queries: make(chan string, 1)}
			s.browser = &remoteBrowser{library: view, stack: []folderLocation{{}}}
			s.changeQuery(s.browser, view)
			if len(word) <= 220 {
				if len(view.queries) != 1 || <-view.queries != word {
					t.Errorf("lost %d-byte live query", len(word))
				}
			} else if len(view.queries) != 0 || i18n.Display(view.progress) != i18n.Text("search.limit") {
				t.Error("oversized live query accepted", view.progress)
			}
		}
	}
}

func TestSearchRequiresLiveSession(t *testing.T) {
	d := &libraryService{}
	s := newPanel(t.Context(), d)
	view := &libraryView{query: "页", page: api.FolderPage{Matches: []api.RemoteMatch{{Path: "/old"}}}}
	s.browser = &remoteBrowser{library: view, stack: []folderLocation{{}}}
	s.startSearch(s.browser, view, false)
	s.changeQuery(s.browser, view)
	if d.request.Op != "" || view.pending || len(view.page.Matches) != 0 || i18n.Display(view.progress) != i18n.Text("daemon.updateFlitKin") {
		t.Fatal("search without a live session", d.request, view.progress)
	}
}

func (d *queryService) Search(ctx context.Context, _ string, _ api.RemoteRequest, _ <-chan string, emit func(api.SearchUpdate) error) error {
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case u, ok := <-d.events:
			if !ok {
				return api.Fail("ACCESS_LOST", "revoked")
			}
			if err := emit(u); err != nil {
				return err
			}
		}
	}
}

func TestSearchEditsKeepRowsInert(t *testing.T) {
	for _, theme := range []string{"light", "dark", "reduced"} {
		t.Run(theme, func(t *testing.T) {
			s, v, backend := workspacePanel(t)
			d := &queryService{libraryService: &libraryService{browserService: backend.browserService}, events: make(chan api.SearchUpdate, 1)}
			ctx, cancel := context.WithCancel(t.Context())
			var workers sync.WaitGroup
			defer func() { cancel(); workers.Wait() }()
			s.ctx, s.d, s.remoteTree, s.liveSearch = ctx, d, true, true
			s.prefs.ReducedMotion = theme == "reduced"
			v.SetDark(theme == "dark")
			v.SetSize(windowWidth, windowHeight)
			must(t, v.Click("打开共享文件夹"))
			tasks := 0
			replies := make(chan func(), 8)
			s.taskRunner = func(work func(func(func()))) {
				tasks++
				workers.Go(func() { work(func(apply func()) { replies <- apply }) })
			}
			must(t, v.Click("搜索"))
			b, view := s.browser, s.browser.library
			apply := func() {
				t.Helper()
				select {
				case f := <-replies:
					f()
					v.Frame()
				case <-time.After(3 * time.Second):
					t.Fatal("missing search reply")
				}
			}
			emit := func(u api.SearchUpdate) { d.events <- u; apply() }
			const old = "/共享资料/一页.pdf"
			result := api.SearchUpdate{Query: "页", Done: true, Scanned: 1, Total: 1,
				Page:  api.FolderPage{Route: "fk:route.lan", Matches: []api.RemoteMatch{{Path: old, GrantID: "root", Size: 9}}},
				Spans: [][][2]int{{{3, 6}}}}
			v.Type("页")
			emit(result)
			v.Move(0, 0)
			v.Advance(400 * time.Millisecond)
			before := cloneRGBA(v.Image())
			sibling := folderBounds(t, v, "返回")
			download := folderBounds(t, v, "下载 "+old)
			poll := folderPoll(s)
			check := func() {
				t.Helper()
				if view.query != "页码" || len(view.page.Matches) != 1 || view.page.Matches[0].Path != old || len(view.positions) != 1 {
					t.Fatal("lost prior results during edit", v.Texts())
				}
				assertRectPixelsEqual(t, "search sibling", before, v.Image(), sibling)
				assertRectPixelsEqual(t, "prior download button", before, v.Image(), download)
			}
			emit(api.SearchUpdate{Query: "earlier", Refreshing: true})
			v.Key(0, ui.KeyEnter)
			if tasks != 1 || len(view.page.Matches) != 1 {
				t.Fatal("content refresh activated or cleared a previous result", v.Texts())
			}
			assertRectPixelsEqual(t, "refresh", before, v.Image(), download)
			emit(result)
			v.Type("码")
			check()
			poll()
			v.Advance(16 * time.Millisecond)
			check()
			emit(api.SearchUpdate{Query: "页", Done: true})
			emit(api.SearchUpdate{Query: "页码", Scanned: 128, Page: api.FolderPage{Route: "fk:route.lan"}})
			check()
			if v.HasText(i18n.Text("search.running")) {
				t.Fatal("short edit flashed busy feedback")
			}
			v.Advance(110 * time.Millisecond)
			if !v.HasText(i18n.Text("search.running")) {
				t.Fatal("long edit had no busy feedback")
			}
			check()
			v.Key(0, ui.KeyEnter)
			for _, label := range []string{"定位 " + old, "预览 " + old, "下载 " + old, i18n.Text("action.favoriteName", old)} {
				r := folderBounds(t, v, label)
				v.ClickAt(r.X+r.W/2, r.Y+r.H/2)
				if tasks != 1 || b.cancel != nil {
					t.Fatal("acted on stale result", label)
				}
			}
			emit(api.SearchUpdate{Query: "页码", Page: api.FolderPage{Route: "fk:route.lan", Matches: []api.RemoteMatch{{Path: "/共享资料/页码.pdf", GrantID: "root", Size: 2}}}})
			if len(view.page.Matches) != 1 || view.page.Matches[0].Path != "/共享资料/页码.pdf" || len(view.positions) != 0 {
				t.Fatal("did not swap in first nonempty batch", v.Texts())
			}
			emit(api.SearchUpdate{Query: "页码", Done: true})
			if len(view.page.Matches) != 0 {
				t.Fatal("retained stale rows on definitive empty result")
			}
			view.query = "页"
			v.Frame()
			emit(result)
			view.query = "页码"
			v.Frame()
			emit(api.SearchUpdate{Query: "页", Partial: i18n.Wire("search.checking")})
			if len(view.page.Matches) != 0 || len(view.positions) != 0 {
				t.Fatal("stale names visible while checking permissions")
			}
			view.query = "页"
			v.Frame()
			emit(result)
			must(t, v.Click("清空"))
			if len(view.page.Matches) != 0 || len(view.positions) != 0 {
				t.Fatal("clear retained stale rows")
			}
			v.Type("页")
			emit(result)
			must(t, v.Click("刷新"))
			apply()
			v.Key(0, ui.KeyEnter)
			if tasks != 2 || len(view.page.Matches) != 1 {
				t.Fatal("old session cleared or activated a retained result", v.Texts())
			}
			emit(result)
			close(d.events)
			apply()
			if len(view.page.Matches) != 0 || len(view.positions) != 0 || i18n.Display(view.progress) != i18n.Text("search.interrupted") {
				t.Fatal("failed validation retained search state", v.Texts())
			}
		})
	}
}

func TestLiveSearchRejectsChangedScope(t *testing.T) {
	for _, change := range []func(*remoteBrowser){
		func(b *remoteBrowser) { b.page.Route = "Tailscale" },
		func(b *remoteBrowser) { b.stack[1].id = "new" },
		func(b *remoteBrowser) { b.stack[1].title = "other" },
		func(b *remoteBrowser) { b.access = api.DropOnly },
		func(b *remoteBrowser) { b.peer.Pin = "new" },
	} {
		d := &queryService{libraryService: &libraryService{}, events: make(chan api.SearchUpdate, 1)}
		d.events <- api.SearchUpdate{Query: "页", Done: true, Page: api.FolderPage{Matches: []api.RemoteMatch{{Path: "/共享资料/页"}}}}
		close(d.events)
		s := newPanel(t.Context(), d)
		s.liveSearch = true
		view := &libraryView{query: "页", last: "页"}
		b := &remoteBrowser{library: view, peer: device{Pin: "peer"}, stack: []folderLocation{{}, {id: "root", title: "共享资料"}}, page: api.FolderPage{Route: "fk:route.lan"}}
		s.browser = b
		var replies []func()
		s.taskRunner = func(work func(func(func()))) { work(func(apply func()) { replies = append(replies, apply) }) }
		s.startSearch(b, view, false)
		change(b)
		replies[0]()
		if len(view.page.Matches) != 0 || view.queries != nil {
			t.Error("retained names outside search scope", b.page.Route, b.peer.Pin, b.stack, b.access)
		}
		replies = nil
		s.startSearch(b, view, true)
		if (len(replies) != 0) != (b.access != api.DropOnly) || len(view.page.Matches) != 0 {
			t.Error("manual refresh did not respect the new scope")
		}
		view.stopSearch()
	}
}

func TestLookupRevocationClearsSearch(t *testing.T) {
	s := newPanel(t.Context(), &libraryService{})
	view := &libraryView{mode: "action.search", page: api.FolderPage{Matches: []api.RemoteMatch{{Path: "/shared/a"}}}}
	b := &remoteBrowser{library: view}
	s.browser = b
	s.lookup(b, "checking", func(context.Context) (func(), error) {
		return nil, api.Fail("ACCESS_LOST", "revoked")
	})
	if len(view.page.Matches) != 0 || b.status == "" {
		t.Fatal("revoked results remained actionable")
	}
}

package gui

import (
	"context"
	"strings"
	"testing"

	"flitkin/internal/api"
	"github.com/egoist/mygo/ui"
)

type libraryService struct {
	*browserService
	favorite api.Favorite
	request  api.RemoteRequest
}

func (f *libraryService) Favorites(ctx context.Context, q api.FavoriteRequest) ([]api.Favorite, error) {
	switch q.Op {
	case "add":
		f.favorite = api.Favorite{ID: "saved", Path: q.Path, GrantID: q.GrantID, Pin: q.Pin, Directory: q.Path == "/共享资料"}
	case "remove":
		if q.ID == f.favorite.ID && q.Pin == f.favorite.Pin {
			f.favorite = api.Favorite{}
		}
	}
	if f.favorite.ID == "" {
		return nil, nil
	}
	return []api.Favorite{f.favorite}, nil
}

func (f *libraryService) Remote(ctx context.Context, pin string, q api.RemoteRequest) (api.FolderPage, error) {
	f.request = q
	root := api.FolderItem{Name: "共享资料", ID: "root", Size: -1, RootAccess: 1, Resume: true}
	file := api.FolderItem{Name: "一页.pdf", ID: "fresh", Size: 9}
	p := api.FolderPage{Route: "fk:route.lan"}
	switch q.Op {
	case "locate":
		p.Trail = []api.FolderItem{root}
		if q.Paths[0] != "/共享资料" {
			p.Trail = append(p.Trail, file)
		}
	case api.Download:
		p.Tree = &api.DownloadTree{Hash: "checked", Directories: []string{"共享资料"}, Files: []string{"共享资料/一页.pdf"}}
		p.Items = []api.FolderItem{file}
	}
	return p, nil
}

func (f *libraryService) Search(ctx context.Context, pin string, q api.RemoteRequest, queries <-chan string, emit func(api.SearchUpdate) error) error {
	select {
	case q.Query = <-queries:
		f.request = q
		return emit(api.SearchUpdate{Query: q.Query, Done: true, Page: api.FolderPage{Route: "fk:route.lan",
			Matches: []api.RemoteMatch{{Path: "/共享资料/一页.pdf", GrantID: "root", Size: 9}}}})
	default:
		return context.Canceled
	}
}

func queueLibrarySearch(t *testing.T, s *panel) func() {
	s.liveSearch = true
	var tasks receiveTasks
	s.taskRunner = func(work func(func(func()))) {
		if b := s.browser; b != nil && b.library != nil && b.library.queries != nil {
			tasks.run(work)
			return
		}
		work(func(apply func()) { apply() })
	}
	return func() {
		t.Helper()
		if !tasks.flushOne() || len(tasks.updates) != 2 {
			t.Fatal("expected a search result followed by session completion")
		}
		tasks.updates[0]()
		tasks.updates = nil
	}
}

func (f *libraryService) SubmitBatch(pin string, b api.Batch) (string, error) {
	id, err := f.browserService.SubmitBatch(pin, b)
	if b.Recursive {
		f.job.Destination = "/inbox/共享资料 (1)"
		f.job.Count = 1
		f.job.Results = []api.Transfer{{Name: "一页.pdf", Direction: api.Received, Status: api.Confirmed}}
	}
	return id, err
}

func TestFolderLibraryAndConfirmedDownload(t *testing.T) {
	s, v := dropPanel(t)
	d := &libraryService{browserService: &browserService{folderService: &folderService{fakeService: s.d.(*fakeService)}}}
	s.d = d
	s.remoteTree = true
	must(t, v.Click("打开共享文件夹"))
	must(t, v.Click("共享资料"))
	must(t, v.Click("收藏目录"))
	if d.favorite.Path != "/共享资料" || d.favorite.GrantID != "root" || d.favorite.Pin != s.browser.peer.Pin {
		t.Fatal(d.favorite)
	}
	must(t, v.Click("返回"))
	must(t, v.Click("收藏夹"))
	must(t, v.Click("打开 /共享资料"))
	if d.request.GrantID != "root" || s.browser.currentPath() != "/共享资料" {
		t.Fatal(d.request, v.Texts())
	}
	must(t, v.Click("下载目录"))
	if d.batch.Kind != "" || !d.request.Recursive || d.request.GrantID != "root" {
		t.Fatal("submitted before confirmation", d.batch)
	}
	must(t, v.Click("确认下载目录"))
	if !d.batch.Recursive || d.batch.TreeHash != "checked" || d.batch.GrantID != "root" || d.batch.Remote[0] != "/共享资料" || !strings.Contains(s.browser.status, "/inbox/共享资料 (1)") {
		t.Fatal(d.batch, v.Texts())
	}
	must(t, v.Click("返回"))
	result := queueLibrarySearch(t, s)
	must(t, v.Click("搜索"))
	s.browser.library.query = "一页"
	v.Frame()
	result()
	v.Frame()
	if d.request.Query != "一页" || d.request.GrantID != "root" || d.request.Paths[0] != "/共享资料" {
		t.Fatal(d.request)
	}
	must(t, v.Click("下载 /共享资料/一页.pdf"))
	if len(d.batch.Items) != 1 || d.batch.Items[0].ID != "fresh" || !d.batch.Resume {
		t.Fatal(d.batch)
	}
	must(t, v.Click("返回"))
	must(t, v.Click("返回"))
	must(t, v.Click("收藏夹"))
	must(t, v.Click("移除 /共享资料"))
	if d.favorite.ID != "" {
		t.Fatal(d.favorite)
	}
}

func TestFolderLibraryGatedByPermissionAndCapability(t *testing.T) {
	for _, tc := range []struct {
		marker  byte
		capable bool
	}{{3, true}, {1, false}} {
		s, v := dropPanel(t)
		d := &browserService{folderService: &folderService{fakeService: s.d.(*fakeService)}, marker: tc.marker}
		s.d = d
		s.remoteTree = tc.capable
		must(t, v.Click("打开共享文件夹"))
		must(t, v.Click("共享资料"))
		for _, label := range []string{"搜索", "下载目录", "收藏目录"} {
			if v.HasText(label) {
				t.Fatal(label, v.Texts())
			}
		}
	}
}

func TestSearchKeyboardAndReturn(t *testing.T) {
	s, v := dropPanel(t)
	d := &libraryService{browserService: &browserService{folderService: &folderService{fakeService: s.d.(*fakeService)}}}
	s.d = d
	s.remoteTree = true
	must(t, v.Click("打开共享文件夹"))
	must(t, v.Click("共享资料"))
	result := queueLibrarySearch(t, s)
	v.Key(ui.Cmd, ui.KeyF)
	v.Frame()
	if s.browser.library == nil || !v.Focused("名称关键词") {
		t.Fatal("find shortcut or focus", v.Texts())
	}
	v.Type("一页")
	result()
	v.Frame()
	view := s.browser.library
	if view.query != "一页" || len(view.page.Matches) != 1 {
		t.Fatal("type to search", v.Texts())
	}
	view.page.Matches = append(view.page.Matches, api.RemoteMatch{Path: "/共享资料/二页.pdf", GrantID: "root", Size: 9})
	v.Frame()
	v.Key(0, ui.KeyDown)
	v.Frame()
	if view.selected != 1 {
		t.Fatal("down", view.selected)
	}
	v.Key(0, ui.KeyUp)
	v.Frame()
	if view.selected != 0 {
		t.Fatal("up", view.selected)
	}
	must(t, v.Click("定位 /共享资料/一页.pdf"))
	if s.browser.highlight != "一页.pdf" {
		t.Fatal("missing highlight")
	}
	must(t, v.Click("返回"))
	v.Frame()
	if s.browser.library != view || view.query != "一页" {
		t.Fatal("lost search")
	}
	must(t, v.Click("清空"))
	v.Frame()
	if view.query != "" || len(view.page.Matches) != 0 {
		t.Fatal("clear")
	}
	v.Key(0, ui.KeyEscape)
	v.Frame()
	if s.browser.library != nil {
		t.Fatal("escape")
	}
}

func TestSearchBackStopsAtResultBeforeRestoringSearch(t *testing.T) {
	s, v := dropPanel(t)
	s.d = &libraryService{browserService: &browserService{folderService: &folderService{fakeService: s.d.(*fakeService)}}}
	s.remoteTree = true
	must(t, v.Click("打开共享文件夹"))
	must(t, v.Click("共享资料"))
	result := queueLibrarySearch(t, s)
	must(t, v.Click("搜索"))
	view := s.browser.library
	view.query = "一页"
	v.Frame()
	result()
	v.Frame()
	must(t, v.Click("定位 /共享资料/一页.pdf"))
	s.enterDirectory(s.browser, api.FolderItem{ID: "sub", Name: "Design", Size: -1})
	v.Frame()
	must(t, v.Click("返回"))
	if s.browser.library != nil || len(s.browser.stack) != 2 {
		t.Fatal("Back skipped the result directory")
	}
	must(t, v.Click("返回"))
	if s.browser.library != view {
		t.Fatal("missing search")
	}
}

func TestNestedSearchUpReplacesOnlyInnerBoundary(t *testing.T) {
	s, v := dropPanel(t)
	s.d = &libraryService{browserService: &browserService{folderService: &folderService{fakeService: s.d.(*fakeService)}}}
	s.remoteTree = true
	must(t, v.Click("打开共享文件夹"))
	must(t, v.Click("共享资料"))
	result := queueLibrarySearch(t, s)
	search := func() *libraryView {
		must(t, v.Click("搜索"))
		view := s.browser.library
		view.query = "一页"
		v.Frame()
		result()
		v.Frame()
		must(t, v.Click("定位 /共享资料/一页.pdf"))
		return view
	}
	outer := search()
	b := s.browser
	s.enterDirectory(b, api.FolderItem{ID: "sub", Name: "Design", Size: -1})
	v.Frame()
	inner := search()
	s.enterDirectory(b, api.FolderItem{ID: "icons", Name: "Icons", Size: -1})
	v.Frame()
	must(t, v.Click("上级文件夹"))
	must(t, v.Click("返回"))
	if b.library != inner {
		t.Fatal("inner result lost its boundary")
	}
	must(t, v.Click("返回"))
	if b.currentPath() != "/共享资料/Design" {
		t.Fatal(b.currentPath())
	}
	must(t, v.Click("返回"))
	must(t, v.Click("返回"))
	if b.library != outer {
		t.Fatal("inner search replaced outer search")
	}
}

func TestSearchPreviewUsesResolvedDirectoryWithoutNavigating(t *testing.T) {
	s, _, d := mediaPanelTest(t, 1080, 680)
	b := s.browser
	view := &libraryView{mode: "action.search", query: "Sunset"}
	b.library = view
	hit := d.page.Items[2]
	d.trail = []api.FolderItem{{ID: "root", Name: "Photos", Size: -1}, hit}
	b.page = api.FolderPage{Items: []api.FolderItem{{Name: "Unrelated.jpg", Size: 10}}}
	m := api.RemoteMatch{Path: "/Photos/" + hit.Name, GrantID: "root", Size: hit.Size, Modified: hit.Modified}
	s.openResult(b, m.Path, m.GrantID, false, &m, "")
	if s.viewer == nil || s.viewer.index != 2 || len(s.viewer.items) < 3 || s.viewer.items[0] != d.page.Items[0] {
		t.Fatal("preview did not use the resolved folder")
	}
	s.closeViewer()
	if b.library != view || b.previous != nil || len(b.stack) != 2 || b.highlight != "" {
		t.Fatal("preview navigated away from search")
	}
}

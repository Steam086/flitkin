package gui

import (
	"context"
	"sync"
	"testing"
	"time"

	"flitkin/internal/api"
	"flitkin/internal/i18n"
)

type libraryScanService struct {
	*libraryService
	release, exited chan struct{}
	scans, lookups  int
	overlap, fail   bool
	query           string
}

func (d *libraryScanService) Search(ctx context.Context, pin string, q api.RemoteRequest, queries <-chan string, emit func(api.SearchUpdate) error) error {
	d.scans++
	if d.scans == 1 {
		defer close(d.exited)
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case d.query = <-queries:
	}
	_ = emit(api.SearchUpdate{Query: d.query, Scanned: 128, Total: 2, Page: api.FolderPage{Matches: []api.RemoteMatch{
		{Path: "/共享资料/一页.pdf", GrantID: "root", Size: 9},
		{Path: "/共享资料/第二页.pdf", GrantID: "root", Size: 10},
	}}})
	<-ctx.Done()
	_ = emit(api.SearchUpdate{Query: d.query, Done: true})
	<-d.release
	return ctx.Err()
}

func (d *libraryScanService) checkSlot() {
	d.lookups++
	select {
	case <-d.exited:
	default:
		d.overlap = true
	}
}

func (d *libraryScanService) Remote(ctx context.Context, pin string, q api.RemoteRequest) (api.FolderPage, error) {
	d.checkSlot()
	if d.fail {
		return api.FolderPage{}, api.Fail("REMOTE_NOT_FOUND", "未找到文件")
	}
	return d.libraryService.Remote(ctx, pin, q)
}

func (d *libraryScanService) Favorites(ctx context.Context, q api.FavoriteRequest) ([]api.Favorite, error) {
	d.checkSlot()
	return d.libraryService.Favorites(ctx, q)
}

func TestSearchResultDrainsScanBeforeLookup(t *testing.T) {
	for _, action := range []string{"locate", "favorite", "failed", "cancel"} {
		t.Run(action, func(t *testing.T) {
			s, v, backend := workspacePanel(t)
			d := &libraryScanService{
				libraryService: &libraryService{browserService: backend.browserService},
				release:        make(chan struct{}), exited: make(chan struct{}), fail: action == "failed",
			}
			ctx, cancel := context.WithCancel(t.Context())
			release := sync.OnceFunc(func() { close(d.release) })
			var workers sync.WaitGroup
			defer func() { cancel(); release(); workers.Wait() }()
			s.ctx, s.d = ctx, d
			s.remoteTree, s.liveSearch, s.prefs.ReducedMotion = true, true, true
			v.SetDark(action == "failed")
			v.SetSize(windowWidth, windowHeight)
			must(t, v.Click("打开共享文件夹"))

			var tasks []func(func(func()))
			s.taskRunner = func(work func(func(func()))) { tasks = append(tasks, work) }
			start := func() func() {
				t.Helper()
				if len(tasks) != 1 {
					t.Fatalf("expected one pending operation, got %d", len(tasks))
				}
				work := tasks[0]
				tasks = nil
				updates := make(chan func(), 4)
				workers.Go(func() { work(func(update func()) { updates <- update }) })
				return func() {
					t.Helper()
					select {
					case update := <-updates:
						update()
						v.Frame()
					case <-time.After(3 * time.Second):
						t.Fatal("missing worker update", v.Texts())
					}
				}
			}
			must(t, v.Click("搜索"))
			v.Type("页")
			scan := start()
			scan()
			v.Move(0, 0)
			v.Advance(400 * time.Millisecond)
			b, view := s.browser, s.browser.library
			if d.query != "页" || len(view.page.Matches) != 2 {
				t.Fatal("missing early results", v.Texts())
			}
			poll := folderPoll(s)
			before := cloneRGBA(v.Image())
			sibling := folderBounds(t, v, "下载 /共享资料/第二页.pdf")
			check := func() {
				t.Helper()
				poll()
				v.Frame()
				if s.browser != b || b.library != view || view.query != "页" || len(view.page.Matches) != 2 {
					t.Fatal("search results regressed", v.Texts())
				}
				assertRectPixelsEqual(t, "other result", before, v.Image(), sibling)
			}
			label := "定位 /共享资料/一页.pdf"
			if action == "favorite" {
				label = i18n.Text("action.favoriteName", "/共享资料/一页.pdf")
			}
			target := folderBounds(t, v, label)
			must(t, v.Click(label))
			v.ClickAt(target.X+target.W/2, target.Y+target.H/2)
			lookup := start()
			scan()
			v.Advance(16 * time.Millisecond)
			check()
			if b.cancel == nil || v.HasText("停止") || v.HasText(i18n.Text("favorite.checking")) {
				t.Fatal("did not silently await scan shutdown", v.Texts())
			}
			v.Advance(110 * time.Millisecond)
			check()
			if !v.HasText("停止") || !v.HasText(i18n.Text("favorite.checking")) {
				t.Fatal("slow lookup had no cancellation feedback", v.Texts())
			}
			if action == "cancel" {
				must(t, v.Click("停止"))
				lookup()
			}
			release()
			scan()
			if action != "cancel" {
				lookup()
			}
			if action == "locate" {
				if b.previous != view || b.library != nil || len(b.page.Items) != 0 || b.highlight != "一页.pdf" || d.request.GrantID != "root" {
					t.Fatal("wrong target or reused the origin's handles", v.Texts())
				}
				v.Advance(16 * time.Millisecond)
				assertRectPixelsEqual(t, "results during handoff", before, v.Image(), sibling)
				read := start()
				read()
				if !v.HasText("一页.pdf") || b.currentPath() != "/共享资料" {
					t.Fatal("location not opened", v.Texts())
				}
				must(t, v.Click("返回"))
			} else if action == "failed" && !v.HasText("未找到文件") || action == "favorite" && d.favorite.GrantID != "root" {
				t.Fatal("action result not reported", v.Texts())
			}
			check()
			resumed := start()
			resumed()
			check()
			want := 1
			if action == "cancel" {
				want = 0
			}
			if b.cancel != nil || d.overlap || d.lookups != want || d.scans != 2 || d.query != "页" || b.currentPath() != "/" {
				t.Fatalf("lookup or resumed scan out of order: %+v", d)
			}
		})
	}
}

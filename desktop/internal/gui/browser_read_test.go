package gui

import (
	"context"
	"slices"
	"testing"
	"time"

	"flitkin/internal/api"
	"flitkin/internal/i18n"
	"github.com/egoist/mygo/ui"
)

func folderPoll(s *panel) func() {
	st := api.Snapshot{Devices: slices.Clone(s.list), States: make(map[string]api.Presence)}
	for _, p := range st.Devices {
		st.States[p.Pin] = api.Presence{Online: true}
	}
	if s.remoteTree {
		st.Capabilities = append(st.Capabilities, api.RemoteTree)
	}
	if s.liveSearch {
		st.Capabilities = append(st.Capabilities, api.LiveSearch)
	}
	gen := s.deviceGen.Load()
	return func() { s.applyPolledSnapshot(st, gen) }
}

func folderBounds(t *testing.T, v *ui.Tester, label string) ui.Rect {
	t.Helper()
	r, ok := v.Find(label)
	if !ok {
		t.Fatalf("missing %q: %v", label, v.Texts())
	}
	return r
}

type delayedFolderRead struct {
	*workspaceService
	root, child context.Context
	failChild   bool
}

func (d *delayedFolderRead) Browse(ctx context.Context, pin string, q api.BrowseRequest) (api.FolderPage, error) {
	if q.Parent == "" {
		d.root = ctx
		return api.FolderPage{Items: []api.FolderItem{{ID: "late", Name: "迟到的根目录", Size: -1}}}, nil
	}
	d.child = ctx
	if d.failChild {
		return api.FolderPage{}, api.Fail("NETWORK_INTERRUPTED", "连接中断")
	}
	return d.workspaceService.Browse(ctx, pin, q)
}

func TestCachedRootReadCannotClobberDirectory(t *testing.T) {
	for _, order := range []string{"root-first", "child-first", "round-trip", "child-error", "drop-only"} {
		t.Run(order, func(t *testing.T) {
			s, v, backend := workspacePanel(t)
			s.remoteTree, s.prefs.ReducedMotion = true, true
			v.SetDark(order == "child-first")
			if order == "drop-only" {
				backend.marker = api.RootAccessCode(api.DropOnly)
			}
			v.SetSize(windowWidth, windowHeight)
			must(t, v.Click("打开共享文件夹"))
			v.Move(0, 0)
			v.Advance(500 * time.Millisecond)
			b := s.browser
			d := &delayedFolderRead{workspaceService: backend, failChild: order == "child-error"}
			s.d = d
			var replies []func()
			s.taskRunner = func(work func(func(func()))) {
				work(func(apply func()) { replies = append(replies, apply) })
			}
			poll := folderPoll(s)
			before := cloneRGBA(v.Image())
			local, search := folderBounds(t, v, "管理全部共享"), folderBounds(t, v, "搜索")
			row := folderBounds(t, v, "共享资料")
			check := func() {
				t.Helper()
				poll()
				v.Frame()
				if s.browser != b || v.HasText("迟到的根目录") || s.remoteRoots[b.peer.Pin].Items[0].ID != "root" {
					t.Fatal("stale page or cache", v.Texts())
				}
				assertRectPixelsEqual(t, "local grants", before, v.Image(), local)
			}
			must(t, v.Click("刷新"))
			v.Advance(16 * time.Millisecond)
			check()
			if !b.revalidating || len(replies) != 2 || d.root.Err() != nil || v.HasText("正在读取…") {
				t.Fatal("refresh lost the cached overview", v.Texts())
			}
			assertRectPixelsEqual(t, "cached root", before, v.Image(), row)
			assertRectPixelsEqual(t, "search tool", before, v.Image(), search)
			replies[0]()
			must(t, v.Click("共享资料"))
			if d.root.Err() == nil || b.currentPath() != "/共享资料" || b.revalidating {
				t.Fatal("old root read still owns the browser")
			}
			v.Advance(16 * time.Millisecond)
			check()
			if order == "drop-only" {
				replies[1]()
				check()
				if len(replies) != 2 || b.cancel != nil || b.listing || len(b.page.Items) != 0 || i18n.Display(b.status) != i18n.Text("browser.dropOnly") {
					t.Fatal("drop-only location inherited the root request", v.Texts())
				}
				return
			}
			v.ClickAt(row.X+row.W/2, row.Y+row.H/2)
			if len(replies) != 3 || !v.HasText("共享给此设备") || v.HasText("正在读取…") {
				t.Fatal("handoff was not inert or flashed a loading page", v.Texts())
			}
			if order == "root-first" {
				replies[1]()
				check()
				if b.cancel == nil || !b.listing || d.child.Err() != nil || i18n.Display(b.status) != i18n.Text("status.loading") {
					t.Fatal("old callback cleared the child's cancel handle or status")
				}
				v.Advance(100 * time.Millisecond)
				if !v.HasText("正在读取…") {
					t.Fatal("slow read never revealed progress", v.Texts())
				}
			}
			replies[2]()
			check()
			if order == "round-trip" {
				s.d = backend
				must(t, v.Click("返回"))
				replies[1]()
				check()
				if len(replies) != 4 || !b.revalidating || b.cancel == nil || b.currentPath() != "/" {
					t.Fatal("old root consumed the new root's read", v.Texts())
				}
				replies[3]()
				check()
				if b.revalidating || b.cancel != nil || !v.HasText("共享资料") {
					t.Fatal("new root did not finish", v.Texts())
				}
				return
			}
			if order != "root-first" {
				replies[1]()
				check()
			}
			if b.cancel != nil || b.listing || b.currentPath() != "/共享资料" || v.HasText("共享给此设备") {
				t.Fatal("left the child directory", v.Texts())
			}
			if d.failChild {
				if i18n.Display(b.status) != i18n.Text("browser.openFailed") || len(b.page.Items) != 0 {
					t.Fatal("lost the current read failure", v.Texts())
				}
				must(t, v.Click("返回"))
				if !v.HasText("共享资料") || !b.revalidating {
					t.Fatal("failed read lost the confirmed root", v.Texts())
				}
			} else if !v.HasText("一页.pdf") || b.page.Items[0].ID != "id" {
				t.Fatal("root replaced the child's handles", v.Texts())
			}
		})
	}
}

func TestFolderColdSwitchUsesFrameClock(t *testing.T) {
	s, v, _ := workspacePanel(t)
	s.prefs.ReducedMotion = true
	v.SetSize(windowWidth, windowHeight)
	must(t, v.Click("打开共享文件夹"))
	v.Advance(time.Minute)
	var q queuedAsyncTasks
	s.taskRunner = q.runner
	peer := s.list[1]
	poll := folderPoll(s)
	before := cloneRGBA(v.Image())
	row := folderBounds(t, v, "共享资料")
	must(t, v.Click(i18n.Text("format.deviceID", peer.Name, peer.Pin)))
	poll()
	v.Advance(16 * time.Millisecond)
	if s.browser.peer.Pin != peer.Pin || !v.HasText("共享资料") || v.HasText("正在读取…") {
		t.Fatal("cold switch skipped the handoff", v.Texts())
	}
	assertRectPixelsEqual(t, "held overview", before, v.Image(), row)
	v.Advance(100 * time.Millisecond)
	if !v.HasText("共享给此设备") || !v.HasText("正在读取…") || !q.flushOne() {
		t.Fatal("cold loading state missing", v.Texts())
	}
	poll()
	v.Frame()
	if !v.HasText("共享资料") || v.HasText("正在读取…") {
		t.Fatal(v.Texts())
	}
}

func TestParentButtonRetainsPathAndRowsDuringHandoff(t *testing.T) {
	s, v, _ := workspacePanel(t)
	s.prefs.ReducedMotion = true
	v.SetSize(windowWidth, windowHeight)
	must(t, v.Click("打开共享文件夹"))
	must(t, v.Click("共享资料"))
	s.enterDirectory(s.browser, api.FolderItem{ID: "child", Name: "Deep", Size: -1})
	v.Frame()
	v.Move(0, 0)
	v.Advance(time.Second)
	old := cloneRGBA(v.Image())
	row := folderBounds(t, v, "一页.pdf")
	poll := folderPoll(s)
	var q queuedAsyncTasks
	s.taskRunner = q.runner
	must(t, v.Click(i18n.Text("action.up")))
	for range 2 {
		if !v.HasText("Deep") || !v.HasText("一页.pdf") {
			t.Fatal("flashed empty parent", v.Texts())
		}
		assertRectPixelsEqual(t, "retained row", old, v.Image(), row)
		poll()
		v.Advance(16 * time.Millisecond)
	}
	if !q.flushOne() {
		t.Fatal("missing directory read")
	}
	v.Frame()
	if v.HasText("Deep") || len(s.browser.stack) != 2 {
		t.Fatal(v.Texts())
	}
}

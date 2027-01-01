package gui

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"flitkin/internal/api"
	"flitkin/internal/i18n"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

type folderService struct {
	*fakeService
	target string
	grants []api.FolderGrant
}

func (f *folderService) Folders(pin string) ([]api.FolderGrant, error) { return f.grants, nil }
func (f *folderService) GrantFolder(pin string, g api.FolderGrant) error {
	g.ID = "id"
	f.target = pin
	f.grants = append(f.grants, g)
	return nil
}
func (f *folderService) UpdateFolder(pin string, before, after api.FolderGrant) error {
	if pin != f.target || len(f.grants) != 1 || f.grants[0] != before {
		return fmt.Errorf("unexpected edit")
	}
	f.grants[0] = after
	return nil
}
func (f *folderService) RevokeFolder(pin, id string) error {
	if pin == f.target && id == "id" {
		f.grants = nil
	}
	return nil
}
func TestFolderDialog(t *testing.T) {
	s, v := dropPanel(t)
	backend := &folderService{fakeService: s.d.(*fakeService)}
	s.d = &browserService{folderService: backend}
	s.list[0].Policy = "auto"
	phone := s.list[0]
	s.openDialog = func(opts mygo.OpenDialogOptions) ([]string, error) {
		if !opts.Directory || opts.Multiple {
			t.Fatal("expected a single directory")
		}
		return []string{"/example/资料"}, nil
	}
	must(t, v.Click("打开共享文件夹"))
	must(t, v.Click("共享给此设备"))
	if s.folders.draft.Tail || len(backend.grants) != 0 {
		t.Fatal("granted without confirmation")
	}
	if s.folders.minutes != 60 {
		t.Error("new shares must default to one hour")
	}
	must(t, v.Click("1 小时"))
	must(t, v.Click("确认共享"))
	if backend.target != phone.Pin || len(backend.grants) != 1 || backend.grants[0].Name != "资料" ||
		backend.grants[0].Until < time.Now().Add(59*time.Minute).UnixMilli() {
		t.Fatal(backend.grants, v.Texts())
	}
	original := backend.grants[0]
	must(t, v.Click("管理全部共享"))
	must(t, v.Click("管理"))
	must(t, v.Click("有效期"))
	must(t, v.ChooseMenuItem("长期"))
	must(t, v.Click("保存更改"))
	original.Until = 0
	if backend.grants[0] != original {
		t.Fatal("duration change replaced grant or changed scope", backend.grants)
	}
	v.SetSize(420, 800)
	must(t, v.Click("管理"))
	must(t, v.Click("仅投递"))
	must(t, v.Click("取消"))
	if backend.grants[0] != original {
		t.Fatal("cancel changed grant")
	}
	must(t, v.Click("管理"))
	must(t, v.Click("暂停此文件夹"))
	if !backend.grants[0].Frozen || !v.HasText("已暂停") {
		t.Fatal(v.Texts())
	}
	must(t, v.Click("管理"))
	must(t, v.Click("允许添加"))
	must(t, v.Click("允许通过 Tailscale 访问"))
	must(t, v.Click("保存更改"))
	want := original
	want.Access, want.Tail, want.Frozen = api.AddFiles, true, true
	if backend.grants[0] != want {
		t.Fatal(backend.grants, v.Texts())
	}
	must(t, v.Click("管理"))
	must(t, v.Click("恢复此文件夹"))
	want.Frozen = false
	if backend.grants[0] != want || v.HasText("已暂停") {
		t.Fatal(backend.grants, v.Texts())
	}
	must(t, v.Click("管理"))
	must(t, v.Click("撤销共享"))
	if len(backend.grants) != 0 || !v.HasText("本机尚未共享文件夹") {
		t.Fatal(v.Texts())
	}
	must(t, v.Click("设备"))
	if s.folders != nil {
		t.Fatal("dialog still open")
	}
}

type workspaceService struct {
	*browserService
	byPin   map[string][]api.FolderGrant
	revoked string
	reads   []string
}

func (d *workspaceService) Folders(pin string) ([]api.FolderGrant, error) {
	d.reads = append(d.reads, pin)
	return slices.Clone(d.byPin[pin]), nil
}
func (d *workspaceService) RevokeFolder(pin, id string) error {
	d.revoked = pin
	d.byPin[pin] = slices.DeleteFunc(d.byPin[pin], func(g api.FolderGrant) bool { return g.ID == id })
	return nil
}
func workspacePanel(t *testing.T) (*panel, *ui.Tester, *workspaceService) {
	t.Helper()
	s, v := dropPanel(t)
	d := &workspaceService{browserService: &browserService{folderService: &folderService{fakeService: s.d.(*fakeService)}}, byPin: map[string][]api.FolderGrant{
		s.list[0].Pin: {{ID: "one", Name: "文档", Path: "/example/文档", Access: api.AddFiles}},
		s.list[1].Pin: {{ID: "two", Name: "收件箱", Path: "/example/收件箱", Access: api.DropOnly}},
	}}
	s.d = d
	return s, v, d
}

func TestFolderWorkspaceNavigation(t *testing.T) {
	for _, width := range []int{420, sidebarAt, splitAt, windowWidth} {
		t.Run(fmt.Sprint(width), func(t *testing.T) {
			s, v, d := workspacePanel(t)
			a, b := s.list[0], s.list[1]
			s.selected, s.picked = 1, true
			s.composer(b.Pin).text = "保留草稿"
			v.SetSize(width, 560)
			v.Frame()
			must(t, v.Click("打开共享文件夹"))
			if s.page != pageFolders || d.pin != b.Pin || v.HasText("收件箱") || v.HasText("文档") || !v.HasText("共享资料") {
				t.Fatal(v.Texts(), d.pin)
			}
			for _, label := range []string{"对方共享给我", "共享给此设备", "访问记录", "管理全部共享"} {
				r, ok := v.Find(label)
				if !ok || r.W <= 0 || r.X < 0 || r.X+r.W > float32(width) || r.Y+r.H > 560 {
					t.Fatal(label, r)
				}
			}
			must(t, v.Click("共享资料"))
			must(t, v.Click("下载 空.txt"))
			if d.batch.Kind != api.Download || len(d.batch.Items) != 1 || d.batch.Items[0].ID != "other" || d.pin != b.Pin {
				t.Fatal(d.batch)
			}
			label := a.Name + " · " + a.Pin[:12]
			if width >= splitAt {
				must(t, v.Click(label))
			} else {
				must(t, v.Click("切换共享设备"))
				must(t, v.ChooseMenuItem(label))
			}
			if d.pin != a.Pin || !v.HasText("共享资料") || v.HasText("收件箱") || v.HasText("空.txt") {
				t.Fatal(v.Texts(), d.pin)
			}
			must(t, v.Click("管理全部共享"))
			if !v.HasText("文档") || !v.HasText("收件箱") || v.HasText("共享资料") || s.browser != nil {
				t.Fatal(v.Texts())
			}
			must(t, v.Click("设备"))
			if s.selected != 1 || s.composer(b.Pin).text != "保留草稿" || s.grants != nil {
				t.Fatal("folder navigation changed send state or retained stale grants")
			}
			must(t, v.Click(i18n.Text("nav.folders")))
			if s.browser != nil || !v.HasText("所有位置") || !v.HasText("共享资料") || v.HasText("收件箱") {
				t.Fatal(v.Texts())
			}
		})
	}
}

func pendingFolderEntry(t *testing.T, width int) (*panel, *ui.Tester, func(), func()) {
	t.Helper()
	s, v, _ := workspacePanel(t)
	v.SetSize(width, 560)
	v.Frame()
	s.page = pageFolders
	s.pageChanged()
	s.folderPeers(v.Now())
	b := s.browser
	g := s.grants[b.peer.Pin]
	page, items := b.page, g.items
	b.page, b.status, b.listing, b.cancel = api.FolderPage{}, "正在读取…", true, func() {}
	g.items, g.loading = nil, true
	remote := func() { b.page, b.status, b.listing, b.cancel = page, "", false, nil }
	local := func() { g.items, g.loading = items, false }
	return s, v, remote, local
}

func TestFolderEntryPresentsFastRepliesTogether(t *testing.T) {
	for _, width := range []int{420, windowWidth} {
		for _, remoteFirst := range []bool{false, true} {
			t.Run(fmt.Sprintf("%d/remoteFirst=%t", width, remoteFirst), func(t *testing.T) {
				_, v, first, second := pendingFolderEntry(t, width)
				if !remoteFirst {
					first, second = second, first
				}
				checkPending := func() {
					t.Helper()
					v.Frame()
					if !v.HasText("已配对设备") || v.HasText("对方共享给我") || v.HasText("停止") {
						t.Fatal("flashed partial overview", v.Texts())
					}
				}
				checkPending()
				v.Advance(15 * time.Millisecond)
				first()
				checkPending()
				v.Advance(15 * time.Millisecond)
				second()
				v.Frame()
				if !v.HasText("共享资料") || !v.HasText("共享给此设备") || v.HasText("正在读取…") || !v.HasText("刷新") {
					t.Fatal("ready overview was delayed", v.Texts())
				}
			})
		}
	}
}

func TestSlowFolderEntryShowsProgress(t *testing.T) {
	_, v, remote, local := pendingFolderEntry(t, windowWidth)
	v.Frame()
	local()
	v.Frame()
	v.Advance(150 * time.Millisecond)
	if !v.HasText("停止") || !v.HasText("共享给此设备") || !v.HasText("正在读取…") {
		t.Fatal("slow listing hid local controls", v.Texts())
	}
	remote()
	v.Frame()
	if !v.HasText("共享资料") {
		t.Fatal(v.Texts())
	}
}

func TestAbandonedFolderEntry(t *testing.T) {
	s, v, remote, local := pendingFolderEntry(t, windowWidth)
	cancelled := false
	s.browser.cancel = func() { cancelled = true }
	v.Frame()
	v.SetClipboard("不得粘贴到上一页")
	v.Key(ui.Cmd, ui.KeyV)
	if s.hasComposerDraft(s.targetPin(s.selected)) {
		t.Fatal("previous page handled paste during navigation")
	}
	must(t, v.Click("设备"))
	remote()
	local()
	v.Advance(time.Second)
	v.Frame()
	if !cancelled || s.browser != nil || s.grants != nil || !v.HasText("已配对设备") {
		t.Fatal("abandoned entry restored by late replies", v.Texts())
	}
}

func TestFolderNavigationDetachesJob(t *testing.T) {
	s, _, _ := workspacePanel(t)
	cancelled := false
	s.browser = &remoteBrowser{batch: true, paths: []string{"file"}, cancel: func() { cancelled = true }}
	if s.folderLocked() {
		t.Fatal("cannot leave submitted job")
	}
	s.selectFolderPeer(device{})
	if cancelled || s.browser != nil {
		t.Fatal("navigation cancelled a background job")
	}
	s.browser = &remoteBrowser{listing: true, cancel: func() { cancelled = true }}
	s.selectFolderPeer(device{})
	if !cancelled {
		t.Fatal("directory request was not cancelled")
	}
}

func TestOfflineFolderGrants(t *testing.T) {
	s, v, d := workspacePanel(t)
	a, b := s.list[0], s.list[1]
	s.states[a.Pin] = presence{offline: true}
	s.picked = true
	s.offlineOpen = true
	v.SetSize(windowWidth, windowHeight)
	must(t, v.Click(i18n.Text("nav.folders")))
	if d.pin != b.Pin || v.HasText("文档") || !v.HasText("共享资料") || !s.center.locations[a.Pin].offline {
		t.Fatal(v.Texts(), d.pin)
	}
	must(t, v.Click("管理全部共享"))
	must(t, v.Click("管理"))
	if !v.HasText("/example/文档") || d.revoked != "" {
		t.Fatal(v.Texts())
	}
	s.list[0], s.list[1] = b, a
	must(t, v.Click("撤销共享"))
	if d.revoked != a.Pin || v.HasText("文档") || !v.HasText("收件箱") || d.pin != b.Pin {
		t.Fatal(d.revoked, v.Texts())
	}
	s.openDialog = func(mygo.OpenDialogOptions) ([]string, error) { return []string{"/example/照片"}, nil }
	must(t, v.Click("添加文件夹"))
	must(t, v.ChooseMenuItem(b.Name+" · "+b.Pin[:12]))
	if s.folders == nil || s.folders.phone.Pin != b.Pin || s.folders.draft.Name != "照片" || d.target != "" {
		t.Fatal(v.Texts())
	}
	must(t, v.Click("取消"))
	must(t, v.Click(a.Name+" · "+a.Pin[:12]))
	s.states[a.Pin] = presence{online: true}
	v.Frame()
	if d.pin != a.Pin || !v.HasText("共享资料") {
		t.Fatal(v.Texts())
	}
}

func TestFolderTrustAndExpiry(t *testing.T) {
	s, v, d := workspacePanel(t)
	a, b := s.list[0], s.list[1]
	s.list[1].Expires = time.Now().Add(time.Hour).UnixMilli()
	v.SetSize(windowWidth, windowHeight)
	must(t, v.Click(i18n.Text("nav.folders")))
	if !slices.Equal(d.reads, []string{a.Pin}) || v.HasText("收件箱") {
		t.Fatal(d.reads, v.Texts())
	}
	s.grants[a.Pin].items[0].Until = time.Now().Add(-time.Second).UnixMilli()
	v.Frame()
	if len(s.grants[a.Pin].items) != 0 {
		t.Fatal("expired grant still shown")
	}
	must(t, v.Click("共享资料"))
	s.list[0].Expires = s.list[1].Expires
	s.list[1] = b
	v.Frame()
	if s.browser != nil || v.HasText("一页.pdf") || !v.HasText("收件箱") || d.pin != a.Pin {
		t.Fatal("retargeted on trust change", v.Texts())
	}
	s.list[1].Expires = s.list[0].Expires
	v.Frame()
	if !v.HasText("尚无受信任设备") {
		t.Fatal(v.Texts())
	}
	must(t, v.Click("前往设备"))
	if _, ok := v.Find("打开共享文件夹"); ok {
		t.Fatal("temporary device has shortcut")
	}
}

func TestFolderLongDeviceList(t *testing.T) {
	s, v, d := workspacePanel(t)
	for i := range 20 {
		s.list = append(s.list, device{Name: "测试设备", Pin: fmt.Sprintf("%012d", i)})
	}
	for i := range 32 {
		d.byPin[s.list[1].Pin] = append(d.byPin[s.list[1].Pin], api.FolderGrant{ID: fmt.Sprint(i), Name: fmt.Sprintf("文件夹-%d", i)})
	}
	v.SetSize(splitAt, 560)
	must(t, v.Click(i18n.Text("nav.folders")))
	if r, ok := v.Find("管理全部共享"); !ok || r.Y+r.H > 560 {
		t.Fatal("local grants unreachable", r)
	}
	must(t, v.Click("管理全部共享"))
	v.Scroll(splitAt-75, 420, 0, 5000)
	if r, ok := v.Find("文件夹-31"); !ok || r.Y < 0 || r.Y+r.H > 560 {
		t.Fatal("last grant unreachable", r, v.Texts())
	}
}

func TestFolderPeerSwitchAvoidsLoadingFlash(t *testing.T) {
	s, v, _ := workspacePanel(t)
	a, b := s.list[0], s.list[1]
	v.SetSize(windowWidth, windowHeight)
	must(t, v.Click(i18n.Text("nav.folders")))
	if len(s.remoteRoots[a.Pin].Items) == 0 {
		t.Fatal("expected peer A root page to be cached")
	}
	must(t, v.Click(b.Name+" · "+b.Pin[:12]))
	if len(s.remoteRoots[b.Pin].Items) == 0 {
		t.Fatal("expected peer B root page to be cached")
	}
	s.selectFolderPeer(a)
	s.browser.listing = true
	s.browser.revalidating = true
	s.browser.cancel = func() {}
	v.Frame()
	if !v.HasText("共享资料") || v.HasText("正在读取…") {
		t.Fatalf("cached peer switch flashed loading state: %v", v.Texts())
	}
	s.browser.listing, s.browser.revalidating, s.browser.cancel = false, false, nil

	delete(s.remoteRoots, b.Pin)
	prev := s.browser
	cold := &remoteBrowser{peer: b, stack: []folderLocation{{title: i18n.Text("folder.title")}}, listing: true, status: "正在读取…", cancel: func() {}}
	s.browser = cold
	s.shownBrowser = prev
	s.showPeerAt = v.Now().Add(100 * time.Millisecond)
	v.Frame()
	if !v.HasText("共享资料") || v.HasText("正在读取…") {
		t.Fatalf("cold switch flashed loading before hold expired: %v", v.Texts())
	}
	v.Advance(120 * time.Millisecond)
	v.Frame()
	if !v.HasText("正在读取…") || !v.HasText("共享给此设备") {
		t.Fatalf("slow cold switch did not reveal loading state and share action: %v", v.Texts())
	}
}

func TestFolderOverviewToolbarAndSeparateManagement(t *testing.T) {
	for _, width := range []int{420, splitAt} {
		s, v, _ := workspacePanel(t)
		s.remoteTree = true
		v.SetSize(width, 560)
		must(t, v.Click("打开共享文件夹"))
		remote, ok := v.Find("对方共享给我")
		if !ok {
			t.Fatal(v.Texts())
		}
		var last ui.Rect
		for _, label := range []string{"搜索", "收藏夹", "刷新"} {
			r, ok := v.Find(label)
			if !ok || r.X < last.X+last.W || r.X+r.W > float32(width) || r.Y+r.H > remote.Y || last.W > 0 && r.Y != last.Y {
				t.Fatal("overview actions must share one toolbar", width, label, r, last)
			}
			last = r
		}
		if v.HasText("文档") || !v.HasText("访问记录") || !v.HasText("共享给此设备") || !v.HasText("共享资料") {
			t.Fatal("browsing should keep sharing actions but not list grants", v.Texts())
		}
		must(t, v.Click("管理全部共享"))
		if !v.HasText("文档") || !v.HasText("管理") || v.HasText("共享资料") {
			t.Fatal(v.Texts())
		}
	}
}

func TestVisibleGrantsFollowExternalChanges(t *testing.T) {
	s, v, d := workspacePanel(t)
	pin := s.list[0].Pin
	must(t, v.Click("打开共享文件夹"))
	must(t, v.Click("管理全部共享"))
	poll := folderPoll(s)
	poll()
	v.Advance(time.Second)
	before := cloneRGBA(v.Image())
	sibling := folderBounds(t, v, "收件箱")
	var q queuedAsyncTasks
	s.taskRunner = q.runner
	d.byPin[pin][0].Frozen = true
	poll()
	v.Advance(5 * time.Second)
	v.Advance(16 * time.Millisecond)
	assertRectPixelsEqual(t, "other peer", before, v.Image(), sibling)
	if !q.flushOne() {
		t.Fatal("no background grant refresh")
	}
	v.Frame()
	if !s.grants[pin].items[0].Frozen {
		t.Fatal("external pause missing")
	}
	must(t, v.Click("管理"))
	d.byPin[pin] = nil
	poll()
	v.Advance(5 * time.Second)
	q.flushOne()
	v.Frame()
	if len(s.grants[pin].items) != 0 || s.folders != nil || v.HasText("文档") {
		t.Fatal("external revocation left stale grant", v.Texts())
	}
}

func TestTailOnlyGrantNeedsExplicitConsent(t *testing.T) {
	s, v, _ := workspacePanel(t)
	p := s.list[0]
	p.Policy = "tail"
	s.list[0] = p
	s.folders = &folderDialog{phone: p, draft: api.FolderGrant{Name: "Test", Path: "/example/Test"}}
	v.Frame()
	if b, ok := v.AccessByRole(ui.RoleButton, i18n.Text("grant.confirm")); !ok || !b.Disabled || s.folders.draft.Tail {
		t.Fatal("invalid LAN grant can be submitted", v.Texts())
	}
	must(t, v.Click(i18n.Text("grant.allowTail")))
	if b, ok := v.AccessByRole(ui.RoleButton, i18n.Text("grant.confirm")); !ok || b.Disabled {
		t.Fatal("remote grant unavailable after consent")
	}
}

func TestGrantExpiryStopsEditing(t *testing.T) {
	s, v, d := workspacePanel(t)
	p := s.list[0]
	g := d.byPin[p.Pin][0]
	g.Until = v.Now().Add(time.Second).UnixMilli()
	s.folders = &folderDialog{phone: p, grant: g, draft: g}
	v.Frame()
	v.Advance(2 * time.Second)
	if !v.HasText("授权已过期") || v.HasText(i18n.Text("grant.pause")) || v.HasText(i18n.Text("action.saveChanges")) {
		t.Fatal("expired editor is still active", v.Texts())
	}
}

func TestGrantRefreshCannotRestoreOldEditorOrRemovedPeer(t *testing.T) {
	s, v, d := workspacePanel(t)
	p := s.list[0]
	must(t, v.Click("打开共享文件夹"))
	must(t, v.Click("管理全部共享"))
	must(t, v.Click("管理"))
	var late func()
	s.taskRunner = func(work func(func(func()))) {
		work(func(apply func()) { late = apply })
	}
	s.loadGrants([]device{p})
	s.taskRunner = nil
	d.byPin[p.Pin][0].Frozen = true
	s.loadGrants([]device{p})
	late()
	v.Frame()
	if !s.folders.grant.Frozen || !s.folders.draft.Frozen || !s.grants[p.Pin].items[0].Frozen {
		t.Fatal("an old read reverted the external change")
	}
	s.list = s.list[1:]
	v.Frame()
	if s.folders != nil {
		t.Fatal("removed peer still editable")
	}
}

func TestGrantConfirmationKeepsDraftVisibleDuringWrite(t *testing.T) {
	s, v, _ := workspacePanel(t)
	must(t, v.Click("打开共享文件夹"))
	s.folders = &folderDialog{phone: s.list[0], draft: api.FolderGrant{Name: "Design", Path: "/example/Design"}, minutes: 60}
	v.Frame()
	v.Advance(time.Second)
	before := cloneRGBA(v.Image())
	sibling := folderBounds(t, v, "/example/Design")
	var q queuedAsyncTasks
	s.taskRunner = q.runner
	must(t, v.Click("确认共享"))
	for _, delay := range []time.Duration{0, 16 * time.Millisecond} {
		v.Advance(delay)
		if b, ok := v.AccessByRole(ui.RoleButton, "确认共享"); !ok || !b.Disabled || !v.HasText("/example/Design") {
			t.Fatal("lost grant draft while waiting for daemon", v.Texts())
		}
		assertRectPixelsEqual(t, "draft", before, v.Image(), sibling)
	}
	if !q.flushOne() || s.folders != nil {
		t.Fatal("confirmation did not finish")
	}
}

func TestGrantExpiryRespectsExternalExtension(t *testing.T) {
	s, v, d := workspacePanel(t)
	p := s.list[0]
	d.byPin[p.Pin][0].Until = v.Now().Add(time.Second).UnixMilli()
	must(t, v.Click("打开共享文件夹"))
	must(t, v.Click("管理全部共享"))
	must(t, v.Click("管理"))
	v.Advance(2 * time.Second)
	if !v.HasText(i18n.Text("grant.ended")) {
		t.Fatal("expected local expiry", v.Texts())
	}
	d.byPin[p.Pin][0].Until = v.Now().Add(time.Hour).UnixMilli()
	v.Advance(5 * time.Second)
	v.Frame()
	if s.folders == nil || s.folders.grant != d.byPin[p.Pin][0] || v.HasText(i18n.Text("grant.ended")) {
		t.Fatal("editor missed extension made just before expiry", v.Texts())
	}
}

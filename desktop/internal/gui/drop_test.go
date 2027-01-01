package gui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"flitkin/internal/api"
	fileops "flitkin/internal/files"
	"flitkin/internal/i18n"
)

func dropPanel(t *testing.T) (*panel, *ui.Tester) {
	t.Helper()
	a := device{Name: "手机", Pin: strings.Repeat("a", 64)}
	b := device{Name: "手机", Pin: strings.Repeat("b", 64)}
	s := &panel{ctx: t.Context(), session: t.TempDir(), d: testBackend(t), list: []device{a, b},
		states: map[string]presence{a.Pin: {online: true}, b.Pin: {online: true}}}
	return s, ui.NewTester(s.view, 420, 560)
}

func dropInGutter(v *ui.Tester, paths ...string) bool {
	return v.DropFiles(gutter/2, 280, paths...)
}

func cardPoint(t *testing.T, v *ui.Tester, p device) (float32, float32) {
	t.Helper()
	r, ok := v.Find(p.Pin[:12])
	if !ok {
		t.Fatal(v.Texts())
	}
	return r.X + r.W/2, r.Y + r.H/2
}

func TestDropOnDevice(t *testing.T) {
	s, v := dropPanel(t)
	p := s.list[1]
	x, y := cardPoint(t, v, p)
	if !v.DragFiles(x, y) || !v.HasText("松开发送给 手机") {
		t.Fatal("missing card feedback", v.Texts())
	}
	v.DragFilesOut()
	if v.HasText("松开发送给 手机") || s.dragOrder != nil || s.selected != 0 {
		t.Fatal("hover changed selection or persisted after leaving")
	}
	paths := testShareFiles(t, "示例 1.txt", "2.txt")
	if !v.DropFiles(x, y, paths[0].path, paths[1].path) {
		t.Fatal("drop missed device")
	}
	v.Frame()
	if s.prompt != nil || s.selected != 1 || len(s.selectedDraft().files) != 2 || len(s.rows) != 1 || s.rows[0].Pin != p.Pin ||
		s.rows[0].Path != paths[0].path || s.rows[0].Status != failed {
		t.Fatal("wrong target, duplicate or missing attempt", v.Texts(), s.rows)
	}
}

func TestDropWhileDeviceGoesOffline(t *testing.T) {
	s, v := dropPanel(t)
	a := s.list[0]
	x, y := cardPoint(t, v, a)
	v.DragFiles(x, y)
	s.states[a.Pin] = presence{offline: true}
	v.Frame()
	if !v.HasText("松开暂存至 手机") {
		t.Fatal("the next phone moved under the pointer", v.Texts())
	}
	v.DropFiles(x, y, testShareFiles(t, "private.txt")[0].path)
	v.Frame()
	if s.selected != 0 || len(s.rows) != 0 || s.dragOrder != nil || !v.HasText("private.txt") {
		t.Fatal("offline drop escaped to another phone or disappeared", v.Texts())
	}
	if !v.HasText(i18n.Text("queue.offlineHint")) {
		t.Fatal("offline next step only available on hover", v.Texts())
	}
	s.states[a.Pin] = presence{online: true}
	v.Frame()
	if len(s.rows) != 0 || len(s.selectedDraft().files) != 1 {
		t.Fatal("reconnect sent the file automatically")
	}
	must(t, v.Click("选择"))
	if v.HasText("private.txt") || v.HasText("发送 1 个文件") || !v.HasText("暂存 1") {
		t.Fatal("selection moved the offline draft", v.Texts())
	}
	must(t, v.Click("选择"))
	must(t, v.Click("发送 1 个文件"))
	if len(s.rows) != 1 || s.rows[0].Pin != a.Pin || len(s.selectedDraft().files) != 1 {
		t.Fatal("lost the original recipient", v.Texts())
	}
}

func TestDropDuringReconnect(t *testing.T) {
	s, v := dropPanel(t)
	p := s.list[0]
	s.states[p.Pin] = presence{offline: true}
	s.offlineOpen = true
	v.Frame()
	retry, ok := v.Find(i18n.Text("device.reconnect"))
	x, y := retry.X+retry.W/2, retry.Y+retry.H/2
	if !ok || !v.DragFiles(x, y) || s.dragOrder == nil || s.dragOrder.stagePin != p.Pin {
		t.Fatal("drag over reconnect missed the device card")
	}
	s.states[p.Pin] = presence{online: true}
	v.Frame()
	v.DropFiles(x, y, testShareFiles(t, "one.txt")[0].path)
	if len(s.selectedDraft().files) != 1 || len(s.rows) != 0 || s.selected != 0 {
		t.Fatal("a reconnect turned staging into a send", v.Texts())
	}
}

func TestDropBehindDeviceCards(t *testing.T) {
	s, v := dropPanel(t)
	paths := testShareFiles(t, "示例 1.txt", "2.txt")
	other := testShareFiles(t, "2.txt")[0]
	if !dropInGutter(v, paths[0].path, paths[1].path, paths[0].path) || s.prompt != nil || len(s.selectedDraft().files) != 2 || !v.HasText("待发送") {
		t.Fatal("missing pending files", v.Texts())
	}
	x, y := cardPoint(t, v, s.list[0])
	if !v.DragFiles(x, y) || !v.HasText("松开暂存至 手机") || v.HasText("松开发送给") {
		t.Fatal("an existing draft must prevent direct send", v.Texts())
	}
	if !v.DropFiles(x, y, paths[1].path, other.path) || s.selected != 0 || len(s.selectedDraft().files) != 3 || len(s.rows) != 0 {
		t.Fatal("append did not preserve the pending files", v.Texts())
	}
	must(t, v.Click("传输记录"))
	must(t, v.Click("设备"))
	must(t, v.Click("移除"))
	if len(s.selectedDraft().files) != 2 || s.selectedDraft().files[0].Path != paths[1].path || s.selectedDraft().files[1].Path != other.path {
		t.Fatal("same-named files were confused", v.Texts())
	}
	must(t, v.Click("清空"))
	if len(s.selectedDraft().files) != 0 || !v.HasText("选择文件") || !fileops.Regular(paths[0].path) || !fileops.Regular(other.path) {
		t.Fatal("clearing must only remove references", v.Texts())
	}
}

func TestFirstSendGuide(t *testing.T) {
	for _, dark := range []bool{false, true} {
		var tasks queuedAsyncTasks
		s := &panel{ctx: t.Context(), d: testBackend(t), taskRunner: tasks.runner}
		v := ui.NewTester(s.view, splitAt, 560)
		v.SetDark(dark)
		v.Advance(400 * time.Millisecond)
		guide := i18n.Text("device.firstSend")
		drop, ok := v.Find("拖入文件或文件夹")
		nearby, found := v.AccessByRole(ui.RoleButton, "附近设备")
		if !ok || !found || !v.HasText(guide) {
			t.Fatal(v.Texts())
		}
		before := cloneRGBA(v.Image())
		path := testShareFiles(t, "first.txt")[0].path
		for _, file := range []string{path + ".missing", path} {
			if !v.DropFiles(drop.X, drop.Y, file) || !s.preparing {
				t.Fatal("drop did not queue scan")
			}
			s.applySnapshot(api.Snapshot{})
			v.Advance(16 * time.Millisecond)
			if !v.HasText(guide) {
				t.Fatal("guide disappeared during scan", v.Texts())
			}
			assertRectPixelsEqual(t, "nearby during scan", before, v.Image(), nearby.Bounds)
			for tasks.flushOne() {
			}
			s.applySnapshot(api.Snapshot{})
			v.Advance(16 * time.Millisecond)
			assertRectPixelsEqual(t, "nearby after scan", before, v.Image(), nearby.Bounds)
			if file != path && (!v.HasText(guide) || !s.draft("").result.failed || !v.HasText(s.draft("").result.label()) || s.hasPending(-1)) {
				t.Fatal("failed drop lost guidance", v.Texts())
			}
		}
		if v.HasText(guide) || !v.HasText("first.txt") || len(s.staged("")) != 1 || len(s.rows) != 0 {
			t.Fatal("expected only a local draft", v.Texts())
		}
	}
}

func TestStageBeforePairing(t *testing.T) {
	s := &panel{ctx: t.Context(), d: testBackend(t)}
	v := ui.NewTester(s.view, 420, 560)
	if !v.HasText(i18n.Text("device.firstSend")) {
		t.Fatal(v.Texts())
	}
	path := testShareFiles(t, "one.txt")[0].path
	if !v.DropFiles(210, 280, path) || !v.HasText("one.txt") || !v.HasText("添加设备") {
		t.Fatal("cannot stage without phones", v.Texts())
	}
	s.list = []device{{Pin: strings.Repeat("a", 64), Name: "A"}}
	s.states = map[string]presence{s.list[0].Pin: {offline: true}}
	v.Frame()
	must(t, v.Click("恢复草稿"))
	if send, ok := v.AccessByRole(ui.RoleButton, "发送 1 个文件"); !ok || !send.Disabled || len(s.selectedDraft().files) != 1 || len(s.rows) != 0 {
		t.Fatal("offline device enabled send or lost files", send, v.Texts())
	}
	s.states[s.list[0].Pin] = presence{online: true}
	v.Frame()
	if send, ok := v.AccessByRole(ui.RoleButton, "发送 1 个文件"); !ok || send.Disabled || len(s.selectedDraft().files) != 1 || len(s.rows) != 0 {
		t.Fatal("pairing lost files or kept send disabled", send, v.Texts())
	}
}

func TestPendingFilesRechecked(t *testing.T) {
	s, v := dropPanel(t)
	files := testShareFiles(t, "first.txt", "second.txt")
	dropInGutter(v, files[0].path, files[1].path)
	dropInGutter(v, files[1].path+".missing")
	if len(s.selectedDraft().files) != 2 || !v.HasText("第 1 项") {
		t.Fatal("bad drop changed the list", v.Texts())
	}
	must(t, os.WriteFile(files[1].path, []byte("changed"), 0600))
	must(t, v.Click("发送 2 个文件"))
	if !v.HasText("第 2 项已移动或更改") || len(s.selectedDraft().files) != 2 || len(s.rows) != 0 {
		t.Fatal("partially sent a changed batch", v.Texts())
	}
}

func TestPendingReceipts(t *testing.T) {
	s, v := dropPanel(t)
	files := testShareFiles(t, "ok.txt", "unknown.txt", "later.txt")
	dropInGutter(v, files[0].path, files[1].path, files[2].path)
	s.pendingResult(s.selectedDraft(), transfer{Status: confirmed})
	s.pendingResult(s.selectedDraft(), transfer{Status: stopped})
	s.pendingResult(s.selectedDraft(), transfer{Status: uncertain})
	v.Frame()
	if len(s.selectedDraft().files) != 2 || !v.HasText("未确认") || s.selectedDraft().files[0].Path != files[1].path {
		t.Fatal("incorrect receipt handling", v.Texts())
	}
	must(t, v.Click("发送 2 个文件"))
	if s.prompt == nil || !v.HasText("unknown.txt") {
		t.Fatal("missing duplicate warning", v.Texts())
	}
	must(t, v.Click("取消"))
	if len(s.rows) != 0 || len(s.selectedDraft().files) != 2 {
		t.Fatal("cancel discarded files")
	}
	s.sendFiles(s.list[0], []string{files[0].path})
	if len(s.selectedDraft().files) != 2 || !s.selectedDraft().files[0].Unconfirmed {
		t.Fatal("unrelated send modified pending files")
	}
}

func TestRejectMixedDrop(t *testing.T) {
	s, v := dropPanel(t)
	file := testShareFiles(t, "ok.txt")[0].path
	dir := filepath.Dir(file)
	hidden := filepath.Join(dir, ".secret")
	must(t, os.WriteFile(hidden, nil, 0600))
	bad := []string{hidden, filepath.Join(dir, "missing")}
	if os.Symlink(file, file+"-link") == nil {
		bad = append(bad, file+"-link")
	}
	for _, path := range bad {
		x, y := cardPoint(t, v, s.list[1])
		v.DropFiles(x, y, file, path)
		if !v.HasText("第 2 项") || len(s.rows) != 0 || s.prompt != nil {
			t.Fatal("partial or silent drop", v.Texts())
		}
	}
}

func TestDropGuardAndShare(t *testing.T) {
	s, v := dropPanel(t)
	file := testShareFiles(t, "ok.txt")[0].path
	x, y := cardPoint(t, v, s.list[0])
	s.sending = func() {}
	v.Frame()
	if v.DropFiles(x, y, file) || dropInGutter(v, file) {
		t.Fatal("accepted files while sending")
	}
	must(t, v.Click("临时分享"))
	if v.DropFiles(210, 280, file) {
		t.Fatal("accepted share while sending")
	}
	s.sending = nil
	v.Frame()
	if !v.DragFiles(210, 280) || !v.HasText("松开以生成二维码和链接") {
		t.Fatal(v.Texts())
	}
	v.DropFiles(210, 280, file, file+".missing")
	if !v.HasText("第 2 项") || s.share != nil {
		t.Fatal("invalid batch made a share", v.Texts())
	}
	must(t, v.Click("传输记录"))
	if v.DropFiles(210, 280, file) || len(s.rows) != 0 || s.prompt != nil {
		t.Fatal("history accepted drop")
	}
}

func TestInteropShareDrop(t *testing.T) {
	if os.Getenv("FLITKIN_INTEROP") != "1" {
		t.Skip("set FLITKIN_INTEROP=1 with a LAN address")
	}
	s, v := dropPanel(t)
	files := testShareFiles(t, "one.txt", "二.txt")
	must(t, v.Click("临时分享"))
	must(t, v.Click("领取时在这台电脑上确认"))
	if !v.DropFiles(210, 280, files[0].path, files[1].path) || s.share == nil {
		t.Fatal("share drop failed", s.shareError)
	}
	sh := s.share
	defer sh.stop()
	if !sh.confirm || len(sh.files) != 2 || sh.files[1].path != files[1].path || s.qr == nil {
		t.Fatal("wrong share options or files")
	}
	if v.DropFiles(210, 280, files[0].path) || s.share != sh {
		t.Fatal("replaced an active share")
	}
	must(t, v.Click("停止"))
	waitClosed(t, sh)
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestDirectDropChecksOnlyDestinationDraft(t *testing.T) {
	s, v := dropPanel(t)
	a, b := s.list[0], s.list[1]
	files := testShareFiles(t, "private.txt", "public.txt")
	s.stageDrop([]string{files[0].path}, 0, false)
	v.Frame()
	x, y := cardPoint(t, v, b)
	if !v.DragFiles(x, y) || !v.HasText("松开发送给 手机") || !v.DropFiles(x, y, files[1].path) {
		t.Fatal("another device's draft blocked direct drop", v.Texts())
	}
	v.Frame()
	if len(s.rows) != 1 || s.rows[0].Pin != b.Pin || s.rows[0].Path != files[1].path ||
		len(s.staged(a.Pin)) != 1 || len(s.staged(b.Pin)) != 1 || v.HasText("private.txt") {
		t.Fatal("direct send crossed drafts", v.Texts())
	}
}

func TestDragNamesActualTargetWithoutMovingDraft(t *testing.T) {
	defer i18n.SetLanguage(i18n.Language())
	for _, lang := range []i18n.Locale{i18n.Chinese, i18n.English} {
		i18n.SetLanguage(lang)
		s, v := dropPanel(t)
		var q queuedAsyncTasks
		s.taskRunner = q.runner
		s.list[0].Name, s.list[1].Name = "Pixel 10", "Studio PC"
		v.SetSize(windowWidth, windowHeight)
		v.SetDark(lang == i18n.English)
		v.Advance(time.Second)
		card, ok := v.AccessByRole(ui.RoleButton, i18n.Text("action.select"))
		if !ok {
			t.Fatal(v.Texts())
		}
		x, y := card.Bounds.X+20, card.Bounds.Y+20
		picker, _ := v.Find(i18n.Text("picker.files"))
		before := cloneRGBA(v.Image())
		direct, stage := "松开发送给 Studio PC", "松开添加到 Pixel 10 的待发送列表"
		if lang == i18n.English {
			direct, stage = "Drop to send to Studio PC", "Drop to queue for Pixel 10"
		}
		if !v.DragFiles(x, y) || !v.HasText(direct) || !v.HasText(i18n.Text("device.folderDrop")) || v.HasText(stage) || s.selected != 0 {
			t.Fatal("ambiguous card target", v.Texts())
		}
		assertRectPixelsEqual(t, "file picker during card drag", before, v.Image(), picker)
		if !v.DragFiles(picker.X, picker.Y) || !v.HasText(stage) || v.HasText(direct) || s.selected != 0 {
			t.Fatal("ambiguous workspace target", v.Texts())
		}
		if !v.DropFiles(picker.X, picker.Y, testShareFiles(t, "draft.pdf")[0].path) || !s.preparing {
			t.Fatal(v.Texts())
		}
		v.Advance(16 * time.Millisecond)
		for q.flushOne() {
		}
		v.Advance(16 * time.Millisecond)
		if !s.hasPending(0) || s.hasPending(1) || len(s.rows) != 0 {
			t.Fatal("draft misdirected")
		}
		send, ok := v.Find(i18n.Text("queue.send", 1))
		if !ok || !v.DragFiles(send.X, send.Y) || !v.HasText(stage) {
			t.Fatal(v.Texts())
		}
		if r, _ := v.Find(i18n.Text("queue.send", 1)); r != send {
			t.Fatal("drag moved send button", send, r)
		}
	}
}

func TestDuplicateTemporaryDropKeepsActionAndIDVisible(t *testing.T) {
	defer i18n.SetLanguage(i18n.Language())
	for _, lang := range []i18n.Locale{i18n.English, i18n.Chinese} {
		i18n.SetLanguage(lang)
		actions := []string{"Send files · Queue folders", "Queue only · Send manually"}
		if lang == i18n.Chinese {
			actions = []string{"普通文件直发 · 文件夹仅暂存", "仅暂存 · 需手动发送"}
		}
		for _, width := range []int{420, splitAt} {
			s, v := dropPanel(t)
			s.list[0].Name, s.list[1].Name = "Studio Laptop", "Studio Laptop"
			s.list[0].Expires = time.Now().Add(time.Hour).Unix()
			v.SetSize(width, 560)
			v.Advance(time.Second)
			p := s.list[0]
			name, _ := v.Find(p.Name)
			pin, _ := v.Find(p.Pin[:12])
			x, y := cardPoint(t, v, p)
			if !v.DragFiles(x, y) {
				t.Fatal("missing drag target")
			}
			for _, action := range actions {
				label, ok := v.Find(action)
				title, named := v.Find(p.Name)
				id, shown := v.Find(p.Pin[:12])
				if !ok || !shown || !named || title != name || id != pin || title.W < 100 || label.W < 168 || label.Y < id.Y+id.H {
					t.Fatalf("%s/%d: clipped or moving drop target: title %v, ID %v, action %v", lang, width, title, id, label)
				}
				s.states[p.Pin] = presence{offline: true}
				v.Frame()
			}
		}
	}
}

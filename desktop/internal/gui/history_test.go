package gui

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func TestHistoryNavigationAndProgress(t *testing.T) {
	s := panel{}
	view := ui.NewTester(s.view, 420, 560)
	if !view.HasText("添加设备") || view.HasText("全部") {
		t.Fatal("wrong default page")
	}
	must(t, view.Click("传输记录"))
	if !view.HasText("暂无传输记录") {
		t.Fatal(view.Texts())
	}
	must(t, view.Click("已接收"))
	if !view.HasText("暂无接收记录") {
		t.Fatal(view.Texts())
	}
	must(t, view.Click("已发送"))
	if !view.HasText("暂无发送记录") {
		t.Fatal(view.Texts())
	}
	must(t, view.Click("前往设备"))
	if !view.HasText("添加设备") {
		t.Fatal(view.Texts())
	}
	must(t, view.Click("传输记录"))
	s.active = &transfer{Direction: sent, Name: "demo.mov", Peer: "手机"}
	s.upload = sendProgress{sent: 42, total: 100, meter: speedMeter{sampled: time.Now(), ready: true, speed: 1200000}}
	cancelled := false
	s.sending = func() { cancelled = true }
	view.Frame()
	if !view.HasText("42%  ·  1.2 MB/s") || !view.HasText("demo.mov") {
		t.Fatal(view.Texts())
	}
	s.upload.sent = s.upload.total
	view.Frame()
	if !view.HasText("等待对方确认") || view.HasText("MB/s") || view.HasText("对方已接收") {
		t.Fatal("premature success")
	}
	must(t, view.Click("停止发送"))
	if !cancelled {
		t.Fatal("did not cancel")
	}
	must(t, view.Click("设备"))
	if view.HasText("全部") || !view.HasText("添加设备") {
		t.Fatal("did not return")
	}
}

func TestHistoryRowsAndActions(t *testing.T) {
	now := time.Now()
	pin := strings.Repeat("a", 64)
	dir := t.TempDir()
	path := filepath.Join(dir, "demo.mov")
	must(t, os.WriteFile(path, nil, 0600))
	s := panel{page: pageHistory, list: []device{{Pin: pin, Name: "手机"}}}
	s.rows = []transfer{
		{ID: "1", Direction: sent, Name: "demo.mov", Path: path, Pin: pin, Peer: "手机", Size: 34000000, At: now, Status: confirmed},
		{ID: "2", Direction: received, Name: "会议纪要.pdf", Path: filepath.Join(dir, "file.pdf"), Peer: "手机", Size: 2400000, At: now.AddDate(0, 0, -1)},
	}
	view := ui.NewTester(s.view, 420, 560)
	for _, label := range []string{"今天", "更早", "对方已接收", "发给 手机", "34 MB", "来自 手机", "2.4 MB"} {
		if !view.HasText(label) {
			t.Fatal(label, view.Texts())
		}
	}
	must(t, view.Click("⋯"))
	if !slices.Equal(view.Menu(), []string{"打开文件", revealLabel(), "删除记录", "再次发送"}) {
		t.Fatal(view.Menu())
	}
	must(t, os.Remove(path))
	must(t, view.ChooseMenuItem("再次发送"))
	if s.sending != nil || !view.HasText("⋯") || !view.HasText("文件已不在原位置") {
		t.Fatal(view.Texts())
	}
	must(t, view.Click("已接收"))
	if view.HasText("demo.mov") || view.HasText("今天") {
		t.Fatal(view.Texts())
	}
	s.list = nil
	must(t, view.Click("会议纪要.pdf"))
	must(t, view.Click("会议纪要.pdf"))
	if !view.HasText("文件已不在原位置") {
		t.Fatal("missing double-click check", view.Texts())
	}
	must(t, view.Click("已发送"))
	if view.HasText("会议纪要.pdf") || !view.HasText("demo.mov") {
		t.Fatal(view.Texts())
	}
	s.rows[0].Missing = false
	s.rows[0].Status = failed
	s.rows[0].Reason = "网络中断"
	view.Frame()
	must(t, view.Click("⋯"))
	if !view.HasText("网络中断") || slices.Contains(view.Menu(), "重试") {
		t.Fatal("allowed retry without original device")
	}
}

func TestMissingSourceAndRetry(t *testing.T) {
	p := device{Pin: strings.Repeat("b", 64)}
	path := filepath.Join(t.TempDir(), "test.txt")
	for _, tc := range []struct {
		status  string
		missing bool
		action  string
		enabled bool
	}{
		{confirmed, true, "再次发送", false}, {failed, true, "重试", false}, {failed, false, "重试", true},
	} {
		s := panel{page: pageHistory, list: []device{p}}
		s.rows = []transfer{{ID: "test", At: time.Now(), Name: "test.txt", Path: path, Status: tc.status, Direction: sent, Pin: p.Pin, Missing: tc.missing}}
		v := ui.NewTester(s.view, 420, 560)
		must(t, v.Click("⋯"))
		if tc.enabled {
			if !slices.Contains(v.Menu(), tc.action) {
				t.Fatal(v.Menu())
			}
		} else {
			for _, label := range []string{"打开文件", revealLabel(), tc.action} {
				if v.ChooseMenuItem(label) == nil {
					t.Fatal("missing file allowed", label)
				}
			}
		}
	}
}

func TestHistoryMultiSelect(t *testing.T) {
	d := testBackend(t)
	path := filepath.Join(t.TempDir(), "same.txt")
	must(t, os.WriteFile(path, []byte("keep"), 0600))
	s := panel{d: d, page: pageHistory}
	add := func(name string, dir direction) {
		r := transfer{At: time.Now(), Path: path, Name: name, Direction: dir, Pin: strings.Repeat("c", 64), Status: confirmed}
		must(t, d.saveTransfer(&r))
		s.addRecord(r)
	}
	add("first", sent)
	add("hidden", received)
	add("middle", sent)
	add("last", sent)
	v := ui.NewTester(s.view, 420, 560)
	must(t, v.Click("已发送"))
	must(t, v.Click("多选"))
	if !v.HasText("已选 0 条") || v.HasText("⋯") {
		t.Fatal(v.Texts())
	}
	must(t, v.Click("选择 first"))
	must(t, v.ClickWith(ui.Shift, "last"))
	if !v.HasText("已选 3 条") || s.selection[s.rows[2].ID] {
		t.Fatal(v.Texts(), s.selection)
	}
	must(t, v.Click("middle"))
	must(t, v.Click("删除记录"))
	if !v.HasText("删除这 2 条传输记录？") || !v.HasText("两端的文件都会保留") {
		t.Fatal(v.Texts())
	}
	must(t, v.Click("取消"))
	if !v.HasText("已选 2 条") || len(s.rows) != 4 {
		t.Fatal(v.Texts())
	}
	v.Key(0, ui.KeyDelete)
	if s.prompt == nil {
		t.Fatal("delete bypassed confirmation")
	}
	v.Key(0, ui.KeyEscape)
	if s.prompt != nil || len(s.selection) != 2 {
		t.Fatal("escape should dismiss only the confirmation")
	}
	v.Key(ui.Cmd, ui.KeyBackspace)
	if s.prompt == nil {
		t.Fatal("missing keyboard confirmation")
	}
	add("new", sent)
	must(t, v.Click("删除记录"))
	rows, err := d.History()
	must(t, err)
	contents, _ := os.ReadFile(path)
	if len(rows) != 3 || len(s.rows) != 3 || s.selection != nil || string(contents) != "keep" {
		t.Fatal(rows, v.Texts())
	}
	for _, r := range rows {
		if r.Name == "first" || r.Name == "last" {
			t.Fatal(rows)
		}
	}
}

func TestSelectionAcrossPagesAndNavigation(t *testing.T) {
	s := panel{page: pageHistory}
	for i := range pageSize + 2 {
		s.rows = append(s.rows, transfer{ID: fmt.Sprint(i), Direction: received, Name: fmt.Sprintf("demo-%02d", i), At: time.Now()})
	}
	s.rows = append(s.rows, transfer{ID: "other", Name: "other", Direction: sent})
	v := ui.NewTester(s.view, 420, 560)
	must(t, v.Click("已接收"))
	if !v.HasText("已接收 52 条") {
		t.Fatal(v.Texts())
	}
	checkBox := func(label string, checked, mixed bool) {
		t.Helper()
		box, ok := v.AccessByRole(ui.RoleCheckBox, label)
		if !ok || box.Checked != checked || box.Mixed != mixed {
			t.Fatalf("unexpected select-all state: %+v", box)
		}
		remove, ok := v.AccessByRole(ui.RoleButton, "删除记录")
		if !ok || remove.Disabled != (!checked && !mixed) {
			t.Fatalf("unexpected delete button state: %+v", remove)
		}
	}
	must(t, v.ClickWith(ui.Cmd, "demo-00"))
	if !v.HasText("已选 1 条") {
		t.Fatal(v.Texts())
	}
	checkBox("全选 52 条", false, true)
	must(t, v.Click("全选 52 条"))
	if len(s.selection) != 52 || s.selection["other"] {
		t.Fatal(s.selection)
	}
	checkBox("取消全选", true, false)
	must(t, v.Click("取消全选"))
	checkBox("全选 52 条", false, false)
	if len(s.selection) != 0 {
		t.Fatal(s.selection)
	}
	v.Key(ui.Cmd, ui.KeyA)
	if len(s.selection) != 52 {
		t.Fatal(s.selection)
	}
	s.rows = s.rows[1:]
	s.addRecord(transfer{ID: "new", Name: "new", Direction: received, At: time.Now()})
	s.reconcileSelection()
	if len(s.selection) != 51 || s.selection["new"] || s.selection["0"] {
		t.Fatal(s.selection)
	}
	v.Key(0, ui.KeyEscape)
	if s.selection != nil {
		t.Fatal("escape did not exit selection")
	}
	must(t, v.Click("多选"))
	must(t, v.Click("new"))
	must(t, v.Click("已发送"))
	if s.selection != nil {
		t.Fatal("stale selection after filter change")
	}
	must(t, v.Click("多选"))
	must(t, v.Click("other"))
	must(t, v.Click("设备"))
	if s.selection != nil {
		t.Fatal("stale selection after navigation")
	}
}

func TestBatchDeletePartialFailure(t *testing.T) {
	s := panel{page: pageHistory, d: testBackend(t)}
	s.addRecord(transfer{Name: "unsaved", Unsaved: true})
	s.addRecord(transfer{ID: "invalid", Name: "invalid"})
	s.selectAll()
	v := ui.NewTester(s.view, 420, 560)
	must(t, v.Click("删除记录"))
	must(t, v.Click("删除记录"))
	if len(s.rows) != 1 || len(s.selection) != 1 || !s.selection["invalid"] || s.writeWarning || !v.HasText("1 条记录删除失败") {
		t.Fatal(v.Texts(), s.selection)
	}
}

func TestHistoryDeviceFilter(t *testing.T) {
	a, b := strings.Repeat("a", 64), strings.Repeat("b", 64)
	s := panel{page: pageHistory}
	s.rows = []transfer{
		{ID: "1", Name: "a-new", Peer: "手机", Pin: a, Direction: sent},
		{ID: "2", Name: "b-new", Peer: "手机", Pin: b, Direction: received},
		{ID: "3", Name: "a-old", Peer: "改名前", Pin: a, Direction: received},
		{ID: "4", Name: "legacy", Peer: "旧手机", Direction: received},
	}
	s.active = &transfer{Direction: sent, Name: "running", Peer: "手机", Pin: a}
	s.limit = pageSize * 2
	v := ui.NewTester(s.view, 420, 560)
	must(t, v.Click("已发送"))
	v.Key(ui.Cmd, ui.KeyA)
	must(t, v.Click("全部设备"))
	if !slices.Equal(v.Menu(), []string{"全部设备", "手机 · aaaaaaaa", "手机 · bbbbbbbb", "旧手机"}) {
		t.Fatal(v.Menu())
	}
	must(t, v.ChooseMenuItem("手机 · bbbbbbbb"))
	if s.selection != nil || v.HasText("running") || !v.HasText("暂无发送记录") {
		t.Fatal(v.Texts())
	}
	must(t, v.Click("查看全部设备"))
	if !v.HasText("running") || !v.HasText("a-new") {
		t.Fatal(v.Texts())
	}
	must(t, v.Click("全部"))
	s.limit = pageSize * 2
	must(t, v.Click("筛选设备"))
	must(t, v.ChooseMenuItem("手机 · aaaaaaaa"))
	if s.limit != pageSize || !v.HasText("a-new") || !v.HasText("a-old") || v.HasText("b-new") || v.HasText("legacy") {
		t.Fatal(v.Texts())
	}
	v.Key(ui.Cmd, ui.KeyA)
	if len(s.selection) != 2 || !s.selection["1"] || !s.selection["3"] {
		t.Fatal(s.selection)
	}
	must(t, v.Click("已接收"))
	v.Key(ui.Cmd, ui.KeyA)
	if len(s.selection) != 1 || !s.selection["3"] {
		t.Fatal(s.selection)
	}
	must(t, v.Click("筛选设备"))
	must(t, v.ChooseMenuItem("旧手机"))
	if !v.HasText("legacy") || v.HasText("a-old") || s.selection != nil {
		t.Fatal(v.Texts())
	}
}

func TestDeviceFilterLimitsBatchDeletionAcrossPages(t *testing.T) {
	d := testBackend(t)
	s := panel{page: pageHistory, d: d}
	for i := range pageSize + 2 {
		r := transfer{Direction: received, Name: "photo.jpg", Path: filepath.Join(d.dir, "photo.jpg"), At: time.Now(), Peer: "手机", Pin: strings.Repeat("a", 64)}
		if i == 0 {
			r.Pin = strings.Repeat("b", 64)
		}
		must(t, d.saveTransfer(&r))
		s.addRecord(r)
	}
	v := ui.NewTester(s.view, 420, 560)
	must(t, v.Click("全部设备"))
	must(t, v.ChooseMenuItem("手机 · aaaaaaaa"))
	v.Key(ui.Cmd, ui.KeyA)
	if len(s.selection) != pageSize+1 {
		t.Fatal(s.selection)
	}
	must(t, v.Click("删除记录"))
	must(t, v.Click("删除记录"))
	rows, err := d.History()
	must(t, err)
	if len(rows) != 1 || rows[0].Pin != strings.Repeat("b", 64) || !v.HasText("查看全部设备") {
		t.Fatal(rows, v.Texts())
	}
	if cap(s.rows) > pageSize {
		t.Errorf("one remaining record retained storage for %d", cap(s.rows))
	}
	if s.historyScroll != nil && s.historyScroll.Key != nil {
		t.Error("empty device list retained the old row keys")
	}
	must(t, v.Click("查看全部设备"))
	if !v.HasText("photo.jpg") {
		t.Fatal(v.Texts())
	}
}

func TestRefreshHistory(t *testing.T) {
	d := testBackend(t)
	now := time.Now()
	path := filepath.Join(t.TempDir(), "demo.txt")
	must(t, os.WriteFile(path, nil, 0600))
	for i := range 8 {
		r := transfer{Path: path, At: now.Add(time.Duration(i) * time.Second), ElapsedMillis: int64(i * 1000)}
		must(t, d.saveTransfer(&r))
	}
	h := panel{historyPanel: historyPanel{limit: pageSize}}
	h.refresh(t.Context(), d)
	if len(h.rows) != 8 || h.rows[0].Missing || !h.rows[0].At.Equal(now.Add(7*time.Second)) {
		t.Fatal("lost, unsorted or missing file")
	}
	if h.rows[0].ElapsedMillis != 7000 || h.rows[7].ElapsedMillis != 0 {
		t.Fatal("lost duration or invented a duration for an older record")
	}
	h.addRecord(h.rows[0])
	if len(h.rows) != 8 {
		t.Fatal("duplicate after simultaneous refresh")
	}
	must(t, os.Rename(path, path+".moved"))
	h.refreshAt = now
	h.refresh(t.Context(), d)
	if !h.rows[0].Missing || len(h.rows) != 8 {
		t.Fatal("lost record after move")
	}
}

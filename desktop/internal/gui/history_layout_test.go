package gui

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	fileops "flitkin/internal/files"
	"flitkin/internal/i18n"
)

func TestHistoryCompactLayout(t *testing.T) {
	s := panel{page: pageHistory}
	now := time.Now()
	s.rows = []transfer{
		{ID: "1", Direction: sent, Status: confirmed, Name: "海边旅行照片与视频备份_2026-12-17_日落原片 (1).zip", Peer: strings.Repeat("测试手机", 10), At: now},
		{ID: "2", Direction: received, Name: "会议纪要.pdf", At: now},
		{ID: "3", Direction: sent, Status: failed, Reason: "连接中断，请检查网络和手机转发", Name: "项目素材.mov", At: now},
		{ID: "4", Direction: received, Name: "已归档照片.jpg", Missing: true, At: now},
		{ID: "5", Direction: sent, Status: uncertain, Reason: "未收到有效的保存回执，请先检查手机接收目录，以免重复发送", Name: "待发送.zip", Path: "staged.zip", Temporary: true, At: now.AddDate(0, 0, -1)},
	}
	s.selectedDraft().files = []fileops.PendingFile{{Path: "staged.zip"}}
	v := ui.NewTester(s.view, 420, 560)
	bounds := func(label string) ui.Rect {
		t.Helper()
		r, ok := v.Find(label)
		if !ok || r.W <= 0 || r.X < 0 || r.X+r.W > 420 || r.Y+r.H > 560 {
			t.Fatalf("%q outside minimum window: %+v", label, r)
		}
		return r
	}
	status := bounds("对方已接收")
	show := bounds(revealLabel() + "：" + s.rows[0].Name)
	more := bounds("更多操作：" + s.rows[0].Name)
	if status.W < 60 || status.X+status.W > show.X || show.X+show.W > more.X || bounds("发送失败").X != status.X || bounds("未确认送达").X != status.X {
		t.Fatalf("overlapping or displaced columns: %v %v %v", status, show, more)
	}
	for _, r := range s.rows {
		title := bounds(r.Name)
		if title.W < 180 || title.X+title.W > status.X || bounds("更多操作："+r.Name).X != more.X {
			t.Fatalf("%q title or actions moved: %v", r.Name, title)
		}
		label := revealLabel() + "：" + r.Name
		a, ok := v.AccessByRole(ui.RoleButton, label)
		if r.Missing || r.Temporary {
			if ok {
				t.Fatalf("inaccessible file has reveal target: %s", label)
			}
		} else if !ok || a.Bounds.X != show.X || !a.Focusable || a.Description != revealLabel() {
			t.Fatalf("bad reveal control: %+v", a)
		}
		if r.Reason != "" && bounds(r.Reason).Y <= title.Y {
			t.Fatal("missing inline explanation")
		}
	}
	bounds("文件已不在原位置")
	bounds("临时 ZIP · 保留在待发送列表中")
	before := bytes.Clone(v.Image().Pix)
	// Keep the same icon so only the extension can change the pixels.
	s.rows[0].Name = strings.TrimSuffix(s.rows[0].Name, "zip") + "rar"
	v.Frame()
	if bytes.Equal(before, v.Image().Pix) {
		t.Fatal("long file extension was lost")
	}
	s.selectedDraft().files = nil
	v.SetDark(true)
	v.Frame()
	bounds("临时 ZIP · 无法从记录重试")
	if bounds("更多操作："+s.rows[0].Name).X != more.X {
		t.Fatal("theme change shifted action columns")
	}
}

type recordingShell struct{ opened, shown []string }

func (s *recordingShell) ShowItemInFolder(path string) { s.shown = append(s.shown, path) }

func (s *recordingShell) OpenPath(path string) error { s.opened = append(s.opened, path); return nil }

func TestHistoryActionsDoNotOverlap(t *testing.T) {
	shell := new(recordingShell)
	s := panel{page: pageHistory}
	s.shell = shell
	dir := t.TempDir()
	for _, name := range []string{"会议纪要.pdf", "项目素材.mov", "临时.zip"} {
		path := filepath.Join(dir, name)
		must(t, os.WriteFile(path, nil, 0600))
		s.rows = append(s.rows, transfer{ID: name, Name: name, Path: path, Direction: sent, Status: confirmed, At: time.Now()})
	}
	a, b, z := &s.rows[0], &s.rows[1], &s.rows[2]
	a.Direction = received
	z.Temporary = true
	v := ui.NewTester(s.view, 420, 560)
	must(t, v.Click(revealLabel()+"："+a.Name))
	if !slices.Equal(shell.shown, []string{a.Path}) || len(shell.opened) != 0 || len(v.Menu()) != 0 {
		t.Fatal(shell, v.Menu())
	}
	must(t, v.Click("更多操作："+b.Name))
	must(t, v.ChooseMenuItem(revealLabel()))
	must(t, v.Click(a.Name))
	must(t, v.Click(a.Name))
	if !slices.Equal(shell.shown, []string{a.Path, b.Path}) || !slices.Equal(shell.opened, []string{a.Path}) {
		t.Fatal(shell)
	}
	must(t, v.Click("更多操作："+z.Name))
	if !v.HasText("临时 ZIP 已清理") || v.ChooseMenuItem(revealLabel()) == nil || v.ChooseMenuItem("打开文件") == nil || slices.Contains(v.Menu(), "再次发送") {
		t.Fatal("temporary ZIP offered a file action")
	}
	v.CloseMenu()
	must(t, os.Remove(b.Path))
	must(t, v.Click(revealLabel()+"："+b.Name))
	if !b.Missing || v.HasText(revealLabel()+"："+b.Name) {
		t.Fatal("stale reveal target")
	}
	must(t, v.Click("多选"))
	must(t, v.Click(a.Name))
	if !s.selection[a.ID] || v.HasText(revealLabel()) || v.HasText("更多操作") || len(shell.shown) != 2 || len(shell.opened) != 1 {
		t.Fatal(shell, v.Texts())
	}
}

func TestHistoryWideLayoutAndFilters(t *testing.T) {
	s := panel{page: pageHistory}
	s.rows = []transfer{
		{ID: "first", Direction: sent, Status: confirmed, Name: strings.Repeat("项目资料", 10) + ".zip", Peer: "手机", Pin: "phone", Size: 34000000, At: time.Now()},
		{ID: "second", Direction: received, Name: "会议纪要.pdf", Peer: "电脑", Pin: "laptop", At: time.Now()},
		{ID: "third", Direction: received, Name: "报告.pdf", Peer: "手机", Pin: "phone", At: time.Now()},
	}
	v := ui.NewTester(s.view, 920, 560)
	for _, width := range []int{920, 1080, 1440} {
		v.SetSize(width, 560)
		find := func(label string) ui.Rect {
			t.Helper()
			r, ok := v.Find(label)
			if !ok || r.W <= 0 || r.X < 0 || r.X+r.W > float32(width) || r.Y+r.H > 560 {
				t.Fatal(label, r)
			}
			return r
		}
		filter, name, size, status, show := find("筛选设备：手机"), find(s.rows[0].Name), find("34 MB"), find("对方已接收"), find(revealLabel()+"："+s.rows[0].Name)
		if filter.X < sidebarWidth || filter.X+filter.W >= name.X || name.X+name.W > size.X || size.X+size.W > status.X || status.X+status.W > show.X {
			t.Fatal("history columns overlap", filter, name, size, status, show)
		}
	}
	must(t, v.Click("筛选设备：手机"))
	must(t, v.Click("已发送"))
	if v.HasText("会议纪要.pdf") || v.HasText("报告.pdf") || !v.HasText(s.rows[0].Name) {
		t.Fatal("device and direction filters failed", v.Texts())
	}
	v.Key(0, ui.KeyDown)
	if s.filter != 2 || !v.HasText("报告.pdf") || v.HasText(s.rows[0].Name) {
		t.Fatal("direction keyboard navigation failed", v.Texts())
	}
	must(t, v.Click("多选"))
	must(t, v.Click("全选 1 条"))
	for _, width := range []int{420, 1080} {
		v.SetSize(width, 560)
		if !v.HasText("已选 1 条") || !s.selection["third"] || s.deviceFilter.key != "phone" || s.filter != 2 {
			t.Fatal("lost filters or selection on resize", v.Texts())
		}
	}
	must(t, v.Click("完成"))
	if s.selection != nil || !v.HasText("已接收 1 条") {
		t.Fatal("finishing selection should keep the filtered history", v.Texts())
	}
	must(t, v.Click("更多操作：报告.pdf"))
	if !slices.Contains(v.Menu(), "打开文件") {
		t.Fatal(v.Menu())
	}
	v.CloseMenu()
}

func TestHistorySelectionLabelsFit(t *testing.T) {
	defer i18n.SetLanguage(i18n.Language())
	for _, lang := range []i18n.Locale{i18n.Chinese, i18n.English} {
		i18n.SetLanguage(lang)
		for _, width := range []int{420, splitAt, windowWidth} {
			s := navigationPanel(3)
			s.page = pageHistory
			selectLabel, doneLabel := i18n.Text("history.select"), i18n.Text("action.done")
			var needed float32
			v := ui.NewTester(func(c *ui.Context) {
				s.view(c)
				needed = max(labelWidth(c, selectLabel, bodySize, 500), labelWidth(c, doneLabel, bodySize, 500))
			}, width, 560)
			for _, scale := range []float32{1, 1.25, 2} {
				v.SetScale(scale)
				var slot ui.Rect
				for _, label := range []string{selectLabel, doneLabel} {
					btn, ok := v.AccessByRole(ui.RoleButton, label)
					r := btn.Bounds
					available := r.W - 2*(spaceS+1) - toolIconSize - toolIconGap
					if !ok || available < needed || r.X+r.W > float32(width) || label == doneLabel && r != slot {
						t.Fatalf("%q at %d scale %g: label space %g, need %g, button %v, select slot %v", label, width, scale, available, needed, r, slot)
					}
					slot = r
					must(t, v.Click(label))
				}
			}
		}
	}
}

func TestHistoryToolbarStaysAboveScrollingRows(t *testing.T) {
	s := panel{page: pageHistory}
	for i := range 20 {
		name := fmt.Sprintf("file-%d.pdf", i)
		s.rows = append(s.rows, transfer{ID: name, Name: name, Direction: received})
	}
	v := ui.NewTester(s.view, windowWidth, windowHeight)
	must(t, v.Click("多选"))
	before, ok := v.Find("完成")
	row, found := v.Find(s.rows[0].Name)
	if !ok || !found || before.Y < 0 || before.Y+before.H > headerHeight || before.Y+before.H >= row.Y {
		t.Fatal("toolbar should sit in the header above the list", before, row)
	}
	if direction, ok := v.Find("传输方向"); !ok || direction.Y <= headerHeight {
		t.Fatal("direction filter should sit cleanly below the pane header", direction, before)
	}
	v.Scroll(row.X+10, row.Y+10, 0, 240)
	if after, ok := v.Find("完成"); !ok || after != before {
		t.Fatal("scroll moved the toolbar", before, after)
	}
	if first, ok := v.AccessByRole(ui.RoleCheckBox, "选择 "+s.rows[0].Name); ok && !first.Offscreen {
		t.Fatal("first row did not scroll away", first)
	}
	must(t, v.Click("全选 20 条"))
	must(t, v.Click("完成"))
	if s.selection != nil || !v.HasText("全部 20 条") {
		t.Fatal("could not finish selection after scrolling", v.Texts())
	}
}

func TestHistoryDeviceRowsScopeAndTotals(t *testing.T) {
	s := navigationPanel(pageSize + 3)
	s.page, s.limit = pageHistory, pageSize
	s.rows[0].Pin, s.rows[0].Peer = "oldphone", "测试手机"
	s.rows[1].Direction = received
	options := s.deviceOptions()
	if len(options) != 3 || options[0].count != len(s.rows) || options[1].count != 1 ||
		options[2].count != pageSize+2 || options[2].last != s.rows[1].At {
		t.Fatal("device counts or latest times only covered part of the history", options)
	}
	v := ui.NewTester(s.view, windowWidth, windowHeight)
	must(t, v.Click("筛选设备：测试手机 · phone"))
	must(t, v.Click("已发送"))
	v.Key(ui.Cmd, ui.KeyA)
	if len(s.selection) != pageSize+1 || s.selection[s.rows[0].ID] || s.selection[s.rows[1].ID] {
		t.Fatal("device and direction were not combined", s.selection)
	}
	must(t, v.Click("筛选设备：测试手机 · oldphone"))
	if s.selection != nil || s.filter != 1 || !v.HasText(s.rows[0].Name) || v.HasText(s.rows[2].Name) {
		t.Fatal("selection leaked between devices", v.Texts())
	}
	must(t, v.Click("全部设备"))
	if s.deviceFilter.key != "" || !v.HasText(s.rows[2].Name) {
		t.Fatal(v.Texts())
	}
}

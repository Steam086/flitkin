package gui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"flitkin/internal/i18n"
	"github.com/egoist/mygo/ui"
)

func TestRemovePairAndHistoryInWindow(t *testing.T) {
	d := testBackend(t)
	p := device{Pin: strings.Repeat("c", 64), Name: "手机"}
	d.list = append(d.list, p)
	other := device{Pin: strings.Repeat("d", 64), Name: "另一台"}
	d.list = append(d.list, other)

	s := panel{d: d, list: []device{p, other}}
	v := ui.NewTester(s.view, 420, 560)
	chooseDeviceAction(t, v, "解除配对")
	must(t, v.Click("取消"))
	if len(s.list) != 2 || len(d.list) != 2 {
		t.Fatal("cancel removed pair")
	}
	chooseDeviceAction(t, v, "解除配对")
	must(t, v.Click("解除配对"))
	list := d.list
	if len(list) != 1 || list[0] != other || len(s.list) != 1 {
		t.Fatal("wrong device removed")
	}
	path := filepath.Join(t.TempDir(), "keep.txt")
	must(t, os.WriteFile(path, []byte("keep"), 0600))
	must(t, v.Click("传输记录"))
	for _, direction := range []direction{received, sent} {
		r := transfer{Direction: direction, Name: "keep.txt", Path: path, At: time.Now(), Pin: p.Pin, Peer: p.Name}
		must(t, d.saveTransfer(&r))
		s.addRecord(r)
		v.Frame()
		must(t, v.Click("⋯"))
		must(t, v.ChooseMenuItem("删除记录"))
		must(t, v.Click("取消"))
		if len(s.rows) != 1 {
			t.Fatal("cancel removed history")
		}
		must(t, v.Click("⋯"))
		must(t, v.ChooseMenuItem("删除记录"))
		must(t, v.Click("删除记录"))
		rows, err := d.History()
		must(t, err)
		body, _ := os.ReadFile(path)
		if len(rows) != 0 || len(s.rows) != 0 || string(body) != "keep" {
			t.Fatal("unsafe deletion")
		}
	}
}

func TestOfflineSectionAndStableSelection(t *testing.T) {
	a := device{Name: "离线手机", Pin: strings.Repeat("a", 64)}
	b := device{Name: "在线手机", Pin: strings.Repeat("b", 64)}
	online := presence{text: "在线", online: true, at: time.Now()}
	offline := presence{text: i18n.Wire("status.retryIn", "5s"), offline: true}
	s := panel{ctx: t.Context(), list: []device{a, b}, states: map[string]presence{a.Pin: offline, b.Pin: online}}
	v := ui.NewTester(s.view, 420, 560)
	if !v.HasText("离线设备") || !v.HasText("展开") || v.HasText(a.Name) || s.list[s.selected] != b {
		t.Fatal("offline phone shown ahead of online destination", v.Texts())
	}
	must(t, v.Click("展开"))
	must(t, v.Click("选择"))
	if s.list[s.selected] != a || !v.HasText("重新连接") {
		t.Fatal(v.Texts())
	}
	s.states[a.Pin], s.states[b.Pin] = online, offline
	v.Frame()
	if s.list[s.selected] != a {
		t.Fatal("selection changed while reordering")
	}
	s.states[a.Pin] = offline
	v.Frame()
	if !v.HasText(a.Name) || !v.HasText(b.Name) || !v.HasText("收起") {
		t.Fatal("all offline should expand", v.Texts())
	}
	must(t, v.Click("收起"))
	if !dropInGutter(v, testShareFiles(t, "pending.txt")[0].path) || !v.HasText("pending.txt") {
		t.Fatal("cannot stage files with the offline list collapsed", v.Texts())
	}
	if v.HasText("上线后发送") || v.HasText("发送 1 个文件") || v.HasText(a.Name) {
		t.Fatal("hidden target still actionable", v.Texts())
	}
	s.states[b.Pin] = online
	s.sending = func() {}
	s.selected = 0
	v.Frame()
	if s.list[s.selected] != a || !v.HasText("停止发送") {
		t.Fatal("retargeted active transfer")
	}
}

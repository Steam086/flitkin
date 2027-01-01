package gui

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func TestSwitchPhone(t *testing.T) {
	s := panel{list: []device{{Pin: "11111111", Name: "Phone A"}, {Pin: "22222222", Name: "Phone B"}}, states: map[string]presence{"11111111": {text: "在线 · IPv6", online: true, at: time.Now()}}, listNote: info("service.delivered", "示例.txt")}
	view := ui.NewTester(s.view, 420, 560)
	if !view.HasText("选择文件") || !view.HasText("对方已接收  ·  示例.txt") {
		t.Fatal("missing file controls")
	}
	must(t, view.Click("选择"))
	if s.selected != 1 || !view.HasText("连接中") || view.HasText("重新连接") || view.HasText("对方已接收  ·  示例.txt") {
		t.Fatal("device state mixed")
	}
	s.states[s.list[1].Pin] = presence{lost: time.Now().Add(-time.Minute)}
	view.Frame()
	if !view.HasText("未连接") || !view.HasText("重新连接") {
		t.Fatal("missing reconnect after disconnection", view.Texts())
	}
}

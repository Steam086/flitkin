package gui

import (
	"context"
	"fmt"
	"os"
	"testing"

	"github.com/egoist/mygo/ui"

	"flitkin/internal/api"
	fileops "flitkin/internal/files"
)

func TestStopWaitingLeavesPendingUntouched(t *testing.T) {
	s, v := dropPanel(t)
	p := s.list[0]
	s.states[p.Pin] = presence{offline: true}
	s.picked, s.offlineOpen = true, true
	file := testShareFiles(t, "pending.txt")[0]
	info, _ := os.Stat(file.path)
	s.selectedDraft().files = []fileops.PendingFile{{Path: file.path, Info: info}}
	v.Frame()
	if send, ok := v.AccessByRole(ui.RoleButton, "发送 1 个文件"); !ok || !send.Disabled {
		t.Fatal("offline file send must be disabled", send, v.Texts())
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	s.ctx = ctx
	s.startPending(p, s.selectedDraft())
	v.Frame()
	if len(s.selectedDraft().files) != 1 || s.selectedDraft().files[0].Path != file.path || len(s.rows) != 0 || s.sending != nil || !v.HasText("已停止") {
		t.Fatal("cancel altered the batch", v.Texts())
	}
}

type reconnectService struct {
	api.Service
	pin string
	err error
}

func (d *reconnectService) Reconnect(pin string) error {
	d.pin = pin
	return d.err
}

func TestWaitingDoesNotLockDeviceNavigation(t *testing.T) {
	for _, width := range []int{420, 927} {
		t.Run(fmt.Sprint(width), func(t *testing.T) {
			s, v := dropPanel(t)
			d := &reconnectService{Service: s.d}
			s.d = d
			p, other := s.list[0], s.list[1]
			s.states[p.Pin] = presence{offline: true}
			s.picked, s.offlineOpen = true, true
			path := testShareFiles(t, "pending.txt")[0].path
			s.stageDrop([]string{path}, 0, false)
			stops := 0
			s.sending = func() { stops++ }
			s.sendSource = sourceFiles
			s.updateSend(api.Job{Target: p, Waiting: true, Count: 1}, "")
			v.SetSize(width, 560)
			v.Frame()
			check := func() {
				t.Helper()
				stop, ok := v.Find("停止发送")
				if !ok || stop.X+stop.W > float32(width) || stop.Y+stop.H > 560 ||
					!v.HasText("发给 "+p.Name+" · "+p.Pin[:12]) || !v.HasText("等待上线") || v.HasText("正在准备文件") {
					t.Fatal("wrong waiting status", stop, v.Texts())
				}
			}
			check()
			for _, name := range []string{"添加设备", "重新连接"} {
				if b, ok := v.AccessByRole(ui.RoleButton, name); !ok || b.Disabled {
					t.Fatal("unavailable action", name, v.Texts())
				}
			}
			must(t, v.Click("更多设备操作"))
			if v.ChooseMenuItem("解除配对") == nil {
				t.Fatal("allowed unpairing the waiting recipient")
			}
			v.CloseMenu()
			must(t, v.Click("重新连接"))
			if d.pin != p.Pin {
				t.Fatal("reconnected the wrong device")
			}
			must(t, v.Click("选择"))
			must(t, v.Click("收起"))
			bar, visible := v.Find("后台任务 · 等待上线")
			button, found := v.Find("查看任务")
			if !visible || !found || button.X+button.W > float32(width) || button.Y+button.H > 560 ||
				bar.X+bar.W > button.X || (width >= splitAt && bar.X >= sidebarWidth+listWidth) ||
				!v.HasText("收件设备："+p.Name+" · "+p.Pin[:12]) ||
				v.HasText("pending.txt") || v.HasText("待发送") || v.HasText("停止发送") {
				t.Fatal("another device inherited the batch", bar, button, v.Texts())
			}
			if !s.sendingTo(p.Pin) || s.sendingTo(other.Pin) || s.selected != 1 || v.HasText("发送 1 个文件") {
				t.Fatal("selection changed the batch", v.Texts())
			}
			must(t, v.Click("查看任务"))
			check()
			if s.selected != 0 || !s.picked || !s.offlineOpen || !v.HasText("pending.txt") {
				t.Fatal("cannot return to the original recipient", v.Texts())
			}
			must(t, v.Click("选择"))
			chooseDeviceAction(t, v, "解除配对")
			must(t, v.Click("取消"))
			must(t, v.Click("连接方式"))
			if s.routePhone == nil || s.routePhone.Pin != other.Pin {
				t.Fatal("wrong card details")
			}
			must(t, v.Click("返回设备"))
			must(t, v.Click("设置"))
			must(t, v.Click("完成"))
			must(t, v.Click("传输记录"))
			check()
			must(t, v.Click("已接收"))
			if v.HasText("停止发送") {
				t.Fatal("waiting send shown as a receipt")
			}
			must(t, v.Click("已发送"))
			check()
			if stops != 0 {
				t.Fatal("navigation cancelled the send")
			}
			must(t, v.Click("停止发送"))
			s.updateSend(api.Job{Target: p, Done: true, Error: "已停止发送"}, "")
			must(t, v.Click("设备"))
			if stops != 1 || s.sending != nil || s.waiting || len(s.selectedDraft().files) != 0 || v.HasText("恢复草稿") || !v.HasText("已停止发送") {
				t.Fatal("stop transferred the draft to a different device", v.Texts())
			}
			must(t, v.Click("选择"))
			if send, ok := v.AccessByRole(ui.RoleButton, "发送 1 个文件"); !ok || !send.Disabled || len(s.selectedDraft().files) != 1 || s.selectedDraft().files[0].Path != path || !v.HasText("pending.txt") {
				t.Fatal("lost the original draft or enabled offline send", send, v.Texts())
			}
		})
	}
}

func TestBackgroundTimeoutKeepsTextSeparate(t *testing.T) {
	s, v := dropPanel(t)
	p := s.list[1]
	s.composer(p.Pin).text = "给第二台设备的文本"
	s.sendSource = sourceText
	s.sending = func() { t.Fatal("unexpected stop") }
	s.updateSend(api.Job{Target: p, Done: true, Error: "等待超时"}, "")
	v.Frame()
	if s.composer(s.list[0].Pin).text != "" || !v.HasText("草稿") {
		t.Fatal("timed-out text leaked to another device or lost draft indicator", v.Texts())
	}
	s.composer(s.list[0].Pin).text = "当前草稿"
	must(t, v.Click("选择"))
	if s.composer(p.Pin).text != "给第二台设备的文本" || s.composer(s.list[0].Pin).text != "当前草稿" {
		t.Fatal("timed-out text did not stay isolated per device")
	}
}

func TestWaitingBecomesActiveWhileViewingAnotherDevice(t *testing.T) {
	s, v := dropPanel(t)
	p := s.list[1]
	s.sending = func() { t.Fatal("unexpected stop") }
	s.updateSend(api.Job{Target: p, Waiting: true, Count: 1}, "")
	v.Frame()
	r := api.Transfer{Pin: p.Pin, Direction: sent, Name: "file.txt", Path: "/file.txt"}
	s.updateSend(api.Job{Target: p, Count: 1, Active: &r, Started: true, Sent: 7, Total: 10}, "")
	v.Frame()
	if s.selected != 0 || s.waiting || v.HasText("等待上线") || !v.HasText("后台任务 · 70%") || !v.HasText("收件设备："+p.Name+" · "+p.Pin[:12]) || v.HasText(r.Name) {
		t.Fatal("progress lost its recipient", v.Texts())
	}
	s.updateSend(api.Job{Target: p, Count: 1, Done: true}, r.Name)
	v.Frame()
	if s.sending != nil || v.HasText("停止发送") || !v.HasText(p.Pin[:12]+"  ·  对方已接收") {
		t.Fatal("receipt attributed to selected card", v.Texts())
	}
}

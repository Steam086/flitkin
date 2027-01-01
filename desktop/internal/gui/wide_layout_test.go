package gui

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func TestResponsiveNavigation(t *testing.T) {
	s, v := dropPanel(t)
	s.list[0].Name = strings.Repeat("同名测试设备", 8)
	s.rows = []transfer{{ID: "1", Name: strings.Repeat("资料", 32) + ".zip", Pin: s.list[0].Pin, At: time.Now(), Direction: sent, Status: confirmed, Route: "局域网 · IPv6"}}
	s.chooseDevice(s.deviceOptions()[1])
	for _, size := range [][2]int{{420, 560}, {sidebarAt - 1, 560}, {sidebarAt, 560}, {splitAt - 1, 600}, {splitAt, 560}, {windowWidth, windowHeight}, {1600, 900}} {
		w, h := size[0], size[1]
		t.Run(fmt.Sprintf("%dx%d", w, h), func(t *testing.T) {
			v.SetSize(w, h)
			bounds := func(label string) ui.Rect {
				t.Helper()
				r, ok := v.Find(label)
				if !ok || r.W <= 0 || r.H <= 0 || r.X < 0 || r.Y < 0 || r.X+r.W > float32(w) || r.Y+r.H > float32(h) {
					t.Fatalf("%q outside window: %+v", label, r)
				}
				return r
			}
			devices, history := bounds("设备"), bounds("传输记录")
			if (devices.Y < history.Y) != (w >= sidebarAt) {
				t.Fatal("incorrect navigation orientation", devices, history)
			}
			bounds(s.list[0].Pin[:12])
			row, route := bounds("当前设备"), bounds("连接方式")
			if w >= splitAt && (route.X <= row.X+row.W || bounds("更多设备操作").Y >= bounds("选择文件").Y) {
				t.Fatal("device controls overlap the list or the file pickers")
			}
			must(t, v.Click("传输记录"))
			direction, selectBtn := bounds("传输方向"), bounds("多选")
			if w >= splitAt {
				deviceRow := bounds("筛选设备：" + s.list[0].Name)
				if deviceRow.X+deviceRow.W >= direction.X || selectBtn.Y+selectBtn.H >= direction.Y {
					t.Fatal("overlapping filter panes", direction, deviceRow, selectBtn)
				}
			} else {
				deviceMenu := bounds("筛选设备")
				if direction.X+direction.W > deviceMenu.X || deviceMenu.Y+deviceMenu.H > selectBtn.Y {
					t.Fatal("overlapping filters", direction, deviceMenu, selectBtn)
				}
			}
			name, status, more := bounds(s.rows[0].Name), bounds("对方已接收"), bounds("更多操作："+s.rows[0].Name)
			if name.X+name.W > status.X || status.X+status.W > more.X {
				t.Fatal("overlapping history columns", name, status, more)
			}
			must(t, v.Click("多选"))
			done, all, first := bounds("完成"), bounds("全选 1 条"), bounds("选择 "+s.rows[0].Name)
			if done != selectBtn || all.X != first.X || done.Y+done.H > first.Y || bounds(s.rows[0].Name).Y != name.Y {
				t.Fatal("history toolbar or first row shifted", selectBtn, done, all, first)
			}
			must(t, v.Click(s.rows[0].Name))
			if !s.selection["1"] {
				t.Fatal("row not selected")
			}
			must(t, v.Click("临时分享"))
			if s.selection != nil {
				t.Fatal("stale selection after navigation")
			}
			file, folder, options := bounds("选择文件"), bounds("选择文件夹"), bounds("领取时在这台电脑上确认")
			bounds("HTTP 明文传输")
			if file.Y != folder.Y || folder.X+folder.W > file.X || options.Y+options.H > folder.Y {
				t.Fatal("misplaced share controls", file, folder, options)
			}
			must(t, v.Click("设备"))
		})
	}
}

func TestPendingSendStaysPrimaryWithText(t *testing.T) {
	s, v := dropPanel(t)
	s.stageDrop([]string{testShareFiles(t, "example.txt")[0].path}, 0, false)
	for _, width := range []int{420, 930} {
		v.SetSize(width, 560)
		for _, dark := range []bool{false, true} {
			s.composer(s.list[0].Pin).text = ""
			v.SetDark(dark)
			v.Frame()
			send, ok := v.Find("发送 1 个文件")
			add, found := v.Find("添加文件夹")
			if !ok || !found || add.X+add.W > send.X || send.X+send.W > float32(width)-gutter {
				t.Fatal("file actions overlap or overflow", add, send)
			}
			x, y := int(send.X+5), int(send.Y+send.H/2)
			fill := v.Image().RGBAAt(x, y)
			s.composer(s.list[0].Pin).text = "另一项文本草稿"
			v.Frame()
			img := v.Image()
			if !v.HasText("发送为 TXT") || img.RGBAAt(x, y) != fill || fill == img.RGBAAt(int(add.X+5), y) {
				t.Fatal("text draft demoted file send", width, dark, v.Texts())
			}
		}
	}
}

func TestWideRecipientAndQueue(t *testing.T) {
	s, v := dropPanel(t)
	v.SetSize(windowWidth, windowHeight)
	p := s.list[1]
	x, y := cardPoint(t, v, p)
	v.ClickAt(x, y)
	if s.selected != 1 || !s.picked {
		t.Fatal("whole card did not select the intended device")
	}
	chooseDeviceAction(t, v, "修改名称和外观")
	if s.rename == nil || s.rename.phone.Pin != p.Pin {
		t.Fatal("management actions target another device")
	}
	v.Key(0, ui.KeyEscape)
	target, ok := v.Find("拖入文件或文件夹")
	file := testShareFiles(t, "文档.pdf")[0]
	if !ok || !v.DropFiles(target.X, target.Y, file.path) || len(s.selectedDraft().files) != 1 || len(s.rows) != 0 {
		t.Fatal("workspace drop should stage only", v.Texts())
	}
	button, _ := v.Find("发送 1 个文件")
	v.SetDark(true)
	if dark, ok := v.Find("发送 1 个文件"); !ok || button != dark || dark.X <= x {
		t.Fatal("unstable send button", button, dark)
	}
	s.localPin = strings.Repeat("ab", 16) + strings.Repeat("cd", 16)
	must(t, v.Click("关于 FlitKin"))
	if !v.HasText(s.localPin[:32]) || !v.HasText(s.localPin[32:]) {
		t.Fatal("missing certificate fingerprint")
	}
	if !v.HasText("桌面版 " + desktopVersion) {
		t.Fatal("missing desktop version")
	}
	v.Key(0, ui.KeyEscape)
	v.SetSize(420, 560)
	if s.selected != 1 || !v.HasText(file.Name) {
		t.Fatal("lost recipient or queue while resizing")
	}
	v.SetSize(splitAt, 560)
	must(t, v.Click("清空"))
	if len(s.selectedDraft().files) != 0 || !v.HasText("拖入文件或文件夹") {
		t.Fatal("stale staging area")
	}
	x, y = cardPoint(t, v, s.list[0])
	if !v.DragFiles(x, y) || !v.HasText("普通文件直发") {
		t.Fatal("missing direct drop target")
	}
	s.states[s.list[0].Pin] = presence{offline: true, text: "离线"}
	v.Frame()
	if !v.DropFiles(x, y, file.path) || s.selected != 0 || len(s.rows) != 0 {
		t.Fatal("presence change retargeted a drop", v.Texts())
	}
	if send, ok := v.AccessByRole(ui.RoleButton, "发送 1 个文件"); !ok || !send.Disabled {
		t.Fatal("offline drop must stage and disable send", send, v.Texts())
	}
}

func TestWideCardDirectDrop(t *testing.T) {
	s, v := dropPanel(t)
	v.SetSize(windowWidth, windowHeight)
	x, y := cardPoint(t, v, s.list[1])
	file := testShareFiles(t, "test.txt")[0]
	if !v.DropFiles(x, y, file.path) || len(s.rows) != 1 || s.rows[0].Pin != s.list[1].Pin {
		t.Fatal("direct drop did not reach the selected peer", v.Texts())
	}
}

func TestDeviceContextMenu(t *testing.T) {
	for _, width := range []int{420, windowWidth} {
		t.Run(fmt.Sprint(width), func(t *testing.T) {
			s, v := dropPanel(t)
			s.list[1].Manual = true
			v.SetSize(width, windowHeight)
			must(t, v.Click("更多设备操作"))
			if !slices.Equal(v.Menu(), []string{"修改名称和外观", "扫码重连", "-", "解除配对"}) {
				t.Fatal("unexpected More menu", v.Menu())
			}
			v.CloseMenu()
			want := []string{"连接方式", "扫码重连", "-", "修改名称和外观", "-", "解除配对"}
			for _, label := range []string{"当前设备", "更多设备操作"} {
				must(t, v.RightClick(label))
				if !slices.Equal(v.Menu(), want) {
					t.Fatalf("%s menu = %v, want %v", label, v.Menu(), want)
				}
				v.CloseMenu()
			}
			v.RightClickAt(cardPoint(t, v, s.list[1]))
			if slices.Contains(v.Menu(), "扫码重连") {
				t.Fatal("manual device offered QR reconnect")
			}
			d := s.d.(*fakeService)
			d.list = slices.Clone(s.list)
			s.routeFailure, s.routeExpanded, s.computerAddress.failed = "old error", true, true
			must(t, v.ChooseMenuItem("连接方式"))
			if s.selected != 0 || s.routePhone == nil || *s.routePhone != s.list[1] || s.routeExpanded || s.routeFailure != "" || s.computerAddress.failed {
				t.Fatal("wrong device or stale connection details", v.Texts())
			}
			must(t, v.Click("自动"))
			must(t, v.Click("返回设备"))
			if s.selected != 0 || d.list[0].Policy != "" || d.list[1].Policy != "auto" {
				t.Fatal("context menu changed the wrong connection", d.list)
			}
			v.RightClickAt(cardPoint(t, v, s.list[1]))
			must(t, v.ChooseMenuItem("修改名称和外观"))
			if s.selected != 0 || s.rename == nil || s.rename.phone != s.list[1] {
				t.Fatal("context menu changed the recipient or edited the wrong device")
			}
		})
	}
}

func TestDeviceContextMenuProtectsActiveRecipient(t *testing.T) {
	s, v := dropPanel(t)
	s.sending, s.sendTarget = func() {}, s.list[1]
	v.Frame()
	v.RightClickAt(cardPoint(t, v, s.sendTarget))
	if !slices.Contains(v.Menu(), "解除配对") || v.ChooseMenuItem("解除配对") == nil || s.prompt != nil {
		t.Fatal("unpair should be disabled for the active recipient", v.Menu())
	}
	v.CloseMenu()
	must(t, v.RightClick("当前设备"))
	must(t, v.ChooseMenuItem("解除配对"))
	if s.prompt == nil || !v.HasText("手机 · "+s.list[0].Pin[:12]) {
		t.Fatal("missing confirmation for the other device", v.Texts())
	}
}

func TestDeviceActionStaysWithRecipient(t *testing.T) {
	for _, width := range []int{420, windowWidth} {
		t.Run(fmt.Sprint(width), func(t *testing.T) {
			s, v := dropPanel(t)
			v.SetSize(width, windowHeight)
			button, ok := v.Find("更多设备操作")
			if !ok {
				t.Fatal("missing device menu")
			}
			x, y := button.X+button.W/2, button.Y+button.H/2
			v.Press(x, y)
			s.states[s.list[0].Pin] = presence{offline: true, text: "离线"}
			v.Frame()
			v.Release(x, y)
			if s.selected != 1 || len(v.Menu()) > 0 {
				t.Fatal("menu press carried over to the new recipient")
			}
		})
	}
}

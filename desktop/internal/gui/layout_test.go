package gui

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"flitkin/internal/api"
	"flitkin/internal/i18n"
	"github.com/egoist/mygo/ui"
)

func chooseDeviceAction(t *testing.T, v *ui.Tester, label string) {
	t.Helper()
	must(t, v.Click("更多设备操作"))
	must(t, v.ChooseMenuItem(label))
}

func TestCompactDesktopLayout(t *testing.T) {
	for _, size := range [][2]int{{420, 560}, {460, 610}, {520, 720}} {
		w, h := size[0], size[1]
		t.Run(fmt.Sprintf("%dx%d", w, h), func(t *testing.T) {
			p := device{Name: strings.Repeat("测试手机", 10), Pin: strings.Repeat("a", 64)}
			s := panel{list: []device{p}, states: map[string]presence{p.Pin: {offline: true, text: i18n.Wire("status.retryIn", "1m0s")}}}
			v := ui.NewTester(s.view, w, h)
			button := func(label string, disabled bool) ui.Rect {
				t.Helper()
				a, ok := v.Access(label)
				r := a.Bounds
				height := float32(34)
				if label == "添加设备" || label == "更多设备操作" {
					height = toolHeight
				}
				if !ok || a.Disabled != disabled || r.H != height || r.W <= 0 || r.X < 24 || r.X+r.W > float32(w)-24 || r.Y+r.H > float32(h) {
					t.Fatalf("%q button outside grid or incorrect state: %+v", label, a)
				}
				return r
			}
			add := button("添加设备", false)
			more, file, folder := button("更多设备操作", false), button("选择文件", false), button("选择文件夹", false)
			input, ok := v.Find("发送文本")
			if add.Y != navHeight+1+spaceM || add.X+add.W != float32(w)-gutter || more.X+more.W < float32(w)-gutter-1 ||
				more.Y+more.H >= file.Y || file.Y != folder.Y || file.X+file.W+spaceM != folder.X ||
				file.X+folder.X+folder.W != float32(w) || !ok || folder.Y+folder.H >= input.Y {
				t.Fatal("misaligned device and file actions", add, more, file, folder, input)
			}
			if name, ok := v.Find(p.Name); !ok || name.H > 24 || name.W == 0 {
				t.Fatal("long device name must stay on one line", name)
			}
			s.states[p.Pin] = presence{online: true, text: "在线 · IPv6"}
			s.listNote = info("service.delivered", "示例文件")
			v.Frame()
			if button("选择文件", false) != file || button("选择文件夹", false) != folder || button("添加设备", false) != add {
				t.Fatal("presence update moved the header or pickers")
			}

			must(t, v.Click("临时分享"))
			files, folders := button("选择文件", false), button("选择文件夹", false)
			if files.Y != folders.Y || folders.X+folders.W+12 != files.X || files.X+files.W != float32(w)-gutter || files.Y+files.H != float32(h)-spaceM {
				t.Fatal("picker actions must align at bottom right", files, folders)
			}
			ask, found := v.AccessByRole(ui.RoleSwitch, "领取时在这台电脑上确认")
			campus, ok := v.AccessByRole(ui.RoleSwitch, "校园网 IPv6")
			if !ok || !found || campus.Bounds.X != ask.Bounds.X || ask.Bounds.Y+ask.Bounds.H+1 != campus.Bounds.Y {
				t.Fatal("misaligned share options", ask.Bounds, campus.Bounds)
			}
			s.preparing = true
			v.Frame()
			if button("选择文件", true) != files || button("选择文件夹", true) != folders {
				t.Fatal("disabled pickers changed size")
			}
		})
	}
}

func TestRouteSettings(t *testing.T) {
	s, v := dropPanel(t)
	fake := s.d.(*fakeService)
	fake.list = append([]device{}, s.list...)
	s.tailIPs = []string{"100.64.0.8", "fd7a:115c:a1e0::8"}
	must(t, v.Click("连接方式"))
	radio, ok := v.AccessByRole(ui.RoleRadio, "仅局域网")
	if !ok || !radio.Checked || v.HasText("100.64.0.8") || !v.HasText("仅通过本地网络连接。") {
		t.Fatal(v.Texts())
	}
	must(t, v.Click("网络详情"))
	if !v.HasText("100.64.0.8") || !v.HasText("fd7a:115c:a1e0::8") {
		t.Fatal(v.Texts())
	}
	must(t, v.Click("网络详情"))
	for _, opt := range []struct{ button, mode string }{{"自动", "auto"}, {"仅 Tailscale", "tail"}, {"仅局域网", ""}} {
		must(t, v.Click(opt.button))
		radio, ok := v.AccessByRole(ui.RoleRadio, opt.button)
		if fake.list[0].Policy != opt.mode || fake.list[1].Policy != "" || !ok || !radio.Checked {
			t.Fatal(v.Texts(), fake.list)
		}
	}
	must(t, v.Click("返回设备"))
	if s.routePhone != nil {
		t.Fatal("settings still open")
	}
}

func TestComputerLANSettings(t *testing.T) {
	p := device{Pin: "pc", Name: "电脑", Manual: true, Inviter: true}
	const addr = "192.168.1.7:38001"
	s := panel{computerLAN: true, routePhone: &p, states: map[string]presence{"pc": {endpoint: addr}}}
	var copied string
	s.writeText = func(v string) error { copied = v; return nil }
	v := ui.NewTester(s.routeView, 520, 900)
	must(t, v.Click("网络详情"))
	must(t, v.Click("复制局域网地址"))
	if copied != addr {
		t.Fatal(copied)
	}
	p.Inviter = false
	v.Frame()
	if _, ok := v.Access("验证并更新局域网地址"); !ok {
		t.Fatal(v.Texts())
	}
	p.Policy = "tail"
	v.Frame()
	if _, ok := v.Access("验证并更新局域网地址"); ok {
		t.Fatal("tail-only enabled LAN controls")
	}
}

func TestLANEventDiagnostics(t *testing.T) {
	p := device{Pin: "guest", Name: "电脑", Manual: true, Policy: "auto"}
	ev := &api.LANEvent{Method: "mdns", Previous: "192.168.1.1:41000", Endpoint: "192.168.1.2:41001", At: time.Now(), ElapsedMS: 1250}
	s := panel{routePhone: &p, states: map[string]presence{p.Pin: {event: ev}}}
	d := diagnosticView{}
	v := ui.NewTester(func(c *ui.Context) { d.render(c, &s) }, 520, 900)
	for _, label := range []string{"发现方式  Bonjour / mDNS", "原地址  " + ev.Previous, "最近验证的局域网地址  " + ev.Endpoint, "恢复用时  1.25 秒"} {
		if !v.HasText(label) {
			t.Fatal(label, v.Texts())
		}
	}
	ev.Method = "listen"
	v.Frame()
	if !v.HasText("上次局域网监听  "+ev.Endpoint) || v.HasText("本机局域网监听  "+ev.Endpoint) {
		t.Fatal("displayed a retired listener as active")
	}
	p.Policy = "tail"
	v.Frame()
	if v.HasText("原地址  " + ev.Previous) {
		t.Fatal("displayed disabled LAN history")
	}
}

func TestDiagnosticView(t *testing.T) {
	s, v := dropPanel(t)
	s.states[s.list[0].Pin] = presence{online: true, text: i18n.Wire("status.standby", "IPv4"), lan: "192.168.1.5", tail: "100.64.0.17"}
	s.list[0].Policy = "auto"
	must(t, v.Click("连接方式"))
	must(t, v.Click("连接诊断"))
	must(t, v.Click("测试局域网"))
	if !v.HasText("局域网测试总耗时  1.4 ms") {
		t.Fatal(v.Texts())
	}
	must(t, v.Click("测试 Tailscale"))
	if !v.HasText("对方  phone-proxy") || !v.HasText("Tailscale  直连 · 往返 7.2 ms") {
		t.Fatal(v.Texts())
	}
	s.states[s.list[0].Pin] = presence{offline: true, text: "离线"}
	v.Frame()
	must(t, v.Click("测试局域网"))
	if !v.HasText("局域网测试总耗时  1.4 ms") || !v.HasText("设备状态  离线") {
		t.Fatal(v.Texts())
	}
	must(t, v.Click("返回连接方式"))
	must(t, v.Click("返回设备"))
	if s.diagnostics != nil || s.routePhone != nil {
		t.Fatal("stale diagnostic state")
	}
}

func TestDesktopDeviceLayout(t *testing.T) {
	s, v := dropPanel(t)
	a, b := s.list[0], s.list[1]
	s.list[0].Name = "Pixel 10 Pro"
	s.list[1].Name = strings.Repeat("测试手机", 12)
	s.list = append(s.list, device{Name: "备用机", Pin: strings.Repeat("c", 64)})
	s.states[a.Pin] = presence{online: true, text: "在线 · IPv6", at: time.Date(2026, 1, 1, 23, 10, 13, 0, time.Local)}
	s.states[b.Pin] = presence{online: true, standby: true, text: i18n.Wire("status.standby", "IPv4")}
	s.states[s.list[2].Pin] = presence{offline: true, text: i18n.Wire("status.retryIn", "5s")}
	s.offlineOpen = true
	for _, size := range [][2]int{{920, 560}, {1080, 680}, {1440, 900}} {
		w, h := size[0], size[1]
		v.SetSize(w, h)
		find := func(label string) ui.Rect {
			t.Helper()
			r, ok := v.Find(label)
			if !ok || r.W <= 0 || r.X < 0 || r.X+r.W > float32(w) || r.Y+r.H > float32(h) {
				t.Fatalf("%q outside %dx%d: %v", label, w, h, r)
			}
			return r
		}
		for _, label := range []string{"2/3 在线", "在线", "在线 · IPv6", "已连接", "离线设备", "文件夹自动打包为 ZIP"} {
			find(label)
		}
		if w >= 1200 {
			find("23:10:13")
		}
		if v.HasText("5s 后重试") {
			t.Fatal("unselected offline retry detail leaked into device list", v.Texts())
		}
		for i, label := range []string{"在线", "已连接", "离线"} {
			name, state := find(s.list[i].Name), find(label)
			if name.X != state.X || state.Y < name.Y+name.H {
				t.Fatalf("misaligned device status at %dx%d: %v, %v", w, h, name, state)
			}
		}
		left, middle, right := find("传输记录"), find("当前设备"), find(a.Pin[:12])
		if left.X+left.W >= middle.X || middle.X+middle.W >= right.X || find("设备").X != left.X {
			t.Fatal("columns overlap or sidebar labels misaligned", left, middle, right)
		}
		if title := find("已配对设备"); title.Y >= headerHeight || title.X >= right.X || right.Y >= headerHeight || middle.Y < headerHeight {
			t.Fatal("device header should only occupy the list column", title, middle, right)
		}
		for _, label := range []string{"添加设备", "连接方式", "更多设备操作"} {
			button, ok := v.Access(label)
			aligned := button.Bounds.X >= right.X
			if label == "添加设备" {
				aligned = button.Bounds.X >= middle.X && button.Bounds.X+button.Bounds.W <= middle.X+middle.W
			}
			if !ok || button.Bounds.H != toolHeight || !aligned {
				t.Fatal("misaligned toolbar", label, button.Bounds)
			}
		}
		file, folder := find("选择文件"), find("选择文件夹")
		dropHint, input := find("拖入文件或文件夹"), find("发送文本")
		if file.Y != folder.Y || file.H != buttonHeight || folder.H != buttonHeight || file.X+file.W+spaceM != folder.X ||
			file.X-input.X != input.X+input.W-folder.X-folder.W || dropHint.Y+dropHint.H >= file.Y || file.Y+file.H >= input.Y {
			t.Fatal("pickers should be centered inside the compact drop area", dropHint, file, folder, input)
		}
	}
	checkRetry := func() {
		t.Helper()
		count := 0
		for _, action := range v.AccessAll() {
			if action.Role == ui.RoleButton && action.Name == "重新连接" {
				count++
				if !strings.Contains(action.Description, s.list[2].Pin[:12]) {
					t.Fatal("reconnect offered for a connected device", action)
				}
			}
		}
		if count != 1 {
			t.Fatal("expected one reconnect action for the offline device", count)
		}
	}
	must(t, v.Click(s.list[1].Name))
	checkRetry()
	if s.selected != 1 || !v.HasText(b.Pin[:12]) || !v.HasText("已连接 · 局域网") {
		t.Fatal(v.Texts())
	}
	chooseDeviceAction(t, v, "修改名称和外观")
	if s.rename == nil || s.rename.phone.Pin != b.Pin {
		t.Fatal("rename targeted stale selection")
	}
	must(t, v.Click("取消"))
	chooseDeviceAction(t, v, "解除配对")
	if s.prompt == nil || !strings.Contains(s.prompt.labels().subject, b.Pin[:12]) {
		t.Fatal("forget targeted stale selection")
	}
	must(t, v.Click("取消"))
	must(t, v.Click("临时分享"))
	v.Key(0, ui.KeyUp)
	if s.page != pageHistory {
		t.Fatal("keyboard navigation lost")
	}
	must(t, v.Click("设备"))
	v.SetSize(420, 560)
	checkRetry()
	if s.selected != 1 || !v.HasText("已连接") {
		t.Fatal("selection lost on resize")
	}
}

func TestDesktopDropTargets(t *testing.T) {
	const stageHint = "松开添加到 手机 · bbbbbbbbbbbb 的待发送列表"
	s, v := dropPanel(t)
	v.SetSize(1080, 680)
	path := testShareFiles(t, "example.txt")[0].path
	x, y := cardPoint(t, v, s.list[1])
	if !v.DragFiles(x, y) || !v.HasText("普通文件直发") || v.HasText(stageHint) {
		t.Fatal("ambiguous direct drop", v.Texts())
	}
	if !v.DropFiles(x, y, path) || len(s.rows) != 1 || s.rows[0].Pin != s.list[1].Pin {
		t.Fatal("wrong direct target", v.Texts())
	}
	must(t, v.Click("清空"))
	target, ok := v.Find("拖入文件或文件夹")
	before, found := v.Find("选择文件")
	if !ok || !v.DragFiles(target.X, target.Y) || !v.HasText(stageHint) {
		t.Fatal("missing staging feedback", v.Texts())
	}
	if during, visible := v.Find("选择文件"); !found || !visible || before != during {
		t.Fatal("drag moved the pickers", before, during)
	}
	if during, visible := v.Find(stageHint); !visible || target.Y != during.Y || target.H != during.H {
		t.Fatal("drag changed the hint line height or position", target, during)
	}
	if !v.DropFiles(before.X+before.W/2, before.Y+before.H/2, path) || len(s.rows) != 1 || len(s.selectedDraft().files) != 1 {
		t.Fatal("background drop was not staged", v.Texts())
	}
	x, y = cardPoint(t, v, s.list[0])
	if !v.DropFiles(x, y, sampleFolder(t)) || len(s.rows) != 1 || len(s.selectedDraft().files) != 1 || len(s.staged(s.list[1].Pin)) != 1 || s.selected != 0 || !v.HasText("研究项目.zip") {
		t.Fatal("folder drop did not stay in its own queue", v.Texts())
	}
	must(t, v.Click("清空"))
	assertEmpty(t, s.session)
}

func (d *fakeService) SetClipboard(pin string, allow bool) error {
	for i, p := range d.list {
		if p.Pin == pin {
			d.list[i].Clipboard = allow
			return nil
		}
	}
	return fmt.Errorf("not paired")
}

func (d *fakeService) SetImageClipboard(pin string, allow bool) error {
	for i, p := range d.list {
		if p.Pin == pin {
			d.list[i].ImageClipboard = allow
			return nil
		}
	}
	return fmt.Errorf("not paired")
}

func TestClipboardSetting(t *testing.T) {
	s, v := dropPanel(t)
	fake := s.d.(*fakeService)
	fake.list = append([]device{}, s.list...)
	for _, allow := range []bool{true, false} {
		must(t, v.Click("连接方式"))
		must(t, v.Click("允许这台手机写入本机剪贴板"))
		if fake.list[0].Clipboard != allow || fake.list[1].Clipboard || s.list[0].Clipboard != allow {
			t.Fatal("wrong device or grant", fake.list)
		}
		if fake.list[0].ImageClipboard == allow {
			t.Fatal("text switch changed picture grant")
		}
		must(t, v.Click("允许这台手机写入图片到剪贴板"))
		if fake.list[0].ImageClipboard != allow || fake.list[1].ImageClipboard || s.list[0].ImageClipboard != allow {
			t.Fatal("image grant")
		}
		must(t, v.Click("返回设备"))
	}
}

func TestTrustControl(t *testing.T) {
	for _, tc := range []struct {
		expires                 int64
		status, summary, action string
	}{
		{0, "受信任设备", "长期有效 · 自动收件", "转为临时设备"},
		{time.Date(2099, 2, 7, 14, 10, 0, 0, time.Local).UnixMilli(), "临时设备", "02/07 14:10 到期", "设为受信任设备"},
	} {
		s, v := dropPanel(t)
		s.list[0].Expires = tc.expires
		v.Frame()
		must(t, v.Click("连接方式"))
		status, ok := v.Find(tc.status)
		button, found := v.AccessByRole(ui.RoleButton, tc.action)
		if !ok || !found || !v.HasText(tc.summary) || button.Disabled || button.Bounds.H != buttonHeight ||
			status.X+status.W >= button.Bounds.X || button.Bounds.X+button.Bounds.W > 420 {
			t.Fatal("trust state or action missing or overlapping", status, button, v.Texts())
		}
		must(t, v.Click(tc.action))
		if s.prompt == nil || !v.HasText(tc.action+"？") {
			t.Fatal("trust change needs confirmation", v.Texts())
		}
		if tc.expires == 0 && (!v.HasText("已有连接会中断") || !v.HasText("撤销剪贴板和文件夹授权")) {
			t.Fatal("missing downgrade warning", v.Texts())
		}
		must(t, v.Click("取消"))
		if s.prompt != nil || s.list[0].Expires != tc.expires {
			t.Fatal("cancel changed trust")
		}
	}
}

func (d *fakeService) SetClipSync(pin string, field int, allow bool) error {
	for i, p := range d.list {
		if p.Pin == pin {
			d.list[i].ClipSync &^= 1 << field
			if allow {
				d.list[i].ClipSync |= 1 << field
			}
			return nil
		}
	}
	return fmt.Errorf("not paired")
}
func (d *fakeService) ClipAction(string, string, string) error { return nil }

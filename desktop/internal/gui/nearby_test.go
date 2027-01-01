package gui

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"flitkin/internal/api"
	"flitkin/internal/i18n"
	"github.com/egoist/mygo/ui"
	"github.com/skip2/go-qrcode"
)

func TestNearbyControls(t *testing.T) {
	p := device{Name: "Test phone", Pin: strings.Repeat("a", 64), Policy: "auto"}
	s := &panel{list: []device{p}, states: map[string]presence{p.Pin: {online: true, tail: "100.64.0.2"}}}
	v := ui.NewTester(s.view, 420, 560)
	button := func(name string, want bool) {
		t.Helper()
		a, ok := v.AccessByRole(ui.RoleButton, name)
		if ok != want || ok && (a.Disabled || a.Bounds.X < 0 || a.Bounds.X+a.Bounds.W > 420 || a.Bounds.Y+a.Bounds.H > 560) {
			t.Fatalf("unexpected %s button: %+v", name, a)
		}
	}
	button("蓝牙发现", false)
	button("重新连接", false)
	must(t, v.Click("更多设备操作"))
	if !slices.Contains(v.Menu(), "扫码重连") {
		t.Fatal(v.Menu())
	}
	v.CloseMenu()
	ctx, stop := context.WithCancel(t.Context())
	s.nearby = &nearbyView{cancel: stop}
	s.applySnapshot(api.Snapshot{Devices: s.list, States: map[string]api.Presence{p.Pin: {Online: true, LANPeer: "192.168.1.5"}}})
	if ctx.Err() == nil || s.nearby != nil {
		t.Fatal("LAN reconnected, but BLE is still active")
	}
	v.Frame()
	button("蓝牙发现", false)
	qr, err := qrcode.New("FKR1|"+strings.Repeat("x", 220), qrcode.Medium)
	must(t, err)
	ctx, stop = context.WithCancel(t.Context())
	s.nearby = &nearbyView{pin: p.Pin, cancel: stop, qr: ui.NewBitmap(qr.Image(-1)).Pixelated(), until: time.Now().Add(time.Minute)}
	v.Frame()
	before := s.nearby
	must(t, v.Click("放大二维码"))
	if !v.HasText("放大后的局域网重连二维码") {
		t.Fatal("missing reconnect preview", v.Texts())
	}
	v.Key(0, ui.KeyEscape)
	if s.nearby != before || ctx.Err() != nil || before.zoomed {
		t.Fatal("escape cancelled reconnect instead of closing preview")
	}
	button("刷新二维码", true)
	button("返回设备", true)
	must(t, v.Click("返回设备"))
	if ctx.Err() == nil || s.nearby != nil {
		t.Fatal("return did not invalidate QR")
	}
	s.list[0].Policy = "tail"
	s.states[p.Pin] = presence{offline: true}
	v.Frame()
	button("蓝牙发现", false)
	must(t, v.Click("更多设备操作"))
	if slices.Contains(v.Menu(), "扫码重连") {
		t.Fatal(v.Menu())
	}
	v.CloseMenu()
}

func TestRecoveryActionsFollowReadiness(t *testing.T) {
	p := device{Name: "phone", Pin: strings.Repeat("a", 64)}
	s := &panel{list: []device{p}, states: map[string]presence{}, d: &reconnectService{}}
	v := ui.NewTester(s.view, 420, 560)
	check := func(st api.Presence, retry bool) {
		t.Helper()
		s.applySnapshot(api.Snapshot{Devices: s.list, States: map[string]api.Presence{p.Pin: st}})
		v.Frame()
		if _, ok := v.AccessByRole(ui.RoleButton, "重新连接"); ok != retry ||
			v.HasText("蓝牙发现") || v.HasText("停止发现") {
			t.Fatal(v.Texts())
		}
	}
	ready := api.Presence{Online: true, Standby: true, LANPeer: "192.168.1.5", Text: "待机 · IPv6"}
	check(ready, false)
	if !v.HasText("已连接") {
		t.Fatal(v.Texts())
	}
	lost := api.Presence{Offline: true, LostAt: time.Now(), LANIssue: "请检查配对"}
	check(lost, false)
	if !v.HasText("正在恢复连接…") || s.states[p.Pin].online || s.states[p.Pin].offline {
		t.Fatal(v.Texts())
	}
	lost.LostAt = time.Now().Add(-4 * time.Second)
	check(lost, true)
	open := func() { t.Helper(); must(t, v.Click(i18n.Text("device.connection"))) }
	closeSheet := func() { t.Helper(); must(t, v.Click(i18n.Text("nav.backDevices"))) }
	open()
	if v.HasText(lost.LANIssue) || !v.HasText(i18n.Text("service.openPhone")) {
		t.Fatal("premature failure")
	}
	closeSheet()
	lost.LostAt = time.Now().Add(-16 * time.Second)
	check(lost, true)
	open()
	if !v.HasText(lost.LANIssue) {
		t.Fatal(v.Texts())
	}
	closeSheet()
	must(t, v.Click("重新连接"))
	check(lost, false)
	check(ready, false)
	open()
	if v.HasText(lost.LANIssue) {
		t.Fatal("stale failure")
	}
}

func TestDiscoveryDoesNotMoveDropTarget(t *testing.T) {
	if !hasBeacon {
		t.Skip("Bluetooth advertising unavailable")
	}
	s, v := dropPanel(t)
	a, b := s.list[0], s.list[1]
	s.states[a.Pin] = presence{online: true, lan: "192.168.1.5"}
	s.states[b.Pin] = presence{offline: true}
	v.Frame()
	x, y := cardPoint(t, v, a)
	if v.HasText("蓝牙发现") || !v.DragFiles(x, y) {
		t.Fatal("unexpected global discovery or missing drop target")
	}
	s.states[b.Pin] = presence{online: true, lan: "192.168.1.6"}
	v.Frame()
	if xx, yy := cardPoint(t, v, a); xx != x || yy != y {
		t.Fatal("reconnecting another phone moved the target during a drag")
	}
	v.DragFilesOut()
	v.Frame()
	if v.HasText("蓝牙发现") {
		t.Fatal("discovery still visible after drag with all phones connected")
	}
}

func TestDaemonTakesOverAutomaticDiscoveryAcrossPolls(t *testing.T) {
	s, v := dropPanel(t)
	s.focus = make(chan string, 1)
	var q queuedAsyncTasks
	s.taskRunner = q.runner
	s.prefs.ReducedMotion = true
	a, b := s.list[0], s.list[1]
	now := time.Now()
	st := api.Snapshot{Devices: s.list, States: map[string]api.Presence{
		a.Pin: {Online: true, At: now}, b.Pin: {Offline: true, LostAt: now.Add(-time.Minute)},
	}}
	s.finishPoll(now, 0, st, nil, true)
	if len(s.focus) != 1 || <-s.focus != "" {
		t.Fatal("missing LAN check for older daemon")
	}
	v.Advance(time.Second)
	rect, ok := v.Find(a.Pin[:12])
	if !ok {
		t.Fatal(v.Texts())
	}
	before := cloneRGBA(v.Image())
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	s.nearby = &nearbyView{cancel: cancel}
	next := st
	next.Capabilities = []string{api.AutomaticBLE, api.AutomaticLAN}
	s.fileTask(func(apply func(func())) { apply(func() { s.finishPoll(now.Add(16*time.Second), 0, next, nil, true) }) })
	v.Advance(16 * time.Millisecond)
	if s.daemonBLE || ctx.Err() != nil {
		t.Fatal("handoff before snapshot")
	}
	assertRectPixelsEqual(t, "online sibling", before, v.Image(), rect)
	q.flushOne()
	s.finishPoll(now.Add(15*time.Second), 0, st, nil, true)
	v.Advance(16 * time.Millisecond)
	if len(s.focus) != 0 {
		t.Fatal("duplicate foreground LAN poll after daemon takeover")
	}
	if !s.daemonBLE || ctx.Err() == nil || s.nearby != nil {
		t.Fatal("stale poll or duplicate window beacon after daemon takeover")
	}
	assertRectPixelsEqual(t, "online sibling", before, v.Image(), rect)
	qr, stop := context.WithCancel(t.Context())
	defer stop()
	s.nearby = &nearbyView{pin: b.Pin, cancel: stop}
	s.finishPoll(now.Add(17*time.Second), 0, next, nil, true)
	if qr.Err() != nil {
		t.Fatal("automatic handoff cancelled explicit QR")
	}
}

func TestNearbyRetryBudget(t *testing.T) {
	var r nearbySchedule
	start := time.Now()
	if !r.resetIfChanged("a", 1, start) {
		t.Fatal("first loss")
	}
	for i := 0; i <= 200; i++ {
		now := start.Add(time.Duration(i) * time.Second)
		want := i == 1 || i == 20 || i == 60 || i == 100
		if r.resetIfChanged("a", 1, now) || r.due(now) != want {
			t.Fatal("wrong tick", i)
		}
	}
	if !r.resetIfChanged("a", 2, start) || r.due(start.Add(499*time.Millisecond)) || !r.due(start.Add(500*time.Millisecond)) {
		t.Fatal("network change")
	}
	r.stop()
	if r.due(start.Add(time.Minute)) {
		t.Fatal("manual stop ignored")
	}
	if !r.resetIfChanged("b", 2, start) || !r.due(start.Add(time.Minute)) || r.due(start.Add(61*time.Second)) {
		t.Fatal("missed ticks replayed")
	}
	if !r.resetIfChanged("", 2, start) || r.due(start.Add(time.Minute)) {
		t.Fatal("LAN online")
	}
	r.resetIfChanged("a", 2, start)
	if !r.due(start.Add(2*time.Second)) || r.due(start.Add(122*time.Second)) {
		t.Fatal("a full broadcast must not trigger another automatic round")
	}
	r.resetIfChanged("a", 3, start)
	if r.due(start.Add(3 * time.Minute)) {
		t.Fatal("stale broadcast after sleep")
	}
}

func TestBluetoothPermissionForReconnectAcrossPolls(t *testing.T) {
	for _, result := range []string{"allowed", "denied", "off", ""} {
		t.Run(result, func(t *testing.T) {
			s, v := dropPanel(t)
			var q queuedAsyncTasks
			d := &reconnectService{Service: s.d}
			s.d, s.taskRunner, s.offlineOpen = d, q.runner, true
			s.prefs.ReducedMotion = result != "allowed"
			v.SetDark(s.prefs.ReducedMotion)
			a, b := s.list[0], s.list[1]
			st := api.Snapshot{Devices: s.list, Capabilities: []string{api.AutomaticBLE, api.AutomaticLAN}, States: map[string]api.Presence{
				a.Pin: {Online: true}, b.Pin: {Offline: true},
			}}
			var modes []string
			s.bluetooth.query = func(_ context.Context, mode string) string {
				modes = append(modes, mode)
				if mode == "--status" {
					return "pending"
				}
				return result
			}
			now := time.Now()
			poll := func(focused bool) {
				now = now.Add(time.Second)
				s.finishPoll(now, 0, st, nil, focused)
			}
			poll(false)
			v.Advance(time.Second)
			rect, ok := v.Find(a.Pin[:12])
			if !ok || len(q.jobs) != 0 {
				t.Fatal("background permission check or missing current device")
			}
			before := cloneRGBA(v.Image())
			check := func() {
				t.Helper()
				v.Frame()
				v.Advance(16 * time.Millisecond)
				assertRectPixelsEqual(t, "online sibling", before, v.Image(), rect)
				if s.nearby != nil || s.pairing != nil || s.selected != 0 {
					t.Fatal("authorization changed discovery or selection")
				}
			}
			poll(true)
			poll(true)
			check()
			if len(q.jobs) != 1 || !q.flushOne() || !slices.Equal(modes, []string{"--status"}) {
				t.Fatal("expected a single foreground permission check", modes)
			}
			poll(false)
			s.appearance.open = true
			poll(true)
			s.appearance.open = false
			if len(q.jobs) != 0 {
				t.Fatal("prompted in the background or over settings")
			}
			poll(true)
			poll(true)
			check()
			if len(q.jobs) != 1 || !s.bluetooth.authorizing || !q.flushOne() {
				t.Fatal("missing or repeated permission request")
			}
			poll(true)
			check()
			if result == "allowed" {
				if !s.reconnectLocked(b.Pin) || s.deviceBusy(b.Pin) || s.reconnectLocked(a.Pin) {
					t.Fatal("the permission retry did not reserve just this phone's reconnect action")
				}
				button, ok := v.AccessByRole(ui.RoleButton, i18n.Text("device.reconnect"))
				if !ok || !button.Disabled {
					t.Fatal("reconnect action still available during permission retry", v.Texts())
				}
				v.ClickAt(button.Bounds.X+4, button.Bounds.Y+4)
				check()
				if len(q.jobs) != 1 || !q.flushOne() || d.pin != b.Pin || s.reconnectLocked(b.Pin) {
					t.Fatal("did not retry the offline phone after granting access")
				}
			}
			if len(q.jobs) != 0 || !slices.Equal(modes, []string{"--status", "--authorize"}) || s.bluetooth.authorizing {
				t.Fatal("permission loop or unexpected retry", modes)
			}
			check()
		})
	}
}

func TestBluetoothReconnectPermissionEligibility(t *testing.T) {
	var q queuedAsyncTasks
	s := newPanel(t.Context(), &reconnectService{})
	s.taskRunner = q.runner
	s.bluetooth.status = "pending"
	s.bluetooth.query = func(_ context.Context, mode string) string {
		if mode != "--authorize" {
			t.Fatal(mode)
		}
		return "allowed"
	}
	phone := device{Pin: strings.Repeat("a", 64)}
	st := api.Snapshot{Capabilities: []string{api.AutomaticBLE, api.AutomaticLAN}}
	poll := func() { s.finishPoll(s.lastPoll.Add(time.Second), 0, st, nil, true) }
	poll()
	st.Devices = []device{{Manual: true, Pin: "computer"}, {Policy: "tail", Pin: "tail"}}
	poll()
	st.Devices = []device{phone}
	st.States = map[string]api.Presence{phone.Pin: {Offline: true, Parked: true, Sleeping: true}}
	poll()
	st.States[phone.Pin] = api.Presence{Online: true}
	s.page = pageHistory
	poll()
	s.page = pageDevices
	s.notifications.authorizing = true
	poll()
	s.notifications.authorizing = false
	s.pairing = &pairingView{}
	poll()
	s.pairing = nil
	if len(q.jobs) != 0 {
		t.Fatal("prompt outside Devices, over another prompt or without an eligible phone")
	}
	poll()
	if len(q.jobs) != 1 || !q.flushOne() || s.bluetooth.status != "allowed" {
		t.Fatal("did not prepare for background reconnection while the phone was online")
	}
	poll()
	if len(q.jobs) != 0 {
		t.Fatal("retried an online phone or prompted again")
	}
}

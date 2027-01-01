package gui

import (
	"slices"
	"testing"
	"time"

	"flitkin/internal/api"
	"flitkin/internal/i18n"

	"github.com/egoist/mygo/ui"
)

func TestScreenStatusAcrossDelayedSnapshots(t *testing.T) {
	for _, dark := range []bool{false, true} {
		s, v := dropPanel(t)
		v.SetDark(dark)
		s.prefs.ReducedMotion = true
		var q queuedAsyncTasks
		s.taskRunner = q.runner
		pin, other := s.list[0].Pin, s.list[1].Pin
		now := time.Now()
		snapshot := func(sleep, park bool) api.Snapshot {
			text := i18n.Wire("status.standby", "IPv4")
			if sleep {
				text = i18n.Wire("status.sleeping")
			}
			return api.Snapshot{Devices: append([]device{}, s.list...), States: map[string]api.Presence{
				pin:   {Online: !park, Standby: !park, Sleeping: sleep, Parked: park, Offline: park, Text: text, At: now},
				other: {Online: true, Text: i18n.Wire("status.onlineVia", "IPv4"), At: now},
			}}
		}
		delayed := func(at time.Time, st api.Snapshot) {
			s.fileTask(func(apply func(func())) { apply(func() { s.finishPoll(at, 0, st, nil, false) }) })
		}
		s.finishPoll(now, 0, snapshot(false, false), nil, false)
		v.Advance(400 * time.Millisecond)
		rect, ok := v.Find(other[:12])
		if !ok {
			t.Fatal(v.Texts())
		}
		before := cloneRGBA(v.Image())
		check := func(sleep bool) {
			t.Helper()
			v.Frame()
			if s.states[pin].sleeping != sleep || v.HasText(i18n.Text("status.sleeping")) != sleep {
				t.Fatal("wrong sleep display", v.Texts())
			}
			assertRectPixelsEqual(t, "unrelated phone", before, v.Image(), rect)
		}
		delayed(now.Add(2*time.Second), snapshot(true, false))
		v.Advance(16 * time.Millisecond)
		check(false)
		q.flushOne()
		check(true)
		delayed(now.Add(time.Second), snapshot(false, false))
		q.flushOne()
		check(true)
		delayed(now.Add(4*time.Second), snapshot(false, false))
		v.Advance(16 * time.Millisecond)
		check(true)
		q.flushOne()
		check(false)
		delayed(now.Add(3*time.Second), snapshot(true, false))
		q.flushOne()
		check(false)
		s.offlineOpen = true
		delayed(now.Add(5*time.Second), snapshot(true, true))
		q.flushOne()
		v.Frame()
		if s.needsNearby() || s.states[pin].recovering || !s.states[pin].parked {
			t.Fatal("automatic recovery of parked phone")
		}
		v.Advance(300 * time.Millisecond)
		v.RightClickAt(cardPoint(t, v, s.list[0]))
		if v.HasText(i18n.Text("device.reconnect")) || !slices.Contains(v.Menu(), "检查连接") {
			t.Fatal("parked sleeping phone should only offer a manual check in the context menu", v.Menu())
		}
	}
}

func TestReconnectUnselectedRowAcrossFrames(t *testing.T) {
	for _, width := range []int{420, windowWidth} {
		s, v := dropPanel(t)
		s.prefs.ReducedMotion = width == 420
		v.SetDark(width == 420)
		var tasks queuedAsyncTasks
		s.taskRunner = tasks.runner
		d := &reconnectService{Service: s.d}
		s.d, s.offlineOpen = d, true
		a, b := s.list[0], s.list[1]
		before := api.Snapshot{Devices: s.list, States: map[string]api.Presence{
			a.Pin: {Online: true}, b.Pin: {Offline: true, LostAt: time.Now().Add(-time.Minute)},
		}}
		s.applySnapshot(before)
		v.SetSize(width, windowHeight)
		v.Advance(time.Second)
		retry := i18n.Text("device.reconnect")
		button, ok := v.AccessByRole(ui.RoleButton, retry)
		r := button.Bounds
		row, _ := v.Find(i18n.Text("action.select"))
		id, _ := v.Find(b.Pin[:12])
		if !ok || button.Disabled || button.Description != i18n.Text("format.deviceID", b.Name, b.Pin) ||
			r.X < id.X+id.W || r.X+r.W > row.X+row.W || r.Y < row.Y || r.Y+r.H > row.Y+row.H || r.W != toolHeight || r.H != toolHeight {
			t.Fatalf("%d: reconnect not on the second device: %+v, row %v, ID %v", width, button, row, id)
		}
		current, _ := v.Find(i18n.Text("device.current"))
		frame := cloneRGBA(v.Image())
		check := func(label string) {
			t.Helper()
			b, ok := v.AccessByRole(ui.RoleButton, label)
			if !ok || !b.Disabled || b.Bounds != r || s.selected != 0 {
				t.Fatalf("%d: reconnect moved, unlocked or switched recipients: %+v", width, b)
			}
			assertRectPixelsEqual(t, "current device", frame, v.Image(), current)
		}
		gen := s.deviceGen.Load()
		must(t, v.Click(retry))
		check(retry)
		v.Move(0, 0)
		v.Advance(16 * time.Millisecond)
		check(retry)
		assertRectPixelsEqual(t, "reconnect while submitting", frame, v.Image(), r)
		s.applyPolledSnapshot(before, gen)
		v.Advance(150 * time.Millisecond)
		busy := i18n.Text("device.recovering")
		check(busy)
		v.ClickAt(r.X+4, r.Y+4)
		if len(tasks.jobs) != 1 || !tasks.flushOne() || d.pin != b.Pin {
			t.Fatal("wrong or repeated reconnect request", d.pin)
		}
		s.applyPolledSnapshot(before, gen)
		v.Frame()
		check(busy)
		v.ClickAt(r.X+4, r.Y+4)
		if len(tasks.jobs) != 0 || s.selected != 0 {
			t.Fatal("recovery click reached the card or repeated the request")
		}
		before.States[b.Pin] = api.Presence{Online: true}
		s.applySnapshot(before)
		v.Frame()
		if v.HasText(retry) || v.HasText(busy) || s.selected != 0 {
			t.Fatal("online device retained a reconnect action or changed selection", v.Texts())
		}
	}
}

func TestReconnectReportsCauseWithoutLockingDevice(t *testing.T) {
	defer i18n.SetLanguage(i18n.Language())
	for _, lang := range []i18n.Locale{i18n.English, i18n.Chinese} {
		i18n.SetLanguage(lang)
		s, v := dropPanel(t)
		var q queuedAsyncTasks
		d := &reconnectService{Service: s.d}
		s.d, s.offlineOpen, s.taskRunner = d, true, q.runner
		s.prefs.ReducedMotion = true
		s.list[1].Manual = true
		a, b := s.list[0], s.list[1]
		st := api.Snapshot{Devices: s.list, States: map[string]api.Presence{
			a.Pin: {Online: true}, b.Pin: {Offline: true},
		}}
		s.applySnapshot(st)
		v.SetSize(windowWidth, windowHeight)
		v.Advance(time.Second)
		row, ok := v.Find(a.Pin[:12])
		if !ok {
			t.Fatal("missing first device")
		}
		before := cloneRGBA(v.Image())
		for _, tc := range []struct{ code, reason string }{
			{"TRANSFER_BUSY", "route.waitReceive"}, {"TRANSFER_BUSY", "job.busy"},
			{"REQUEST_FAILED", "device.unknown"}, {"REQUEST_FAILED", "daemon.unreachable"},
		} {
			d.err = api.Fail(tc.code, i18n.Wire(tc.reason))
			if tc.reason == "daemon.unreachable" {
				d.err = api.Fail(tc.code, "dial unix /private/example.sock: unavailable")
			}
			must(t, v.Click(i18n.Text("device.reconnect")))
			v.Move(1, 1)
			v.Advance(16 * time.Millisecond)
			s.applyPolledSnapshot(st, 0)
			v.Frame()
			assertRectPixelsEqual(t, "other recipient", before, v.Image(), row)
			if len(q.jobs) != 1 || !s.reconnectLocked(b.Pin) || s.reconnectLocked(a.Pin) {
				t.Fatal("reconnect did not guard just its recipient")
			}
			q.flushOne()
			v.Frame()
			if !v.HasText(i18n.Text(tc.reason)) || s.reconnectLocked(b.Pin) || v.HasText("example.sock") {
				t.Fatal("wrong reconnect feedback", tc.reason, v.Texts())
			}
			st.States[b.Pin] = api.Presence{Online: true}
			s.applySnapshot(st)
			v.Frame()
			if s.listNote.label != nil {
				t.Fatal("error remained after device came online")
			}
			st.States[b.Pin] = api.Presence{Offline: true}
			s.applySnapshot(st)
			v.Frame()
			v.Advance(time.Second)
		}
		s.listNote = problem("independent failure")
		d.err = nil
		must(t, v.Click(i18n.Text("device.reconnect")))
		if s.deviceBusy(b.Pin) {
			t.Fatal("reconnect locked unrelated device controls")
		}
		q.flushOne()
		v.Frame()
		if !v.HasText("independent failure") {
			t.Fatal("retry cleared unrelated feedback")
		}
		st.States[b.Pin] = api.Presence{Online: true}
		s.applySnapshot(st)
		v.Frame()
		st.States[b.Pin] = api.Presence{Offline: true}
		s.applySnapshot(st)
		v.Frame()
		v.Advance(time.Second)
		d.err = api.Fail("TRANSFER_BUSY", i18n.Wire("job.busy"))
		must(t, v.Click(i18n.Text("device.reconnect")))
		st.States[b.Pin] = api.Presence{Online: true}
		s.applySnapshot(st)
		v.Advance(16 * time.Millisecond)
		if !q.flushOne() {
			t.Fatal("missing reconnect response")
		}
		v.Frame()
		if !v.HasText("independent failure") || v.HasText(i18n.Text("job.busy")) {
			t.Fatal("a late reconnect error replaced the current message after recovery", v.Texts())
		}
	}
}

func TestReconnectFirstOnlineKeepsOfflineRecipient(t *testing.T) {
	s, v := dropPanel(t)
	d := &reconnectService{Service: s.d}
	s.d = d
	s.list[1].Manual = true
	a, b := s.list[0], s.list[1]
	snapshot := api.Snapshot{Devices: s.list, States: map[string]api.Presence{
		a.Pin: {Offline: true}, b.Pin: {Offline: true},
	}}
	s.applySnapshot(snapshot)
	v.SetSize(windowWidth, windowHeight)
	v.Advance(time.Second)
	var buttons []ui.Rect
	for _, action := range v.AccessAll() {
		if action.Role == ui.RoleButton && action.Name == i18n.Text("device.reconnect") {
			buttons = append(buttons, action.Bounds)
		}
	}
	if len(buttons) != 2 || buttons[0].X != buttons[1].X || buttons[0].Y >= buttons[1].Y {
		t.Fatal("expected one aligned reconnect icon per device", buttons)
	}
	v.ClickAt(buttons[1].X+8, buttons[1].Y+8)
	s.applySnapshot(snapshot)
	v.Frame()
	busy, ok := v.AccessByRole(ui.RoleButton, i18n.Text("device.recovering"))
	if d.pin != b.Pin || !ok || busy.Bounds != buttons[1] || !busy.Disabled {
		t.Fatal("offline computer lost reconnect feedback", v.Texts())
	}
	snapshot.States[b.Pin] = api.Presence{Online: true}
	s.applySnapshot(snapshot)
	v.Frame()
	if s.selected != 0 || !v.HasText(i18n.Text("device.current")) || !v.HasText(i18n.Text("device.connection")) {
		t.Fatal("first online device displaced the offline recipient", v.Texts())
	}
}

func TestSleepingStandbyCheckAcrossFrames(t *testing.T) {
	s, v := dropPanel(t)
	s.prefs.ReducedMotion = true
	var tasks queuedAsyncTasks
	s.taskRunner = tasks.runner
	d := &reconnectService{Service: s.d}
	s.d = d
	pin, other := s.list[1].Pin, s.list[0].Pin
	now := time.Now()
	snapshot := func(sleep bool) api.Snapshot {
		return api.Snapshot{Devices: s.list, States: map[string]api.Presence{
			pin: {Online: true, Sleeping: sleep, Standby: true, At: now}, other: {Online: true, At: now},
		}}
	}
	asleep := snapshot(true)
	s.finishPoll(now, 0, asleep, nil, true)
	v.Frame()
	v.Advance(400 * time.Millisecond)
	row, ok := v.Find(other[:12])
	if !ok {
		t.Fatal(v.Texts())
	}
	before := cloneRGBA(v.Image())
	check := func(sleep bool) {
		t.Helper()
		v.Frame()
		if v.HasText(i18n.Text("device.reconnect")) || v.HasText(i18n.Text("device.recovering")) ||
			s.states[pin].sleeping != sleep || !s.states[pin].online || s.selected != 0 {
			t.Fatal("checking a connected phone exposed reconnect or changed the recipient", v.Texts())
		}
		assertRectPixelsEqual(t, "other phone", before, v.Image(), row)
	}
	open := func() { v.RightClickAt(cardPoint(t, v, s.list[1])) }
	check(true)
	open()
	must(t, v.ChooseMenuItem("检查连接"))
	v.Move(0, 0)
	check(true)
	v.Advance(16 * time.Millisecond)
	check(true)
	open()
	if !slices.Contains(v.Menu(), "检查连接") || v.ChooseMenuItem("检查连接") == nil || len(tasks.jobs) != 1 || d.pin != "" {
		t.Fatal("duplicate connection check during delayed IPC", v.Menu())
	}
	v.CloseMenu()
	v.Move(0, 0)
	s.finishPoll(now.Add(time.Second), 0, asleep, nil, true)
	tasks.flushOne()
	check(true)
	if d.pin != pin {
		t.Fatal("wrong reconnect target")
	}
	d.err = api.Fail("REQUEST_FAILED", "unavailable")
	open()
	must(t, v.ChooseMenuItem("检查连接"))
	v.Move(0, 0)
	check(true)
	tasks.flushOne()
	check(true)
	if !v.HasText(i18n.Text("daemon.unreachable")) || s.deviceBusy(pin) {
		t.Fatal("IPC failure hid the error or prevented retry")
	}
	s.finishPoll(now.Add(3*time.Second), s.deviceGen.Load(), snapshot(false), nil, true)
	check(false)
	s.finishPoll(now.Add(2*time.Second), 0, asleep, nil, true)
	check(false)
	open()
	if slices.Contains(v.Menu(), "检查连接") {
		t.Fatal("awake phone retained the sleep check")
	}
}

func TestSleepingStandbySendsWaitForConnection(t *testing.T) {
	for _, source := range []string{"files", "history", "generated"} {
		t.Run(source, func(t *testing.T) {
			s, v := dropPanel(t)
			p := s.list[0]
			s.states[p.Pin] = presence{online: true, standby: true, sleeping: true}
			var tasks queuedAsyncTasks
			s.taskRunner = tasks.runner
			calls := 0
			s.d = draftService{Service: s.d, submit: func(pin string, files []api.File, wait bool) {
				calls++
				if pin != p.Pin || !wait || len(files) != 1 {
					t.Fatal("sleeping phone bypassed recovery", wait)
				}
			}}
			path := testShareFiles(t, "standby.txt")[0].path
			switch source {
			case "files":
				s.stageDrop([]string{path}, 0, true)
			case "history":
				s.sendFiles(p, []string{path})
			case "generated":
				s.selectedComposer().text = "draft"
				s.sendTextFile(p)
			}
			for calls == 0 && tasks.flushOne() {
				v.Advance(16 * time.Millisecond)
			}
			if !s.waiting || calls != 1 || s.sendTarget.Pin != p.Pin {
				t.Fatal("wrong waiting state", calls, v.Texts())
			}
			tasks.flushOne()
			if s.waiting || s.sending != nil || calls != 1 {
				t.Fatal("job completion retried or left the UI waiting")
			}
		})
	}
}

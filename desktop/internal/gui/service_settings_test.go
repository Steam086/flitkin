package gui

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"flitkin/internal/api"
	"flitkin/internal/i18n"
)

type restartService struct {
	*fakeService
	request string
	next    api.Snapshot
	err     error
}

func (d *restartService) RestartDaemon(_ context.Context, instance string) (api.Snapshot, error) {
	d.request = instance
	return d.next, d.err
}

func TestServiceSettingsAcrossFrames(t *testing.T) {
	defer i18n.SetLanguage(i18n.Language())
	for _, dark := range []bool{false, true} {
		for _, lang := range []i18n.Locale{i18n.Chinese, i18n.English} {
			i18n.SetLanguage(lang)
			var q queuedAsyncTasks
			d := &restartService{fakeService: testBackend(t)}
			s := newPanel(t.Context(), d)
			s.taskRunner = q.runner
			s.prefs.ReducedMotion = dark
			initial := api.Snapshot{Version: "4.1.2", DaemonInstance: "first", Capabilities: []string{api.RestartDaemon},
				Devices: []device{{Name: "Tablet", Pin: "fictional-tablet"}}, States: map[string]api.Presence{"fictional-tablet": {Online: true}}}
			s.applySnapshot(initial)
			d.next = initial
			d.next.Version, d.next.DaemonInstance = "4.2.1", "second"
			v := ui.NewTester(s.view, windowWidth, windowHeight)
			v.SetDark(dark)
			must(t, v.Click(i18n.Text("settings.title")))
			must(t, v.Click(i18n.Text("settings.service")))
			v.Move(0, 0)
			v.Advance(time.Second)
			sibling, ok := v.AccessByRole(ui.RoleTab, i18n.Text("diagnostics.logsTitle"))
			if !ok {
				t.Fatal("missing diagnostics tab")
			}
			before := cloneRGBA(v.Image())
			label := i18n.Text("service.restart")
			button, ok := v.AccessByRole(ui.RoleButton, label)
			if !ok || button.Disabled {
				t.Fatal(v.Texts())
			}
			check := func(version, key string, disabled bool) {
				t.Helper()
				b, ok := v.AccessByRole(ui.RoleButton, label)
				if !ok || b.Disabled != disabled || b.Bounds != button.Bounds || !v.HasText(version) || !v.HasText(i18n.Text(key)) || s.disconnected || !s.states["fictional-tablet"].online || len(s.list) != 1 {
					t.Fatalf("unstable service panel: %+v %v", b, v.Texts())
				}
				assertRectPixelsEqual(t, "diagnostics tab", before, v.Image(), sibling.Bounds)
			}
			stale := time.Now()
			must(t, v.Click(label))
			check(initial.Version, "service.running", true)
			s.finishPoll(stale, 0, api.Snapshot{}, errors.New("unavailable"), true)
			v.Advance(16 * time.Millisecond)
			check(initial.Version, "service.running", true)
			v.Advance(150 * time.Millisecond)
			check(initial.Version, "service.restarting", true)
			v.Click(label)
			if len(q.jobs) != 1 || !q.flushOne() || d.request != "first" {
				t.Fatal("duplicate or missing restart", len(q.jobs))
			}
			s.finishPoll(stale, 0, initial, nil, true)
			v.Frame()
			check(d.next.Version, "service.restarted", false)
			for _, failure := range []struct {
				err error
				key string
			}{
				{api.Fail("BUSY", "busy"), "service.restartBusy"}, {errors.New("failed"), "service.restartFailed"},
			} {
				d.err = failure.err
				must(t, v.Click(label))
				v.Advance(16 * time.Millisecond)
				check(d.next.Version, "service.running", true)
				if !q.flushOne() || d.request != "second" {
					t.Fatal("missing retry against current instance")
				}
				v.Frame()
				check(d.next.Version, failure.key, false)
			}
		}
	}
}

func TestServiceSettingsAvailability(t *testing.T) {
	d := &restartService{fakeService: testBackend(t)}
	s := newPanel(t.Context(), d)
	state := api.Snapshot{Version: "4.1.2", DaemonInstance: "first"}
	s.applySnapshot(state)
	v := ui.NewTester(s.serviceSettings, 360, 350)
	check := func(key string, blocked bool) {
		t.Helper()
		v.Frame()
		b, ok := v.AccessByRole(ui.RoleButton, i18n.Text("service.restart"))
		if !ok || b.Disabled != blocked || !v.HasText(i18n.Text(key)) || !v.HasText(state.Version) {
			t.Fatal(key, v.Texts())
		}
	}
	check("service.restartOld", true)
	state.Capabilities = []string{api.RestartDaemon}
	s.applySnapshot(state)
	check("service.running", false)
	s.pairing = &pairingView{background: true}
	check("service.restartWait", true)
	s.pairing = nil
	s.sending = func() {}
	check("service.restartWait", true)
	s.sending = nil
	s.inbox.active = &api.InboxNotice{}
	check("service.restartWait", true)
	s.inbox.active = nil
	s.playback = &api.Playback{State: api.PlayerStreaming}
	check("service.restartWait", true)
	s.playback = nil
	s.finishPoll(time.Now(), 0, api.Snapshot{}, errors.New("offline"), true)
	check("status.disconnected", true)
	s.finishPoll(time.Now().Add(time.Second), 0, state, nil, true)
	check("service.running", false)
}

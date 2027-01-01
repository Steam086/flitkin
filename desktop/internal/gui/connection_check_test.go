package gui

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"flitkin/internal/api"
	"flitkin/internal/i18n"
)

func TestTailPairRetryChecksDataNotJustReconnect(t *testing.T) {
	defer i18n.SetLanguage(i18n.Language())
	for _, lang := range []i18n.Locale{i18n.English, i18n.Chinese} {
		i18n.SetLanguage(lang)
		var q queuedAsyncTasks
		p := device{Name: "Studio", Pin: "studio", Policy: "auto", Manual: true, Clipboard: true}
		base := testBackend(t)
		base.list = []device{{Name: "Desk", Pin: "other"}, p}
		svc := &reconnectService{Service: base}
		s := newPanel(t.Context(), svc)
		s.taskRunner = q.runner
		s.prefs.ReducedMotion = lang == i18n.Chinese
		snap := api.Snapshot{Devices: slices.Clone(base.list), Capabilities: []string{api.TailAuto}, TailAvailable: true,
			States: map[string]api.Presence{p.Pin: {Online: true, LANPeer: "192.0.2.1"}}}
		s.applySnapshot(snap)
		s.tailPair = &tailPairView{paired: &p, result: api.TailPairCheck{Message: i18n.Wire("tail.dataFailed"), Issue: i18n.Wire("tail.keyExpired")}}
		v := ui.NewTesterWith(s.view, 420, 560, ui.TesterOptions{Dark: lang == i18n.Chinese})
		v.Advance(time.Second)
		if !v.HasText(i18n.Text("tail.keyExpired")) || !v.HasText(i18n.Text("guiTail.unverified")) {
			t.Fatal(v.Texts())
		}
		retry, settings := i18n.Text("guiTail.retry"), i18n.Text("device.connection")
		done, ok := v.AccessByRole(ui.RoleButton, i18n.Text("action.done"))
		r, rok := v.AccessByRole(ui.RoleButton, retry)
		if !ok || !rok || done.Offscreen || r.Offscreen || r.Bounds.X+r.Bounds.W > done.Bounds.X || done.Bounds.X+done.Bounds.W > 420 {
			t.Fatalf("unreachable result actions: %v %v", r, done)
		}
		before := cloneRGBA(v.Image())
		pending := func() {
			t.Helper()
			b, ok := v.AccessByRole(ui.RoleButton, retry)
			if !ok || !b.Disabled || b.Bounds != r.Bounds || len(q.jobs) != 1 || v.HasText(i18n.Text("guiTail.verified")) || v.HasText(i18n.Text("route.locked")) {
				t.Fatalf("lost pending state or falsely verified: %v %v", b, v.Texts())
			}
			assertRectPixelsEqual(t, "Done", before, v.Image(), done.Bounds)
		}
		svc.err = api.Fail("TRANSFER_BUSY", i18n.Wire("route.waitReceive"))
		gen := s.deviceGen.Load()
		stale := snap
		stale.Devices = stale.Devices[:1]
		must(t, v.Click(retry))
		pending()
		v.Advance(16 * time.Millisecond)
		pending()
		v.ClickAt(r.Bounds.X+4, r.Bounds.Y+4)
		pending()
		q.flushOne()
		v.Frame()
		if svc.pin != p.Pin || !v.HasText(i18n.Text("route.waitReceive")) || len(q.jobs) != 0 {
			t.Fatal("failed reconnect lost feedback or started a probe", v.Texts())
		}
		svc.err = nil
		must(t, v.Click(retry))
		q.flushOne()
		s.deviceGen.Add(1)
		s.applyPolledSnapshot(stale, gen)
		v.Frame()
		pending()
		v.Advance(150 * time.Millisecond)
		pending()
		if !v.HasText(i18n.Text("guiTail.checking")) || !q.flushOne() {
			t.Fatal("missing data probe", v.Texts())
		}
		s.applyPolledSnapshot(stale, gen)
		v.Frame()
		if !v.HasText(i18n.Text("guiTail.verified")) || s.localTests[p.Pin].tail == nil || v.HasText(retry) || len(q.jobs) != 0 {
			t.Fatal("missing confirmed data probe", v.Texts())
		}
		assertRectPixelsEqual(t, "Done", before, v.Image(), done.Bounds)
		must(t, v.Click(settings))
		if s.tailPair != nil || s.routePhone == nil || *s.routePhone != p || !slices.Equal(s.list, base.list) || len(q.jobs) != 0 {
			t.Fatal("settings did not retain peer and grants", s.routePhone, s.list)
		}
	}
}

func TestTailPairOnDemandAndRevokedActions(t *testing.T) {
	for _, phone := range []bool{true, false} {
		var q queuedAsyncTasks
		s := newPanel(t.Context(), testBackend(t))
		s.taskRunner = q.runner
		p := device{Name: "Studio", Pin: "studio", Manual: !phone, Policy: "auto"}
		s.applySnapshot(api.Snapshot{Devices: []device{p}, Capabilities: []string{api.TailAuto}})
		check := api.TailPairCheck{Message: i18n.Wire("tail.phoneDemand")}
		if !phone {
			check = api.TailPairCheck{Message: i18n.Wire("tail.dataFailed"), Issue: i18n.Wire("tail.identityMismatch")}
		}
		s.tailPair = &tailPairView{paired: &p, result: check}
		v := ui.NewTester(s.view, 420, 560)
		if v.HasText(i18n.Text("guiTail.retry")) || phone && (!v.HasText(i18n.Text("guiTail.onDemand")) || v.HasText(i18n.Text("guiTail.unverified"))) {
			t.Fatal("offered a futile retry", v.Texts())
		}
		if phone {
			must(t, v.Click(i18n.Text("device.connection")))
			if s.routePhone == nil || s.routePhone.Pin != p.Pin || !s.routeExpanded || len(q.jobs) != 0 {
				t.Fatal("phone did not open its existing route details")
			}
			continue
		}
		s.tailPair.result.Issue = ""
		p.Policy, p.Expires = "", 1
		s.applySnapshot(api.Snapshot{Devices: []device{p}})
		v.Frame()
		if v.HasText(i18n.Text("guiTail.retry")) || !v.HasText(i18n.Text("route.tailOff")) || len(q.jobs) != 0 {
			t.Fatal("offered repair after trust was revoked")
		}
	}
}

type testProbeService struct {
	*fakeService
	err error
}

func (d *testProbeService) Diagnose(ctx context.Context, pin string, tail bool) (api.Diagnostic, error) {
	sample, _ := d.fakeService.Diagnose(ctx, pin, tail)
	return sample, d.err
}

func TestDiagnosticsRetestKeepsPreviousSample(t *testing.T) {
	defer i18n.SetLanguage(i18n.Language())
	for _, lang := range []i18n.Locale{i18n.English, i18n.Chinese} {
		i18n.SetLanguage(lang)
		var q queuedAsyncTasks
		svc := &testProbeService{fakeService: testBackend(t)}
		s := newPanel(t.Context(), svc)
		s.taskRunner = q.runner
		s.prefs.ReducedMotion = lang == i18n.Chinese
		p := device{Name: "Studio", Pin: "studio", Policy: "auto", Manual: true}
		s.applySnapshot(api.Snapshot{Devices: []device{p}, Capabilities: []string{api.TailAuto}, TailAvailable: true})
		s.openConnection(p)
		s.diagnostics = &diagnosticView{}
		v := ui.NewTesterWith(s.view, 420, 560, ui.TesterOptions{Dark: lang == i18n.Chinese})
		v.Advance(time.Second)
		testTail, back := i18n.Text("diagnostics.testTail"), i18n.Text("diagnostics.back")
		must(t, v.Click(testTail))
		if !q.flushOne() || s.localTests[p.Pin].tail == nil {
			t.Fatal("joining computer cannot test a saved route without a standby", v.Texts())
		}
		v.Frame()
		v.Advance(time.Second)
		last := s.localTests[p.Pin].tail
		detail := i18n.Text("brand.tailscale") + "  " + i18n.Text("diagnostics.roundTrip", i18n.Text("diagnostics.direct"), 7.2)
		r, ok := v.AccessByRole(ui.RoleButton, back)
		if !ok || r.Offscreen || !v.HasText(detail) {
			t.Fatal("missing sample or return action", v.Texts())
		}
		before := cloneRGBA(v.Image())
		svc.err = i18n.Error("tail.verify")
		must(t, v.Click(testTail))
		for _, delay := range []time.Duration{0, 16 * time.Millisecond, 150 * time.Millisecond} {
			v.Advance(delay)
			if !v.HasText(detail) || v.HasText(i18n.Text("diagnostics.running")) != (delay > 120*time.Millisecond) || len(q.jobs) != 1 {
				t.Fatal("sample blanked or test indicator flashed", v.Texts())
			}
			assertRectPixelsEqual(t, "return action", before, v.Image(), r.Bounds)
		}
		q.flushOne()
		v.Frame()
		if !v.HasText(i18n.Text("tail.verify")) || s.localTests[p.Pin].tail != last {
			t.Fatal("error lost previous test", v.Texts())
		}
		assertRectPixelsEqual(t, "return action", before, v.Image(), r.Bounds)
		svc.err = nil
		must(t, v.Click(testTail))
		must(t, v.Click(back))
		q.flushOne()
		if s.diagnostics != nil || s.localTests[p.Pin].tail != last {
			t.Fatal("late test updated closed dialog")
		}
		s.applySnapshot(api.Snapshot{})
		if len(s.localTests) != 0 {
			t.Fatal("unpaired device retained test results")
		}
	}
}

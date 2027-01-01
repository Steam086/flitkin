package gui

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"flitkin/internal/api"
	"flitkin/internal/i18n"
)

func TestConnectionsOverviewRoutesWithoutRetargeting(t *testing.T) {
	defer i18n.SetLanguage(i18n.Language())
	for _, lang := range []i18n.Locale{i18n.English, i18n.Chinese} {
		i18n.SetLanguage(lang)
		for _, width := range []int{420, 764, windowWidth} {
			t.Run(fmt.Sprintf("%s/%d", lang, width), func(t *testing.T) {
				var q queuedAsyncTasks
				s := newPanel(t.Context(), testBackend(t))
				s.localName = "Workshop"
				s.taskRunner = q.runner
				s.prefs.ReducedMotion = width == 420
				now := time.Unix(1800000000, 0)
				snap := api.Snapshot{Capabilities: []string{api.TailAuto}, TailIPs: []string{"100.64.0.3"}, TailAvailable: true,
					Devices: []device{{Name: "Studio", Pin: "desk", Manual: true, Policy: "auto"}, {Name: strings.Repeat("Mobile", 10), Pin: "phone", Policy: "auto"}, {Name: "Guest", Pin: "temporary", Expires: 1}},
					States: map[string]api.Presence{
						"desk":      {Online: true, LANPeer: "192.0.2.1", Sending: i18n.Wire("route.lan")},
						"phone":     {HintSent: true, LastTest: &api.Diagnostic{Path: "derp", Micros: 8400, At: now}},
						"temporary": {Offline: true},
						"unpaired":  {Online: true, TailPeer: "100.64.0.4", Receiving: "Tailscale"},
					},
				}
				for i := 0; i < 10; i++ {
					name := fmt.Sprintf("Computer-%d", i)
					snap.Devices = append(snap.Devices, device{Name: name, Pin: name, Manual: true})
				}
				s.applySnapshot(snap)
				s.selected, s.picked = 0, true
				v := ui.NewTesterWith(s.view, width, 560, ui.TesterOptions{Dark: lang == i18n.Chinese, Now: now})
				v.Advance(time.Second)
				open := i18n.Text("connections.title")
				button, ok := v.AccessByRole(ui.RoleButton, open)
				near, _ := v.AccessByRole(ui.RoleButton, i18n.Text("nearby.title"))
				if !ok || button.Offscreen || button.Bounds.W < toolHeight || button.Bounds.X+button.Bounds.W > near.Bounds.X {
					t.Fatal("crowded overview action", button, near)
				}
				must(t, v.Click(open))
				v.Advance(time.Second)
				name := func(i int) string { return i18n.Text("connections.open", snap.Devices[i].Name) }
				first, a := v.AccessByRole(ui.RoleButton, name(0))
				phone, b := v.AccessByRole(ui.RoleButton, name(1))
				last, l := v.AccessByRole(ui.RoleButton, name(len(snap.Devices)-1))
				if !s.connections || !a || !b || !l || first.Offscreen || phone.Offscreen || !last.Offscreen || !phone.Focusable || !v.HasText(s.localName) || len(q.jobs) != 0 {
					t.Fatal("invalid map or extra probes", first, phone, last, v.Texts())
				}
				if first.Bounds.H != 104 || phone.Bounds.H != 104 || first.Bounds.X < 0 || phone.Bounds.X+phone.Bounds.W > float32(width) || width == 420 && first.Bounds.Y+first.Bounds.H > phone.Bounds.Y || width != 420 && first.Bounds.X+first.Bounds.W > phone.Bounds.X {
					t.Fatal("overlapping nodes", first.Bounds, phone.Bounds)
				}
				if !strings.Contains(first.Description, i18n.Text("route.sending")) || !strings.Contains(phone.Description, i18n.Text("guiTail.onDemand")) || !strings.Contains(phone.Description, i18n.Text("diagnostics.derp")) || !strings.Contains(phone.Description, i18n.Text("format.elapsed", 8.4)) || v.HasText("Tailscale · "+i18n.Text("route.receiving")) {
					t.Fatal("inaccessible routes or unknown peer included", first.Description, phone.Description)
				}
				before := cloneRGBA(v.Image())
				s.fileTask(func(post func(func())) {
					snap.States["desk"] = api.Presence{Receiving: "Tailscale"}
					post(func() { s.applySnapshot(snap) })
				})
				v.Advance(16 * time.Millisecond)
				assertRectPixelsEqual(t, "unrelated phone", before, v.Image(), phone.Bounds)
				if len(q.jobs) != 1 || !q.flushOne() {
					t.Fatal("unexpected asynchronous work")
				}
				v.Frame()
				if updated, _ := v.AccessByRole(ui.RoleButton, name(0)); !strings.Contains(updated.Description, i18n.Text("route.receiving")) || updated.Bounds != first.Bounds {
					t.Fatal("transfer did not change in place", updated)
				}
				assertRectPixelsEqual(t, "unrelated phone", before, v.Image(), phone.Bounds)
				must(t, v.Click(name(1)))
				if s.routePhone == nil || s.routePhone.Pin != "phone" || s.selected != 0 || !s.picked {
					t.Fatal("opening details retargeted recipient")
				}
				must(t, v.Click(i18n.Text("connections.back")))
				v.Advance(time.Second)
				if s.routePhone != nil || !s.connections {
					t.Fatal("failed to return to overview")
				}
				v.Scroll(first.Bounds.X+8, first.Bounds.Y+8, 0, 5000)
				if last, _ := v.AccessByRole(ui.RoleButton, name(len(snap.Devices)-1)); last.Offscreen || last.Bounds.H < 104 || last.Bounds.W != first.Bounds.W {
					t.Fatal("last node unreachable or misaligned", last.Bounds, first.Bounds)
				}
				v.Key(0, ui.KeyEscape)
				if s.connections || s.selected != 0 || len(q.jobs) != 0 || !v.HasText(i18n.Text("device.paired")) {
					t.Fatal("did not restore list")
				}
			})
		}
	}
}

func TestRouteTestCaptionsExpireWithoutProbing(t *testing.T) {
	defer i18n.SetLanguage(i18n.Language())
	for _, lang := range []i18n.Locale{i18n.English, i18n.Chinese} {
		i18n.SetLanguage(lang)
		var q queuedAsyncTasks
		s := newPanel(t.Context(), testBackend(t))
		s.localName = "Station"
		s.prefs.ReducedMotion = lang == i18n.English
		s.taskRunner = q.runner
		p := device{Name: "Mobile", Pin: "phone", Policy: "auto"}
		now := time.Date(2026, 3, 4, 16, 21, 0, 0, time.Local)
		check := &api.Diagnostic{At: now.Add(-routeSampleLifetime + 3*time.Second), Path: "peer", Micros: 9500}
		s.applySnapshot(api.Snapshot{Devices: []device{p}, Capabilities: []string{api.TailAuto}, TailAvailable: true, TailIPs: []string{"100.64.0.2"}, States: map[string]api.Presence{p.Pin: {LastTest: check}}})
		s.rememberTest(p, false, &api.Diagnostic{At: now, Micros: 1400, Origin: i18n.Wire("route.lan")})
		s.rememberTest(p, true, &api.Diagnostic{At: check.At.Add(-time.Minute), Path: "direct", Micros: 7000})
		s.openConnection(p)
		v := ui.NewTesterWith(s.view, 420, 560, ui.TesterOptions{Now: now, Dark: lang == i18n.Chinese})
		v.Advance(time.Second)
		lan := i18n.Text("format.elapsed", 1.4) + " · " + now.Format(i18n.Text("date.time"))
		tail := i18n.Text("diagnostics.peerRelay") + " · " + i18n.Text("format.elapsed", 9.5) + " · " + check.At.Format(i18n.Text("date.time"))
		l, lok := v.Access(lan)
		r, rok := v.Access(tail)
		state, _ := v.Find(i18n.Text("brand.tailscale") + " · " + i18n.Text("guiTail.onDemand"))
		if !lok || !rok || l.Offscreen || r.Offscreen || l.Bounds.Y+l.Bounds.H >= r.Bounds.Y || r.Bounds.Y < state.Y+state.H || !strings.Contains(r.Description, check.At.Format(i18n.Text("date.details"))) || v.HasText(i18n.Text("route.tailConnected")) {
			t.Fatalf("wrong measurement, timing, or connection: %v %v %v %v", l, r, state, v.Texts())
		}
		before := cloneRGBA(v.Image())
		v.Advance(2 * time.Second)
		if v.HasText(tail) || !v.HasText(i18n.Text("connections.last", check.At.Format(i18n.Text("date.short")))) || len(q.jobs) != 0 {
			t.Fatal("didn't retire stale path", v.Texts())
		}
		assertRectPixelsEqual(t, "unrelated LAN sample", before, v.Image(), l.Bounds)
		s.disconnected = true
		v.Frame()
		if v.HasText(lan) || v.HasText(tail) || !v.HasText(i18n.Text("brand.tailscale")+" · "+i18n.Text("status.unknown")) {
			t.Fatal("offline daemon reported active data", v.Texts())
		}
	}
}

func TestConnectionsKeyboardAndRetiredPeer(t *testing.T) {
	var q queuedAsyncTasks
	s := newPanel(t.Context(), testBackend(t))
	s.localName = "Workshop"
	s.taskRunner = q.runner
	p := device{Pin: "temporary", Name: "Visitor", Expires: 1}
	s.applySnapshot(api.Snapshot{Devices: []device{p}})
	s.connections = true
	v := ui.NewTester(s.view, 420, 560)
	label := i18n.Text("connections.open", p.Name)
	for range 6 {
		if b, _ := v.AccessByRole(ui.RoleButton, label); b.Focused {
			if !strings.Contains(b.Description, i18n.Text("trust.guest")) || !strings.Contains(b.Description, i18n.Text("status.disabled")) {
				t.Fatal("missing guest restrictions", b)
			}
			break
		}
		v.Key(0, ui.KeyTab)
	}
	v.Key(0, ui.KeySpace)
	if s.routePhone == nil || *s.routePhone != p || v.HasText(i18n.Text("route.preference")) {
		t.Fatal("could not open guest details from the keyboard", v.Texts())
	}
	must(t, v.Click(i18n.Text("trust.makeTrusted")))
	if s.prompt == nil || !v.HasText(i18n.Text("trust.confirm", i18n.Text("trust.makeTrusted"))) || len(q.jobs) != 0 {
		t.Fatal("overview covered the confirmation prompt", v.Texts())
	}
	must(t, v.Click(i18n.Text("action.cancel")))
	must(t, v.Click(label))
	s.applySnapshot(api.Snapshot{})
	v.Frame()
	if s.routePhone != nil || !s.connections || !v.HasText(i18n.Text("device.empty")) || v.HasText(label) || len(q.jobs) != 0 {
		t.Fatal("retired peer retained an action", v.Texts())
	}
	must(t, v.Click(i18n.Text("nav.backDevices")))
	if s.connections {
		t.Fatal("could not dismiss empty overview")
	}
}

func TestRouteSamplesRespectIdentityAndPolicy(t *testing.T) {
	s := newPanel(t.Context(), testBackend(t))
	p := device{Pin: "studio", Policy: "auto", Manual: true}
	lan := &api.Diagnostic{At: time.Now(), Origin: i18n.Wire("route.lan"), Micros: 4200}
	tail := &api.Diagnostic{At: lan.At, Path: "direct", Micros: 8600}
	s.rememberTest(p, true, tail)
	st := presence{lastTest: lan}
	m := s.routeStatus(p, st)
	if m.samples.lan != lan || m.samples.tail != tail || m.online || m.tail.state == connected {
		t.Fatalf("measurement promoted to live route: %+v", m)
	}
	p.Policy = "tail"
	if m := s.routeStatus(p, st); m.samples.lan != nil || m.samples.tail != tail {
		t.Fatal("disabled LAN retained timing")
	}
	p.Policy = ""
	if m := s.routeStatus(p, st); m.samples.tail != nil || m.samples.lan != lan {
		t.Fatal("disabled Tailscale retained timing")
	}
	p.Pin, p.Policy = "different", "auto"
	if m := s.routeStatus(p, presence{}); m.samples != (routeSamples{}) {
		t.Fatal("another peer inherited local tests")
	}
}

func TestMissingDiagnosticTimingIsNotZeroLatency(t *testing.T) {
	s := newPanel(t.Context(), testBackend(t))
	p := device{Pin: "phone", Name: "Mobile", Policy: "auto"}
	warning := &api.Diagnostic{TailWarning: i18n.Wire("tail.keySoon")}
	s.applySnapshot(api.Snapshot{Devices: []device{p}, States: map[string]api.Presence{p.Pin: {LastTest: warning}}})
	s.openConnection(p)
	s.diagnostics = &diagnosticView{}
	v := ui.NewTester(s.view, 420, 560)
	text := strings.Join(v.Texts(), "\n")
	if !v.HasText(i18n.Text("tail.keySoon")) || strings.Contains(text, i18n.Text("format.elapsed", 0.0)) || strings.Contains(text, warning.At.Local().Format(i18n.Text("date.details"))) {
		t.Fatal("missing fields rendered as measurements", text)
	}
}

func TestForgetClearsRouteTestsBeforeNextPoll(t *testing.T) {
	s := newPanel(t.Context(), testBackend(t))
	p := device{Pin: "studio", Name: "Studio", Policy: "auto"}
	s.applySnapshot(api.Snapshot{Devices: []device{p}})
	s.rememberTest(p, true, &api.Diagnostic{At: time.Now(), Path: "direct", Micros: 7200})
	s.confirmForget(p)
	s.prompt.confirm()
	if len(s.list) != 0 || len(s.localTests) != 0 {
		t.Fatal("a forgotten peer retained a local measurement")
	}
}

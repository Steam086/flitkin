package gui

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"flitkin/internal/api"
	"flitkin/internal/i18n"
)

func TestTailForegroundConfirmationUsesRequestDeadline(t *testing.T) {
	defer i18n.SetLanguage(i18n.Language())
	for _, lang := range []i18n.Locale{i18n.English, i18n.Chinese} {
		i18n.SetLanguage(lang)
		for _, outgoing := range []bool{false, true} {
			now := time.Unix(1800000000, 0)
			s := newPanel(t.Context(), testBackend(t))
			answer := make(chan bool, 1)
			s.tailPair = &tailPairView{joining: outgoing, answer: answer,
				discovery:  api.TailscaleDiscovery{DiscoverableUntil: now.Add(5 * time.Minute)},
				confirmReq: &api.TailPairRequest{Name: "Studio", PeerIP: "100.65.0.1", Code: "123456", Until: now.Add(120 * time.Second)}}
			v := ui.NewTesterWith(s.view, 420, 560, ui.TesterOptions{Now: now, Dark: outgoing})
			v.Advance(300 * time.Millisecond)
			confirm := i18n.Text("tailpair.confirm")
			button, ok := v.AccessByRole(ui.RoleButton, confirm)
			if !ok || button.Offscreen || !v.HasText(i18n.Text("tailpair.remaining", 120)) {
				t.Fatalf("missing confirmation deadline or action (%s): %v", lang, v.Texts())
			}
			code, _ := v.Find("123 456")
			before := cloneRGBA(v.Image())
			v.Advance(111 * time.Second)
			if b, _ := v.AccessByRole(ui.RoleButton, confirm); b.Bounds != button.Bounds || !v.HasText(i18n.Text("tailpair.remaining", 9)) {
				t.Fatalf("countdown moved confirmation action: %+v %v", b, v.Texts())
			}
			assertRectPixelsEqual(t, "verification code", before, v.Image(), code)
			v.Advance(9 * time.Second)
			if b, _ := v.AccessByRole(ui.RoleButton, confirm); !b.Disabled || !v.HasText(i18n.Text("tailpair.expired")) {
				t.Fatalf("expired request still actionable: %+v %v", b, v.Texts())
			}
			v.ClickAt(button.Bounds.X+4, button.Bounds.Y+4)
			if len(answer) != 0 {
				t.Fatal("approved expired request")
			}
		}
	}
}

func TestTailKnownPeerRequiresExplicitLocalOptIn(t *testing.T) {
	defer i18n.SetLanguage(i18n.Language())
	for _, lang := range []i18n.Locale{i18n.English, i18n.Chinese} {
		i18n.SetLanguage(lang)
		var q queuedAsyncTasks
		svc := &fakeTailPairService{fakeService: testBackend(t)}
		pc := device{Pin: strings.Repeat("ab", 32), Name: "Paired studio", Manual: true, Clipboard: true}
		svc.list = []device{pc, {Pin: "temporary", Name: "Temporary", Manual: true, Expires: 1}}
		s := newPanel(t.Context(), svc)
		s.prefs.ReducedMotion = lang == i18n.Chinese
		s.taskRunner = q.runner
		stale := api.Snapshot{Version: api.Version, Capabilities: []string{api.TailPair, api.TailAuto}, TailAvailable: true, Devices: slices.Clone(svc.list)}
		initial := stale
		initial.Devices = slices.Clone(stale.Devices)
		s.applySnapshot(initial)
		s.tailPair = &tailPairView{loaded: true, discovery: api.TailscaleDiscovery{Connected: true, CLIAvailable: true,
			KnownPeers: []api.TailPeer{{PairedPin: pc.Pin, Name: "Unverified", FlitKinName: "Forged"}, {PairedPin: "temporary"}, {PairedPin: "absent"}},
			Peers:      []api.TailPeer{{Name: "New computer", IP: "100.64.0.21"}}}}
		v := ui.NewTesterWith(s.view, 420, 560, ui.TesterOptions{Dark: lang == i18n.Chinese})
		v.Advance(time.Second)
		if !v.HasText(pc.Name) || !v.HasText(i18n.Text("guiTail.known")) || !v.HasText(i18n.Text("trust.guest")) ||
			strings.Contains(strings.Join(v.Texts(), " "), "Unverified") || v.HasText("Forged") || !v.HasText("New computer") || len(q.jobs) != 0 {
			t.Fatalf("wrong paired device or unsolicited change: %v", v.Texts())
		}
		sibling, ok := v.Find(i18n.Text("trust.guest"))
		if !ok {
			t.Fatal("missing temporary sibling")
		}
		before, gen := cloneRGBA(v.Image()), s.deviceGen.Load()
		check := func() {
			t.Helper()
			if s.list[0].Policy != "auto" || !v.HasText(i18n.Text("route.auto")) || len(q.jobs) > 1 || v.HasText(i18n.Text("route.locked")) {
				t.Fatalf("lost automatic route: %v %v", s.list, v.Texts())
			}
			assertRectPixelsEqual(t, "temporary device", before, v.Image(), sibling)
		}
		must(t, v.Click(i18n.Text("guiTail.enable")))
		check()
		v.Advance(16 * time.Millisecond)
		check()
		s.applyPolledSnapshot(stale, gen)
		v.Frame()
		check()
		if !q.flushOne() {
			t.Fatal("no route write")
		}
		s.applyPolledSnapshot(stale, gen)
		v.Frame()
		check()
		pc.Policy = "auto"
		if svc.list[0] != pc || svc.list[1].Policy != "" || svc.joinedTarget != "" || len(q.jobs) != 0 {
			t.Fatal("opt-in changed trust or another device", svc.list)
		}
		s.applySnapshot(stale)
		svc.list = nil
		v.Frame()
		must(t, v.Click(i18n.Text("guiTail.enable")))
		q.flushOne()
		v.Frame()
		if s.list[0].Policy != "" || !v.HasText("unknown phone") {
			t.Fatal("failure not visible in discovery", v.Texts())
		}
	}
}

func TestTailRouteOptInAndRepair(t *testing.T) {
	defer i18n.SetLanguage(i18n.Language())
	i18n.SetLanguage(i18n.English)
	for _, inviter := range []bool{false, true} {
		var q queuedAsyncTasks
		base := testBackend(t)
		pc := device{Pin: "studio", Name: "Studio", Manual: true, Inviter: inviter}
		base.list = []device{pc}
		svc := &reconnectService{Service: base}
		s := newPanel(t.Context(), svc)
		s.taskRunner = q.runner
		s.prefs.ReducedMotion = inviter
		stale := api.Snapshot{Version: api.Version, Capabilities: []string{api.TailAuto}, TailAvailable: true, Devices: slices.Clone(base.list)}
		initial := stale
		initial.Devices = slices.Clone(stale.Devices)
		s.applySnapshot(initial)
		s.openConnection(pc)
		v := ui.NewTesterWith(s.view, 720, 740, ui.TesterOptions{Dark: inviter})
		v.Advance(time.Second)
		trust, ok := v.Find(i18n.Text("trust.makeTemporary"))
		if !ok {
			t.Fatal(v.Texts())
		}
		before, gen := cloneRGBA(v.Image()), s.deviceGen.Load()
		check := func() {
			t.Helper()
			if s.routePhone.Policy != "auto" || s.list[0].Policy != "auto" || v.HasText(i18n.Text("route.locked")) {
				t.Fatalf("wrong optimistic route: %+v %v", s.routePhone, v.Texts())
			}
			assertRectPixelsEqual(t, "trust action", before, v.Image(), trust)
		}
		must(t, v.Click(i18n.Text("guiTail.enable")))
		check()
		v.Advance(16 * time.Millisecond)
		check()
		s.applyPolledSnapshot(stale, gen)
		v.Frame()
		check()
		q.flushOne()
		s.applyPolledSnapshot(stale, gen)
		v.Frame()
		check()
		issue := "tail.keyExpired"
		s.applySnapshot(api.Snapshot{Version: api.Version, Capabilities: stale.Capabilities, TailAvailable: true, Devices: slices.Clone(base.list),
			States: map[string]api.Presence{pc.Pin: {Online: true, LANPeer: "192.0.2.1", TailIssue: i18n.Wire(issue)}}})
		v.Frame()
		if !v.HasText(i18n.Text(issue)) || v.HasText(i18n.Text("route.tailConnected")) {
			t.Fatalf("missing localized issue or false connection: %v", v.Texts())
		}
		check()
		svc.err = api.Fail("TRANSFER_BUSY", i18n.Wire("route.waitReceive"))
		must(t, v.Click(i18n.Text("guiTail.retry")))
		check()
		v.Advance(16 * time.Millisecond)
		check()
		if retry, ok := v.AccessByRole(ui.RoleButton, i18n.Text("guiTail.retry")); !ok || !retry.Disabled || len(q.jobs) != 1 || !s.reconnectLocked(pc.Pin) {
			t.Fatal("retry not scoped to a single request", v.Texts())
		}
		q.flushOne()
		v.Frame()
		if svc.pin != pc.Pin || !v.HasText(i18n.Text("route.waitReceive")) || base.list[0].Policy != "auto" {
			t.Fatal("wrong repair target or no failure detail", svc.pin, v.Texts())
		}
		must(t, v.Click(i18n.Text("diagnostics.heading")))
		if !v.HasText(i18n.Text(issue)) {
			t.Fatal("missing diagnostic", v.Texts())
		}
	}
}

func TestTailPostPairCheckInWorker(t *testing.T) {
	defer i18n.SetLanguage(i18n.Language())
	i18n.SetLanguage(i18n.English)
	for _, tc := range []struct {
		manual, inviter bool
		result          string
	}{
		{true, false, "tail.dataVerified"},
		{true, true, "tail.dataFailed"},
		{false, false, "tail.phoneDemand"},
	} {
		t.Run(tc.result, func(t *testing.T) {
			svc := &fakeTailPairService{fakeService: testBackend(t)}
			peer := device{Name: "Studio", Pin: "studio", Manual: tc.manual, Inviter: tc.inviter, Policy: "auto"}
			svc.onJoin = func(string, func(context.Context, api.TailPairRequest) bool) (device, error) { return peer, nil }
			svc.onListen = func(func(api.TailscaleDiscovery), func(context.Context, api.TailPairRequest) bool) (device, error) {
				return peer, nil
			}
			s := newPanel(t.Context(), svc)
			var updates []func()
			s.taskRunner = func(work func(func(func()))) { work(func(apply func()) { updates = append(updates, apply) }) }
			s.tailPair = &tailPairView{}
			if tc.inviter || !tc.manual {
				s.runTailListen(s.tailPair)
			} else {
				s.joinTailPeer(s.tailPair, "studio")
			}
			if len(updates) < 2 {
				t.Fatal("pair saved and data check must be separate states")
			}
			updates[0]()
			v := ui.NewTesterWith(s.view, 420, 560, ui.TesterOptions{Dark: tc.inviter})
			v.Advance(200 * time.Millisecond)
			if !v.HasText(i18n.Text("guiTail.checking")) || v.HasText(i18n.Text("pair.verified", peer.Name)) {
				t.Fatal("claimed connection before check", v.Texts())
			}
			done, _ := v.Find(i18n.Text("action.done"))
			before := cloneRGBA(v.Image())
			for _, apply := range updates[1:] {
				apply()
			}
			v.Frame()
			v.Advance(16 * time.Millisecond)
			if !v.HasText(i18n.Text(tc.result)) || v.HasText(i18n.Text("guiTail.checking")) {
				t.Fatal("incorrect verification result", v.Texts())
			}
			assertRectPixelsEqual(t, "done", before, v.Image(), done)
			must(t, v.Click(i18n.Text("action.done")))
			if s.tailPair != nil {
				t.Fatal("paired dialog did not close")
			}
		})
	}
}

func TestTailBoundListenerShowsAndroidQRBeforeEnumeration(t *testing.T) {
	defer i18n.SetLanguage(i18n.Language())
	for _, lang := range []i18n.Locale{i18n.English, i18n.Chinese} {
		i18n.SetLanguage(lang)
		for _, width := range []int{420, windowWidth} {
			var q queuedAsyncTasks
			svc := &fakeTailPairService{fakeService: testBackend(t)}
			s := newPanel(t.Context(), svc)
			s.taskRunner = q.runner
			s.prefs.ReducedMotion = width == 420
			snap := api.Snapshot{Version: api.Version, Capabilities: []string{api.TailPair, api.TailAuto}, LocalPin: strings.Repeat("ef", 32)}
			s.applySnapshot(snap)
			now := time.Unix(1800000000, 0)
			d := api.TailscaleDiscovery{State: "running", Connected: true, SelfIPs: []string{"100.64.0.21"}, DiscoverableUntil: now.Add(5 * time.Minute)}
			s.tailPair = &tailPairView{discovery: d, loaded: true, refreshing: true, cancel: func() {}}
			v := ui.NewTesterWith(s.view, width, 560, ui.TesterOptions{Dark: lang == i18n.Chinese, Now: now})
			v.Advance(time.Second)
			if !v.HasText(i18n.Text("guiTail.searching")) || v.HasText(i18n.Text("tailpair.empty")) || v.HasText(i18n.Text("tailpair.cliMissing")) {
				t.Fatal("initial bound state advertised a false failure", v.Texts())
			}
			button, ok := v.AccessByRole(ui.RoleButton, i18n.Text("guiTail.androidQR"))
			manual, mok := v.AccessByRole(ui.RoleButton, i18n.Text("tailpair.manualButton"))
			if !ok || !mok || button.Offscreen || button.Bounds.X+button.Bounds.W > manual.Bounds.X || manual.Bounds.X+manual.Bounds.W > float32(width) {
				t.Fatal("unreachable QR or manual address", button, manual)
			}
			must(t, v.Click(i18n.Text("guiTail.androidQR")))
			if s.tailPair.qr == nil || s.tailPair.qrPayload != api.TailPairQR(s.localPin, d.SelfIPs[0]) || !v.HasText(i18n.Text("guiTail.scan")) {
				t.Fatal("missing local QR", v.Texts())
			}
			code, ok := v.AccessByRole(ui.RoleButton, i18n.Text("qr.enlarge"))
			back, bok := v.AccessByRole(ui.RoleButton, i18n.Text("guiTail.backList"))
			if !ok || !bok || code.Offscreen || back.Offscreen || code.Bounds.W < 192 || code.Bounds.Y+code.Bounds.H >= back.Bounds.Y {
				t.Fatal("QR or navigation clipped", code, back)
			}
			before := cloneRGBA(v.Image())
			s.tailPair.discovery.CLIAvailable = true
			s.tailPair.refreshing = false
			v.Frame()
			v.Advance(16 * time.Millisecond)
			assertRectPixelsEqual(t, "bound QR", before, v.Image(), code.Bounds)
			s.tailPair.discovery.DiscoverableUntil = v.Now().Add(time.Second)
			must(t, v.Click(i18n.Text("qr.enlarge")))
			v.Advance(time.Second)
			if s.tailPair.qr != nil || s.tailPair.zoomed || v.HasText(i18n.Text("guiTail.androidQR")) || len(q.jobs) != 0 {
				t.Fatal("QR survived its listener or changed discovery settings", v.Texts())
			}
			d.State = "cli_missing"
			d.DiscoverableUntil = v.Now().Add(time.Minute)
			s.tailPair.discovery = d
			snap.Capabilities = []string{api.TailPair}
			s.applySnapshot(snap)
			v.Frame()
			if !v.HasText(i18n.Text("tailpair.cliMissingHint")) || v.HasText(i18n.Text("guiTail.androidQR")) {
				t.Fatal("legacy fallback", v.Texts())
			}
		}
	}
}

func TestTailPhoneOnDemandAndKeyWarning(t *testing.T) {
	defer i18n.SetLanguage(i18n.Language())
	i18n.SetLanguage(i18n.English)
	s := newPanel(t.Context(), testBackend(t))
	p := device{Name: "Phone", Pin: "mobile", Policy: "auto"}
	d := &api.Diagnostic{TailWarning: i18n.Wire("tail.keySoon"), At: time.Unix(1800000000, 0)}
	s.applySnapshot(api.Snapshot{Capabilities: []string{api.TailAuto}, Devices: []device{p}, TailAvailable: true, TailIPs: []string{"100.64.0.42"},
		States: map[string]api.Presence{p.Pin: {HintSent: true, LastTest: d}}})
	s.openConnection(p)
	v := ui.NewTester(s.view, 720, 740)
	if !v.HasText(i18n.Text("guiTail.onDemand")) || v.HasText(i18n.Text("route.syncPending")) || v.HasText(i18n.Text("route.tailConnected")) {
		t.Fatal("on-demand phone incorrectly reported", v.Texts())
	}
	must(t, v.Click(i18n.Text("diagnostics.heading")))
	if !v.HasText(i18n.Text("tail.keySoon")) {
		t.Fatal("missing localized node key warning", v.Texts())
	}
}

func TestTailKnownPhoneQRRequiresExistingEnabledRoute(t *testing.T) {
	var q queuedAsyncTasks
	s := newPanel(t.Context(), testBackend(t))
	s.taskRunner = q.runner
	p := device{Name: "Phone", Pin: "phone"}
	snap := api.Snapshot{Version: api.Version, Capabilities: []string{api.TailAuto}, LocalPin: strings.Repeat("cd", 32),
		TailAvailable: true, TailIPs: []string{"100.64.0.2"}, Devices: []device{p}}
	s.applySnapshot(snap)
	s.openConnection(p)
	s.routeExpanded = true
	v := ui.NewTester(s.view, 720, 1050)
	label := i18n.Text("guiTail.androidQR")
	if v.HasText(label) {
		t.Fatal("offered a route QR for LAN-only phone")
	}
	p.Policy = "auto"
	snap.Devices = []device{p}
	s.applySnapshot(snap)
	v.Frame()
	must(t, v.Click(label))
	if !v.HasText(i18n.Text("qr.enlarged", label)) || len(q.jobs) != 0 || s.tailPair != nil || s.tailDiscoverable {
		t.Fatal("QR must only show the existing local endpoint", v.Texts())
	}
	snap.TailIPs = nil
	s.applySnapshot(snap)
	v.Frame()
	if v.HasText(label) || v.HasText(i18n.Text("qr.enlarged", label)) {
		t.Fatal("QR survived endpoint retirement", v.Texts())
	}
}

func TestTailManualMagicDNSRequiresCapability(t *testing.T) {
	defer i18n.SetLanguage(i18n.Language())
	i18n.SetLanguage(i18n.English)
	var q queuedAsyncTasks
	svc := &routeBackend{fakeService: testBackend(t)}
	s := newPanel(t.Context(), svc)
	s.taskRunner = q.runner
	pc := device{Pin: "studio", Name: "Studio", Manual: true, Policy: "auto"}
	snap := api.Snapshot{Version: api.Version, Devices: []device{pc}}
	s.applySnapshot(snap)
	s.openConnection(pc)
	s.routeExpanded = true
	v := ui.NewTester(s.view, 720, 1050)
	if v.HasText(i18n.Text("guiTail.manualHint")) || v.HasText(i18n.Text("guiTail.retry")) || !v.HasText(i18n.Text("address.enterTail")) {
		t.Fatal("unsupported MagicDNS or retry offered", v.Texts())
	}
	snap.Capabilities = []string{api.TailAuto}
	snap.TailAvailable = true
	s.applySnapshot(snap)
	s.computerAddress.ip = "studio.example.ts.net"
	v.Frame()
	if !v.HasText(i18n.Text("guiTail.manualHint")) {
		t.Fatal("MagicDNS not explained", v.Texts())
	}
	must(t, v.Click(i18n.Text("address.verify")))
	v.Advance(16 * time.Millisecond)
	if len(q.jobs) != 1 || svc.tail != "" {
		t.Fatal("manual check not queued")
	}
	q.flushOne()
	v.Frame()
	if svc.tail != "studio studio.example.ts.net" || !s.computerAddress.failed {
		t.Fatal("manual address was not verified by the daemon", svc.tail, v.Texts())
	}
}

func TestTailRefreshRetiresUnboundQR(t *testing.T) {
	var q queuedAsyncTasks
	svc := &fakeTailPairService{fakeService: testBackend(t)}
	s := newPanel(t.Context(), svc)
	s.taskRunner = q.runner
	s.applySnapshot(api.Snapshot{Version: api.Version, Capabilities: []string{api.TailPair, api.TailAuto}, LocalPin: strings.Repeat("ef", 32)})
	now := time.Unix(1800000000, 0)
	d := api.TailscaleDiscovery{State: "running", CLIAvailable: true, Connected: true, SelfIPs: []string{"100.64.0.21"}, DiscoverableUntil: now.Add(time.Minute)}
	s.tailPair = &tailPairView{loaded: true, discovery: d, cancel: func() {}}
	v := ui.NewTesterWith(s.view, 420, 560, ui.TesterOptions{Now: now})
	v.Advance(time.Second)
	svc.discovery = api.TailscaleDiscovery{State: "running", CLIAvailable: true, Connected: true}
	must(t, v.Click(i18n.Text("action.refresh")))
	must(t, v.Click(i18n.Text("guiTail.androidQR")))
	must(t, v.Click(i18n.Text("qr.enlarge")))
	if !s.tailPair.zoomed || !q.flushOne() {
		t.Fatal("missing pending refresh or QR")
	}
	v.Frame()
	if s.tailPair.qr != nil || s.tailPair.zoomed || !s.tailPair.discovery.DiscoverableUntil.IsZero() || v.HasText(i18n.Text("guiTail.androidQR")) {
		t.Fatal("lost binding restored old timer or QR", v.Texts())
	}
}

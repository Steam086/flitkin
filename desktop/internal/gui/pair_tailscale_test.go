package gui

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"flitkin/internal/api"
	"flitkin/internal/i18n"
)

type fakeTailPairService struct {
	*fakeService
	discovery    api.TailscaleDiscovery
	discoverable bool
	setErr       error
	setCalls     []bool
	joinedTarget string
	decidedID    string
	decidedCode  string
	decidedAllow bool
	onListen     func(show func(api.TailscaleDiscovery), confirm func(context.Context, api.TailPairRequest) bool) (api.Device, error)
	onJoin       func(target string, confirm func(context.Context, api.TailPairRequest) bool) (api.Device, error)
}

func (f *fakeTailPairService) Snapshot() (api.Snapshot, error) {
	return api.Snapshot{
		Version:          api.Version,
		Capabilities:     []string{api.TailPair, api.RestartDaemon},
		TailDiscoverable: f.discoverable,
	}, nil
}

func (f *fakeTailPairService) TailscaleDiscover(context.Context) (api.TailscaleDiscovery, error) {
	return f.discovery, nil
}

func (f *fakeTailPairService) TailscaleListen(ctx context.Context, show func(api.TailscaleDiscovery), confirm func(context.Context, api.TailPairRequest) bool) (api.Device, error) {
	if f.onListen != nil {
		return f.onListen(show, confirm)
	}
	d := f.discovery
	d.DiscoverableUntil = time.Now().Add(2 * time.Minute)
	show(d)
	<-ctx.Done()
	return api.Device{}, ctx.Err()
}

func (f *fakeTailPairService) TailscaleJoin(ctx context.Context, target string, confirm func(context.Context, api.TailPairRequest) bool) (api.Device, error) {
	f.joinedTarget = target
	if f.onJoin != nil {
		return f.onJoin(target, confirm)
	}
	return api.Device{}, errors.New("canceled")
}

func (f *fakeTailPairService) SetTailscaleDiscoverable(enabled bool) error {
	f.setCalls = append(f.setCalls, enabled)
	if f.setErr != nil {
		return f.setErr
	}
	f.discoverable = enabled
	return nil
}

func (f *fakeTailPairService) DecideTailPair(id, code string, allow bool) error {
	f.decidedID, f.decidedCode, f.decidedAllow = id, code, allow
	return nil
}

func TestTailscaleDiscoverableToggleNoFlickerStaleSnapshotAndRollback(t *testing.T) {
	old := i18n.Language()
	defer i18n.SetLanguage(old)
	i18n.SetLanguage(i18n.Chinese)

	var q queuedAsyncTasks
	base := testBackend(t)
	svc := &fakeTailPairService{fakeService: base}
	s := newPanel(t.Context(), svc)
	s.taskRunner = q.runner
	s.applySnapshot(api.Snapshot{
		Version:        api.Version,
		Capabilities:   []string{api.TailPair, api.RestartDaemon},
		DaemonInstance: "inst-1",
	})
	s.appearance.open = true
	s.settingsPage = settingsService

	for _, dark := range []bool{false, true} {
		v := ui.NewTesterWith(s.view, windowWidth, windowHeight, ui.TesterOptions{Dark: dark})
		v.Frame()
		versionRect, ok := v.Find(i18n.Text("service.version"))
		if !ok {
			t.Fatal("missing sibling service.version row")
		}
		before := *v.Image()
		before.Pix = bytes.Clone(before.Pix)

		// Capture poll generation BEFORE click to simulate a stale background poll.
		staleGen := s.deviceGen.Load()
		staleSnap := api.Snapshot{
			Version:          api.Version,
			Capabilities:     []string{api.TailPair, api.RestartDaemon},
			DaemonInstance:   "inst-1",
			TailDiscoverable: false,
		}

		// Click toggle -> optimistic update immediately, no sibling pixel change.
		must(t, v.Click(i18n.Text("tailpair.alwaysTitle")))
		if !s.tailDiscoverable || len(q.jobs) != 1 {
			t.Fatalf("optimistic toggle failed: discoverable=%v jobs=%d", s.tailDiscoverable, len(q.jobs))
		}
		v.Advance(16 * time.Millisecond)
		after := v.Image()
		for y := int(versionRect.Y); y < int(versionRect.Y+versionRect.H); y++ {
			start, end := before.PixOffset(int(versionRect.X), y), before.PixOffset(int(versionRect.X+versionRect.W), y)
			if !bytes.Equal(before.Pix[start:end], after.Pix[start:end]) {
				t.Fatalf("unrelated sibling flashed on row %d (dark=%v)", y, dark)
			}
		}

		// Inject stale snapshot during in-flight write -> must NOT revert toggle.
		s.applyPolledSnapshot(staleSnap, staleGen)
		v.Frame()
		if !s.tailDiscoverable {
			t.Fatal("stale snapshot reverted optimistic toggle during write")
		}

		// Rapid second click while first write is in flight -> coalesces to latest value (false -> true).
		must(t, v.Click(i18n.Text("tailpair.alwaysTitle")))
		must(t, v.Click(i18n.Text("tailpair.alwaysTitle")))
		if !s.tailDiscoverable || len(q.jobs) != 1 {
			t.Fatalf("coalescing failed: discoverable=%v jobs=%d", s.tailDiscoverable, len(q.jobs))
		}

		// Drain queued writes -> converges to true.
		for q.flushOne() {
		}
		v.Frame()
		if !s.tailDiscoverable || !svc.discoverable {
			t.Fatalf("did not converge on true: ui=%v svc=%v", s.tailDiscoverable, svc.discoverable)
		}

		// Inject stale snapshot even after write completes -> must still not revert.
		s.applyPolledSnapshot(staleSnap, staleGen)
		if !s.tailDiscoverable {
			t.Fatal("stale snapshot reverted acknowledged toggle after completion")
		}

		// Simulate write failure -> rolls back to true and shows error.
		svc.setErr = errors.New("save failed")
		must(t, v.Click(i18n.Text("tailpair.alwaysTitle")))
		if s.tailDiscoverable {
			t.Fatal("optimistic off did not apply")
		}
		for q.flushOne() {
		}
		v.Frame()
		if !s.tailDiscoverable || !v.HasText("save failed") {
			t.Fatalf("failed write did not roll back with error: discoverable=%v texts=%v", s.tailDiscoverable, v.Texts())
		}
		svc.setErr = nil
		// Reset back to false for next theme iteration.
		must(t, v.Click(i18n.Text("tailpair.alwaysTitle")))
		for q.flushOne() {
		}
	}
}

func TestTailscaleRefreshPreservesRowsAndThreeTabLayouts(t *testing.T) {
	old := i18n.Language()
	defer i18n.SetLanguage(old)

	for _, lang := range []i18n.Locale{i18n.Chinese, i18n.English} {
		i18n.SetLanguage(lang)
		for _, w := range []int{420, windowWidth} {
			var q queuedAsyncTasks
			svc := &fakeTailPairService{
				fakeService: testBackend(t),
				discovery: api.TailscaleDiscovery{
					State: "running", CLIAvailable: true, Connected: true, SelfName: "MacBook-Pro", SelfIPs: []string{"100.64.0.10"},
					Peers: []api.TailPeer{
						{Name: "Ubuntu-Server", OS: "Linux", IP: "100.64.0.20", Discoverable: true, SameUser: true},
					},
				},
			}
			s := newPanel(t.Context(), svc)
			s.taskRunner = q.runner
			s.applySnapshot(api.Snapshot{Version: api.Version, Capabilities: []string{api.TailPair}})
			s.startWelcome(api.Snapshot{Capabilities: []string{api.TailPair}})

			v := ui.NewTester(s.view, w, 580)
			// Verify all 3 tabs are present and visible in Welcome Guide.
			tailTab, ok := v.AccessByRole(ui.RoleRadio, i18n.Text("brand.tailscale"))
			if !ok || tailTab.Offscreen || tailTab.Bounds.W < 40 {
				t.Fatalf("Tailscale tab missing or clipped (%s/%d): %+v", lang, w, tailTab)
			}
			must(t, v.Click(i18n.Text("brand.tailscale")))
			if s.tailPair == nil {
				t.Fatalf("clicking Tailscale tab did not start Tailscale view (%s/%d)", lang, w)
			}
			// Simulate discovery arrival.
			s.tailPair.discovery = svc.discovery
			s.tailPair.discovery.DiscoverableUntil = time.Now().Add(time.Minute)
			s.tailPair.loaded = true
			s.tailPair.refreshing = false
			v.Frame()
			if !v.HasText("Ubuntu-Server") {
				t.Fatalf("discovered peer missing (%s/%d): %v", lang, w, v.Texts())
			}

			// Trigger background refresh: old row MUST remain visible during in-flight refresh.
			s.refreshTailPair(s.tailPair)
			v.Advance(16 * time.Millisecond)
			if !v.HasText("Ubuntu-Server") {
				t.Fatalf("peer row disappeared during refresh (%s/%d)", lang, w)
			}

			// Switch to manual address entry.
			must(t, v.Click(i18n.Text("tailpair.manualButton")))
			if !s.tailPair.manual || !v.HasText(i18n.Text("tailpair.manualHint")) {
				t.Fatalf("manual address view did not open (%s/%d)", lang, w)
			}
		}
	}
}

func TestPairTabsKeepDialogAndNavigationStable(t *testing.T) {
	defer i18n.SetLanguage(i18n.Language())
	qr, err := desktopQR("fixture", pairQRVersion)
	must(t, err)
	for _, lang := range []i18n.Locale{i18n.English, i18n.Chinese} {
		i18n.SetLanguage(lang)
		for _, tc := range []struct {
			width, height int
			dark, reduced bool
		}{
			{windowWidth, windowHeight, false, false},
			{420, 560, true, true},
			{759, 680, true, false},
			{760, 560, false, true},
		} {
			w, h := tc.width, tc.height
			t.Run(fmt.Sprintf("%s/%dx%d", lang, w, h), func(t *testing.T) {
				var q queuedAsyncTasks
				s := newPanel(t.Context(), &fakeTailPairService{fakeService: testBackend(t)})
				s.taskRunner = q.runner
				s.prefs.ReducedMotion = tc.reduced
				s.pairing = &pairingView{nets: qrTestAddresses(), qr: ui.NewBitmap(qr.Image(-1)).Pixelated(),
					invite: api.Invite{Code: "123456", Port: 54321, Until: time.Now().Add(time.Minute)}}
				v := ui.NewTesterWith(s.view, w, h, ui.TesterOptions{Dark: tc.dark})
				v.Advance(time.Second)
				nearby := "nearby.title"
				if w < 480 {
					nearby = "nearby.short"
				}
				bounds := func(role ui.Role, key string) ui.Rect {
					t.Helper()
					a, ok := v.AccessByRole(role, i18n.Text(key))
					if !ok || a.Offscreen {
						t.Fatalf("missing %s: %v", key, v.Texts())
					}
					return a.Bounds
				}
				geometry := func() [6]ui.Rect {
					t.Helper()
					return [6]ui.Rect{bounds(ui.RoleDialog, "device.add"), bounds(ui.RoleText, "device.add"), bounds(ui.RoleButton, "action.back"),
						bounds(ui.RoleRadio, nearby), bounds(ui.RoleRadio, "brand.tailscale"), bounds(ui.RoleRadio, "welcome.qr")}
				}
				want, before := geometry(), cloneRGBA(v.Image())
				if r := bounds(ui.RoleButton, "pair.enterCode"); r.H < buttonHeight+spaceXS {
					t.Fatalf("clipped QR actions: %v", r)
				}
				check := func() {
					t.Helper()
					if got := geometry(); got != want {
						t.Fatalf("pairing navigation moved: %v, want %v", got, want)
					}
					assertRectPixelsEqual(t, "pairing title", before, v.Image(), want[1])
					assertRectPixelsEqual(t, "back button", before, v.Image(), want[2])
				}
				switchTo := func(key string) {
					t.Helper()
					must(t, v.Click(i18n.Text(key)))
					if a, ok := v.AccessByRole(ui.RoleRadio, i18n.Text(key)); !ok || !a.Checked {
						t.Fatalf("did not switch to %s", key)
					}
					check()
					v.Advance(16 * time.Millisecond)
					check()
				}
				scrollResults := func(first, last, action string, footer ui.Rect) {
					t.Helper()
					row, ok := v.Find(first)
					if !ok || bounds(ui.RoleButton, action) != footer {
						t.Fatalf("missing %s or moved %s after discovery", first, action)
					}
					if a, ok := v.Access(last); !ok || !a.Offscreen {
						t.Fatalf("expected %s below the visible list", last)
					}
					v.Scroll(row.X+2, row.Y+2, 0, 5000)
					check()
					if a, ok := v.Access(last); !ok || a.Offscreen || bounds(ui.RoleButton, action) != footer {
						t.Fatalf("cannot reach %s without moving %s", last, action)
					}
				}
				switchTo("brand.tailscale")
				if s.tailPair == nil || len(q.jobs) != 1 {
					t.Fatal("missing pending discovery")
				}
				manual := bounds(ui.RoleButton, "tailpair.manualButton")
				s.tailPair.loaded, s.tailPair.refreshing = true, false
				s.tailPair.discovery = api.TailscaleDiscovery{Connected: true, CLIAvailable: true}
				v.Frame()
				check()
				for i := range 16 {
					s.tailPair.discovery.Peers = append(s.tailPair.discovery.Peers, api.TailPeer{Name: fmt.Sprintf("Studio-%d", i), IP: fmt.Sprintf("100.64.0.%d", i+1)})
				}
				v.Frame()
				check()
				scrollResults("Studio-0", "Studio-15", "tailpair.manualButton", manual)
				must(t, v.Click(i18n.Text("tailpair.manualButton")))
				check()
				switchTo(nearby)
				s.pairing.failure = ""
				v.Frame()
				stop := bounds(ui.RoleButton, "nearby.stop")
				s.pairing.invite = api.Invite{LocalID: "abcdef", Code: "654321", Until: v.Now().Add(time.Minute)}
				for i := range 16 {
					p := api.PairCandidate{ID: fmt.Sprintf("%06d", i), V4: netip.MustParseAddrPort("192.0.2.5:12345")}
					s.pairing.invite.Candidates = append(s.pairing.invite.Candidates, p)
				}
				v.Frame()
				check()
				scrollResults(pairAlias("000000"), pairAlias("000015"), "nearby.stop", stop)
				switchTo("welcome.qr")
				s.pairing.failure = i18n.Text("nearby.offline")
				v.Frame()
				check()
			})
		}
	}
}

func TestTailscaleIncomingModalApproveAndExternalWarning(t *testing.T) {
	old := i18n.Language()
	defer i18n.SetLanguage(old)
	i18n.SetLanguage(i18n.Chinese)

	var q queuedAsyncTasks
	svc := &fakeTailPairService{fakeService: testBackend(t)}
	s := newPanel(t.Context(), svc)
	s.taskRunner = q.runner
	req := api.TailPairRequest{
		ID: "inc-1", Name: "MacBook-Pro", PeerNode: "macbook-pro", PeerDNS: "macbook-pro.tail.ts.net",
		PeerIP: "100.64.0.10", PeerUser: "bob@example.com", PinPrefix: "aabbccdd",
		Code: "382196", SameUser: false, Until: time.Now().Add(2 * time.Minute),
	}
	s.applySnapshot(api.Snapshot{
		Version:          api.Version,
		Capabilities:     []string{api.TailPair},
		TailPairRequests: []api.TailPairRequest{req},
	})
	v := ui.NewTester(s.view, windowWidth, windowHeight)
	if !v.HasText("382 196") || !v.HasText(i18n.Text("tailpair.trustNotice")) || !v.HasText(i18n.Text("tailpair.externalUser", "bob@example.com")) {
		t.Fatalf("incoming modal missing required verification/trust/external details: %v", v.Texts())
	}
	must(t, v.Click(i18n.Text("tailpair.confirm")))
	v.Advance(16 * time.Millisecond)
	for q.flushOne() {
	}
	v.Frame()
	if svc.decidedID != "inc-1" || svc.decidedCode != "382196" || !svc.decidedAllow || len(s.tailPairRequests) != 0 {
		t.Fatalf("incoming approval failed: id=%q code=%q allow=%v remaining=%d", svc.decidedID, svc.decidedCode, svc.decidedAllow, len(s.tailPairRequests))
	}
}

func TestAddDeviceNoLANStillOffersTailscaleTab(t *testing.T) {
	old := i18n.Language()
	defer i18n.SetLanguage(old)
	i18n.SetLanguage(i18n.Chinese)

	var q queuedAsyncTasks
	svc := &fakeTailPairService{fakeService: testBackend(t)}
	s := newPanel(t.Context(), svc)
	s.taskRunner = q.runner
	s.applySnapshot(api.Snapshot{Version: api.Version, Capabilities: []string{api.TailPair}})
	// Simulate Add Device opened when there are zero LAN interfaces.
	s.pairing = &pairingView{failure: i18n.Text("nearby.offline")}
	v := ui.NewTester(s.view, windowWidth, windowHeight)
	if _, ok := v.AccessByRole(ui.RoleRadio, i18n.Text("brand.tailscale")); !ok {
		t.Fatalf("Tailscale tab unreachable when LAN is offline: %v", v.Texts())
	}
	must(t, v.Click(i18n.Text("brand.tailscale")))
	if s.tailPair == nil || s.pairing != nil {
		t.Fatalf("did not switch from offline LAN failure to Tailscale tab: tailPair=%v pairing=%v", s.tailPair, s.pairing)
	}
	_ = strings.TrimSpace("")
}

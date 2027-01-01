//go:build linux || windows

package gui

import (
	"context"
	"testing"
	"time"

	"flitkin/internal/api"
	"flitkin/internal/i18n"
	"github.com/egoist/mygo/ui"
)

type beaconPairDialog struct {
	api.Service
	t *testing.T
}

func (f beaconPairDialog) Pair(ctx context.Context, q api.PairRequest, show func(api.Invite), _ api.ConfirmPair) (device, error) {
	if !q.Bluetooth || !q.Discover {
		f.t.Error("GUI did not request the nearby beacon")
	}
	until := time.Now().Add(time.Minute)
	show(api.Invite{Code: "123456", LocalID: "ffffff", Until: until, Beacon: &api.Nearby{Until: until}})
	<-ctx.Done()
	return device{}, ctx.Err()
}

func testBeaconFallbackPreservesPairDialog(t *testing.T, delayFailure func() func()) {
	old, language := hasBeacon, i18n.Language()
	defer func() { hasBeacon = old; i18n.SetLanguage(language) }()
	hasBeacon = true
	for _, locale := range []i18n.Locale{i18n.English, i18n.Chinese} {
		i18n.SetLanguage(locale)
		for _, dark := range []bool{false, true} {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			fail := delayFailure()
			s := &panel{ctx: ctx, d: beaconPairDialog{t: t}, pairing: &pairingView{discover: true, nets: qrTestAddresses()}}
			s.prefs.ReducedMotion = dark
			updates := make(chan func(), 4)
			s.taskRunner = func(work func(func(func()))) {
				s.watchers.Go(func() { work(func(apply func()) { updates <- apply }) })
			}
			t.Cleanup(func() { cancel(); s.watchers.Wait() })
			next := func() func() {
				t.Helper()
				select {
				case f := <-updates:
					return f
				case <-ctx.Done():
					t.Fatal("missing invitation update")
					return nil
				}
			}
			s.runPair(s.pairing)
			next()()
			v := ui.NewTesterWith(s.view, 420, 560, ui.TesterOptions{Dark: dark})
			v.Frame()
			if !v.HasText(i18n.Text("pair.startBroadcast")) {
				t.Fatal("missing pending notice", v.Texts())
			}
			before := cloneRGBA(v.Image())
			code := qrBounds(t, v, "123456")
			check := func() {
				t.Helper()
				if qrBounds(t, v, "123456") != code {
					t.Fatal("Bluetooth status moved the pairing code", locale, dark, code, qrBounds(t, v, "123456"), v.Texts())
				}
				assertRectPixelsEqual(t, "pairing code", before, v.Image(), code)
			}
			v.Advance(16 * time.Millisecond)
			check()
			fail()
			fallback := next()
			v.Advance(16 * time.Millisecond)
			check()
			fallback()
			v.Frame()
			if !v.HasText(i18n.Text("pair.lanFallback", i18n.Text("bluetooth.discovery"))) {
				t.Fatal("missing LAN fallback", v.Texts())
			}
			check()
			v.Advance(300 * time.Millisecond)
			check()
			must(t, v.Click(i18n.Text("nearby.stop")))
			cancel()
			s.watchers.Wait()
			fallback()
			if s.pairing != nil {
				t.Fatal("late failure reopened the dialog")
			}
		}
	}
}

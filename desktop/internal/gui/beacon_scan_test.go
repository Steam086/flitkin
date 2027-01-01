//go:build darwin || linux || windows

package gui

import (
	"context"
	"encoding/binary"
	"net"
	"net/netip"
	"strings"
	"testing"
	"time"

	"flitkin/internal/api"
	"flitkin/internal/i18n"
	"github.com/egoist/mygo/ui"
)

func TestNearbyBluetoothResultAndLANRefresh(t *testing.T) {
	oldScan, oldAd := scanPairs, advertise
	t.Cleanup(func() { scanPairs, advertise = oldScan, oldAd })
	advertise = func(ctx context.Context, _ api.Nearby, _ func()) error { <-ctx.Done(); return nil }
	for _, welcome := range []bool{false, true} {
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		s := &panel{ctx: ctx}
		t.Cleanup(func() { cancel(); s.watchers.Wait() })
		if welcome {
			s.welcome = &welcomeGuide{step: welcomePair}
		}
		nets := []*net.IPNet{{IP: net.IPv4(192, 168, 1, 10), Mask: net.CIDRMask(24, 32)}}
		p := &pairingView{discover: true, nets: nets}
		s.pairing = p
		updates := make(chan func(), 10)
		s.taskRunner = func(work func(func(func()))) { s.watchers.Go(func() { work(func(f func()) { updates <- f }) }) }
		until := time.Now().Add(time.Minute).Truncate(time.Second)
		local := strings.Repeat("cd", 28)
		invite := api.Invite{Code: "123456", LocalID: local, Until: until, Beacon: &api.Nearby{Service: "464b5001-cdcd-cdcd-cdcd-cdcdcdcdcdcd", Until: until}}
		lan := make(chan api.Invite, 1)
		s.d = scanPairFixture{invite: invite, lan: lan}
		send := make(chan struct{}, 1)
		stopped := make(chan struct{})
		scanPairs = func(ctx context.Context, own string, show func([16]byte, []byte)) error {
			defer close(stopped)
			if own != invite.Beacon.Service {
				t.Error("scan missing local ID")
			}
			service := [16]byte{'F', 'K', 'P', 1}
			raw := make([]byte, 56)
			copy(raw, "FKP1")
			for i := 4; i < 32; i++ {
				raw[i] = 0xab
			}
			copy(service[4:], raw[4:16])
			binary.BigEndian.PutUint64(raw[32:], uint64(until.Unix()))
			for {
				select {
				case <-ctx.Done():
					return nil
				case <-send:
					show(service, append(raw, 4, 192, 168, 1, 5, 0x30, 0x39))
				}
			}
		}
		next := func() func() {
			t.Helper()
			select {
			case f := <-updates:
				return f
			case <-ctx.Done():
				t.Fatal("missing scan result")
				return nil
			}
		}
		s.runPair(p)
		next()()
		v := ui.NewTester(s.view, 420, 560)
		v.Advance(time.Second)
		s.windowBlur()
		send <- struct{}{}
		apply := next()
		v.Advance(16 * time.Millisecond)
		if !v.HasText(i18n.Text("nearby.searching")) {
			t.Fatal(v.Texts())
		}
		apply()
		v.Frame()
		if !v.HasText("ABABAB") || v.HasText(i18n.Text("nearby.searching")) {
			t.Fatal(v.Texts())
		}
		v.Advance(time.Second)
		before, row := cloneRGBA(v.Image()), qrBounds(t, v, "配对")
		lan <- api.Invite{LocalID: local, Code: invite.Code, Until: until}
		next()()
		v.Advance(16 * time.Millisecond)
		assertRectPixelsEqual(t, "nearby computer", before, v.Image(), row)
		must(t, v.Click("配对"))
		if !s.pairing.joining || s.pairing.draft.IP != "192.168.1.5" || s.pairing.draft.Port != "12345" || s.pairing.draft.LocalID != strings.Repeat("ab", 28) {
			t.Fatal("lost beacon identity", s.pairing.draft)
		}
		select {
		case <-stopped:
		case <-ctx.Done():
			t.Fatal("scan outlived invitation")
		}
		apply()
		if !s.pairing.joining {
			t.Fatal("stale scan result reopened discovery")
		}
		cancel()
		s.watchers.Wait()
	}
}

type scanPairFixture struct {
	api.Service
	invite api.Invite
	lan    <-chan api.Invite
}

func (d scanPairFixture) Pair(ctx context.Context, _ api.PairRequest, show func(api.Invite), _ api.ConfirmPair) (device, error) {
	show(d.invite)
	select {
	case <-ctx.Done():
	case inv := <-d.lan:
		show(inv)
		<-ctx.Done()
	}
	return device{}, ctx.Err()
}

func TestPhoneRequestPreservesNearbyInvitation(t *testing.T) {
	for _, welcome := range []bool{false, true} {
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		s := &panel{ctx: ctx}
		t.Cleanup(func() { cancel(); s.watchers.Wait() })
		if welcome {
			s.welcome = &welcomeGuide{step: welcomePair}
		}
		updates := make(chan func(), 4)
		s.taskRunner = func(work func(func(func()))) { s.watchers.Go(func() { work(func(f func()) { updates <- f }) }) }
		next := func() func() {
			t.Helper()
			select {
			case f := <-updates:
				return f
			case <-ctx.Done():
				t.Fatal("missing nearby update")
				return nil
			}
		}
		phone := api.PairCandidate{ID: strings.Repeat("ef", 16), Phone: netip.MustParseAddr("192.168.1.12")}
		invite := api.Invite{Code: "123456", LocalID: strings.Repeat("ab", 28), Until: time.Now().Add(time.Minute), Candidates: []api.PairCandidate{phone}}
		lan := make(chan api.Invite, 1)
		s.d = scanPairFixture{invite: invite, lan: lan}
		p := &pairingView{discover: true, nets: qrTestAddresses()}
		s.pairing = p
		s.runPair(p)
		next()()
		v := ui.NewTester(s.view, 420, 620)
		v.Advance(time.Second)
		label := i18n.Text("nearby.invitePhone")
		alias := i18n.Text("nearby.phone", "EFEFEF")
		code := invite.Code
		if welcome {
			code = pairCodeText(code)
		}
		before, rect := cloneRGBA(v.Image()), qrBounds(t, v, code)
		qrBounds(t, v, alias)
		must(t, v.Click(label))
		select {
		case id := <-p.phoneRequests:
			if id != phone.ID {
				t.Fatal(id)
			}
		default:
			t.Fatal("invitation not sent")
		}
		if s.pairing != p || p.joining || !v.HasText(code) {
			t.Fatal("left discovery on click", v.Texts())
		}
		phone.Requested = true
		invite.Candidates = []api.PairCandidate{phone}
		lan <- invite
		apply := next()
		v.Advance(16 * time.Millisecond)
		if !v.HasText(label) || v.HasText(i18n.Text("nearby.invited")) {
			t.Fatal("premature acknowledgement", v.Texts())
		}
		assertRectPixelsEqual(t, "pairing code", before, v.Image(), rect)
		apply()
		v.Advance(16 * time.Millisecond)
		if !v.HasText(i18n.Text("nearby.invited")) || !v.HasText(alias) || p.joining {
			t.Fatal(v.Texts())
		}
		assertRectPixelsEqual(t, "pairing code", before, v.Image(), rect)
		s.closePair()
		apply()
		if s.pairing != nil {
			t.Fatal("stale phone request restored discovery")
		}
		cancel()
		s.watchers.Wait()
	}
}

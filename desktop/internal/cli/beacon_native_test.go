//go:build linux || windows

package cli

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"net"
	"net/netip"
	"strings"
	"testing"
	"time"

	"flitkin/internal/api"
	"flitkin/internal/i18n"
)

type beaconPairFixture struct {
	api.Service
	ble      bool
	log      bytes.Buffer
	notified chan struct{}
	ended    chan struct{}
	cancel   context.CancelFunc
}

func (f *beaconPairFixture) Write(p []byte) (int, error) {
	n, err := f.log.Write(p)
	line := strings.TrimSpace(string(p))
	if line == i18n.Text("pair.broadcast") || line == i18n.Text("pair.lanFallback", i18n.Text("bluetooth.unavailable")) {
		close(f.notified)
	}
	return n, err
}

func (f *beaconPairFixture) Snapshot() (api.Snapshot, error) {
	caps := []string{"pair", "pair-local"}
	if f.ble {
		caps = append(caps, api.PairBLE)
	}
	return api.Snapshot{IPCVersion: 1, Capabilities: caps}, nil
}

func (f *beaconPairFixture) Pair(ctx context.Context, q api.PairRequest, show func(api.Invite), confirm api.ConfirmPair) (api.Device, error) {
	if q.Bluetooth != (q.Discover && f.ble) {
		return api.Device{}, errors.New("wrong Bluetooth request")
	}
	inv := api.Invite{Until: time.Now().Add(time.Minute), LocalID: fixtureSession, Code: "011234"}
	if q.Bluetooth {
		inv.Beacon = &api.Nearby{Service: "test", Until: inv.Until}
	}
	show(inv)
	if q.Bluetooth {
		inv.Beacon = nil
		show(inv)
		select {
		case <-f.notified:
		case <-ctx.Done():
			return api.Device{}, ctx.Err()
		}
		if f.cancel != nil {
			f.cancel()
			return api.Device{}, ctx.Err()
		}
	}
	if decision := confirm(ctx, "Phone", "654321"); !decision.Allow || decision.Trusted {
		return api.Device{}, errors.New("unexpected pairing decision")
	}
	return api.Device{Name: "Phone"}, nil
}

const fixtureSession = "0123456789abcdef0123456789abcdef83e04fb3a7bc96ae84edf87c"

func TestNativePairBeacon(t *testing.T) {
	original := advertisePair
	defer func() { advertisePair = original }()
	if original == nil {
		t.Fatal("missing Bluetooth advertiser")
	}
	for _, test := range []string{"nearby", "unavailable", "cancel", "old daemon", "qr"} {
		t.Run(test, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			f := &beaconPairFixture{ble: test != "old daemon", notified: make(chan struct{}), ended: make(chan struct{})}
			if test == "cancel" {
				f.cancel = cancel
			}
			advertisePair = func(ctx context.Context, n api.Nearby, ready func(), background bool) error {
				defer close(f.ended)
				if deadline, ok := ctx.Deadline(); !ok || deadline.After(n.Until) || n.Service != "test" || background {
					t.Error("wrong foreground advertisement")
				}
				if test == "unavailable" {
					return errors.New(i18n.Text("bluetooth.unavailable"))
				}
				ready()
				<-ctx.Done()
				return nil
			}
			mode := "--nearby"
			if test == "qr" {
				mode = "--qr"
			}
			c := command{ctx: ctx, in: strings.NewReader("654321\ntemporary\n"), log: f, tty: true,
				Service: f, flags: map[string]string{}, out: result{}}
			if err := c.parse([]string{"pair", mode, "--ip", "192.0.2.5"}); err != nil {
				t.Fatal(err)
			}
			err := c.run()
			if test == "cancel" && api.Code(err) != "CANCELLED" || test != "cancel" && err != nil {
				t.Fatalf("unexpected result: %v", err)
			}
			want := mode == "--nearby" && f.ble
			select {
			case <-f.ended:
				if !want {
					t.Fatal("unexpected broadcast")
				}
			default:
				if want {
					t.Fatal("broadcast outlived invitation")
				}
			}
			log := f.log.String()
			if strings.Count(log, i18n.Text("pair.broadcast")) != 0 && (!want || test == "unavailable") {
				t.Fatal("false ready notification")
			}
			if test == "nearby" && strings.Count(log, i18n.Text("pair.broadcast")) != 1 {
				t.Fatal("missing or repeated broadcast notice")
			}
			if test == "unavailable" && !strings.Contains(log, i18n.Text("pair.lanFallback", i18n.Text("bluetooth.unavailable"))) {
				t.Fatal("missing LAN fallback")
			}
		})
	}
}

func TestNativeJoinNearbyBLE(t *testing.T) {
	oldScan, oldAvail, oldBrowse, oldIfaces := scanPair, beaconAvailable, browseNearbyPairs, pairingInterfaces
	t.Cleanup(func() {
		scanPair, beaconAvailable, browseNearbyPairs, pairingInterfaces = oldScan, oldAvail, oldBrowse, oldIfaces
	})
	if oldScan == nil || oldAvail == nil {
		t.Fatal("missing native Bluetooth scanner")
	}
	lanNet := &net.IPNet{IP: net.IPv4(192, 168, 1, 10), Mask: net.CIDRMask(24, 32)}
	pairingInterfaces = func() []*net.IPNet { return []*net.IPNet{lanNet} }

	t.Run("ble-only", func(t *testing.T) {
		beaconAvailable = func() bool { return true }
		browseNearbyPairs = func(ctx context.Context, _ []*net.IPNet, _ string, _ []api.Device, ble bool, _ func([]api.PairCandidate)) error {
			if !ble {
				t.Error("expected Bluetooth-assisted browse")
			}
			<-ctx.Done()
			return ctx.Err()
		}
		stopped := make(chan struct{})
		scanPair = func(ctx context.Context, own string, show func([16]byte, []byte)) error {
			defer close(stopped)
			if own != "" {
				t.Errorf("scan-only join should pass empty own UUID, got %q", own)
			}
			service := [16]byte{'F', 'K', 'P', 1}
			raw := make([]byte, 56)
			copy(raw, "FKP1")
			for i := 4; i < 32; i++ {
				raw[i] = 0xcd
			}
			copy(service[4:], raw[4:16])
			binary.BigEndian.PutUint64(raw[32:], uint64(time.Now().Add(time.Minute).Unix()))
			show(service, append(raw, 4, 192, 168, 1, 22, 0x30, 0x39))
			<-ctx.Done()
			return nil
		}
		svc := &joinNearbyFixture{}
		var log bytes.Buffer
		c := command{
			ctx:     t.Context(),
			in:      strings.NewReader("1\n654321\n654321\ntemporary\n"),
			log:     &log,
			tty:     true,
			Service: svc,
			flags:   map[string]string{},
			out:     result{},
		}
		if err := c.parse([]string{"pair", "join", "--nearby"}); err != nil {
			t.Fatal(err)
		}
		if err := c.run(); err != nil {
			t.Fatal(err)
		}
		select {
		case <-stopped:
		case <-time.After(time.Second):
			t.Fatal("BLE scan outlived selection")
		}
		want := api.JoinRequest{LocalID: strings.Repeat("cd", 28), IP: "192.168.1.22", Port: "12345", Code: "654321"}
		if svc.got != want || !svc.decision.Allow || svc.decision.Trusted {
			t.Fatalf("unexpected BLE join: %+v %+v", svc.got, svc.decision)
		}
	})

	t.Run("ble-fallback-to-lan", func(t *testing.T) {
		beaconAvailable = func() bool { return true }
		bleFailed := make(chan struct{})
		scanPair = func(context.Context, string, func([16]byte, []byte)) error {
			defer close(bleFailed)
			return errors.New(i18n.Text("bluetooth.unavailable"))
		}
		browseNearbyPairs = func(ctx context.Context, _ []*net.IPNet, _ string, _ []api.Device, _ bool, show func([]api.PairCandidate)) error {
			<-bleFailed
			show([]api.PairCandidate{{ID: strings.Repeat("ef", 28), V4: netip.MustParseAddrPort("192.168.1.33:54321")}})
			<-ctx.Done()
			return ctx.Err()
		}
		svc := &joinNearbyFixture{}
		var log bytes.Buffer
		c := command{
			ctx:     t.Context(),
			in:      strings.NewReader("1\n111222\n654321\ntrusted\n"),
			log:     &log,
			tty:     true,
			Service: svc,
			flags:   map[string]string{},
			out:     result{},
		}
		if err := c.parse([]string{"pair", "join", "--nearby"}); err != nil {
			t.Fatal(err)
		}
		if err := c.run(); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(log.String(), i18n.Text("pair.lanFallback", i18n.Text("bluetooth.unavailable"))) {
			t.Fatalf("missing LAN fallback notice: %s", log.String())
		}
		if svc.got.IP != "192.168.1.33" || svc.got.Port != "54321" {
			t.Fatalf("did not join LAN candidate after BLE failure: %+v", svc.got)
		}
	})

	t.Run("no-dbus-skips-ble", func(t *testing.T) {
		beaconAvailable = func() bool { return false }
		scanPair = func(context.Context, string, func([16]byte, []byte)) error {
			t.Error("BLE scanner invoked when unavailable")
			return nil
		}
		browseNearbyPairs = func(ctx context.Context, _ []*net.IPNet, _ string, _ []api.Device, ble bool, show func([]api.PairCandidate)) error {
			if ble {
				t.Error("expected LAN-only browse when Bluetooth unavailable")
			}
			show([]api.PairCandidate{{ID: strings.Repeat("ef", 28), V4: netip.MustParseAddrPort("192.168.1.44:54321")}})
			<-ctx.Done()
			return ctx.Err()
		}
		svc := &joinNearbyFixture{}
		var log bytes.Buffer
		c := command{
			ctx:     t.Context(),
			in:      strings.NewReader("1\n111222\n654321\ntrusted\n"),
			log:     &log,
			tty:     true,
			Service: svc,
			flags:   map[string]string{},
			out:     result{},
		}
		if err := c.parse([]string{"pair", "join", "--nearby"}); err != nil {
			t.Fatal(err)
		}
		if err := c.run(); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(log.String(), i18n.Text("bluetooth.unavailable")) {
			t.Fatalf("spurious Bluetooth warning when unavailable: %s", log.String())
		}
	})
}

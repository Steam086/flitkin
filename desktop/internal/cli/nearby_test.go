package cli

import (
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"net"
	"net/netip"
	"runtime"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"flitkin/internal/api"
	"flitkin/internal/i18n"
	"flitkin/internal/ipc"
)

type nearbyFixture struct {
	api.Service
	requests  chan api.PairRequest
	decisions chan api.PairDecision
}

func (s *nearbyFixture) Snapshot() (api.Snapshot, error) {
	return api.Snapshot{IPCVersion: 1, Capabilities: []string{"pair", "pair-local"}}, nil
}

func (s *nearbyFixture) Pair(ctx context.Context, req api.PairRequest, show func(api.Invite), confirm api.ConfirmPair) (api.Device, error) {
	s.requests <- req
	inv := api.Invite{Code: "012345", Port: 54321, Until: time.Now().Add(time.Minute), Text: "fixture-QR"}
	if req.Discover {
		inv.LocalID = strings.Repeat("ac", 28)
	}
	show(inv)
	if req.Discover {
		inv.Candidates = []api.PairCandidate{{ID: strings.Repeat("de", 28)}}
		show(inv)
		inv.Candidates = nil
		show(inv)
	}
	s.decisions <- confirm(ctx, "Demo", "654321")
	return api.Device{Name: "Demo"}, nil
}

func TestNearbyInvitationOverIPC(t *testing.T) {
	if runtime.GOOS == "darwin" {
		t.Setenv("TMPDIR", "/private/tmp")
	}
	root := t.TempDir()
	listener, err := ipc.Listen(root)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	client, err := ipc.New(root)
	if err != nil {
		t.Fatal(err)
	}
	server := &nearbyFixture{requests: make(chan api.PairRequest, 1), decisions: make(chan api.PairDecision, 1)}
	ctx, stop := context.WithTimeout(t.Context(), 10*time.Second)
	done := make(chan error, 1)
	go func() { done <- listener.Serve(ctx, server) }()
	defer func() {
		stop()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	old := i18n.Language()
	defer i18n.SetLanguage(old)
	for _, test := range []struct {
		mode, input string
		lang        i18n.Locale
		want        api.PairDecision
	}{
		{"--nearby", "654321\ntrusted\n", i18n.Chinese, api.PairDecision{Allow: true, Trusted: true}},
		{"--nearby", "654321\ntemporary\n", i18n.English, api.PairDecision{Allow: true}},
		{"--nearby", "000000\ntrusted\n", i18n.English, api.PairDecision{}},
		{"--qr", "654321\ntemporary\n", i18n.English, api.PairDecision{Allow: true}},
	} {
		i18n.SetLanguage(test.lang)
		var log bytes.Buffer
		c := command{ctx: ctx, in: strings.NewReader(test.input), log: &log, tty: true, flags: map[string]string{}, out: result{}, Service: client}
		const ip = "192.0.2.13"
		if err := c.parse([]string{"pair", test.mode, "--ip", ip}); err != nil {
			t.Fatal(err)
		}
		err := c.run()
		if (err == nil) != test.want.Allow {
			t.Fatalf("unexpected approval outcome for %s: %v", test.mode, err)
		}
		discover := test.mode == "--nearby"
		select {
		case got := <-server.requests:
			if got != (api.PairRequest{IP: ip, Discover: discover}) {
				t.Fatal("wrong pairing mode", got)
			}
		case <-ctx.Done():
			t.Fatal("missing invitation request")
		}
		select {
		case got := <-server.decisions:
			if got != test.want {
				t.Fatal("confirmation mismatch", got)
			}
		case <-ctx.Done():
			t.Fatal("missing confirmation")
		}
		text := log.String()
		if discover {
			if strings.Count(text, "012345") != 1 || strings.Count(text, "ACACAC") != 1 || !strings.Contains(text, "Ctrl+C") ||
				!strings.Contains(text, i18n.Text("nearby.instructions")) || strings.Contains(text, "acacacac") ||
				strings.Contains(text, "dededede") || strings.Contains(text, "fixture-QR") || strings.Contains(text, ip) {
				t.Fatal("show only the short local identifier and a single invitation")
			}
		} else if !strings.Contains(text, ip) || strings.Contains(text, "Ctrl+C") {
			t.Fatal("QR flow changed")
		}
	}
}

type interruptedPair struct {
	nearbyFixture
	stop context.CancelFunc
}

func (s *interruptedPair) Pair(ctx context.Context, _ api.PairRequest, _ func(api.Invite), _ api.ConfirmPair) (api.Device, error) {
	s.stop()
	return api.Device{}, ctx.Err()
}

func TestNearbyInterrupt(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	c := command{ctx: ctx, tty: true, Service: &interruptedPair{stop: cancel}, flags: map[string]string{}, out: result{}}
	if err := c.parse([]string{"pair", "--nearby", "--ip", "192.0.2.1"}); err != nil {
		t.Fatal(err)
	}
	if err := c.run(); api.Code(err) != "CANCELLED" || err.Error() != i18n.Text("pair.canceled") {
		t.Fatal("missing localized cancellation", err)
	}
}

func TestNearbyRequiresExplicitSupportedMode(t *testing.T) {
	for _, tt := range []struct {
		args string
		tty  bool
		code string
	}{
		{"pair --nearby", false, "APPROVAL_REQUIRED"},
		{"pair join --nearby", false, "APPROVAL_REQUIRED"},
		{"pair --nearby --qr", true, "INVALID_ARGUMENT"},
		{"pair join --nearby --qr", true, "INVALID_ARGUMENT"},
		{"pair --nearby --ip 192.0.2.1", true, "UNSUPPORTED_CAPABILITY"},
		{"pair join --nearby", true, "UNSUPPORTED_CAPABILITY"},
		{"status --nearby", true, "INVALID_ARGUMENT"},
	} {
		c := command{ctx: t.Context(), tty: tt.tty, Service: &approvals{}, flags: map[string]string{}, out: result{}}
		if err := c.parse(strings.Fields(tt.args)); err != nil {
			t.Fatal(err)
		}
		if err := c.run(); api.Code(err) != tt.code {
			t.Fatalf("%s: %v", tt.args, err)
		}
	}
}

type joinNearbyFixture struct {
	api.Service
	got      api.JoinRequest
	decision api.PairDecision
}

func (f *joinNearbyFixture) Snapshot() (api.Snapshot, error) {
	return api.Snapshot{IPCVersion: 1, Capabilities: []string{"pair", "pair-local"}}, nil
}

func (f *joinNearbyFixture) Join(ctx context.Context, req api.JoinRequest, confirm api.ConfirmPair) (api.Device, error) {
	f.got = req
	f.decision = confirm(ctx, "Studio", "654321")
	return api.Device{Name: "Studio", Pin: strings.Repeat("b", 64)}, nil
}

func TestNearbyJoinLAN(t *testing.T) {
	oldBrowse, oldScan, oldAvail, oldIfaces := browseNearbyPairs, scanPair, beaconAvailable, pairingInterfaces
	t.Cleanup(func() {
		browseNearbyPairs, scanPair, beaconAvailable, pairingInterfaces = oldBrowse, oldScan, oldAvail, oldIfaces
	})
	scanPair = nil
	beaconAvailable = nil
	lanNet := &net.IPNet{IP: net.IPv4(192, 168, 1, 10), Mask: net.CIDRMask(24, 32)}
	pairingInterfaces = func() []*net.IPNet { return []*net.IPNet{lanNet} }
	peerID := strings.Repeat("ab", 28)
	stopped := make(chan struct{})
	browseNearbyPairs = func(ctx context.Context, nets []*net.IPNet, _ string, _ []api.Device, ble bool, show func([]api.PairCandidate)) error {
		defer close(stopped)
		if ble || len(nets) != 1 || !nets[0].IP.Equal(lanNet.IP) {
			t.Errorf("unexpected browse args: ble=%v nets=%v", ble, nets)
		}
		show([]api.PairCandidate{{ID: peerID, V4: netip.MustParseAddrPort("192.168.1.5:54321")}})
		<-ctx.Done()
		return ctx.Err()
	}

	svc := &joinNearbyFixture{}
	var log bytes.Buffer
	c := command{
		ctx:     t.Context(),
		in:      strings.NewReader("1\n012 345\n654 321\ntrusted\n"),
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
		t.Fatal("LAN discovery outlived selection")
	}
	want := api.JoinRequest{LocalID: peerID, IP: "192.168.1.5", Port: "54321", Code: "012345"}
	if svc.got != want || !svc.decision.Allow || !svc.decision.Trusted {
		t.Fatalf("unexpected join request or decision: %+v %+v", svc.got, svc.decision)
	}
	if !strings.Contains(log.String(), "ABABAB") || !strings.Contains(log.String(), "192.168.1.5:54321") {
		t.Fatalf("missing candidate display in log: %s", log.String())
	}
}

func TestLANSelectionBetweenRefreshes(t *testing.T) {
	for _, mode := range []string{"withdrawn", "queued", "expired", "live"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				hints := make(chan lanPairHint, 1)
				h := lanPairHint{id: strings.Repeat("ab", 28), addr: netip.MustParseAddrPort("192.168.1.5:54321")}
				var last []api.PairCandidate
				done := make(chan error, 1)
				go func() {
					done <- trackLANPairs(ctx, nil, nil, false, hints, func(list []api.PairCandidate) { last = list })
				}()
				synctest.Wait()
				time.Sleep(100 * time.Millisecond)
				hints <- h
				time.Sleep(200 * time.Millisecond)
				synctest.Wait()
				if len(last) != 1 || last[0].V4 != h.addr {
					t.Fatal("initial invitation missing")
				}
				h.remove = true
				switch mode {
				case "expired":
					time.Sleep(9800 * time.Millisecond)
				case "withdrawn":
					hints <- h
					synctest.Wait()
				}
				cancel()
				if mode == "queued" {
					synctest.Wait()
					hints <- h
				}
				close(hints)
				if err := <-done; err != context.Canceled || (len(last) == 1) != (mode == "live") {
					t.Fatalf("selection used stale LAN results: %v, %v", last, err)
				}
			})
		})
	}
}

func TestNearbyJoinRechecksChoice(t *testing.T) {
	oldBrowse, oldScan, oldAvail, oldIfaces := browseNearbyPairs, scanPair, beaconAvailable, pairingInterfaces
	t.Cleanup(func() {
		browseNearbyPairs, scanPair, beaconAvailable, pairingInterfaces = oldBrowse, oldScan, oldAvail, oldIfaces
	})
	pairingInterfaces = func() []*net.IPNet {
		return []*net.IPNet{{IP: net.IPv4(192, 168, 1, 10), Mask: net.CIDRMask(24, 32)}}
	}
	beaconAvailable = nil
	for _, mode := range []string{"withdrawn", "moved", "reappeared", "expired BLE", "last withdrawal"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				scanPair = nil
				if mode == "expired BLE" {
					scanPair = func(ctx context.Context, _ string, show func([16]byte, []byte)) error {
						data := make([]byte, 56)
						copy(data, "FKP1")
						binary.BigEndian.PutUint64(data[32:], uint64(time.Now().Add(time.Minute).Unix()))
						show([16]byte{'F', 'K', 'P', 1}, append(data, 4, 192, 168, 1, 5, 0xd4, 0x31))
						<-ctx.Done()
						return ctx.Err()
					}
				}
				browseNearbyPairs = func(ctx context.Context, _ []*net.IPNet, _ string, _ []api.Device, _ bool, show func([]api.PairCandidate)) error {
					if mode != "expired BLE" {
						p := api.PairCandidate{ID: strings.Repeat("ab", 28), V4: netip.MustParseAddrPort("192.168.1.5:54321")}
						show([]api.PairCandidate{p})
						if mode == "last withdrawal" {
							<-ctx.Done()
							for range 32 {
								show([]api.PairCandidate{p})
							}
							show(nil)
							return ctx.Err()
						}
						show(nil)
						if mode == "moved" {
							p.V4 = netip.MustParseAddrPort("192.168.1.7:54321")
						}
						if mode != "withdrawn" {
							show([]api.PairCandidate{p})
						}
					}
					<-ctx.Done()
					return ctx.Err()
				}
				svc := &joinNearbyFixture{}
				reader, writer := io.Pipe()
				var log bytes.Buffer
				c := command{ctx: t.Context(), in: reader, log: &log, Service: svc, tty: true, out: result{}, flags: map[string]string{}}
				if err := c.parse([]string{"pair", "join", "--nearby"}); err != nil {
					t.Fatal(err)
				}
				done := make(chan error, 1)
				go func() { done <- c.run() }()
				synctest.Wait()
				time.Sleep(11 * time.Second)
				go func() {
					defer writer.Close()
					io.WriteString(writer, "1\n012345\n654321\ntrusted\n")
				}()
				err := <-done
				reader.Close()
				shortID := "ABABAB"
				if mode == "expired BLE" {
					shortID = "000000"
				}
				prompt := i18n.Text("cli.enterDeviceCode", i18n.Text("nearby.computer", shortID))
				if mode == "reappeared" {
					if err != nil || svc.got.IP != "192.168.1.5" || !strings.Contains(log.String(), prompt) {
						t.Fatal("returned invitation lost its number", err)
					}
				} else if err == nil || err.Error() != i18n.Text("pair.expired") || svc.got.IP != "" ||
					strings.Contains(log.String(), prompt) {
					t.Fatal("selected an inactive invitation", err, log.String())
				}
			})
		})
	}
}

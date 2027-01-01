package core

import (
	"context"
	"errors"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"flitkin/internal/api"
	"flitkin/internal/files"
	"flitkin/internal/i18n"
)

const (
	lookupClient = "100.64.0.17"
	lookupServer = "100.64.0.9"
)

// Pairing is already complete; no pairing endpoint is open on either side.
func tailLookupFixture(t *testing.T, policy, saved string) (*Engine, device) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	e := startTestTailEngine(t, ctx)
	host := startTestTailEngine(t, ctx)
	peer := device{Pin: fingerprint(host.d.cert.Certificate[0]), Name: "Renamed server", Computer: true, Policy: policy, TailIP: saved}
	client := device{Pin: fingerprint(e.d.cert.Certificate[0]), Name: "Laptop", Computer: true, Inviter: true, Policy: "tail"}
	must(t, e.d.save(peer))
	must(t, host.d.save(client))
	host.mu.Lock()
	host.monitor(client)
	host.mu.Unlock()
	mesh := newTailMesh()
	mesh.attach(e, lookupClient, func() []byte {
		return tailStatusJSON("Laptop", lookupClient, 1, []tailStatusNode{
			{HostName: "files", DNSName: "files.example.ts.net.", UserID: 1, OS: "linux", Online: true, TailscaleIPs: []net.IP{net.ParseIP(lookupServer)}},
			{HostName: "other", UserID: 1, OS: "linux", Online: true, TailscaleIPs: []net.IP{net.ParseIP("100.64.0.8")}},
		}, nil)
	})
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	must(t, err)
	var wg sync.WaitGroup
	wg.Go(func() {
		for {
			raw, err := l.Accept()
			if err != nil {
				return
			}
			wg.Go(func() { host.serveTail(sampleConn{raw}) })
		}
	})
	t.Cleanup(func() { cancel(); l.Close(); wg.Wait() })
	e.d.dialTail = func(ctx context.Context, p device) (*channel, error) {
		if p.Pin != peer.Pin || p.TailIP != lookupServer {
			return nil, errUnknown
		}
		loop := net.ParseIP("127.0.0.1")
		c, err := e.d.dialPinned(ctx, route{loop, loop}, l.Addr().(*net.TCPAddr).Port, computerTailALPN, p.Pin)
		if err == nil {
			c.remote = net.ParseIP(lookupServer)
		}
		return c, err
	}
	return e, peer
}

func waitMatchedTail(t *testing.T, e *Engine, p device) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		s, err := e.Snapshot()
		must(t, err)
		if s.States[p.Pin].TailPeer == lookupServer {
			got, err := e.d.readPair(p.Pin)
			must(t, err)
			if got.TailIP != lookupServer || got.Policy != "auto" || got.Name != p.Name {
				t.Fatal("unverified or destructive update")
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("no verified Tailscale standby without LAN")
}

func TestTailKnownPeerAutomaticAddress(t *testing.T) {
	e, p := tailLookupFixture(t, "", "")
	e.mu.Lock()
	e.monitor(p)
	e.mu.Unlock()
	must(t, e.SetRoute(p.Pin, "auto"))
	waitMatchedTail(t, e, p)
}

func TestTailKnownPeerReenableWithoutCLI(t *testing.T) {
	e, p := tailLookupFixture(t, "auto", lookupServer)
	newTailMesh().attach(e, lookupClient, nil)
	e.mu.Lock()
	e.monitor(p)
	e.mu.Unlock()
	waitMatchedTail(t, e, p)
	must(t, e.SetRoute(p.Pin, ""))
	disabled, err := e.d.readPair(p.Pin)
	must(t, err)
	if disabled.TailIP != "" || disabled.Policy != "" || e.d.tail(p.Pin) != nil {
		t.Fatal("LAN-only retained an active endpoint")
	}
	must(t, e.SetRoute(p.Pin, "auto"))
	waitMatchedTail(t, e, p)
}

func TestTailAddressMagicDNS(t *testing.T) {
	e, p := tailLookupFixture(t, "auto", "")
	c := &controller{phone: p, ctx: e.ctx, refreshTail: make(chan struct{}, 1)}
	e.phones[p.Pin] = c
	must(t, e.SetComputerTailIP(t.Context(), p.Pin, "files.example.ts.net"))
	saved, err := e.d.readPair(p.Pin)
	must(t, err)
	if saved.TailIP != lookupServer {
		t.Fatal("name not resolved and verified")
	}
	if err := e.SetComputerTailIP(t.Context(), p.Pin, "other"); err == nil {
		t.Fatal("identity mismatch accepted")
	}
	if e.d.latest(p).TailIP != lookupServer {
		t.Fatal("wrong node displaced working address")
	}
}

func TestTailAutoCancellationAndLimits(t *testing.T) {
	e, p := tailLookupFixture(t, "", "")
	var attempts atomic.Int32
	started := make(chan struct{}, 1)
	stopped := make(chan struct{}, 1)
	e.d.dialTail = func(ctx context.Context, p device) (*channel, error) {
		attempts.Add(1)
		select {
		case started <- struct{}{}:
		default:
		}
		<-ctx.Done()
		select {
		case stopped <- struct{}{}:
		default:
		}
		return nil, ctx.Err()
	}
	e.mu.Lock()
	e.monitor(p)
	e.mu.Unlock()
	if attempts.Load() != 0 {
		t.Fatal("LAN-only attempted to dial")
	}
	must(t, e.SetRoute(p.Pin, "auto"))
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("no match attempt")
	}
	must(t, e.SetRoute(p.Pin, ""))
	select {
	case <-stopped:
	case <-time.After(time.Second):
		t.Fatal("failed to cancel matching on disable")
	}
	saved, err := e.d.readPair(p.Pin)
	must(t, err)
	if saved.Policy != "" || saved.TailIP != "" {
		t.Fatal("revoked policy was restored")
	}
}

func TestTailManualAddressRequiresActualMatch(t *testing.T) {
	e, p := tailLookupFixture(t, "auto", "")
	e.phones[p.Pin] = &controller{phone: p, ctx: e.ctx}
	e.d.dialTail = func(ctx context.Context, p device) (*channel, error) { return nil, errUnknown }
	if err := e.SetComputerTailIP(t.Context(), p.Pin, lookupServer); err == nil || err.Error() != i18n.Wire("tail.identityMismatch") {
		t.Fatal("no actionable mismatch", err)
	}
	if e.d.latest(p).TailIP != "" {
		t.Fatal("unverified IP saved")
	}
	h := e.tailHub()
	h.mu.Lock()
	h.statusCmd = func(context.Context) ([]byte, error) { return nil, errors.New("missing") }
	h.lookupIP = func(context.Context, string) ([]net.IPAddr, error) {
		return []net.IPAddr{{IP: net.ParseIP("192.168.1.20")}}, nil
	}
	h.mu.Unlock()
	if err := e.SetComputerTailIP(t.Context(), p.Pin, "files.example.ts.net"); err == nil {
		t.Fatal("non-overlay DNS target accepted")
	}
}

func TestTailEndpointExpiryDiagnostics(t *testing.T) {
	for _, tc := range []struct {
		expiry time.Duration
		want   string
	}{
		{-time.Hour, i18n.Wire("tail.keyExpired")},
		{2 * 24 * time.Hour, i18n.Wire("tail.keySoon")},
		{30 * 24 * time.Hour, ""},
	} {
		when := time.Now().UTC().Add(tc.expiry).Format(time.RFC3339)
		data := strings.Replace(fakeNodes, `"Active":true`, `"Active":true,"KeyExpiry":"`+when+`"`, 1)
		var s api.Diagnostic
		s.PhoneIP, s.DesktopIP = lookupClient, lookupServer
		matchStatus([]byte(data), &s)
		if s.TailWarning != "" {
			t.Fatal("another peer's key expiry leaked")
		}
		data = strings.ReplaceAll(fakeNodes, `"Active":true`, `"Active":true,"KeyExpiry":"`+when+`"`)
		matchStatus([]byte(data), &s)
		if s.TailWarning != tc.want {
			t.Errorf("expiry %s: got %q", tc.expiry, s.TailWarning)
		}
		encoded := encodeSample(s)
		s.TailWarning = ""
		if string(encoded) != string(encodeSample(s)) {
			t.Fatal("diagnostic warning changed phone protocol")
		}
	}
}

func TestTailAutoRevokingTrustDropsHint(t *testing.T) {
	e, p := tailLookupFixture(t, "auto", lookupServer)
	e.mu.Lock()
	e.monitor(p)
	e.mu.Unlock()
	waitMatchedTail(t, e, p)
	must(t, e.SetRoute(p.Pin, ""))
	if e.d.latest(p).TailHint != lookupServer {
		t.Fatal("missing inactive hint")
	}
	must(t, e.SetTrusted(p.Pin, false))
	got, err := e.d.readPair(p.Pin)
	must(t, err)
	if got.TailHint != "" || got.TailIP != "" || got.Policy != "" || got.Expires == 0 {
		t.Fatal("temporary record contains tail settings")
	}
}

func TestTailManualAddressConvergesWithAutomaticRepair(t *testing.T) {
	e, p := tailLookupFixture(t, "auto", lookupServer)
	e.mu.Lock()
	e.monitor(p)
	c := e.phones[p.Pin]
	e.mu.Unlock()
	waitMatchedTail(t, e, p)
	if err := e.SetComputerTailIP(t.Context(), p.Pin, lookupServer); err != nil {
		t.Fatalf("matching active route: %v", err)
	}
	if err := e.saveComputerAddress(c, "", lookupServer, true); err != nil {
		t.Fatalf("same result arrived concurrently: %v", err)
	}
	if err := e.saveComputerAddress(c, "", "100.64.0.21", true); err == nil {
		t.Fatal("overwrote a newer address")
	}
	must(t, e.SetRoute(p.Pin, ""))
	if err := e.saveComputerAddress(c, "", lookupServer, true); err == nil {
		t.Fatal("revoked route accepted late result")
	}
}

func TestTailStartupSamplesBeforeInstallerStatus(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", root)
	t.Setenv("USERPROFILE", root)
	e, err := Start(t.Context(), root, root)
	must(t, err)
	defer e.Close()
	initial := e.networks.snapshot()
	if initial.id == "" && len(initial.tails) == 0 && (len(files.Interfaces()) != 0 || len(localTails()) != 0) {
		t.Fatal("first status read preceded the initial network sample")
	}
	snap, err := e.Snapshot()
	must(t, err)
	if snap.TailAvailable != (len(initial.tails) > 0) || len(snap.TailIPs) != 0 || snap.TailDiscoverable {
		t.Fatal("interface availability should not enable a listener")
	}
}

func TestTailAutomaticRepairKeepsOriginalTrust(t *testing.T) {
	const stale = "100.64.0.25"
	e, p := tailLookupFixture(t, "auto", stale)
	newTailMesh().attach(e, lookupClient, func() []byte {
		return tailStatusJSON("Laptop", lookupClient, 1, []tailStatusNode{
			{HostName: "files", DNSName: "files.example.ts.net.", Online: false, TailscaleIPs: []net.IP{net.ParseIP(stale)}},
			{HostName: "files", DNSName: "files-1.example.ts.net.", Online: true, TailscaleIPs: []net.IP{net.ParseIP(lookupServer)}},
			{HostName: "unrelated", Online: true, TailscaleIPs: []net.IP{net.ParseIP("100.64.0.21")}},
		}, nil)
	})
	dial := e.d.dialTail
	e.d.dialTail = func(ctx context.Context, target device) (*channel, error) {
		switch target.TailIP {
		case stale:
			return nil, errors.New("unreachable")
		case lookupServer:
			return dial(ctx, target)
		default:
			t.Error("offline peer caused unrelated probes")
			return nil, errUnknown
		}
	}
	e.mu.Lock()
	e.monitor(p)
	e.mu.Unlock()
	waitMatchedTail(t, e, p)
}

func TestTailAutoProbeBudgetDoesNotTrustNames(t *testing.T) {
	e, p := tailLookupFixture(t, "auto", "")
	var ips []net.IP
	for n := 1; n <= 100; n++ {
		ips = append(ips, net.IPv4(100, 65, 0, byte(n)))
	}
	newTailMesh().attach(e, lookupClient, func() []byte {
		return tailStatusJSON("Laptop", lookupClient, 1, []tailStatusNode{
			{HostName: p.Name, UserID: 1, Online: true, TailscaleIPs: ips},
		}, nil)
	})
	var attempts, active atomic.Int32
	gate := make(chan struct{})
	e.d.dialTail = func(ctx context.Context, target device) (*channel, error) {
		n := attempts.Add(1)
		if active.Add(1) > tailProbeConcurrency {
			t.Error("too many concurrent probes")
		}
		defer active.Add(-1)
		if n == tailProbeConcurrency {
			close(gate)
		}
		select {
		case <-gate:
		case <-ctx.Done():
		}
		return nil, errUnknown
	}
	c := &controller{ctx: e.ctx, phone: p, refreshTail: make(chan struct{}, 1)}
	e.phones[p.Pin] = c
	if issue := e.matchComputerTail(c, p); issue != i18n.Wire("tail.notMatched") {
		t.Fatal("accepted a name without the paired identity", issue)
	}
	if n := attempts.Load(); n < tailProbeConcurrency || n > 2*maxAutoProbePeers || e.d.latest(p).TailIP != "" {
		t.Fatalf("probe budget or wrong pin: %d", n)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	c.matchAfter = time.Now().Add(time.Minute)
	e.retryTailMatch(c, p, nil)
	if c.matchingTail {
		t.Fatal("backoff bypassed")
	}
	c.wakeTail(tailManual)
	if !c.matchAfter.IsZero() {
		t.Fatal("manual retry blocked")
	}
}

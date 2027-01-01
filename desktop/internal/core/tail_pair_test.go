package core

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"flitkin/internal/api"
	"flitkin/internal/i18n"
)

func TestTailProbeNameBytes(t *testing.T) {
	full := strings.Repeat("😀", 16)
	prefix := strings.Repeat("界", 21)
	for name, want := range map[string]string{
		prefix + "😀": prefix,
		prefix + "!": prefix + "!",
		full + "x":   full,
		"e\u0301":    "e\u0301",
	} {
		if got := tailProbeName(name); got != want {
			t.Fatalf("probe name %q, want %q", got, want)
		}
	}
}

type tailVirtAddr struct {
	local  net.IP
	remote net.IP
	port   int
}

type tailVirtConn struct {
	net.Conn
	local, remote *net.TCPAddr
}

func (c *tailVirtConn) LocalAddr() net.Addr  { return c.local }
func (c *tailVirtConn) RemoteAddr() net.Addr { return c.remote }

type tailVirtListener struct {
	net.Listener
	localIP net.IP
	port    int
	mu      sync.Mutex
	remotes map[string]net.IP // client loopback addr -> virtual Tailscale IP
}

func (l *tailVirtListener) register(clientAddr string, remoteIP net.IP) {
	l.mu.Lock()
	l.remotes[clientAddr] = remoteIP
	l.mu.Unlock()
}

func (l *tailVirtListener) Accept() (net.Conn, error) {
	raw, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	clientKey := raw.RemoteAddr().String()
	deadline := time.Now().Add(time.Second)
	var remoteIP net.IP
	for time.Now().Before(deadline) {
		l.mu.Lock()
		remoteIP = l.remotes[clientKey]
		l.mu.Unlock()
		if remoteIP != nil {
			break
		}
		time.Sleep(2 * time.Millisecond)
	}
	if remoteIP == nil {
		remoteIP = net.ParseIP("100.64.0.99")
	}
	return &tailVirtConn{
		Conn:   raw,
		local:  &net.TCPAddr{IP: l.localIP, Port: l.port},
		remote: &net.TCPAddr{IP: remoteIP, Port: raw.RemoteAddr().(*net.TCPAddr).Port},
	}, nil
}

type tailMesh struct {
	mu        sync.Mutex
	listeners map[string]*tailVirtListener // tailIP -> listener
}

func newTailMesh() *tailMesh {
	return &tailMesh{listeners: make(map[string]*tailVirtListener)}
}

func (m *tailMesh) attach(e *Engine, selfIP string, statusJSON func() []byte) {
	h := e.tailHub()
	h.mu.Lock()
	h.localIPs = func() []string { return []string{selfIP} }
	h.statusCmd = func(context.Context) ([]byte, error) {
		if statusJSON == nil {
			return nil, errTailCLIMissing
		}
		return statusJSON(), nil
	}
	h.listen = func(_, address string) (net.Listener, error) {
		host, portStr, err := net.SplitHostPort(address)
		if err != nil {
			return nil, err
		}
		ip := net.ParseIP(host)
		raw, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			return nil, err
		}
		var port int
		fmt.Sscanf(portStr, "%d", &port)
		vl := &tailVirtListener{Listener: raw, localIP: ip, port: port, remotes: make(map[string]net.IP)}
		m.mu.Lock()
		m.listeners[host] = vl
		m.mu.Unlock()
		return &tailTrackedListener{tailVirtListener: vl, mesh: m, key: host}, nil
	}
	h.dial = func(ctx context.Context, local, remote net.IP, port int) (net.Conn, error) {
		m.mu.Lock()
		target := m.listeners[remote.String()]
		m.mu.Unlock()
		if target == nil {
			return nil, errors.New("connection refused")
		}
		var d net.Dialer
		raw, err := d.DialContext(ctx, "tcp4", target.Addr().String())
		if err != nil {
			return nil, err
		}
		target.register(raw.LocalAddr().String(), local)
		return &tailVirtConn{
			Conn:   raw,
			local:  &net.TCPAddr{IP: local, Port: raw.LocalAddr().(*net.TCPAddr).Port},
			remote: &net.TCPAddr{IP: remote, Port: port},
		}, nil
	}
	h.mu.Unlock()
}

type tailTrackedListener struct {
	*tailVirtListener
	mesh *tailMesh
	key  string
}

func (l *tailTrackedListener) Close() error {
	l.mesh.mu.Lock()
	if l.mesh.listeners[l.key] == l.tailVirtListener {
		delete(l.mesh.listeners, l.key)
	}
	l.mesh.mu.Unlock()
	return l.tailVirtListener.Close()
}

func startTestTailEngine(t *testing.T, ctx context.Context) *Engine {
	t.Helper()
	d, err := loadDesktop(t.TempDir())
	must(t, err)
	lifetime, stop := context.WithCancel(ctx)
	e := &Engine{
		ctx:              lifetime,
		stop:             stop,
		d:                d,
		phones:           map[string]*controller{},
		routesChanged:    make(chan struct{}, 1),
		lanChanged:       make(chan struct{}, 1),
		advertiseChanged: make(chan struct{}, 1),
		recoveryChanged:  make(chan struct{}, 1),
		tailPair:         newTailPairHub(false),
	}
	e.wg.Go(e.monitorNetworks)
	e.wg.Go(e.listenTailPair)
	t.Cleanup(e.Close)
	return e
}

func tailStatusJSON(selfName, selfIP string, selfUser int64, peers []tailStatusNode, users map[string]tailStatusUser) []byte {
	peerMap := make(map[string]tailStatusNode, len(peers))
	for i, p := range peers {
		peerMap[fmt.Sprintf("peer-%d", i)] = p
	}
	b, _ := json.Marshal(tailStatusSnapshot{
		BackendState: "Running",
		Self: tailStatusNode{
			HostName:     selfName,
			DNSName:      strings.ToLower(selfName) + ".tail123.ts.net.",
			OS:           "macOS",
			UserID:       selfUser,
			TailscaleIPs: []net.IP{net.ParseIP(selfIP)},
			Online:       true,
		},
		Peer: peerMap,
		User: users,
	})
	return b
}

func TestTailscalePurePairingDiscoveryPrivacyAndTransfer(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()

	mesh := newTailMesh()
	mac := startTestTailEngine(t, ctx)
	srv := startTestTailEngine(t, ctx)
	const macIP = "100.64.0.10"
	const srvIP = "100.64.0.20"

	users := map[string]tailStatusUser{"42": {LoginName: "alice@example.com"}}
	mesh.attach(mac, macIP, func() []byte {
		return tailStatusJSON("MacBook-Pro", macIP, 42, []tailStatusNode{
			{HostName: "ubuntu-server", DNSName: "ubuntu-server.tail123.ts.net.", OS: "linux", UserID: 42, TailscaleIPs: []net.IP{net.ParseIP(srvIP)}, Online: true},
		}, users)
	})
	mesh.attach(srv, srvIP, func() []byte {
		return tailStatusJSON("ubuntu-server", srvIP, 42, []tailStatusNode{
			{HostName: "MacBook-Pro", DNSName: "macbook-pro.tail123.ts.net.", OS: "macOS", UserID: 42, TailscaleIPs: []net.IP{net.ParseIP(macIP)}, Online: true},
		}, users)
	})

	// Before srv enables discovery, mac must find 0 discoverable peers.
	before, err := mac.TailscaleDiscover(ctx)
	must(t, err)
	if !before.Connected || !before.CLIAvailable || len(before.Peers) != 0 {
		t.Fatalf("unexpected pre-discovery state: %+v", before)
	}

	// Start temporary discovery on srv.
	srvCtx, stopSrv := context.WithCancel(ctx)
	defer stopSrv()
	srvReqCh := make(chan api.TailPairRequest, 1)
	srvDone := make(chan tailPairResult, 1)
	srvReady := make(chan struct{}, 1)
	go func() {
		dev, err := srv.TailscaleListen(srvCtx, func(api.TailscaleDiscovery) {
			select {
			case srvReady <- struct{}{}:
			default:
			}
		}, func(_ context.Context, req api.TailPairRequest) bool {
			srvReqCh <- req
			return true
		})
		srvDone <- tailPairResult{dev, err}
	}()
	<-srvReady

	// Verify discovery probe uses ephemeral TLS cert (never leaks srv's static LocalPin).
	rawProbe, err := mac.tailHub().dialTCP(ctx, net.ParseIP(macIP), net.ParseIP(srvIP), tailPairPort)
	must(t, err)
	probeTLS := tls.Client(rawProbe, &tls.Config{MinVersion: tls.VersionTLS13, NextProtos: []string{tailDiscoverALPN}, InsecureSkipVerify: true})
	must(t, probeTLS.HandshakeContext(ctx))
	srvStaticPin := fingerprint(srv.d.cert.Certificate[0])
	probeCertPin := fingerprint(probeTLS.ConnectionState().PeerCertificates[0].Raw)
	probeTLS.Close()
	if probeCertPin == srvStaticPin {
		t.Fatal("discovery probe leaked permanent TLS certificate fingerprint")
	}

	// Now mac discovers srv with blinded LocalID.
	disc, err := mac.TailscaleDiscover(ctx)
	must(t, err)
	if len(disc.Peers) != 1 || disc.Peers[0].IP != srvIP || disc.Peers[0].OS != "Linux" || !disc.Peers[0].SameUser || !disc.Peers[0].Discoverable {
		t.Fatalf("unexpected discovered peers: %+v", disc.Peers)
	}

	// Install the 27484 dialer before pairing starts the standby watcher.
	dataListener, err := net.Listen("tcp4", "127.0.0.1:0")
	must(t, err)
	defer dataListener.Close()
	go func() {
		for {
			raw, err := dataListener.Accept()
			if err != nil {
				return
			}
			go srv.serveTail(&tailVirtConn{
				Conn:   raw,
				local:  &net.TCPAddr{IP: net.ParseIP(srvIP), Port: tailPort},
				remote: &net.TCPAddr{IP: net.ParseIP(macIP), Port: raw.RemoteAddr().(*net.TCPAddr).Port},
			})
		}
	}()
	mac.d.dialTail = func(ctx context.Context, p device) (*channel, error) {
		if p.TailIP != srvIP {
			t.Errorf("unexpected TailIP %q", p.TailIP)
		}
		loop := net.ParseIP("127.0.0.1")
		c, err := mac.d.dialPinned(ctx, route{loop, loop}, dataListener.Addr().(*net.TCPAddr).Port, computerTailALPN, p.Pin)
		if err == nil {
			c.remote = net.ParseIP(srvIP)
		}
		return c, err
	}

	// Pair mac -> srv by MagicDNS short name (pure Tailscale, no LAN).
	macReqCh := make(chan api.TailPairRequest, 1)
	macDev, err := mac.TailscaleJoin(ctx, "ubuntu-server", func(_ context.Context, req api.TailPairRequest) bool {
		macReqCh <- req
		return true
	})
	must(t, err)
	srvRes := <-srvDone
	must(t, srvRes.err)

	macReq := <-macReqCh
	srvReq := <-srvReqCh
	if macReq.Code == "" || macReq.Code != srvReq.Code {
		t.Fatalf("verification codes diverged: mac=%q srv=%q", macReq.Code, srvReq.Code)
	}
	if srvReq.PeerNode != "macbook-pro" || srvReq.PeerIP != macIP || !srvReq.SameUser {
		t.Fatalf("receiver did not receive Tailscale-verified peer metadata: %+v", srvReq)
	}

	waitComputer(t, ctx, func() bool {
		for _, e := range []*Engine{mac, srv} {
			s, err := e.Snapshot()
			must(t, err)
			if len(s.Devices) != 1 || s.Devices[0].OS != testDesktopOS() {
				return false
			}
		}
		return true
	})
	// Check persisted records on both sides.
	macSaved, err := mac.d.readPair(macDev.Pin)
	must(t, err)
	srvSaved, err := srv.d.readPair(srvRes.device.Pin)
	must(t, err)
	if macSaved.OS != testDesktopOS() || srvSaved.OS != testDesktopOS() {
		t.Fatal("Tailscale standby did not persist both peers' reported platforms")
	}
	if !macSaved.Computer || macSaved.Inviter || macSaved.Policy != "auto" || macSaved.Expires != 0 || macSaved.TailIP != srvIP || len(macSaved.Discovery) != 64 {
		t.Fatalf("unexpected initiator record: %+v", macSaved)
	}
	if !srvSaved.Computer || !srvSaved.Inviter || srvSaved.Policy != "auto" || srvSaved.Expires != 0 || srvSaved.TailIP != "" || srvSaved.Discovery != macSaved.Discovery {
		t.Fatalf("unexpected receiver record: %+v", srvSaved)
	}

	// Verify already-paired filtering works on BOTH sides (including Inviter which has no TailIP).
	must(t, srv.SetTailscaleDiscoverable(true))
	must(t, mac.SetTailscaleDiscoverable(true))
	must(t, srv.waitTailPairBind(ctx, srv.tailHub()))
	must(t, mac.waitTailPairBind(ctx, mac.tailHub()))
	afterMac, err := mac.TailscaleDiscover(ctx)
	must(t, err)
	if len(afterMac.Peers) != 0 || afterMac.PairedCount != 1 {
		t.Fatalf("initiator failed to filter already-paired peer: %+v", afterMac)
	}
	afterSrv, err := srv.TailscaleDiscover(ctx)
	must(t, err)
	if len(afterSrv.Peers) != 0 || afterSrv.PairedCount != 1 {
		t.Fatalf("inviter failed to filter already-paired peer: %+v", afterSrv)
	}

	// Verify file transfer immediately using the pure-Tailscale pair.
	inbox := t.TempDir()
	must(t, srv.SetInbox(inbox))
	payload := filepath.Join(t.TempDir(), "tailscale-hello.txt")
	must(t, os.WriteFile(payload, []byte("over tailscale"), 0600))
	jobID, err := mac.Submit(macDev.Pin, []api.File{{Path: payload}}, false)
	must(t, err)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		j, err := mac.Job(jobID, 0)
		must(t, err)
		if j.Done {
			if j.Error != "" || len(j.Results) != 1 || j.Results[0].Route != "Tailscale" || j.Results[0].Status != api.Confirmed {
				t.Fatalf("unexpected transfer result: %+v", j)
			}
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	gotData, err := os.ReadFile(filepath.Join(inbox, "tailscale-hello.txt"))
	must(t, err)
	if string(gotData) != "over tailscale" {
		t.Fatalf("unexpected delivered bytes: %q", string(gotData))
	}
}

func TestTailscaleDiscoveryPrioritizationCapAndFallback(t *testing.T) {
	ctx := t.Context()
	e := startTestTailEngine(t, ctx)

	// 1. CLI missing with local Tailscale IP -> cli_missing + Connected=true.
	h := e.tailHub()
	h.mu.Lock()
	h.statusCmd = func(context.Context) ([]byte, error) { return nil, errTailCLIMissing }
	h.localIPs = func() []string { return []string{"100.64.0.5"} }
	h.mu.Unlock()
	d, err := e.TailscaleDiscover(ctx)
	must(t, err)
	if d.State != "cli_missing" || !d.Connected || d.CLIAvailable || len(d.SelfIPs) != 1 {
		t.Fatalf("unexpected cli_missing fallback: %+v", d)
	}

	// 2. Large tailnet prioritization, filtering, and cap at maxAutoProbePeers.
	var peers []tailStatusNode
	for i := range 30 {
		peers = append(peers, tailStatusNode{
			HostName: fmt.Sprintf("other-%02d", i), DNSName: fmt.Sprintf("other-%02d.tail.ts.net.", i),
			OS: "linux", UserID: 99, TailscaleIPs: []net.IP{net.ParseIP(fmt.Sprintf("100.64.2.%d", i+1))}, Online: true,
		})
	}
	peers = append(peers,
		tailStatusNode{HostName: "my-mac", DNSName: "my-mac.tail.ts.net.", OS: "macOS", UserID: 1, TailscaleIPs: []net.IP{net.ParseIP("100.64.1.1")}, Online: true},
		tailStatusNode{HostName: "my-srv", DNSName: "my-srv.tail.ts.net.", OS: "linux", UserID: 2, Tags: []string{"tag:server"}, TailscaleIPs: []net.IP{net.ParseIP("100.64.1.2")}, Online: true},
		tailStatusNode{HostName: "offline-box", DNSName: "offline.tail.ts.net.", OS: "linux", UserID: 1, TailscaleIPs: []net.IP{net.ParseIP("100.64.1.3")}, Online: false},
		tailStatusNode{HostName: "expired-box", DNSName: "expired.tail.ts.net.", OS: "linux", UserID: 1, TailscaleIPs: []net.IP{net.ParseIP("100.64.1.4")}, Online: true, Expired: true},
		tailStatusNode{HostName: "my-phone", DNSName: "phone.tail.ts.net.", OS: "android", UserID: 1, TailscaleIPs: []net.IP{net.ParseIP("100.64.1.5")}, Online: true},
		tailStatusNode{HostName: "mullvad-us", DNSName: "us-nyc.mullvad.ts.net.", OS: "linux", UserID: 0, TailscaleIPs: []net.IP{net.ParseIP("100.64.1.6")}, Online: true},
	)
	st, err := parseTailscaleStatus(tailStatusJSON("self", "100.64.0.1", 1, peers, nil))
	must(t, err)
	candidates, onlineCount, truncated := st.candidatePeers()
	if !truncated || len(candidates) != maxAutoProbePeers {
		t.Fatalf("expected truncation at %d, got len=%d truncated=%v", maxAutoProbePeers, len(candidates), truncated)
	}
	if onlineCount != 33 { // 30 other + my-mac + my-srv + my-phone (excludes offline, expired, mullvad)
		t.Fatalf("unexpected onlineCount=%d", onlineCount)
	}
	if candidates[0].Name != "my-mac" || candidates[1].Name != "my-srv" {
		t.Fatalf("wrong priority ordering: [0]=%q [1]=%q", candidates[0].Name, candidates[1].Name)
	}
	for _, c := range candidates {
		if c.Name == "offline-box" || c.Name == "expired-box" || c.Name == "my-phone" || c.Name == "mullvad-us" {
			t.Fatalf("disallowed candidate included: %+v", c)
		}
	}
}

func TestTailscaleTargetResolutionSecurity(t *testing.T) {
	ctx := t.Context()
	st, err := parseTailscaleStatus(tailStatusJSON("self", "100.64.0.1", 1, []tailStatusNode{
		{HostName: "lab-box", DNSName: "lab-box.tail123.ts.net.", OS: "linux", UserID: 1, TailscaleIPs: []net.IP{net.ParseIP("fd7a:115c:a1e0::20"), net.ParseIP("100.64.0.20")}, Online: true},
	}, nil))
	must(t, err)

	// Valid raw IPv4 and IPv6.
	if ips, _, err := resolveTailTarget(ctx, "100.64.0.5", st, nil); err != nil || len(ips) != 1 || ips[0].String() != "100.64.0.5" {
		t.Fatalf("valid IPv4 rejected: %v %v", ips, err)
	}
	if ips, _, err := resolveTailTarget(ctx, "fd7a:115c:a1e0::7", st, nil); err != nil || len(ips) != 1 {
		t.Fatalf("valid IPv6 rejected: %v %v", ips, err)
	}
	// Non-Tailscale IPs must be rejected.
	for _, bad := range []string{"192.168.1.5", "8.8.8.8", "127.0.0.1", "fe80::1", "", "bad host/path"} {
		if _, _, err := resolveTailTarget(ctx, bad, st, nil); err == nil {
			t.Fatalf("invalid target %q accepted", bad)
		}
	}
	// Short name matched from status snapshot prefers IPv4 first.
	ips, meta, err := resolveTailTarget(ctx, "lab-box", st, nil)
	must(t, err)
	if len(ips) != 2 || ips[0].String() != "100.64.0.20" || meta == nil || meta.DNSName != "lab-box.tail123.ts.net" {
		t.Fatalf("status match failed: ips=%v meta=%+v", ips, meta)
	}
	// DNS hijacking defense: host resolving to a public IP must be rejected.
	hijackLookup := func(context.Context, string) ([]net.IPAddr, error) {
		return []net.IPAddr{{IP: net.ParseIP("93.184.216.34")}}, nil
	}
	if _, _, err := resolveTailTarget(ctx, "evil.example.com", nil, hijackLookup); err == nil {
		t.Fatal("public IP DNS resolution was accepted")
	}
	// Custom Headscale domain resolving to a Tailscale IP must succeed.
	headscaleLookup := func(context.Context, string) ([]net.IPAddr, error) {
		return []net.IPAddr{{IP: net.ParseIP("100.64.9.9")}}, nil
	}
	if ips, _, err := resolveTailTarget(ctx, "srv.headscale.internal", nil, headscaleLookup); err != nil || len(ips) != 1 || ips[0].String() != "100.64.9.9" {
		t.Fatalf("headscale Tailscale resolution failed: %v %v", ips, err)
	}
}

func TestTailscaleAlwaysDiscoverableQueueCooldownAndIdleGate(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()

	mesh := newTailMesh()
	srv := startTestTailEngine(t, ctx)
	peerA := startTestTailEngine(t, ctx)
	peerB := startTestTailEngine(t, ctx)

	const srvIP, ipA, ipB = "100.64.0.30", "100.64.0.31", "100.64.0.32"
	users := map[string]tailStatusUser{"1": {LoginName: "owner@example.com"}, "2": {LoginName: "guest@example.com"}}
	mesh.attach(srv, srvIP, func() []byte {
		return tailStatusJSON("srv", srvIP, 1, []tailStatusNode{
			{HostName: "peerA", DNSName: "peera.tail.ts.net.", OS: "linux", UserID: 2, TailscaleIPs: []net.IP{net.ParseIP(ipA)}, Online: true},
			{HostName: "peerB", DNSName: "peerb.tail.ts.net.", OS: "macOS", UserID: 1, TailscaleIPs: []net.IP{net.ParseIP(ipB)}, Online: true},
		}, users)
	})
	mesh.attach(peerA, ipA, func() []byte {
		return tailStatusJSON("peerA", ipA, 2, []tailStatusNode{
			{HostName: "srv", DNSName: "srv.tail.ts.net.", OS: "linux", UserID: 1, TailscaleIPs: []net.IP{net.ParseIP(srvIP)}, Online: true},
		}, users)
	})
	mesh.attach(peerB, ipB, func() []byte {
		return tailStatusJSON("peerB", ipB, 1, []tailStatusNode{
			{HostName: "srv", DNSName: "srv.tail.ts.net.", OS: "linux", UserID: 1, TailscaleIPs: []net.IP{net.ParseIP(srvIP)}, Online: true},
		}, users)
	})

	notified := make(chan api.TailPairRequest, 4)
	srv.OnTailPairRequest(func(req api.TailPairRequest) { notified <- req })

	must(t, srv.SetTailscaleDiscoverable(true))
	must(t, srv.waitTailPairBind(ctx, srv.tailHub()))
	snap, err := srv.Snapshot()
	must(t, err)
	if !snap.TailDiscoverable {
		t.Fatal("TailDiscoverable not reflected in Snapshot")
	}

	// Both peerA and peerB initiate concurrently — queue must hold both (no single-slot DoS).
	resA := make(chan error, 1)
	go func() {
		_, err := peerA.TailscaleJoin(ctx, srvIP, func(_ context.Context, _ api.TailPairRequest) bool { return true })
		resA <- err
	}()
	resB := make(chan tailPairResult, 1)
	go func() {
		dev, err := peerB.TailscaleJoin(ctx, srvIP, func(_ context.Context, _ api.TailPairRequest) bool { return true })
		resB <- tailPairResult{dev, err}
	}()

	var reqA, reqB api.TailPairRequest
	for range 2 {
		r := <-notified
		if r.PeerIP == ipA {
			reqA = r
		} else if r.PeerIP == ipB {
			reqB = r
		}
	}
	if reqA.ID == "" || reqB.ID == "" || reqA.SameUser || reqA.PeerUser != "guest@example.com" || !reqB.SameUser {
		t.Fatalf("unexpected queued requests: A=%+v B=%+v", reqA, reqB)
	}

	// WhileIdle must NOT fire while pending Tailscale pairing requests exist.
	idleRan := false
	srv.WhileIdle(func() { idleRan = true })
	if idleRan {
		t.Fatal("WhileIdle ran while Tailscale pairing requests were pending")
	}

	// Wrong confirmation code must be rejected and leave request intact.
	if err := srv.DecideTailPair(reqB.ID, "000000", true); api.Code(err) != "INVALID_ARGUMENT" {
		t.Fatalf("wrong code was not rejected with INVALID_ARGUMENT: %v", err)
	}

	// Decline peerA -> peerA receives explicit declined error AND enters cooldown.
	must(t, srv.DecideTailPair(reqA.ID, "", false))
	if err := <-resA; err == nil || err.Error() != i18n.Wire("tailpair.declined") {
		t.Fatalf("expected declined error for peerA, got %v", err)
	}
	if _, err := peerA.TailscaleJoin(ctx, srvIP, func(context.Context, api.TailPairRequest) bool { return true }); err == nil || err.Error() != i18n.Wire("tailpair.rateLimited") {
		t.Fatalf("expected rateLimited cooldown after decline, got %v", err)
	}

	// Approve peerB -> completes pairing.
	must(t, srv.DecideTailPair(reqB.ID, reqB.Code, true))
	rB := <-resB
	must(t, rB.err)

	// Disabling always-discoverable closes the listener.
	must(t, srv.SetTailscaleDiscoverable(false))
	must(t, srv.waitTailPairBind(ctx, srv.tailHub()))
	if _, err := peerB.TailscaleJoin(ctx, srvIP, func(context.Context, api.TailPairRequest) bool { return true }); err == nil {
		t.Fatal("listener remained open after disabling always-discoverable")
	}
}

func TestTailscaleOneSidedUnpairAndRoleSwitch(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()

	mesh := newTailMesh()
	a := startTestTailEngine(t, ctx)
	b := startTestTailEngine(t, ctx)
	const ipA, ipB = "100.64.0.41", "100.64.0.42"
	mesh.attach(a, ipA, nil)
	mesh.attach(b, ipB, nil)

	// First pair: A joins B (A=Joiner, B=Inviter).
	must(t, b.SetTailscaleDiscoverable(true))
	must(t, b.waitTailPairBind(ctx, b.tailHub()))
	bNotified := make(chan api.TailPairRequest, 2)
	b.OnTailPairRequest(func(r api.TailPairRequest) { bNotified <- r })

	go func() {
		r := <-bNotified
		_ = b.DecideTailPair(r.ID, r.Code, true)
	}()
	devB, err := a.TailscaleJoin(ctx, ipB, func(context.Context, api.TailPairRequest) bool { return true })
	must(t, err)
	must(t, b.SetTailscaleDiscoverable(false))

	// Now B forgets A, while A still keeps B (previously A was Joiner).
	// B initiates pairing to A (reversing roles: now B=Joiner, A=Inviter).
	must(t, b.Forget(fingerprint(a.d.cert.Certificate[0])))
	must(t, a.SetTailscaleDiscoverable(true))
	must(t, a.waitTailPairBind(ctx, a.tailHub()))
	aNotified := make(chan api.TailPairRequest, 2)
	a.OnTailPairRequest(func(r api.TailPairRequest) { aNotified <- r })
	go func() {
		r := <-aNotified
		_ = a.DecideTailPair(r.ID, r.Code, true)
	}()
	_, err = b.TailscaleJoin(ctx, ipA, func(context.Context, api.TailPairRequest) bool { return true })
	must(t, err)

	// Verify A cleanly transitioned to Inviter and B became Joiner with A's TailIP.
	aSaved, err := a.d.readPair(devB.Pin)
	must(t, err)
	bSaved, err := b.d.readPair(fingerprint(a.d.cert.Certificate[0]))
	must(t, err)
	if !aSaved.Inviter || aSaved.TailIP != "" || bSaved.Inviter || bSaved.TailIP != ipA {
		t.Fatalf("role switch failed: a=%+v b=%+v", aSaved, bSaved)
	}
}

func TestTailscaleOnlyDeviceInvariants(t *testing.T) {
	d, err := loadDesktop(t.TempDir())
	must(t, err)
	pin := strings.Repeat("a", 64)

	// Pure Tailscale Inviter (no LAN IP, no Bind, Port=0).
	inviter := device{Pin: pin, Name: "srv", Policy: "auto", Computer: true, Inviter: true}
	must(t, d.save(inviter))
	loaded, err := d.readPair(pin)
	must(t, err)
	if !loaded.isComputer() || !loaded.isInviter() {
		t.Fatalf("lost computer/inviter flags: %+v", loaded)
	}

	// Pure Tailscale Joiner (no LAN IP, Port=0, TailIP set).
	joiner := device{Pin: pin, Name: "srv", Policy: "auto", Computer: true, TailIP: "100.64.0.8"}
	must(t, d.save(joiner))
	loaded, err = d.readPair(pin)
	must(t, err)
	if !loaded.isComputer() || loaded.isInviter() || loaded.TailIP != "100.64.0.8" {
		t.Fatalf("unexpected joiner reload: %+v", loaded)
	}

	// Invalid: Inviter=true without Computer=true or with TailIP.
	bad1 := device{Pin: pin, Name: "bad", Policy: "auto", Inviter: true}
	bad2 := device{Pin: pin, Name: "bad", Policy: "auto", Computer: true, Inviter: true, TailIP: "100.64.0.8"}
	for _, bad := range []device{bad1, bad2} {
		if !errors.Is(d.save(bad), errPairRecord) {
			t.Fatal("saved invalid inviter")
		}
		if p, err := d.readPair(pin); err != nil || p != loaded {
			t.Fatal("lost valid pairing", err)
		}
		raw, err := json.Marshal(bad)
		must(t, err)
		if _, err = decodePair(raw, pin); !errors.Is(err, errPairRecord) {
			t.Fatal("accepted invalid inviter", err)
		}
	}
}

func TestTailscaleSimultaneousGlareResolution(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()

	mesh := newTailMesh()
	e1 := startTestTailEngine(t, ctx)
	e2 := startTestTailEngine(t, ctx)
	// Ensure low has lexicographically smaller fingerprint than high.
	low, high := e1, e2
	if fingerprint(low.d.cert.Certificate[0]) > fingerprint(high.d.cert.Certificate[0]) {
		low, high = e2, e1
	}
	const lowIP, highIP = "100.64.0.51", "100.64.0.52"
	mesh.attach(low, lowIP, nil)
	mesh.attach(high, highIP, nil)

	must(t, low.SetTailscaleDiscoverable(true))
	must(t, high.SetTailscaleDiscoverable(true))
	must(t, low.waitTailPairBind(ctx, low.tailHub()))
	must(t, high.waitTailPairBind(ctx, high.tailHub()))

	// Pin an active outgoing dial on low targeting highIP, then have high dial lowIP:
	// low has smaller fingerprint so low must reject high with tailpair.glare.
	lowHub := low.tailHub()
	lowHub.mu.Lock()
	lowHub.outgoing = &tailOutgoing{targetIPs: []string{highIP}, cancel: func() {}}
	lowHub.mu.Unlock()
	defer func() {
		lowHub.mu.Lock()
		lowHub.outgoing = nil
		lowHub.mu.Unlock()
	}()

	if _, err := high.TailscaleJoin(ctx, lowIP, func(context.Context, api.TailPairRequest) bool { return true }); err == nil || err.Error() != i18n.Wire("tailpair.glare") {
		t.Fatalf("expected glare error when higher-pin peer dials lower-pin peer with outgoing dial, got: %v", err)
	}

	// Conversely, if high has an unconfirmed outgoing dial targeting lowIP and low dials highIP,
	// high must yield (cancel its outgoing dial) and accept low's incoming request.
	highNotified := make(chan api.TailPairRequest, 1)
	high.OnTailPairRequest(func(r api.TailPairRequest) { highNotified <- r })
	canceled := make(chan struct{}, 1)
	highHub := high.tailHub()
	highHub.mu.Lock()
	highHub.outgoing = &tailOutgoing{targetIPs: []string{lowIP}, cancel: func() { canceled <- struct{}{} }}
	highHub.mu.Unlock()
	lowHub.mu.Lock()
	lowHub.outgoing = nil
	lowHub.mu.Unlock()

	go func() {
		r := <-highNotified
		_ = high.DecideTailPair(r.ID, r.Code, true)
	}()
	if _, err := low.TailscaleJoin(ctx, highIP, func(context.Context, api.TailPairRequest) bool { return true }); err != nil {
		t.Fatalf("lower-pin initiator failed when higher-pin yielded: %v", err)
	}
	select {
	case <-canceled:
	default:
		t.Fatal("higher-pin outgoing attempt was not canceled on glare yield")
	}
}

package core

import (
	"context"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"flitkin/internal/api"
	"flitkin/internal/i18n"
)

func TestTailPairReportsBoundSocketsBeforeProbing(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	e := startTestTailEngine(t, ctx)
	const first, second, blocked = "100.64.0.10", "100.64.0.11", "100.64.0.12"
	newTailMesh().attach(e, first, nil)
	h := e.tailHub()
	scan, release := make(chan struct{}, 1), make(chan struct{})
	h.mu.Lock()
	h.localIPs = func() []string { return []string{first, blocked} }
	listen := h.listen
	h.listen = func(network, addr string) (net.Listener, error) {
		if addr == blocked+":27485" {
			return nil, errors.New("busy")
		}
		return listen(network, addr)
	}
	h.statusCmd = func(ctx context.Context) ([]byte, error) {
		select {
		case scan <- struct{}{}:
		default:
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-release:
			return tailStatusJSON("host", first, 1, nil, nil), nil
		}
	}
	h.mu.Unlock()
	updates := make(chan api.TailscaleDiscovery, 8)
	done := make(chan error, 1)
	go func() {
		_, err := e.TailscaleListen(ctx, func(d api.TailscaleDiscovery) { updates <- d }, nil)
		done <- err
	}()
	select {
	case <-scan:
	case <-ctx.Done():
		t.Fatal("no status query")
	}
	select {
	case d := <-updates:
		if !d.Connected || !slices.Equal(d.SelfIPs, []string{first}) || time.Until(d.DiscoverableUntil) < 299*time.Second {
			t.Fatalf("initial readiness: %+v", d)
		}
	case <-time.After(time.Second):
		t.Fatal("status query blocked listener readiness")
	}
	h.mu.Lock()
	h.localIPs = func() []string { return []string{second, blocked} }
	h.mu.Unlock()
	must(t, e.waitTailPairBind(ctx, h))
	close(release)
	for {
		select {
		case d := <-updates:
			if !slices.Equal(d.SelfIPs, []string{second}) {
				t.Fatalf("advertised a stale or unbound socket: %+v", d)
			}
			if d.SelfName == "host" {
				cancel()
				if err := <-done; err == nil {
					t.Fatal("listener succeeded after cancellation")
				}
				return
			}
		case <-ctx.Done():
			t.Fatal("missing refreshed discovery")
		}
	}
}

func TestTailPairNoSocketIsNotReady(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	e := startTestTailEngine(t, ctx)
	h := e.tailHub()
	h.mu.Lock()
	h.statusCmd = func(context.Context) ([]byte, error) { return tailStatusJSON("host", "100.64.0.1", 1, nil, nil), nil }
	h.localIPs = func() []string { return nil }
	h.always = true
	h.mu.Unlock()
	if err := e.waitTailPairBind(ctx, h); err == nil {
		t.Fatal("accepted an active listener with zero bound sockets")
	}
}

type tailPipeListener struct {
	net.Listener
	incoming chan net.Conn
	closed   chan struct{}
}

func (l *tailPipeListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.incoming:
		return c, nil
	case <-l.closed:
		return nil, net.ErrClosed
	}
}

func (l *tailPipeListener) Close() error { close(l.closed); return nil }

func TestTailPairClaimDuringBindReportsHelloFailure(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	host := startTestTailEngine(t, ctx)
	newTailMesh().attach(host, "100.64.0.1", nil)
	guest, _, err := generate()
	must(t, err)
	l := &tailPipeListener{incoming: make(chan net.Conn), closed: make(chan struct{})}
	busy, release := make(chan struct{}), make(chan struct{})
	defer close(release)
	h := host.tailHub()
	h.mu.Lock()
	h.localIPs = func() []string { return []string{"100.64.0.1", "100.64.0.2"} }
	h.listen = func(_, addr string) (net.Listener, error) {
		if addr == "100.64.0.1:27485" {
			return l, nil
		}
		close(busy)
		<-release
		return nil, errors.New("busy")
	}
	h.mu.Unlock()
	done := make(chan error, 1)
	go func() {
		_, err := host.TailscaleListen(ctx, nil, nil)
		done <- err
	}()
	<-busy
	s, c := net.Pipe()
	defer c.Close()
	l.incoming <- &tailVirtConn{Conn: s, remote: &net.TCPAddr{IP: net.ParseIP("100.64.0.3")}}
	client := tls.Client(c, &tls.Config{MinVersion: tls.VersionTLS13, InsecureSkipVerify: true,
		NextProtos: []string{tailPairALPN}, Certificates: []tls.Certificate{guest}})
	must(t, client.HandshakeContext(ctx))
	must(t, writeTailHello(client, tailPairKindDesktop, "Guest"))
	c.Close()
	select {
	case err := <-done:
		if err == nil || err.Error() != i18n.Wire("tailpair.unreachable") || h.hasActivity() {
			t.Fatalf("lost the claimed connection failure: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("claimed connection was still waiting for other binds")
	}
}

func TestTailPairLateArrivalKeepsOnlyConfirmationAlive(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, stop := context.WithCancel(t.Context())
		defer stop()
		const hostIP, guestIP = "100.64.0.1", "100.64.0.2"
		host, guest := startTestTailEngine(t, ctx), startTestTailEngine(t, ctx)
		mesh := newTailMesh()
		mesh.attach(host, hostIP, nil)
		mesh.attach(guest, guestIP, nil)
		l := &tailPipeListener{incoming: make(chan net.Conn), closed: make(chan struct{})}
		h := host.tailHub()
		h.mu.Lock()
		h.listen = func(_, _ string) (net.Listener, error) { return l, nil }
		h.mu.Unlock()
		g := guest.tailHub()
		g.mu.Lock()
		g.dial = func(ctx context.Context, local, remote net.IP, port int) (net.Conn, error) {
			time.Sleep(3 * time.Second)
			s, c := net.Pipe()
			l.incoming <- &tailVirtConn{Conn: s, remote: &net.TCPAddr{IP: local}, local: &net.TCPAddr{IP: remote, Port: port}}
			return c, nil
		}
		g.mu.Unlock()
		ready := make(chan time.Time, 1)
		done := make(chan error, 1)
		go func() {
			_, err := host.TailscaleListen(ctx, func(d api.TailscaleDiscovery) {
				select {
				case ready <- d.DiscoverableUntil:
				default:
				}
			}, func(wait context.Context, req api.TailPairRequest) bool {
				if deadline, ok := wait.Deadline(); !ok || !deadline.Equal(req.Until) || time.Until(deadline) != 2*time.Minute {
					t.Errorf("shortened host confirmation: %v", time.Until(deadline))
				}
				return true
			})
			done <- err
		}()
		until := <-ready
		if ttl := time.Until(until); ttl != 5*time.Minute {
			t.Fatalf("discovery lasted %v", ttl)
		}
		time.Sleep(time.Until(until) - 4*time.Second)
		prompted := false
		_, err := guest.TailscaleJoin(ctx, hostIP, func(wait context.Context, req api.TailPairRequest) bool {
			prompted = true
			if deadline, ok := wait.Deadline(); !ok || !deadline.Equal(req.Until) || time.Until(deadline) != 2*time.Minute {
				t.Errorf("joiner's dial consumed confirmation time: %v", time.Until(deadline))
			}
			time.Sleep(119 * time.Second)
			select {
			case <-l.closed:
			default:
				t.Error("discovery socket outlived discovery")
			}
			info, err := host.TailscaleDiscover(ctx)
			if err != nil || !info.DiscoverableUntil.IsZero() || wait.Err() != nil || !h.hasActivity() {
				t.Errorf("discovery and confirmation shared a lifetime: %+v, %v, %v", info, err, wait.Err())
			}
			return false
		})
		if !prompted || err == nil {
			t.Fatalf("late confirmation: prompted=%t, err=%v", prompted, err)
		}
		if err := <-done; err == nil || err.Error() != i18n.Wire("tailpair.declined") {
			t.Fatalf("listener did not receive late decline: %v", err)
		}
	})
}

func TestTailPairAndroidJoiner(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	const hostIP, phoneIP = "100.64.0.7", "100.64.0.8"
	mesh := newTailMesh()
	host, phone := startTestTailEngine(t, ctx), startTestTailEngine(t, ctx)
	mesh.attach(host, hostIP, nil)
	mesh.attach(phone, phoneIP, nil)
	requests := make(chan api.TailPairRequest, 1)
	host.OnTailPairRequest(func(r api.TailPairRequest) { requests <- r })
	must(t, host.SetTailscaleDiscoverable(true))
	must(t, host.waitTailPairBind(ctx, host.tailHub()))
	raw, err := phone.tailHub().dialTCP(ctx, net.ParseIP(phoneIP), net.ParseIP(hostIP), tailPairPort)
	must(t, err)
	defer raw.Close()
	must(t, raw.SetDeadline(time.Now().Add(5*time.Second)))
	c := tls.Client(raw, &tls.Config{MinVersion: tls.VersionTLS13, InsecureSkipVerify: true,
		NextProtos: []string{"flitkin-tail-pair/1"}, Certificates: []tls.Certificate{phone.d.cert}})
	must(t, c.HandshakeContext(ctx))
	_, err = c.Write(append([]byte{1, 2, 5}, "Phone"...))
	must(t, err)
	if !replyByte(c, 1) {
		t.Fatal("desktop rejected Android v1 hello")
	}
	kind, name, err := readTailHello(c)
	must(t, err)
	if kind != 1 || name == "" {
		t.Fatalf("unexpected host hello: %d %q", kind, name)
	}
	pin := fingerprint(phone.d.cert.Certificate[0])
	check, discovery, err := tailPairKeys(c.ConnectionState(), fingerprint(host.d.cert.Certificate[0]), pin)
	must(t, err)
	req := <-requests
	if req.Code != check || req.Name != "Phone" || req.PeerIP != phoneIP || time.Until(req.Until) < 119*time.Second {
		t.Fatalf("unexpected Android confirmation: %+v", req)
	}
	if host.d.paired(pin) {
		t.Fatal("paired before mutual approval")
	}
	must(t, host.DecideTailPair(req.ID, check, true))
	if !replyByte(c, 1) || host.d.paired(pin) {
		t.Fatal("missing local approval or saved before remote approval")
	}
	_, err = c.Write([]byte{1, 1})
	must(t, err)
	if !replyByte(c, 1) {
		t.Fatal("missing save receipt")
	}
	reload, err := loadDesktop(filepath.Dir(host.d.dir))
	must(t, err)
	peers, err := reload.devices()
	must(t, err)
	want := device{Pin: pin, Name: "Phone", Policy: "auto", Discovery: discovery}
	if !slices.Equal(peers, []device{want}) || host.d.tail(pin) == nil {
		t.Fatalf("unexpected phone record: %+v", peers)
	}
	lan := host.lanPeers()
	if len(lan) != 1 || lan[0].role != desktopNotice || hex.EncodeToString(lan[0].key) != discovery {
		t.Fatalf("phone unavailable for signed LAN discovery: %d peers", len(lan))
	}
	data, err := os.ReadFile(filepath.Join(reload.dir, pin+".json"))
	must(t, err)
	var old device
	must(t, json.Unmarshal(data, &old))
	if ip := net.ParseIP(old.IP); ip == nil || !ip.IsUnspecified() {
		t.Fatalf("old daemons require a parseable, non-routable IP, got %q", old.IP)
	}
	must(t, host.SetTrusted(pin, false))
	p, err := reload.readPair(pin)
	must(t, err)
	if p.Expires == 0 || p.Policy != "" || p.IP != "" || p.Discovery != discovery || host.d.tail(pin) != nil {
		t.Fatalf("downgrade changed phone identity or retained Tailscale: %+v", p)
	}
}

func TestTailPairRevocationDuringApproval(t *testing.T) {
	for _, side := range []string{"host", "joiner"} {
		for _, revoke := range []string{"forget", "downgrade"} {
			t.Run(side+"/"+revoke, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
				defer cancel()
				mesh := newTailMesh()
				host, guest := startTestTailEngine(t, ctx), startTestTailEngine(t, ctx)
				const hostIP = "100.64.0.41"
				mesh.attach(host, hostIP, nil)
				mesh.attach(guest, "100.64.0.42", nil)
				target, other := host, guest
				if side == "joiner" {
					target, other = guest, host
				}
				pin := fingerprint(other.d.cert.Certificate[0])
				old := device{Pin: pin, Computer: true, Inviter: true, Policy: "tail", Name: "Peer"}
				_, err := target.finishPair(old, target.d.save(old))
				must(t, err)
				confirm := func(e *Engine) func(context.Context, api.TailPairRequest) bool {
					return func(context.Context, api.TailPairRequest) bool {
						if e == target {
							var err error
							if revoke == "forget" {
								err = e.Forget(pin)
							} else {
								err = e.SetTrusted(pin, false)
							}
							if err != nil {
								t.Error(err)
							}
						}
						return true
					}
				}
				ready := make(chan struct{}, 2)
				done := make(chan error, 1)
				go func() {
					_, err := host.TailscaleListen(ctx, func(api.TailscaleDiscovery) { ready <- struct{}{} }, confirm(host))
					done <- err
				}()
				<-ready
				_, joinErr := guest.TailscaleJoin(ctx, hostIP, confirm(guest))
				hostErr := <-done
				if hostErr == nil || joinErr == nil {
					t.Fatalf("paired despite revocation: host %v, guest %v", hostErr, joinErr)
				}
				if side == "host" {
					// The joiner has committed locally, but cannot claim a two-sided save.
					hostPin := fingerprint(host.d.cert.Certificate[0])
					_, err := guest.d.readPair(hostPin)
					must(t, err)
					state, err := guest.Snapshot()
					must(t, err)
					if _, ok := state.States[hostPin]; !ok {
						t.Fatal("lost receipt hid a persisted device until restart")
					}
				}
				// The LAN listener can replace the record after a downgrade.
				target.d.pairs.Lock()
				p, err := target.d.readPair(pin)
				target.d.pairs.Unlock()
				if revoke == "forget" && !errors.Is(err, os.ErrNotExist) || revoke == "downgrade" && (err != nil || p.Expires == 0 || p.Policy != "") {
					t.Fatalf("restored revoked trust: %+v %v", p, err)
				}
			})
		}
	}
}

func TestTailPairEngineCloseCancelsListener(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	e := startTestTailEngine(t, ctx)
	newTailMesh().attach(e, "100.64.0.31", nil)
	ready := make(chan struct{}, 2)
	done := make(chan error, 1)
	go func() {
		_, err := e.TailscaleListen(ctx, func(api.TailscaleDiscovery) { ready <- struct{}{} }, nil)
		done <- err
	}()
	<-ready
	e.Close()
	select {
	case err := <-done:
		if err == nil || e.tailHub().hasActivity() {
			t.Fatalf("close left a pairing session: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("closing the engine did not stop foreground discovery")
	}
}

func TestTailPairDiscoveryReturnsKnownPeerSeparately(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	const localIP, remoteIP = "100.64.0.13", "100.64.0.14"
	e, peer := startTestTailEngine(t, ctx), startTestTailEngine(t, ctx)
	mesh := newTailMesh()
	mesh.attach(e, localIP, func() []byte {
		return tailStatusJSON("host", localIP, 1, []tailStatusNode{{HostName: "guest", UserID: 1, OS: "linux", Online: true, TailscaleIPs: []net.IP{net.ParseIP(remoteIP)}}}, nil)
	})
	mesh.attach(peer, remoteIP, nil)
	must(t, peer.SetTailscaleDiscoverable(true))
	must(t, peer.waitTailPairBind(ctx, peer.tailHub()))
	pin := fingerprint(peer.d.cert.Certificate[0])
	must(t, e.d.save(device{Pin: pin, Name: "Friend", Computer: true}))
	info, err := e.TailscaleDiscover(ctx)
	must(t, err)
	if info.PairedCount != 1 || len(info.Peers) != 0 || len(info.KnownPeers) != 1 {
		t.Fatalf("incorrect paired filter: %+v", info)
	}
	p := info.KnownPeers[0]
	if !p.Paired || p.PairedPin != pin || p.Name != "guest" || !p.SameUser || p.IP != remoteIP || !p.Discoverable || !p.AlwaysDiscoverable || !matchesLocalID(p.LocalID, pin) {
		t.Fatalf("incomplete matched peer: %+v", p)
	}
}

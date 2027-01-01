package core

import (
	"bytes"
	"context"
	"errors"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"testing"
	"time"

	"flitkin/internal/api"
	"golang.org/x/net/dns/dnsmessage"
)

const fixtureID = "0123456789abcdef0123456789abcdefe719739a92c5f6da68213e3c"

func fixtureEndpoint(address string) pairEndpoint {
	a := netip.MustParseAddrPort(address)
	ip := a.Addr().AsSlice()
	bits := 64
	if a.Addr().Is4() {
		bits = 24
	}
	return pairEndpoint{addr: a, lan: &net.IPNet{IP: ip, Mask: net.CIDRMask(bits, a.Addr().BitLen())}}
}

func TestLocalPairUDP(t *testing.T) {
	pin := strings.Repeat("a", 64)
	if !matchesLocalID(fixtureID, pin) || matchesLocalID(fixtureID, strings.Repeat("b", 64)) {
		t.Fatal("session hint mismatch")
	}
	host := fixtureEndpoint("192.168.1.8:54321")
	nonce := bytes.Repeat([]byte{0x23}, 16)
	var b [pairPacket]byte
	copy(b[4:20], nonce)
	host.writeReply(b[:], fixtureID)
	if string(b[:4]) != "FP1!" {
		t.Fatalf("unexpected discovery reply: %q", b[:4])
	}
	h, ok := udpPairHint(b[:], nonce, host.lan.IP)
	if !ok || h.id != fixtureID || h.addr != host.addr {
		t.Fatal(h)
	}
	for _, n := range []int{0, 4, 19, 50, 53} {
		if _, ok := udpPairHint(b[:n], nonce, host.lan.IP); ok {
			t.Fatal("truncated response")
		}
	}
	for _, index := range []int{0, 4, 53} {
		b[index]++
		if _, ok := udpPairHint(b[:], nonce, host.lan.IP); ok {
			t.Fatal("accepted changed header, nonce or source")
		}
		b[index]--
	}
	for _, ip := range []string{"192.168.1.8", "192.168.1.0", "192.168.1.255", "192.168.2.8", "100.64.0.9", "203.0.113.8"} {
		if host.accepts(net.ParseIP(ip)) {
			t.Fatal(ip)
		}
	}
}

func TestLocalPairMDNSAndExpiry(t *testing.T) {
	now := time.Now()
	known := pairList{known: []string{strings.Repeat("a", 64)}}
	var list pairList
	for index, endpoints := range [][2]string{
		{"192.168.1.8:54321", "192.168.1.10:4444"},
		{"[2001:db8:1::8]:54322", "[2001:db8:1:abcd::10]:5555"},
	} {
		host, guest := fixtureEndpoint(endpoints[0]), fixtureEndpoint(endpoints[1])
		record := pairRecord(fixtureID, host.addr, 10)
		packet, err := record.Pack()
		must(t, err)
		var decoded dnsmessage.Message
		must(t, decoded.Unpack(packet))
		h, ok := guest.mdnsPairHint(decoded, host.lan.IP)
		if !ok || h.id != fixtureID || h.addr != host.addr || h.remove {
			t.Fatal(h, ok)
		}
		if _, ok := guest.mdnsPairHint(decoded, net.ParseIP("192.168.1.15")); ok {
			t.Fatal("accepted unrelated source")
		}
		if index == 1 {
			if _, ok := guest.mdnsPairHint(decoded, net.ParseIP("fe80::1")); !ok {
				t.Fatal("IPv6 link-local responder")
			}
			other := fixtureEndpoint("[2001:db8:2::8]:5555")
			if _, ok := other.mdnsPairHint(decoded, net.ParseIP("fe80::1")); ok {
				t.Fatal("outside /48")
			}
		}
		list.observe(h, now)
		list.observe(h, now)
		known.observe(h, now)
	}
	if len(known.snapshot(now)) != 0 {
		t.Fatal("already paired")
	}
	s := list.snapshot(now)
	if len(s) != 1 || s[0].V4.Port() != 54321 || s[0].V6.Port() != 54322 {
		t.Fatal(s)
	}
	list.observe(pairHint{id: fixtureID, addr: s[0].V6, remove: true}, now)
	if got := list.snapshot(now); len(got) != 1 || got[0].V6.IsValid() {
		t.Fatal(got)
	}
	if len(list.snapshot(now.Add(10*time.Second))) != 0 {
		t.Fatal("stale")
	}
}

func TestLocalPairShortCode(t *testing.T) {
	ip := manualTestIP(t)
	n, err := localNet(ip)
	must(t, err)
	a, err := loadDesktop(t.TempDir())
	must(t, err)
	b, err := loadDesktop(t.TempDir())
	must(t, err)
	i, err := a.invite(n)
	must(t, err)
	defer i.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	stopped := false
	i.stopDiscovery = func() { stopped = true }
	prompt := make(chan string, 1)
	done := make(chan error, 1)
	go func() {
		_, err := a.pair(ctx, i, func(_ context.Context, _ string, check string) api.PairDecision {
			prompt <- check
			return api.PairDecision{Allow: stopped}
		})
		done <- err
	}()
	q := api.JoinRequest{IP: ip, Port: strconv.Itoa(i.Addr().(*net.TCPAddr).Port), Code: i.code, LocalID: fixtureID}
	if _, err := b.join(ctx, q, nil); err == nil || err.Error() != "fk:pair.changed" {
		t.Fatal("wrong identity", err)
	}
	q.LocalID = localID(fixtureID[:32], fingerprint(a.cert.Certificate[0]))
	p, err := b.join(ctx, q, func(_ context.Context, _ string, check string) api.PairDecision {
		select {
		case other := <-prompt:
			return api.PairDecision{Allow: check == other && len(check) == 6}
		case <-ctx.Done():
			return api.PairDecision{}
		}
	})
	must(t, err)
	must(t, <-done)
	if !stopped || !b.paired(p.Pin) || p.Expires == 0 {
		t.Fatal("did not save temporary pairing")
	}
}

func TestLocalPairPacketLifetime(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	c, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	must(t, err)
	defer c.Close()
	poll := make(chan struct{}, 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		pairPackets(ctx, c, func() { poll <- struct{}{} }, func([]byte, *net.UDPAddr) {})
	}()
	<-poll
	cancel()
	select {
	case <-done:
	case <-time.After(500 * time.Millisecond):
		t.Fatal("discovery read survived cancellation")
	}
}

func TestLocalPairStartupPollBurst(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	c, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	must(t, err)
	defer c.Close()
	polls := make(chan time.Time, 8)
	done := make(chan struct{})
	go func() {
		defer close(done)
		pairPackets(ctx, c, func() { polls <- time.Now() }, func([]byte, *net.UDPAddr) {})
	}()
	var times []time.Time
	for len(times) < 3 {
		select {
		case at := <-polls:
			times = append(times, at)
		case <-time.After(2 * time.Second):
			cancel()
			<-done
			t.Fatalf("expected 3 startup polls within 2s, got %d", len(times))
		}
	}
	select {
	case at := <-polls:
		cancel()
		<-done
		t.Fatalf("expected steady 3s interval after startup burst, got fourth poll after %v", at.Sub(times[2]))
	case <-time.After(900 * time.Millisecond):
	}
	cancel()
	<-done
	if d := times[1].Sub(times[0]); d < 400*time.Millisecond || d > time.Second {
		t.Fatalf("unexpected first retry gap: %v", d)
	}
	if d := times[2].Sub(times[1]); d < 400*time.Millisecond || d > time.Second {
		t.Fatalf("unexpected second retry gap: %v", d)
	}
}

func TestBLEPairingScopeAndBeacon(t *testing.T) {
	v4 := fixtureEndpoint("192.168.1.8:54321")
	v6 := fixtureEndpoint("[2001:db8:10::1]:54322")
	challenge := bytes.Repeat([]byte{42}, 16)
	peer := net.ParseIP("2001:db8:13::1")
	if !blePairSource(v6.lan, peer, challenge) || blePairSource(v6.lan, peer, nil) || pairSource(v6.lan, peer, false) || pairSource(v6.lan, peer, true) || v6.accepts(peer) {
		t.Fatal("only a BLE invitation should reach the other /47")
	}
	if blePairSource(v6.lan, net.ParseIP("2001:db8:14::1"), challenge) ||
		blePairSource(v4.lan, net.ParseIP("192.168.2.1"), challenge) || !blePairSource(v4.lan, net.ParseIP("192.168.1.9"), challenge) {
		t.Fatal("unexpected scope")
	}
	b := pairBeacon(fixtureID, challenge, time.Unix(1120, 0), []pairEndpoint{v4, v6})
	if b.Service != "464b5001-0123-4567-89ab-cdef01234567" || len(b.Records) != 1 || b.Code != "" {
		t.Fatal("wrong service")
	}
	data := b.Records[pairField]
	if len(data) != 82 || string(data[:4]) != "FKP1" || !bytes.Equal(data[40:56], challenge) {
		t.Fatal("wrong GATT record")
	}
	msg := pairRecord(fixtureID, v6.addr, 10)
	wire, err := msg.Pack()
	must(t, err)
	if bytes.Contains(wire, challenge) {
		t.Fatal("mDNS contained BLE challenge")
	}
}

func TestNearbyComputerRepairAfterOneSidedForget(t *testing.T) {
	ip := manualTestIP(t)
	n, err := localNet(ip)
	must(t, err)
	for _, tc := range []struct {
		name           string
		port           int
		allow, trusted bool
	}{
		{"trusted", 54321, true, true},
		{"temporary", 54321, true, false},
		{"declined", 54321, false, false},
		{"phone record", 0, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			host, err := loadDesktop(t.TempDir())
			must(t, err)
			guest, err := loadDesktop(t.TempDir())
			must(t, err)
			old := device{Pin: fingerprint(guest.cert.Certificate[0]), Name: "Studio", IP: "192.168.1.8",
				Port: tc.port, Clipboard: true, Discovery: strings.Repeat("ab", 32)}
			must(t, host.save(old))
			i, err := host.invite(n)
			must(t, err)
			defer i.Close()
			i.stopDiscovery = func() {}
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			done := make(chan error, 1)
			var hostCheck, guestCheck string
			go func() {
				_, err := host.pair(ctx, i, func(_ context.Context, _ string, code string) api.PairDecision {
					hostCheck = code
					return api.PairDecision{Allow: tc.allow, Trusted: tc.trusted}
				})
				done <- err
			}()
			pin := fingerprint(host.cert.Certificate[0])
			q := api.JoinRequest{IP: ip, Port: strconv.Itoa(i.Addr().(*net.TCPAddr).Port), Code: i.code, LocalID: localID(fixtureID[:32], pin)}
			peer, joinErr := guest.join(ctx, q, func(_ context.Context, _ string, code string) api.PairDecision {
				guestCheck = code
				return api.PairDecision{Allow: true}
			})
			hostErr := <-done
			saved, err := host.readPair(old.Pin)
			must(t, err)
			if !tc.allow {
				if hostErr == nil || joinErr == nil || saved != old || guest.paired(pin) {
					t.Fatal("rejected repair changed a pairing", hostErr, joinErr)
				}
				if tc.port == 0 {
					if hostCheck != "" || guestCheck != "" {
						t.Fatal("prompted to replace a phone with a computer")
					}
				} else if len(hostCheck) != 6 || !errors.Is(hostErr, errPairCanceled) {
					t.Fatal("expected a fresh confirmation", hostErr)
				}
				return
			}
			must(t, hostErr)
			must(t, joinErr)
			if len(hostCheck) != 6 || hostCheck != guestCheck || peer.Pin != pin || !guest.paired(pin) ||
				saved.Discovery == old.Discovery || saved.Discovery != peer.Discovery || saved.Name != old.Name ||
				saved.Clipboard != tc.trusted || (saved.Expires == 0) != tc.trusted || peer.Expires == 0 {
				t.Fatal("repair did not renew the pairing with each side's chosen trust")
			}
		})
	}
}

func TestNearbyPhoneRepairRequiresApproval(t *testing.T) {
	n, err := localNet(manualTestIP(t))
	must(t, err)
	host, err := loadDesktop(t.TempDir())
	must(t, err)
	phone, err := loadDesktop(t.TempDir())
	must(t, err)
	old := device{Pin: fingerprint(phone.cert.Certificate[0]), Name: "old name", IP: "192.168.1.8", Policy: "auto", Discovery: strings.Repeat("ab", 32)}
	must(t, host.save(old))
	i, err := host.invite(n)
	must(t, err)
	defer i.Close()
	i.stopDiscovery = func() {}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	done := make(chan error, 1)
	var prompted string
	go func() {
		_, err := host.pair(ctx, i, func(_ context.Context, _ string, code string) api.PairDecision {
			prompted = code
			return api.PairDecision{}
		})
		done <- err
	}()
	c, err := phone.dialPinned(ctx, route{n.IP, n.IP}, i.Addr().(*net.TCPAddr).Port, phoneALPN, fingerprint(host.cert.Certificate[0]))
	must(t, err)
	defer c.Close()
	keys, err := phone.manualKeys(c.Conn, i.code, false)
	must(t, err)
	must(t, sendIdentity(c, keys.join))
	if err := <-done; !errors.Is(err, errPairCanceled) || prompted != keys.check {
		t.Fatal("expected a fresh confirmation", err)
	}
	if host.latest(old) != old || !host.paired(old.Pin) {
		t.Fatal("declining repair changed the stored pairing")
	}
}

func TestDesktopPairBeaconDiscovery(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	v4 := fixtureEndpoint("192.168.1.8:54321")
	v6 := fixtureEndpoint("[2001:db8:1::8]:54322")
	nets := []*net.IPNet{fixtureEndpoint("192.168.1.9:1111").lan, fixtureEndpoint("[2001:db8:1::9]:1111").lan}
	b := pairBeacon(fixtureID, make([]byte, 16), now.Add(time.Minute), []pairEndpoint{v4, v6})
	payload := b.Records[pairField]
	service := [16]byte{'F', 'K', 'P', 1}
	copy(service[4:], payload[4:16])
	var scan PairBeacons
	scan.Observe(service, payload, now, nets, "", nil)
	want := api.PairCandidate{ID: fixtureID, V4: v4.addr, V6: v6.addr}
	if got := scan.Candidates(nil, now); len(got) != 1 || got[0] != want {
		t.Fatal("no desktop visible when LAN discovery is blocked", got)
	}
	lan := []api.PairCandidate{{ID: fixtureID, V4: netip.MustParseAddrPort("192.168.1.8:5000")}}
	if got := scan.Candidates(lan, now); len(got) != 1 || got[0].V4 != lan[0].V4 || got[0].V6 != v6.addr || lan[0].V6.IsValid() {
		t.Fatal("overwrote LAN results or displayed a duplicate", got)
	}
	if got := scan.Candidates(lan, now.Add(11*time.Second)); len(got) != 1 || got[0] != lan[0] {
		t.Fatal("stale BLE result", got)
	}
	scan.Observe(service, payload, now.Add(58*time.Second), nets[:1], "", nil)
	if got := scan.Candidates(nil, now.Add(59*time.Second)); len(got) != 1 || got[0].V6.IsValid() || got[0].V4 != v4.addr {
		t.Fatal("incorrect subnet filtering", got)
	}
	if len(scan.Candidates(nil, now.Add(time.Minute))) != 0 {
		t.Fatal("invitation outlived its expiry")
	}
}

func TestDesktopPairBeaconRejections(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	local := fixtureEndpoint("192.168.1.9:12345")
	payload := func(address string, expiry time.Duration) []byte {
		return pairBeacon(fixtureID, make([]byte, 16), now.Add(expiry), []pairEndpoint{fixtureEndpoint(address)}).Records[pairField]
	}
	valid := payload("192.168.1.8:12345", time.Minute)
	service := [16]byte{'F', 'K', 'P', 1}
	copy(service[4:], valid[4:16])
	var scan PairBeacons
	nets := []*net.IPNet{local.lan}
	pin := strings.Repeat("a", 64)
	scan.Observe(service, valid, now, nets, pin, nil)
	scan.Observe(service, valid, now, nets, "", []api.Device{{Pin: pin}})
	scan.Observe([16]byte{}, valid, now, nets, "", nil)
	for _, data := range [][]byte{valid[:62], append(bytes.Clone(valid), valid[56:]...), append(bytes.Clone(valid), 5), payload("192.168.1.8:12345", 0),
		payload("192.168.1.8:12345", 151*time.Second), payload("192.168.1.8:80", time.Minute), payload("192.168.1.9:12345", time.Minute),
		payload("192.168.2.8:12345", time.Minute), payload("192.168.1.255:12345", time.Minute)} {
		scan.Observe(service, data, now, nets, "", nil)
	}
	for _, i := range []int{0, 4, 56} {
		b := bytes.Clone(valid)
		b[i]++
		scan.Observe(service, b, now, nets, "", nil)
	}
	if len(scan.Candidates(nil, now)) != 0 {
		t.Fatal("accepted invalid, stale, known or off-LAN invitation")
	}
}

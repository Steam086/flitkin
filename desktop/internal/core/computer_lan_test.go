package core

import (
	"bytes"
	"context"
	"encoding/hex"
	"net"
	"net/netip"
	"os"
	"testing"
	"time"

	"flitkin/internal/files"
)

func TestComputerDiscoveryPacket(t *testing.T) {
	key, nonce := bytes.Repeat([]byte{3}, 32), bytes.Repeat([]byte{7}, 16)
	src := net.ParseIP("192.168.1.22")
	for _, ip := range []string{"192.168.1.22", "2001:db8::1"} {
		a := &net.TCPAddr{IP: net.ParseIP(ip), Port: 52001}
		packet := computerReply(key, nonce, src, a)
		if got := readComputerReply(packet, key, nonce, src); got.String() != a.String() {
			t.Fatal(got)
		}
		if readComputerReply(packet, key, make([]byte, 16), src).IsValid() ||
			readComputerReply(packet, make([]byte, 32), nonce, src).IsValid() ||
			readComputerReply(packet, key, nonce, net.ParseIP("192.168.1.23")).IsValid() ||
			readComputerReply(packet[:53], key, nonce, src).IsValid() {
			t.Fatal("accepted mismatched reply")
		}
		for i := range packet {
			packet[i] ^= 1
			if readComputerReply(packet, key, nonce, src).IsValid() {
				t.Fatalf("accepted changed byte %d", i)
			}
			packet[i] ^= 1
		}
	}
	for _, ip := range []string{"127.0.0.1", "::1", "100.64.0.2", "203.0.113.1", "fe80::1", "fd00::1"} {
		if decodeEndpoint(encodeEndpoint(&net.TCPAddr{IP: net.ParseIP(ip), Port: 2})).IsValid() {
			t.Fatal(ip)
		}
	}
	if decodeEndpoint(encodeEndpoint(&net.TCPAddr{IP: src})).IsValid() {
		t.Fatal("port zero")
	}
}

func waitComputer(t *testing.T, ctx context.Context, test func() bool) {
	t.Helper()
	for !test() {
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(20 * time.Millisecond):
		}
	}
}

func TestComputerMigration(t *testing.T) {
	ip := manualTestIP(t)
	if net.ParseIP(ip).To4() == nil {
		t.Skip("requires private IPv4")
	}
	probe, err := net.ListenUDP("udp4", &net.UDPAddr{Port: computerUDP})
	if err != nil {
		t.Skip("UDP 27483 already in use")
	}
	probe.Close()
	busy, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.ParseIP(ip)})
	must(t, err)
	defer busy.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	home, away := t.TempDir(), t.TempDir()
	host, err := loadDesktop(home)
	must(t, err)
	guest, err := loadDesktop(away)
	must(t, err)
	key := bytes.Repeat([]byte{4}, 32)
	a := device{Pin: fingerprint(guest.cert.Certificate[0]), Name: "guest", IP: ip, Bind: "192.0.2.1", Port: busy.Addr().(*net.TCPAddr).Port, Discovery: hex.EncodeToString(key)}
	b := device{Pin: fingerprint(host.cert.Certificate[0]), Name: "host", IP: a.Bind, Port: a.Port, Discovery: a.Discovery, Clipboard: true}
	must(t, host.save(a))
	must(t, guest.save(b))
	h, err := Start(ctx, home, home)
	must(t, err)
	defer h.Close()
	var endpoint string
	waitComputer(t, ctx, func() bool {
		s, _ := h.Snapshot()
		endpoint = s.States[a.Pin].LANEndpoint
		return endpoint != ""
	})
	active := netip.MustParseAddrPort(endpoint)
	if active.Addr().String() != ip || int(active.Port()) == a.Port {
		t.Fatal("listener did not migrate")
	}
	if stored := host.latest(a); stored.Bind != ip || stored.Port != int(active.Port()) {
		t.Fatal("listener not saved")
	}
	if _, _, addr := h.matchComputer(computerQuery(make([]byte, 32), make([]byte, 16)), time.Now()); addr != nil {
		t.Fatal("answered another device's challenge")
	}
	g, err := Start(ctx, away, away)
	must(t, err)
	defer g.Close()
	waitComputer(t, ctx, func() bool {
		s, _ := g.Snapshot()
		return s.States[b.Pin].LANPeer == ip
	})
	s, err := g.Snapshot()
	must(t, err)
	ev := s.States[b.Pin].LANEvent
	if ev == nil || (ev.Method != "udp" && ev.Method != "mdns") || ev.Endpoint != endpoint || ev.Previous != computerAddress(b.IP, b.Port) {
		t.Fatal(ev)
	}
	stored, err := guest.readPair(b.Pin)
	must(t, err)
	if stored.IP != ip || stored.Port != int(active.Port()) || !stored.Clipboard || stored.Discovery != b.Discovery {
		t.Fatal("wrong cached endpoint or lost permissions")
	}
	must(t, g.d.probe(ctx, b))
	c, err := g.d.computerChannel(ctx, b, false)
	must(t, err)
	c.Close()
	h.Close()
	occupied, err := net.Listen("tcp", endpoint)
	must(t, err)
	defer occupied.Close()
	restarted, err := Start(ctx, home, home)
	must(t, err)
	defer restarted.Close()
	waitComputer(t, ctx, func() bool {
		s, _ := restarted.Snapshot()
		return s.States[a.Pin].LANEndpoint != ""
	})
	occupied.Close()
	waitComputer(t, ctx, func() bool {
		s, _ := restarted.Snapshot()
		cached := guest.latest(b)
		return s.States[a.Pin].LANPeer == ip && cached.Port != stored.Port && cached.Port == host.latest(a).Port
	})
	must(t, restarted.Forget(a.Pin))
	if _, _, addr := restarted.matchComputer(computerQuery(key, make([]byte, 16)), time.Now().Add(time.Second)); addr != nil {
		t.Fatal("responded after unpair")
	}
}

func TestManualComputerRecovery(t *testing.T) {
	ip := manualTestIP(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	home := t.TempDir()
	away, err := os.MkdirTemp("", "ll-")
	must(t, err)
	t.Cleanup(func() { os.RemoveAll(away) })
	host, err := loadDesktop(home)
	must(t, err)
	guest, err := loadDesktop(away)
	must(t, err)
	otherDir := t.TempDir()
	other, err := loadDesktop(otherDir)
	must(t, err)
	a := device{Pin: fingerprint(guest.cert.Certificate[0]), Name: "guest", IP: ip, Bind: ip, Port: 38501}
	b := device{Pin: fingerprint(host.cert.Certificate[0]), Name: "host", IP: "192.0.2.2", Port: 1}
	must(t, host.save(a))
	must(t, other.save(a))
	must(t, guest.save(b))
	g, _ := testPeer(t, away)
	start := func(dir string) string {
		e, err := Start(ctx, dir, dir)
		must(t, err)
		t.Cleanup(e.Close)
		var addr string
		waitComputer(t, ctx, func() bool { s, _ := e.Snapshot(); addr = s.States[a.Pin].LANEndpoint; return addr != "" })
		return addr
	}
	right, wrong := start(home), start(otherDir)
	for _, invalid := range []string{wrong, right + "#123456", "127.0.0.1:1234", "100.64.0.1:27484"} {
		if g.SetComputerLAN(ctx, b.Pin, invalid) == nil || guest.latest(b) != b {
			t.Fatal("accepted or cached an invalid address")
		}
	}
	must(t, g.SetComputerLAN(ctx, b.Pin, right))
	waitComputer(t, ctx, func() bool {
		s, err := g.Snapshot()
		must(t, err)
		return s.States[b.Pin].LANPeer == ip
	})
	snap, err := g.Snapshot()
	must(t, err)
	if ev := snap.States[b.Pin].LANEvent; ev == nil || ev.Method != "manual" || ev.Endpoint != right {
		t.Fatal(ev)
	}
	cache := guest.latest(b)
	if cache.IP != ip || cache.Discovery == "" || cache.Discovery != host.latest(a).Discovery {
		t.Fatal("failed to upgrade old pairing")
	}
	if g.SetComputerLAN(ctx, b.Pin, wrong) == nil {
		t.Fatal("replaced live LAN connection")
	}
}

func TestComputerBindSelection(t *testing.T) {
	nets := files.Interfaces()
	if len(nets) == 0 {
		t.Skip("requires LAN")
	}
	p := device{Bind: nets[0].IP.String(), IP: "192.168.1.1"}
	if computerBind(p, nil) != nil || !computerBind(p, nets).Equal(nets[0].IP) {
		t.Fatal("lost original interface")
	}
	p.Bind = "192.168.1.2"
	p.LANInterface = interfaceName(nets[0].IP)
	fake := &net.IPNet{IP: net.ParseIP("192.168.1.3"), Mask: net.CIDRMask(24, 32)}
	if !computerBind(p, append([]*net.IPNet{fake}, nets...)).Equal(nets[0].IP) {
		t.Fatal("changed selected interface on DHCP renewal")
	}
}

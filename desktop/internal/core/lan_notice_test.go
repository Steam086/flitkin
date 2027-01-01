package core

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/hex"
	"net"
	"net/netip"
	"os"
	"testing"
	"time"

	"flitkin/internal/files"
)

func TestNoticeInterop(t *testing.T) {
	key := bytes.Repeat([]byte{3}, 32)
	now := time.Unix(1700000000, 0)
	for role, vector := range map[byte]string{
		transferNotice: "Rks1IQYAAAAAZVPxAAABAgMEBQYHCAkKC8CoAgkAAAAAAAAAAAAA___AqAIJa1s0xdUzyqHpSGU4mDjt9gX5cqysHQSbESgtH4wvpu0s4g",
		mobileNotice6:  "Rks1IQUAAAAAZVPxAAABAgMEBQYHCAkKCwAAAAAgAQ24AAwAAAAAAAAAAAACa1miABtvzrKIglS9Y10FP9G5hNSZcb6njB4RHy2r0cJL1A",
		mobileNotice:   "Rks1IQEAAAAAZVPxAAABAgMEBQYHCAkKC8CoAgkAAAAAAAAAAAAA___AqAIJa1mh_imZwHmEPvBPoJuWgeRTsSGynikuWS9BRo8ZxU6BbQ",
		desktopNotice:  "Rks1IQIAAAAAZVPxAAABAgMEBQYHCAkKC8CoAgkAAAAAAAAAAAAA___AqAIJa1ulA_99D0ungxOWHWgW99VYDpYeWKBGAg3_bjAP_v5cYw",
	} {
		ip := net.ParseIP("192.168.2.9")
		if role == mobileNotice6 {
			ip = net.ParseIP("2001:db8:c::2")
		}
		data, err := base64.RawURLEncoding.DecodeString(vector)
		must(t, err)
		if got := readNotice(data, key, role, ip, now); !got.IsValid() || int(got.Port()) != map[byte]int{mobileNotice: phonePort, mobileNotice6: phonePort, desktopNotice: computerUDP, transferNotice: computerUDP}[role] {
			t.Fatal(got)
		}
		if readNotice(data, key, role, ip, now.Add(121*time.Second)).IsValid() ||
			readNotice(data, key, role, net.ParseIP("2001:db8:c::3"), now).IsValid() ||
			readNotice(data, key, role+1, ip, now).IsValid() || readNotice(data, key, role, net.ParseIP("192.168.2.10"), now).IsValid() {
			t.Fatal("accepted expired, reflected or redirected notice")
		}
		for i := range data {
			data[i] ^= 1
			if readNotice(data, key, role, ip, now).IsValid() {
				t.Fatal("accepted tampering", i)
			}
			data[i] ^= 1
		}
	}
}

func TestDesktopServiceScope(t *testing.T) {
	key := bytes.Repeat([]byte{7}, 32)
	ip := net.ParseIP("192.168.1.8")
	addr := &net.TCPAddr{IP: ip, Port: 42111}
	p := device{Pin: "synthetic", Name: "private-name", Discovery: hex.EncodeToString(key)}
	ctrl := &controller{ctx: t.Context(), phone: p}
	e := &Engine{phones: map[string]*controller{p.Pin: ctrl}}
	peers := e.lanPeers()
	if len(peers) != 1 || peers[0].role != desktopNotice {
		t.Fatal("ordinary phone missing")
	}
	ctrl.phone.Policy = "tail"
	if len(e.lanPeers()) != 0 {
		t.Fatal("published tail-only peer")
	}
	ctrl.phone.Policy = ""
	ctrl.phone.Expires = 1
	if len(e.lanPeers()) != 0 {
		t.Fatal("published expired peer")
	}
	record := newRegistration(peers[0])
	now := time.Now()
	for _, ttl := range []uint32{60, 0} {
		msg := record.message(ip, makeNotice(key, inviterNotice, ip, addr, now), ttl)
		packet, err := msg.Pack()
		must(t, err)
		if bytes.Contains(packet, []byte(p.Name)) || bytes.Contains(packet, []byte(p.Pin)) || bytes.Contains(packet, key) {
			t.Fatal("identity disclosed")
		}
		got := desktopHint(packet, key, ip, now)
		if (ttl > 0) != (got.String() == addr.String()) || desktopHint(packet, make([]byte, 32), ip, now).IsValid() {
			t.Fatal(got)
		}
	}
}

func TestDesktopMDNSLocal(t *testing.T) {
	if os.Getenv("FLITKIN_INTEROP") != "1" {
		t.Skip("requires multicast loopback and UDP 5353")
	}
	nets := files.Interfaces()
	if len(nets) == 0 || nets[0].IP.To4() == nil {
		t.Skip("requires IPv4")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	key := bytes.Repeat([]byte{8}, 32)
	n := nets[0]
	peer := lanPeer{ctrl: &controller{ctx: ctx}, key: key, role: inviterNotice, listen: &net.TCPAddr{IP: n.IP, Port: 41921}}
	done := make(chan struct{})
	go func() { defer close(done); serveMDNS(ctx, n, []desktopServiceRecord{newRegistration(peer)}) }()
	got := findDesktopMDNS(ctx, nets, key)
	cancel()
	<-done
	if got.String() != peer.listen.String() {
		t.Fatal("mDNS query did not recover the signed TCP endpoint")
	}
}

func TestVerifiedMobileNotice(t *testing.T) {
	ip := net.ParseIP(manualTestIP(t))
	if ip.To4() == nil {
		t.Skip("requires IPv4")
	}
	l, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: ip, Port: phonePort})
	if err != nil {
		t.Skip("mobile port occupied")
	}
	defer l.Close()
	d, err := loadDesktop(t.TempDir())
	must(t, err)
	phone, _, err := generate()
	must(t, err)
	other, _, err := generate()
	must(t, err)
	p := device{Pin: fingerprint(phone.Certificate[0]), IP: "192.0.2.2", Discovery: hex.EncodeToString(bytes.Repeat([]byte{5}, 32))}
	must(t, d.save(p))
	ctrl := &controller{phone: p, ctx: t.Context()}
	e := Engine{d: d, phones: map[string]*controller{p.Pin: ctrl}}
	v := e.lanPeers()[0]
	for _, tc := range []struct {
		cert  tls.Certificate
		same  bool
		extra []byte
		newer bool
		good  bool
	}{
		{other, false, nil, false, false},
		{phone, true, nil, false, false},
		{phone, true, []byte{0}, false, false},
		{phone, true, []byte{1}, false, true},
		{phone, false, nil, true, false},
		{phone, false, nil, false, true},
	} {
		done := make(chan bool, 1)
		go func() {
			raw, err := l.AcceptTCP()
			if err != nil {
				done <- false
				return
			}
			defer raw.Close()
			raw.SetDeadline(time.Now().Add(4 * time.Second))
			c := tls.Server(raw, &tls.Config{Certificates: []tls.Certificate{tc.cert}, ClientAuth: tls.RequireAnyClientCert, NextProtos: []string{phoneDataALPN}})
			if !testOpen(c, phoneCallback, 0) {
				done <- false
				return
			}
			c.Write(append(bytes.Clone(ip.To4()), tc.extra...))
			done <- true
		}()
		d.phonePaths.Delete(p.Pin)
		start := time.Now()
		ctrl.state.Online = tc.newer
		ctrl.state.At = start.Add(time.Millisecond)
		ok, _ := e.verifyMobileNotice(t.Context(), v, route{ip, ip}, start, tc.same)
		sent := <-done
		path, remembered := d.phonePaths.Load(p.Pin)
		if remembered != tc.good || remembered && !path.(route).local.Equal(ip) {
			t.Fatal("unexpected notice path preference", remembered)
		}
		if sent != (tc.same || tc.newer || tc.good) || ok != tc.good || (d.latest(p).IP == ip.String()) != (tc.good && !tc.same) {
			t.Fatal("unverified mobile route", sent, ok)
		}
	}
	if ctrl.event == nil || ctrl.event.Method != "notice" || ctrl.event.Previous != p.IP {
		t.Fatal(ctrl.event)
	}
}

func TestNoticeAdmissionDoesNotLoseTheOtherFamily(t *testing.T) {
	now := time.Now()
	for _, first := range []bool{true, false} {
		c := &controller{}
		a, b := net.ParseIP("192.168.1.2"), net.ParseIP("2001:db8:1::2")
		if first {
			a, b = b, a
		}
		reserve := func(ip net.IP, at time.Time) *noticeGate {
			return c.queueNotice(noticeProbe{src: ip, addr: netip.AddrPortFrom(netip.MustParseAddr(ip.String()), phonePort), at: at})
		}
		slow, fast := reserve(a, now), reserve(b, now)
		if slow == nil || fast == nil || slow == fast {
			t.Fatal("a stalled callback blocked the other family")
		}
		slow.take(now)
		fast.take(now)
		if reserve(a, now.Add(time.Minute)) != nil || slow.next != nil {
			t.Fatal("a stalled callback admitted concurrent repeats")
		}
		fast.take(now)
		if reserve(b, now.Add(time.Second)) != nil || reserve(b, now.Add(4*time.Second)) != fast {
			t.Fatal("duplicate suppression or next Wi-Fi announcement lost")
		}
	}
}

func TestDualStackNotice(t *testing.T) {
	c := &controller{lanTarget: "192.168.1.2:27481", lan: route{remote: net.ParseIP("2001:db8::2")}}
	c.state.Online = true
	if !c.usingLANEndpoint(netip.MustParseAddrPort("192.168.1.2:27481")) ||
		c.usingLANEndpoint(netip.MustParseAddrPort("192.168.1.3:27481")) {
		t.Fatal("wrong phone address comparison on an IPv6 session")
	}
	if !c.usingLANEndpoint(netip.MustParseAddrPort("[2001:db8::2]:27481")) ||
		c.usingLANEndpoint(netip.MustParseAddrPort("[2001:db8::3]:27481")) {
		t.Fatal("wrong IPv6 phone notice comparison")
	}
	c.lanTarget = "[2001:db8::2]:42001"
	c.phone = device{Port: 42002}
	addr := netip.MustParseAddrPort("[2001:db8::2]:42001")
	if !c.usingLANEndpoint(addr) || c.usingLANEndpoint(netip.MustParseAddrPort("[2001:db8::2]:42002")) {
		t.Fatal("inviter address comparison ignored IPv6 or TCP port")
	}
	c.state.Online = false
	if c.usingLANEndpoint(addr) {
		t.Fatal("offline peer must still respond to a notice")
	}
}

func TestLANEvent(t *testing.T) {
	c := &controller{}
	c.recordLAN("udp", "192.168.1.2:23000", "192.168.1.3:23001", time.Now().Add(-time.Second))
	first := c.event
	c.recordLAN("cache", "", first.Endpoint, time.Now())
	if c.event != first || first.ElapsedMS < 1000 || first.Method != "udp" || first.Previous == "" {
		t.Fatal("cache hit replaced discovery")
	}
	c.recordLAN("notice", "", "192.168.1.4:23001", time.Now())
	if c.event.Previous != first.Endpoint || c.event.Method != "notice" {
		t.Fatal("lost transition")
	}
}

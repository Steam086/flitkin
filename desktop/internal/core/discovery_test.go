package core

import (
	"encoding/base64"
	"net"
	"strings"
	"testing"

	"golang.org/x/net/dns/dnsmessage"
)

func TestDiscoveryScope(t *testing.T) {
	key, nonce := make([]byte, 32), make([]byte, 16)
	ip := net.ParseIP("192.168.6.10")
	body := append(ip.To4(), net.ParseIP("2001:db8:10:5::2")...)
	packet := append(body, tag(key, "FlitKin/3/here", nonce, body)...)
	if len(reply(packet, key, nonce, ip)) != 2 {
		t.Fatal("valid reply lost")
	}
	if reply(packet[:51], key, nonce, ip) != nil || reply(packet, key, nonce, net.IPv4(10, 0, 0, 1)) != nil {
		t.Fatal("wrong sender or size")
	}
	nonce[0]++
	if reply(packet, key, nonce, ip) != nil {
		t.Fatal("replay")
	}
	nonce[0]--
	packet[5]++
	if reply(packet, key, nonce, ip) != nil {
		t.Fatal("tampered address")
	}
	n := &net.IPNet{IP: ip, Mask: net.CIDRMask(23, 32)}
	if broadcast(n).String() != "192.168.7.255" || n.IP.String() != "192.168.6.10" {
		t.Fatal("broadcast")
	}
	nets := []*net.IPNet{n, {IP: net.ParseIP("2001:db8:10:3::5"), Mask: net.CIDRMask(64, 128)}}
	good := routes(nets, []string{"::", "10.0.0.1", "127.0.0.1", "example.org", "192.168.7.9", "2001:db8:20::5", "2001:db8:10:5::2"}, sameLAN)
	if len(good) != 2 || good[0].local.To4() == nil || good[1].local.To4() != nil {
		t.Fatal("unroutable candidate or lost IPv6")
	}
}

func TestBonjourCandidate(t *testing.T) {
	ip := net.ParseIP("192.168.6.10")
	body := make([]byte, 48)
	copy(body[12:], ip.To4())
	copy(body[16:], net.ParseIP("2001:db8::2"))
	txt := "fk1=" + base64.RawURLEncoding.EncodeToString(body)
	response := dnsmessage.Message{Header: dnsmessage.Header{Response: true}, Additionals: []dnsmessage.Resource{{
		Header: dnsmessage.ResourceHeader{Name: dnsmessage.MustNewName("FK-test." + service), TTL: 120},
		Body:   &dnsmessage.TXTResource{TXT: []string{txt}},
	}}}
	b, err := response.Pack()
	must(t, err)
	if got := bonjour(b, ip); len(got) != 2 || got[1] != "2001:db8::2" {
		t.Fatal(got)
	}
	if bonjour(b, net.IPv4(10, 1, 2, 3)) != nil || bonjour(b[:20], ip) != nil || bonjour(browseQuery(), ip) != nil {
		t.Fatal("invalid mDNS reply")
	}
}

func TestDiscoveredPhoneIPv6Sources(t *testing.T) {
	nets := []*net.IPNet{
		{IP: net.ParseIP("192.168.1.1"), Mask: net.CIDRMask(24, 32)},
		{IP: net.ParseIP("2001:db8:f:1::1")},
		{IP: net.ParseIP("2001:db8:f:1::2")},
		{IP: net.ParseIP("2001:db8:e:2::1")},
		{IP: net.ParseIP("2001:db8:f:3::1")},
	}
	addresses := []string{"2001:db8:f:4::9"}
	for _, tc := range []struct {
		method string
		on     int
		want   []int
	}{
		{"udp", 0, []int{1, 3, 4, 2}},
		{"mdns", 0, []int{1, 4, 2}},
		{"mdns", 2, []int{2, 4, 1}},
	} {
		got := discoveredRoutes(nets, nets[tc.on], addresses, tc.method)
		if len(got) != len(tc.want) {
			t.Fatal(tc.method, got)
		}
		for i, index := range tc.want {
			if !got[i].local.Equal(nets[index].IP) {
				t.Fatal(tc.method, "wrong source order", got)
			}
		}
	}
}

func TestPairedCampusRoute(t *testing.T) {
	v4, v6 := "10.1.1.10", "2001:db8:c:1111::2"
	p := device{Pin: strings.Repeat("b", 64), IP: "2001:db8:d:2222::2", IPv4: v4, IPv6: v6}
	nets := []*net.IPNet{
		{IP: net.ParseIP("10.1.1.5"), Mask: net.CIDRMask(24, 32)},
		{IP: net.ParseIP("2001:db8:d:3333::1"), Mask: net.CIDRMask(64, 128)},
	}
	{
		hints := append(phoneHints(p), "2001:db8:e::2", "2001:db8:10::2", "10.1.2.1")
		got := routes(nets, hints, cachedPeer)
		if len(got) != 4 || got[0].remote.String() != p.IP || got[1].remote.String() != v6 ||
			got[2].remote.String() != v4 || got[3].remote.String() != "2001:db8:e::2" {
			t.Fatalf("bad cached order/scope: %v", got)
		}
		if got := routes(nets, hints, sameLAN); len(got) != 2 || got[1].remote.String() != v4 {
			t.Fatal("unexpected discovery scope", got)
		}
	}
	changed := "2001:db8:e::2"
	if got := append(discoveredRoutes(nets, nets[0], []string{changed, "2001:db8:10::2"}, "udp"), discoveredRoutes(nets, nets[0], []string{changed, v6, v4}, "mdns")...); len(got) != 2 ||
		got[0].remote.String() != changed || got[1].remote.String() != v4 {
		t.Fatal("signed and public discovery scopes mixed", got)
	}
	other := &net.IPNet{IP: net.ParseIP("10.1.1.8"), Mask: nets[0].Mask}
	if got := discoveredRoutes(append(nets, other), other, []string{v4}, "udp"); len(got) != 1 || !got[0].local.Equal(other.IP) {
		t.Fatal("lost responding interface", got)
	}
}

package core

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/hex"
	"net"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"flitkin/internal/api"
	"flitkin/internal/i18n"
)

func TestNearbyReturnEnvelope(t *testing.T) {
	key := bytes.Repeat([]byte{4}, 32)
	service := bytes.Repeat([]byte{3}, 16)
	token := bytes.Repeat([]byte{2}, 16)
	body := make([]byte, 36)
	copy(body, net.IPv4(192, 168, 1, 4).To4())
	copy(body[4:], net.ParseIP("2001:db8:10::2"))
	block, err := aes.NewCipher(tag(key, "FlitKin/nearby/return", service))
	must(t, err)
	gcm, err := cipher.NewGCM(block)
	must(t, err)
	v := nearbyReturn{key: key}
	for i := range 5 {
		packet := append(tag(key, "FlitKin/nearby/id", service)[:16:16], bytes.Repeat([]byte{byte(i)}, 12)...)
		packet = gcm.Seal(packet, packet[16:28], body, token)
		if len(packet) != api.NearbyReplySize {
			t.Fatal("incorrect packet length")
		}
		corrupt := bytes.Clone(packet)
		corrupt[28]++
		if v.open(service, token, corrupt) != nil || v.open(token, service, packet) != nil ||
			v.open(service, service, packet) != nil || v.open(service, token, packet[:4]) != nil {
			t.Fatal("tampered or unrelated GATT reply accepted")
		}
		got := v.open(service, token, packet)
		if (i < 4) != bytes.Equal(body, got) || v.open(service, token, packet) != nil {
			t.Fatal("bad replay or retry budget", i)
		}
	}
}

func TestNearbyReturnScope(t *testing.T) {
	nets := []*net.IPNet{
		{IP: net.ParseIP("192.168.1.2"), Mask: net.CIDRMask(24, 32)},
		{IP: net.ParseIP("2001:db8:10::1")},
		{IP: net.ParseIP("2001:db8:10::2")},
	}
	for _, tc := range []struct {
		a, b, c string
		count   int
	}{
		{"192.168.1.3", "2001:db8:13::4", "2001:db8:13::5", 5},
		{"192.168.1.2", "2001:db8:10::2", "2001:db8:10::1", 0},
		{"192.168.2.3", "2001:db8:14::1", "::ffff:192.168.1.3", 0},
		{"100.64.0.3", "fd00::3", "::1", 0},
		{"192.168.1.3", "::", "::", 1},
	} {
		body := make([]byte, 36)
		copy(body, net.ParseIP(tc.a).To4())
		copy(body[4:], net.ParseIP(tc.b))
		copy(body[20:], net.ParseIP(tc.c))
		if got := returnRoutes(nets, body); len(got) != tc.count {
			t.Fatalf("unexpected return scope %+v: %+v", tc, got)
		}
	}
}

func TestNearbyReturnIPv6Prefixes(t *testing.T) {
	nets := []*net.IPNet{
		{IP: net.ParseIP("2001:db8:10:1::1")},
		{IP: net.ParseIP("2001:db8:10:1::2")},
		{IP: net.ParseIP("2001:db8:11:2::1")},
		{IP: net.ParseIP("2001:db8:11:2::2")},
	}
	body := make([]byte, 36)
	copy(body[4:], net.ParseIP("2001:db8:13::4"))
	copy(body[20:], body[4:20])
	got := returnRoutes(nets, body)
	if len(got) != 4 || !got[1].local.Equal(nets[2].IP) || !got[3].local.Equal(nets[3].IP) {
		t.Fatal("missing prefixes or duplicate BLE routes", got)
	}
}

func TestNearbyReturnFailureHint(t *testing.T) {
	synctest.Test(t, nearbyReturnFailureHint)
}

func nearbyReturnFailureHint(t *testing.T) {
	e, c := recoveryFixture(t)
	pin := c.phone.Pin
	key, err := hex.DecodeString(c.phone.Discovery)
	must(t, err)
	s := nearbySession{e: e, peers: map[string]*controller{pin: c}}
	reply := &nearbyReturn{pin: pin, key: key}
	generic := i18n.Wire("phone.lan")
	nearby := i18n.Wire("phone.bleLAN")
	c.lost = time.Now().Add(-time.Minute)
	c.state = api.Presence{LostAt: c.lost, Offline: true, LANIssue: generic}
	check := func(want string) {
		t.Helper()
		st, err := e.Snapshot()
		must(t, err)
		if got := st.States[pin].LANIssue; got != want {
			t.Fatalf("LAN issue = %q, want %q", got, want)
		}
	}
	if _, err := s.recoverReturn(t.Context(), reply, nil); err != errUnknown {
		t.Fatal("expected no eligible route", err)
	}
	check(generic)
	// Mismatched loopback families fail before sending any packets.
	targets := []phoneRoute{{route{net.IPv6loopback, net.IPv4(127, 0, 0, 1)}, "nearby"}}
	if _, err := s.recoverReturn(t.Context(), reply, targets); err == nil {
		t.Fatal("unexpected callback success")
	}
	check(nearby)
	c.state.LANIssue = ""
	check(nearby)
	c.state.LANIssue = i18n.Wire("phone.certificate")
	check(c.state.LANIssue)
	c.state.LANIssue = generic
	c.state.Parked = true
	check(generic)
	c.state.Parked = false
	check(nearby)
	e.observeLAN("changed")
	check(generic)
	if _, err := s.recoverReturn(t.Context(), reply, targets); err == nil {
		t.Fatal("unexpected callback success")
	}
	check(nearby)
	c.state = api.Presence{Online: true}
	check("")
	c.lost = time.Now()
	c.state = api.Presence{LostAt: c.lost, Offline: true, LANIssue: generic}
	check(generic)
}

func TestNearbyReturnCommitGuard(t *testing.T) {
	d, err := loadDesktop(t.TempDir())
	must(t, err)
	key := bytes.Repeat([]byte{2}, 32)
	p := device{Pin: strings.Repeat("ab", 32), IP: "192.168.1.3", Discovery: hex.EncodeToString(key)}
	must(t, d.save(p))
	e, c := nearbyFixture(t.Context(), d, p)
	defer e.Close()
	s := nearbySession{e: e, peers: map[string]*controller{p.Pin: c}}
	nets := []*net.IPNet{
		{IP: net.ParseIP("2001:db8:10:1::1")},
		{IP: net.ParseIP("2001:db8:10:2::1")},
		{IP: net.ParseIP("2001:db8:10:2::2")},
	}
	probe := &channel{route: route{nets[2].IP, net.ParseIP("2001:db8:10::4")}, v4: net.ParseIP("192.168.1.4")}
	reject := func(ctx context.Context, k []byte) {
		t.Helper()
		if _, err := s.commit(ctx, p.Pin, probe, k); err == nil || s.committed || len(c.refreshLAN) != 0 || d.latest(p).IP != p.IP {
			t.Fatal("stale reply replaced a route")
		}
		if _, ok := d.phonePaths.Load(p.Pin); ok {
			t.Fatal("rejected callback changed the preferred source")
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	reject(ctx, key)
	reject(t.Context(), make([]byte, 32))
	c.state.Online = true
	reject(t.Context(), key)
	c.state.Online = false
	for _, mode := range []string{"tail", "expired", "revoked"} {
		next := p
		switch mode {
		case "tail":
			next.Policy = "tail"
		case "expired":
			next.Expires = 1
		case "revoked":
			must(t, d.forget(p.Pin))
		}
		if mode != "revoked" {
			must(t, d.save(next))
		}
		reject(t.Context(), key)
	}
	must(t, d.save(p))
	_, err = s.commit(t.Context(), p.Pin, probe, key)
	must(t, err)
	if _, err = s.commit(t.Context(), p.Pin, probe, nil); err == nil || len(c.refreshLAN) != 1 || d.latest(p).IP != probe.remote.String() {
		t.Fatal("two paths must commit only once")
	}
	current := d.latest(p)
	got := d.phoneCandidates(nets, current)
	if len(got) != 3 || !got[0].local.Equal(probe.local) || !got[1].local.Equal(nets[0].IP) {
		t.Fatal("reconnect lost the verified path or its fallback", got)
	}
	if got := d.phoneCandidates(nets[:2], current); len(got) != 2 || !got[0].local.Equal(nets[0].IP) {
		t.Fatal("reused an address after the network changed", got)
	}
	changed := current
	changed.IP = "2001:db8:10::5"
	if got := d.phoneCandidates(nets, changed); !got[0].local.Equal(nets[0].IP) {
		t.Fatal("applied preference to a different endpoint", got)
	}
	must(t, d.forget(p.Pin))
	if _, ok := d.phonePaths.Load(p.Pin); ok {
		t.Fatal("forgotten phone retained a path")
	}
}

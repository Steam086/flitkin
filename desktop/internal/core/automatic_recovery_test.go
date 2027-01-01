package core

import (
	"context"
	"crypto/tls"
	"net"
	"net/netip"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"flitkin/internal/api"
)

func TestDaemonChecksLANWithoutWindowOrBluetooth(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		e := &Engine{ctx: ctx, d: &desktop{}, phones: map[string]*controller{}, recoveryChanged: make(chan struct{}, 1)}
		for _, pin := range []string{"offline", "standby", "online", "adaptive", "parked", "asleep", "expiredLease", "tail", "computer", "expired"} {
			e.phones[pin] = &controller{ctx: ctx, phone: device{Pin: pin}, focus: make(chan struct{}, 1), state: api.Presence{Offline: true}}
		}
		e.phones["online"].state = api.Presence{Online: true}
		e.phones["standby"].state = api.Presence{Online: true, Standby: true, At: time.Now()}
		e.phones["adaptive"].state = api.Presence{Online: true, Standby: true}
		e.phones["adaptive"].adaptive = true
		e.phones["parked"].state.Parked = true
		e.phones["asleep"].state.Sleeping = true
		e.phones["expiredLease"].lease.until = time.Now().Add(-time.Second)
		e.phones["tail"].phone.Policy = "tail"
		e.phones["computer"].phone.Port = 12345
		e.phones["expired"].phone.Expires = 1
		check := func(offline, standby bool) {
			t.Helper()
			synctest.Wait()
			for pin, c := range e.phones {
				want := pin == "offline" && offline || pin == "standby" && standby
				if got := len(c.focus) != 0; got != want {
					t.Fatalf("%s: queued check = %v, want %v", pin, got, want)
				}
				if want {
					<-c.focus
				}
			}
		}
		go e.watchRecovery()
		check(false, false)
		e.observeLAN("home")
		check(true, false)
		time.Sleep(14 * time.Second)
		e.signalRecovery()
		check(false, false)
		time.Sleep(time.Second)
		e.signalRecovery()
		check(true, true)
		time.Sleep(15 * time.Second)
		check(true, true)
		e.observeLAN("")
		time.Sleep(30 * time.Second)
		check(false, false)
	})
}

func TestNetworkReturnResumesExpiredLeaseButNotSleepingPhone(t *testing.T) {
	e, c := recoveryFixture(t)
	e.observeLAN("first")
	c.lease.until = time.Now().Add(-time.Minute)
	c.state = api.Presence{Offline: true, Parked: true}
	e.observeLAN("")
	if !c.lease.paused() || len(c.refreshLAN) != 0 {
		t.Fatal("retried without a LAN")
	}
	e.observeLAN("second")
	if c.lease.paused() || len(c.refreshLAN) != 1 {
		t.Fatal("network returned but expired monitor still parked")
	}
	<-c.refreshLAN
	e.observeLAN("second")
	if len(c.refreshLAN) != 0 {
		t.Fatal("unchanged LAN restarted the monitor")
	}
	c.lease.report(true, true)
	c.state.Sleeping = true
	e.observeLAN("third")
	if !c.lease.paused() || len(c.refreshLAN) != 0 {
		t.Fatal("network change woke a sleeping phone")
	}
}

func TestDesktopResumeRechecksLiveInboxWithoutTearingItDown(t *testing.T) {
	e, c := recoveryFixture(t)
	e.observeLAN("home")
	c.focus = make(chan struct{}, 1)
	c.state = api.Presence{Online: true, Standby: true}
	c.lease.until = time.Now().Add(-time.Minute)
	now := time.Now()
	e.recoveryTick(now.Add(-3*time.Second), now)
	if len(c.focus) != 0 || !c.lease.paused() {
		t.Fatal("ordinary timer tick restarted the inbox")
	}
	e.recoveryTick(now.Add(-time.Hour), now)
	if len(c.focus) != 1 || len(c.refreshLAN) != 0 || c.lease.paused() {
		t.Fatal("desktop resume did not verify the existing connection in place")
	}
	<-c.focus
	c.state.Online = false
	c.state.Parked = true
	c.lease.until = now.Add(-time.Minute)
	e.recoveryTick(now.Add(-time.Hour), now)
	if len(c.refreshLAN) != 1 || c.lease.paused() {
		t.Fatal("desktop resume left the monitor parked")
	}
}

func TestAutomaticBeaconBudgetAndEligibility(t *testing.T) {
	e, c := recoveryFixture(t)
	now := time.Now()
	c.beacon = beaconWindow{start: now}
	if c.beacon.due(now) != now.Add(500*time.Millisecond) || !c.beacon.due(now.Add(recoveryWindow)).IsZero() {
		t.Fatal("incorrect window boundaries")
	}
	for _, st := range []api.Presence{{Online: true}, {Parked: true}, {Sleeping: true}} {
		c.state = st
		if e.autoEligible(c) {
			t.Fatal("automatic discovery of a quiet or connected phone")
		}
	}
	c.state = api.Presence{Offline: true}
	c.lease.report(true, true)
	if e.autoEligible(c) {
		t.Fatal("stale presence overrode sleep")
	}
	c.lease.resume()
	if !e.autoEligible(c) {
		t.Fatal("eligible offline phone ignored")
	}
	c.phone.Policy = "tail"
	if e.autoEligible(c) {
		t.Fatal("tail-only phone advertised")
	}
}

func TestFocusCanReopenAnExpiredDaemonWindowButPollingCannot(t *testing.T) {
	e, c := recoveryFixture(t)
	e.broadcast = func(context.Context, api.Nearby) error { return nil }
	c.state.Offline = true
	c.focus = make(chan struct{}, 1)
	before := time.Now()
	c.beacon = beaconWindow{start: before.Add(-time.Hour), next: len(beaconStarts)}
	must(t, e.RefreshLAN(""))
	if !c.beacon.due(before).IsZero() {
		t.Fatal("automatic poll reopened an expired window")
	}
	must(t, e.RefreshLAN(c.phone.Pin))
	if c.beacon.start.Before(before) || c.beacon.next != 0 {
		t.Fatal("returning to Devices could no longer help an offline phone")
	}
	start := c.beacon.start
	must(t, e.RefreshLAN(c.phone.Pin))
	if c.beacon.start != start {
		t.Fatal("focus extended a live window")
	}
}

func TestMobileNoticeRetriesTransientCallback(t *testing.T) {
	ip := net.ParseIP(manualTestIP(t)).To4()
	if ip == nil {
		t.Skip("requires IPv4")
	}
	l, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: ip, Port: phonePort})
	if err != nil {
		t.Skip("mobile port occupied")
	}
	defer l.Close()
	d, err := loadDesktop(t.TempDir())
	must(t, err)
	cert, _, err := generate()
	must(t, err)
	p := device{Pin: fingerprint(cert.Certificate[0]), IP: "192.0.2.2", Discovery: strings.Repeat("ab", 32)}
	must(t, d.save(p))
	e, c := nearbyFixture(t.Context(), d, p)
	defer e.Close()
	c.state = api.Presence{Offline: true, Parked: true}
	c.lease.report(true, true)
	go func() {
		first, err := l.AcceptTCP()
		if err != nil {
			return
		}
		first.Close()
		raw, err := l.AcceptTCP()
		if err != nil {
			return
		}
		defer raw.Close()
		raw.SetDeadline(time.Now().Add(4 * time.Second))
		conn := tls.Server(raw, &tls.Config{Certificates: []tls.Certificate{cert}, ClientAuth: tls.RequireAnyClientCert, NextProtos: []string{phoneDataALPN}})
		if testOpen(conn, phoneCallback, 0) {
			conn.Write(ip)
		}
	}()
	addr := netip.AddrPortFrom(netip.MustParseAddr(ip.String()), phonePort)
	e.probeNotice(noticeProbe{e.lanPeers()[0], mobileNotice, addr, ip, &net.IPNet{IP: ip}, time.Now()}, &c.notice4)
	if c.lease.paused() || len(c.refreshLAN) != 1 || c.phone.IP != ip.String() {
		t.Fatal("a transient callback failure lost the only notice")
	}
}

func TestAutomaticRecoveryYieldsToPairingAndExplicitReconnect(t *testing.T) {
	e, c := recoveryFixture(t)
	started := make(chan context.Context, 2)
	e.broadcast = func(ctx context.Context, _ api.Nearby) error {
		started <- ctx
		<-ctx.Done()
		return ctx.Err()
	}
	e.observeLAN("home")
	for _, other := range e.phones {
		if other != c {
			other.state.Parked = true
		}
	}
	now := time.Now()
	c.beacon.start = now.Add(-time.Second)
	leave := e.useForegroundBLE()
	e.recoveryTick(now, now)
	if e.recovery != nil || c.beacon.next != 0 {
		t.Fatal("automatic discovery competed with pairing")
	}
	leave()
	e.mu.Lock()
	e.recoveryTick(now, now)
	e.mu.Unlock()
	select {
	case ctx := <-started:
		must(t, e.Reconnect(c.phone.Pin))
		select {
		case <-ctx.Done():
		case <-time.After(time.Second):
			t.Fatal("automatic ticket blocked explicit reconnect")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("did not start automatic ticket after pairing")
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	r := e.recovery
	e.recoveryTick(now, now)
	if r == nil || !r.autoStarted.IsZero() || e.recovery != r || len(c.refreshLAN) != 1 {
		t.Fatal("automatic discovery took the manual slot")
	}
}

func TestAutomaticRecoveryWithoutWindow(t *testing.T) {
	e, c := recoveryFixture(t)
	for pin := range e.phones {
		if pin != c.phone.Pin {
			delete(e.phones, pin)
		}
	}
	started := make(chan context.Context, 2)
	e.broadcast = func(ctx context.Context, n api.Nearby) error {
		if len(n.Records) != 1 || n.Code != "" || n.Reply == nil {
			t.Error("expected a single encrypted reconnect record")
		}
		started <- ctx
		<-ctx.Done()
		return ctx.Err()
	}
	e.recoveryChanged = make(chan struct{}, 1)
	e.wg.Go(e.watchRecovery)
	e.observeLAN("home")
	select {
	case ctx := <-started:
		e.mu.Lock()
		c.state.Online = true
		e.phoneReady(c)
		e.mu.Unlock()
		select {
		case <-ctx.Done():
		case <-time.After(time.Second):
			t.Fatal("recovered phone kept advertising")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("daemon did not advertise after startup without a GUI")
	}
}

package core

import (
	"context"
	"errors"
	"net"
	"testing"
	"testing/synctest"
	"time"

	cs "flitkin/internal/clipsync"
)

func TestScreenNegotiation(t *testing.T) {
	for _, tc := range []struct {
		protocol           uint64
		first              byte
		ok, screen, asleep bool
	}{
		{testScreen, screenSleep, true, true, true},
		{testScreen, screenActive, true, true, false},
		{testScreen, 9, false, true, false},
		{testMedia, 0, true, false, false},
		{0, 0, true, false, false},
	} {
		c, phone := net.Pipe()
		go func() { defer phone.Close(); phone.Write(standbyBytes(frameScreen, tc.first)) }()
		wire := negotiatedConn{c, tc.protocol}
		h := inboxHealth{adaptive: true}
		ok := h.accept(wire)
		c.Close()
		if ok != tc.ok || h.screen != tc.screen || h.asleep != tc.asleep {
			t.Fatalf("invalid negotiation %+v", tc)
		}
		if tc.screen && (!batchWire(wire) || !streamTreeWire(wire) || !mediaWire(wire)) {
			t.Fatal("lost media or batch support")
		}
	}
}

func TestScreenQuietEightHoursAndImmediateWake(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, phone := net.Pipe()
		defer c.Close()
		defer phone.Close()
		d := &desktop{}
		h := &inboxHealth{screen: true, adaptive: true}
		seen := make(chan bool, 1)
		done := make(chan error, 1)
		focus := make(chan struct{}, 1)
		go func() { done <- d.readOffer(t.Context(), c, device{}, "", nil, focus, func() { seen <- h.asleep }, h) }()
		send := func(b byte) { t.Helper(); _, err := phone.Write(standbyBytes(frameScreen, b)); must(t, err) }
		expect := func(b byte, delay time.Duration) {
			t.Helper()
			start := time.Now()
			must(t, phone.SetReadDeadline(start.Add(delay+time.Second)))
			if !expectStandby(phone, b, 0) || time.Since(start) != delay {
				t.Fatal("wrong check or timing", b, time.Since(start))
			}
		}
		send(screenSleep)
		if !<-seen {
			t.Fatal("sleep not published")
		}
		must(t, phone.SetReadDeadline(time.Now().Add(8*time.Hour)))
		var timeout net.Error
		if _, err := phone.Read(make([]byte, 1)); !errors.As(err, &timeout) || !timeout.Timeout() {
			t.Fatal("idle sleep traffic", err)
		}
		focus <- struct{}{}
		expect(framePing, 0)
		_, err := phone.Write(pollResponse(true))
		must(t, err)
		if !<-seen {
			t.Fatal("manual check woke phone")
		}
		time.Sleep(2 * time.Minute)
		send(screenActive)
		expect(frameScreenAck, 0)
		if <-seen {
			t.Fatal("no wake")
		}
		expect(framePing, 30*time.Second)
		send(screenSleep)
		if !<-seen {
			t.Fatal("crossed sleep lost")
		}
		_, err = phone.Write(pollResponse(false))
		must(t, err)
		if !<-seen {
			t.Fatal("unexpected resume")
		}
		time.Sleep(10 * time.Minute)
		send(screenActive)
		expect(frameScreenAck, 0)
		if <-seen {
			t.Fatal("did not recover")
		}
		phone.Close()
		<-done
	})
}

func TestScreenLeaseParksLostPhoneAndSkipsGuiRetries(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := &controller{phone: device{Pin: "phone"}, focus: make(chan struct{}, 1), ctx: t.Context()}
		e := &Engine{phones: map[string]*controller{"phone": c}}
		c.lease.report(true, false)
		time.Sleep(60 * time.Second)
		c.lease.report(true, false)
		start := time.Now()
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		done := make(chan bool, 1)
		parked := make(chan presence, 1)
		go func() {
			done <- c.lease.wait(ctx, nil, c.focus, 2*time.Minute, "", func(p presence) {
				if p.parked {
					parked <- p
				}
			})
		}()
		if p := <-parked; p.sleeping || !p.offline || time.Since(start) != 90*time.Second {
			t.Fatal(p, time.Since(start))
		}
		for range 20 {
			must(t, e.RefreshLAN(""))
			time.Sleep(15 * time.Second)
		}
		if len(c.focus) != 0 || len(done) != 0 {
			t.Fatal("polling restarted expired lease")
		}
		cancel()
		if <-done {
			t.Fatal("cancelled monitor would dial")
		}
		c.lease.report(true, true)
		wake := make(chan struct{}, 1)
		go func() {
			done <- c.lease.wait(t.Context(), wake, c.focus, 0, "", func(p presence) { parked <- p })
		}()
		if p := <-parked; !p.sleeping || !p.parked {
			t.Fatal(p)
		}
		time.Sleep(8 * time.Hour)
		if len(done) != 0 {
			t.Fatal("reconnected during sleep")
		}
		wake <- struct{}{}
		if !<-done || c.lease.paused() {
			t.Fatal("authenticated wake ignored")
		}
		c.lease.report(false, false)
		time.Sleep(2 * time.Hour)
		if c.lease.paused() {
			t.Fatal("legacy or enhanced peer incorrectly parked")
		}
	})
}

func TestScreenReconnectDuringPark(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
		defer cancel()
		c := &controller{focus: make(chan struct{}, 1)}
		c.state.Online, c.state.Standby, c.state.Sleeping = true, true, true
		c.lease.report(true, true)
		// The request sees the last online snapshot just before the monitor publishes the loss.
		if !c.lease.wait(ctx, nil, c.focus, 0, "", func(v presence) {
			if !v.parked || !c.requestLANCheck() {
				t.Fatal("expected an in-place check while parking")
			}
		}) || ctx.Err() != nil {
			t.Fatal("lost a manual retry between checking the lease and parking")
		}
	})
}

func TestScreenManualReconnectReopensParkedWindow(t *testing.T) {
	e, c := recoveryFixture(t)
	c.lease.report(true, true)
	c.state.Sleeping, c.state.Parked, c.state.Offline = true, true, true
	c.focus = make(chan struct{}, 1)
	must(t, e.RefreshLAN(""))
	if !c.lease.paused() || len(c.focus) != 0 {
		t.Fatal("automatic GUI refresh resumed sleep")
	}
	must(t, e.Reconnect(c.phone.Pin))
	if c.lease.paused() || len(c.refreshLAN) != 1 {
		t.Fatal("explicit reconnect did not resume monitor")
	}
}

func TestWakePhoneResumesParkedAndOfflineWithoutDisturbingLiveOrTail(t *testing.T) {
	e, c := recoveryFixture(t)
	c.lease.report(true, true)
	c.state.Sleeping, c.state.Parked, c.state.Offline = true, true, true
	b := &batch{pin: c.phone.Pin, Waiting: true, ready: make(chan struct{}, 1)}
	e.mu.Lock()
	e.jobs = []*batch{b}
	e.wakePhone(c)
	e.mu.Unlock()
	if c.lease.paused() || len(c.refreshLAN) != 1 || len(b.ready) != 1 {
		t.Fatal("authenticated LAN check did not wake parked monitor and batch")
	}
	<-c.refreshLAN

	c.state.Online, c.state.Standby, c.state.Offline, c.state.Parked = true, true, false, false
	e.mu.Lock()
	e.wakePhone(c)
	e.mu.Unlock()
	if len(c.refreshLAN) != 0 {
		t.Fatal("probe disturbed live standby monitor")
	}

	c.state.Online, c.state.Standby, c.state.Offline, c.state.Parked = false, false, true, true
	c.phone.Policy = "tail"
	c.lease.report(true, true)
	e.mu.Lock()
	e.wakePhone(c)
	e.mu.Unlock()
	if !c.lease.paused() || len(c.refreshLAN) != 0 {
		t.Fatal("tail-only peer resumed LAN monitor")
	}
}

func TestScreenSleepSuppressesClipboardWithoutGrantingOnWake(t *testing.T) {
	h := newClipHub(t.Context())
	h.now = func() int64 { return 10 }
	l := &clipLink{pin: "p", activeUntil: 1000, remote: cs.ReadText, out: make(chan cs.Frame, 2)}
	h.grants[l.pin] = cs.ShareText
	h.links[l.pin] = l
	h.screen(l.pin, true)
	h.publish(cs.Text, []byte("sleeping"), 10)
	h.screen(l.pin, false)
	h.publish(cs.Text, []byte("still locked"), 10)
	if len(l.out) != 0 || l.activeUntil != 0 {
		t.Fatal("screen activity bypassed clipboard unlock")
	}
}

func TestScreenUnlockProbeBeforeInboxWake(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	hub := newClipHub(ctx)
	hub.grants["mobile"] = cs.ShareText
	hub.publish(cs.Text, []byte("shared"), hub.now())
	desktop, mobile := net.Pipe()
	defer mobile.Close()
	go hub.serve(ctx, desktop, "mobile", false, true)
	_, err := cs.Read(mobile)
	must(t, err)
	hub.screen("mobile", true)
	active := cs.Frame{Op: cs.State, Meta: cs.Meta{Key: cs.Key{Epoch: 7}, Format: byte(cs.ReadText|cs.Auto) | cs.Active}}
	must(t, active.Write(mobile))
	probe := cs.Frame{Op: cs.Probe, ID: 1}
	must(t, probe.Write(mobile))
	reply, err := cs.Read(mobile)
	must(t, err)
	if reply.Op != cs.Reply || reply.ID != 1 || string(reply.Body) != "shared" {
		t.Fatal("missing authorized response", reply.Op)
	}
	hub.screen("mobile", false)
}

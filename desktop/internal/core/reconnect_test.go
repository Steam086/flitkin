package core

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"flitkin/internal/api"
	"flitkin/internal/files"
)

func recoveryFixture(t *testing.T) (*Engine, *controller) {
	t.Helper()
	if len(files.Interfaces()) == 0 {
		t.Skip("no LAN interface")
	}
	d, err := loadDesktop(t.TempDir())
	must(t, err)
	p := device{Pin: strings.Repeat("ab", 32), Discovery: strings.Repeat("cd", 32), IP: "192.0.2.1"}
	must(t, d.save(p))
	e, c := nearbyFixture(t.Context(), d, p)
	t.Cleanup(e.Close)
	other := device{Pin: strings.Repeat("de", 32), Discovery: strings.Repeat("ef", 32)}
	e.phones[other.Pin] = &controller{phone: other, ctx: e.ctx}
	return e, c
}

func TestRecoveryOnDemand(t *testing.T) {
	e, c := recoveryFixture(t)
	type ticket struct {
		ctx  context.Context
		info api.Nearby
	}
	started := make(chan ticket, 4)
	e.broadcast = func(ctx context.Context, n api.Nearby) error {
		started <- ticket{ctx, n}
		<-ctx.Done()
		return ctx.Err()
	}
	next := func() ticket {
		t.Helper()
		select {
		case v := <-started:
			if len(v.info.Records) != 1 || v.info.Code != "" || v.info.Reply == nil {
				t.Fatal("not a single-phone BLE ticket")
			}
			return v
		case <-time.After(4 * time.Second):
			t.Fatal("missing background discovery")
		}
		return ticket{}
	}
	before := time.Now()
	must(t, e.Reconnect(c.phone.Pin))
	if len(c.refreshLAN) != 1 {
		t.Fatal("did not immediately refresh LAN")
	}
	first := next()
	if time.Since(before) < 450*time.Millisecond || first.info.Until.After(before.Add(recoveryWindow+100*time.Millisecond)) {
		t.Fatal("wrong grace period or deadline")
	}
	must(t, e.Reconnect(c.phone.Pin))
	if first.ctx.Err() != nil {
		t.Fatal("repeated retry revoked a live ticket")
	}
	leave := e.useForegroundBLE()
	select {
	case <-first.ctx.Done():
	case <-time.After(time.Second):
		t.Fatal("did not yield to foreground")
	}
	select {
	case <-started:
		t.Fatal("two broadcasts at once")
	case <-time.After(600 * time.Millisecond):
	}
	leave()
	second := next()
	if !second.info.Until.Equal(first.info.Until) || first.info.Service == second.info.Service {
		t.Fatal("resumed with extended deadline or stale ticket")
	}
	c.cancel()
	select {
	case <-second.ctx.Done():
	case <-time.After(time.Second):
		t.Fatal("broadcast outlived controller")
	}
}

func TestWaitingBatchCancelsOnlyItsBeacon(t *testing.T) {
	testWaitingBatchRecovery(t, false)
}

func TestWaitingBatchChecksSilentStandby(t *testing.T) {
	testWaitingBatchRecovery(t, true)
}

func testWaitingBatchRecovery(t *testing.T, standby bool) {
	t.Helper()
	e, c := recoveryFixture(t)
	if standby {
		c.focus = make(chan struct{}, 1)
		c.state = api.Presence{Online: true, Standby: true, At: time.Now().Add(-time.Minute)}
	}
	started := make(chan context.Context, 1)
	e.broadcast = func(ctx context.Context, n api.Nearby) error {
		started <- ctx
		<-ctx.Done()
		return ctx.Err()
	}
	path := filepath.Join(t.TempDir(), "test.txt")
	must(t, os.WriteFile(path, []byte("test"), 0600))
	id, err := e.Submit(c.phone.Pin, []api.File{{Path: path}}, true)
	must(t, err)
	if standby {
		if len(c.focus) != 1 || len(c.refreshLAN) != 0 {
			t.Fatal("waiting send did not ask the idle reader to verify standby")
		}
		local, phone := net.Pipe()
		defer local.Close()
		defer phone.Close()
		must(t, phone.SetDeadline(time.Now().Add(4*time.Second)))
		done := make(chan error, 1)
		go func() {
			done <- e.d.focusedOffer(c.ctx, local, c.phone, "", nil, c.focus, nil)
		}()
		if !expectStandby(phone, framePing, 0) {
			t.Fatal("no standby check")
		}
		must(t, e.Reconnect(c.phone.Pin))
		if len(c.focus) != 0 {
			t.Fatal("manual retry duplicated a pending check")
		}
		select {
		case <-started:
			t.Fatal("advertised while the standby was still online")
		case err := <-done:
			if !os.IsTimeout(err) {
				t.Fatal("expected standby timeout", err)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("standby check did not finish")
		}
		e.mu.Lock()
		c.state = api.Presence{Offline: true}
		e.mu.Unlock()
	} else if len(c.refreshLAN) != 1 {
		t.Fatal("queued send did not request LAN refresh")
	}
	select {
	case ctx := <-started:
		must(t, e.Cancel(id))
		select {
		case <-ctx.Done():
		case <-time.After(2 * time.Second):
			t.Fatal("cancelled job kept advertising")
		}
	case <-time.After(4 * time.Second):
		t.Fatal("job did not start a beacon")
	}
	e.wg.Wait()
	job, err := e.Job(id, 0)
	must(t, err)
	if job.ErrorCode != "CANCELLED" || job.Started || job.Sent != 0 || c.ctx.Err() != nil {
		t.Fatal("cancelled a monitor or offered a file")
	}
}

func TestRecoveryHealthyStandby(t *testing.T) {
	e, c := recoveryFixture(t)
	c.focus = make(chan struct{}, 1)
	c.state = api.Presence{Online: true, Standby: true}
	e.broadcast = func(context.Context, api.Nearby) error {
		t.Error("healthy standby triggered a broadcast")
		return nil
	}
	must(t, e.Reconnect(c.phone.Pin))
	if len(c.focus) != 1 || len(c.refreshLAN) != 0 {
		t.Fatal("manual retry did not preserve the standby")
	}
	e.mu.Lock()
	e.phoneReady(c)
	e.mu.Unlock()
	e.wg.Wait()
	if e.recovery != nil || c.ctx.Err() != nil {
		t.Fatal("verified standby kept a pending recovery or lost its monitor")
	}
}

func TestRecoverySkipsIneligibleTargets(t *testing.T) {
	d := &desktop{}
	e := &Engine{d: d, broadcast: func(context.Context, api.Nearby) error { return errors.New("unexpected broadcast") }}
	for _, kind := range []string{"online", "tail", "tail-ready", "computer", "expired"} {
		c := &controller{phone: device{Pin: kind}, refreshLAN: make(chan struct{}, 1)}
		switch kind {
		case "online":
			c.state.Online = true
		case "tail":
			c.phone.Policy = "tail"
		case "tail-ready":
			c.phone.Policy = "auto"
			peer := newReversePeer(t.Context(), c.phone)
			peer.ready.Store(time.Now().UnixNano())
			d.tails.Store(kind, peer)
		case "computer":
			c.phone.Port = 1234
		case "expired":
			c.phone.Expires = 1
		}
		e.retryPhone(c, &batch{})
		if len(c.refreshLAN) > 0 || e.recovery != nil {
			t.Fatal(kind)
		}
	}
}

func TestRecoveryStopsOnAuthenticatedStandby(t *testing.T) {
	e, c := recoveryFixture(t)
	started := make(chan context.Context, 1)
	e.broadcast = func(ctx context.Context, _ api.Nearby) error {
		started <- ctx
		<-ctx.Done()
		return ctx.Err()
	}
	must(t, e.Reconnect(c.phone.Pin))
	var ctx context.Context
	select {
	case ctx = <-started:
	case <-time.After(4 * time.Second):
		t.Fatal("missing beacon")
	}
	b := &batch{pin: c.phone.Pin, ready: make(chan struct{}, 1), Job: api.Job{Waiting: true}}
	e.mu.Lock()
	e.jobs = []*batch{b}
	e.retryPhone(c, b)
	adopted := e.recovery != nil && e.recovery.batch == b && ctx.Err() == nil
	e.phoneReady(c)
	e.mu.Unlock()
	if !adopted || len(b.ready) != 1 || ctx.Err() == nil {
		t.Fatal("standby did not wake batch and stop the existing beacon")
	}
}

func TestSleepingStandbyExplicitRecovery(t *testing.T) {
	for _, action := range []string{"reconnect", "send", "wait", "no-wait", "ping", "diagnose"} {
		t.Run(action, func(t *testing.T) {
			e, c := recoveryFixture(t)
			c.focus = make(chan struct{}, 1)
			c.adaptive = true
			c.state = api.Presence{Online: true, Standby: true, Sleeping: true, At: time.Now().Add(-10 * time.Minute)}
			c.lease.report(true, true)
			must(t, e.RefreshLAN(c.phone.Pin))
			if len(c.focus) != 0 || !c.lease.paused() {
				t.Fatal("ordinary foreground refresh disturbed sleeping standby")
			}
			pin := c.phone.Pin
			switch action {
			case "reconnect":
				must(t, e.Reconnect(pin))
			case "ping", "diagnose":
				ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
				defer cancel()
				if action == "ping" {
					_ = e.Probe(ctx, pin)
				} else {
					_, _ = e.Diagnose(ctx, pin, false)
				}
			default:
				path := filepath.Join(t.TempDir(), "queued.txt")
				must(t, os.WriteFile(path, []byte("queued"), 0600))
				files := []api.File{{Path: path}}
				var id string
				var err error
				if action == "no-wait" {
					id, err = e.SubmitBatch(pin, api.Batch{Kind: api.Send, Files: files})
				} else {
					id, err = e.Submit(pin, files, action == "wait")
				}
				must(t, err)
				j, err := e.Job(id, 0)
				must(t, err)
				if j.Waiting != (action != "no-wait") || j.Started || j.Sent != 0 {
					t.Fatalf("unexpected connection phase: waiting=%v started=%v", j.Waiting, j.Started)
				}
				if action == "send" && (j.ConnectRemaining <= 0 || j.ConnectRemaining > int(quickConnectWindow.Seconds())) {
					t.Fatal("simple submission did not use the bounded quick connection")
				}
			}
			if len(c.focus) != 1 || len(c.refreshLAN) != 0 || c.lease.paused() {
				t.Fatalf("dead standby would remain parked: checks=%d restarts=%d paused=%v", len(c.focus), len(c.refreshLAN), c.lease.paused())
			}
			if !c.state.Online || !c.state.Sleeping {
				t.Fatal("request alone changed the verified sleep report")
			}
		})
	}
}

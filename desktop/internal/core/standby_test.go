package core

import (
	"context"
	"errors"
	"io"
	"net"
	"testing"
	"testing/synctest"
	"time"

	"flitkin/internal/api"
)

func TestWaitForSelectedPhone(t *testing.T) {
	attempts := 0
	err := waitForPhone(t.Context(), nil, func(context.Context) error {
		attempts++
		if attempts == 1 {
			return io.EOF
		}
		return nil
	})
	if err != nil || attempts != 2 {
		t.Fatal(err, attempts)
	}
	ctx, cancel := context.WithCancel(t.Context())
	err = waitForPhone(ctx, nil, func(context.Context) error {
		cancel()
		return nil
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatal("cancel lost to late probe", err)
	}
	bounded, stop := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer stop()
	err = waitForPhone(bounded, nil, func(attempt context.Context) error {
		<-attempt.Done()
		return attempt.Err()
	})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal("unbounded wait", err)
	}
}

func TestReadyInboxInterruptsStaleWait(t *testing.T) {
	ready := make(chan struct{}, 1)
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	err := waitForPhone(ctx, ready, func(attempt context.Context) error {
		ready <- struct{}{}
		<-attempt.Done()
		return attempt.Err()
	})
	must(t, err)
}

func TestUpdateWaitsForTransfers(t *testing.T) {
	e := &Engine{ctx: t.Context(), d: &desktop{}}
	updates := 0
	tryUpdate := func(want int) {
		t.Helper()
		e.WhileIdle(func() { updates++ })
		if updates != want {
			t.Fatalf("got %d updates, want %d", updates, want)
		}
	}
	e.jobs = []*batch{{}}
	e.jobs[0].Waiting = true
	tryUpdate(0)
	e.jobs[0].Waiting = false
	e.jobs[0].Started = true
	tryUpdate(0)
	e.jobs[0].Done = true
	tryUpdate(1)

	server, phone := net.Pipe()
	defer server.Close()
	defer phone.Close()
	must(t, phone.SetDeadline(time.Now().Add(2*time.Second)))
	done := make(chan error, 1)
	go func() { done <- e.d.receive(t.Context(), server, device{}, "", func(transfer) {}) }()
	if !expectStandby(phone, frameAccept, tailUpload) {
		t.Fatal("offer not accepted")
	}
	tryUpdate(1)
	phone.Close()
	if <-done == nil {
		t.Fatal("accepted incomplete header")
	}
	tryUpdate(2)
}

func TestQuietReverseChannelClearsHandshakeDeadline(t *testing.T) {
	desktopEnd, phone := net.Pipe()
	defer desktopEnd.Close()
	defer phone.Close()
	must(t, desktopEnd.SetDeadline(time.Now().Add(-time.Second)))
	done := make(chan error, 1)
	d := &desktop{}
	dir := t.TempDir()
	go func() { done <- d.quietOffer(t.Context(), desktopEnd, device{}, dir, func(transfer) {}) }()
	must(t, phone.SetReadDeadline(time.Now().Add(50*time.Millisecond)))
	var b [1]byte
	if n, err := phone.Read(b[:]); n != 0 || err == nil {
		t.Fatal("unsolicited wake", n, err)
	}
	must(t, phone.SetDeadline(time.Now().Add(time.Second)))
	_, err := phone.Write(standbyBytes(framePing, 0))
	must(t, err)
	if !expectStandby(phone, framePong, 0) {
		t.Fatal("no reply to wake check")
	}
	_, err = phone.Write(standbyBytes(frameOffer, tailUpload))
	must(t, err)
	if !expectStandby(phone, frameAccept, tailUpload) {
		t.Fatal("did not accept a late offer")
	}
	phone.Close()
	if err := <-done; err == nil {
		t.Fatal("incomplete file was accepted")
	}
}

func TestInboxControlReplacement(t *testing.T) {
	routes, publish := inboxRoutes(t.Context())
	r := route{net.ParseIP("192.168.1.2"), net.ParseIP("192.168.1.3")}
	publish(r, true)
	first := <-routes
	publish(r, false)
	if next := <-routes; next.idle != first.idle || first.idle.Err() != nil {
		t.Fatal("heartbeat retired the current inbox")
	}
	publish(r, true)
	if first.idle.Err() == nil {
		t.Fatal("stale socket survived Wi-Fi reconnect with same IP")
	}
	r.remote = net.ParseIP("192.168.1.4")
	publish(r, true)
	latest := <-routes
	if latest.idle.Err() != nil || !latest.remote.Equal(r.remote) || len(routes) != 0 {
		t.Fatal("did not keep just the latest verified route")
	}
}

func TestInboxReplacementOnlyCancelsIdleRead(t *testing.T) {
	for name, active := range map[string]bool{"idle": false, "receiving": true} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			routes, publish := inboxRoutes(ctx)
			publish(route{}, true)
			target := <-routes
			attempt, closeAttempt := context.WithCancel(ctx)
			defer closeAttempt()
			stop := context.AfterFunc(target.idle, closeAttempt)
			defer stop()
			server, phone := net.Pipe()
			defer server.Close()
			defer phone.Close()
			stopClose := context.AfterFunc(attempt, func() { server.Close() })
			defer stopClose()
			done := make(chan error, 1)
			d := &desktop{}
			dir := t.TempDir()
			go func() { done <- d.acceptOffer(attempt, server, device{}, dir, func(transfer) {}, stop) }()
			if active {
				_, err := phone.Write(standbyBytes(frameOffer, tailUpload))
				must(t, err)
				if !expectStandby(phone, frameAccept, tailUpload) {
					t.Fatal("offer did not claim the socket")
				}
			}
			publish(route{}, true)
			if active {
				if attempt.Err() != nil {
					t.Fatal("new route cancelled an active transfer")
				}
				_, err := phone.Write([]byte{offerFile})
				must(t, err)
				phone.Close()
			}
			select {
			case err := <-done:
				if err == nil {
					t.Fatal("accepted an incomplete file")
				}
			case <-time.After(time.Second):
				t.Fatal("old receiver blocked the new route")
			}
		})
	}
}

func TestFocusSignalsOnlyEligiblePhonesAndCoalesces(t *testing.T) {
	e := &Engine{phones: map[string]*controller{}}
	for _, pin := range []string{"ready", "offline", "fresh", "computer", "tail", "expired"} {
		e.phones[pin] = &controller{phone: device{Pin: pin}, focus: make(chan struct{}, 1), refreshLAN: make(chan struct{}, 1)}
	}
	e.phones["ready"].state.Online = true
	e.phones["offline"].state.Offline = true
	e.phones["fresh"].state = api.Presence{Online: true, At: time.Now().Add(-20 * time.Second)}
	e.phones["computer"].phone.Port = 12345
	e.phones["tail"].phone.Policy = "tail"
	e.phones["expired"].phone.Expires = 1
	must(t, e.RefreshLAN(""))
	for pin, c := range e.phones {
		if (len(c.focus) == 1) != (pin == "ready" || pin == "offline") || len(c.refreshLAN) != 0 {
			t.Fatalf("incorrect focus signal for %s", pin)
		}
	}
	<-e.phones["ready"].focus
	must(t, e.RefreshLAN(""))
	if len(e.phones["ready"].focus) != 0 {
		t.Fatal("rapid refocus triggered another check")
	}
}

func TestFocusOnSilentInbox(t *testing.T) {
	for _, scenario := range []string{"crossed", "stale", "offer", "wake"} {
		t.Run(scenario, func(t *testing.T) {
			c, phone := net.Pipe()
			defer c.Close()
			defer phone.Close()
			must(t, phone.SetDeadline(time.Now().Add(4*time.Second)))
			focus := make(chan struct{}, 1)
			verified := make(chan struct{}, 1)
			done := make(chan error, 1)
			d := &desktop{}
			dir := t.TempDir()
			go func() {
				done <- d.focusedOffer(t.Context(), c, device{}, dir, func(transfer) {}, focus, func() { verified <- struct{}{} })
			}()
			if scenario == "wake" {
				_, err := phone.Write(standbyBytes(framePing, 0))
				must(t, err)
				if !expectStandby(phone, framePong, 0) {
					t.Fatal("missing wake reply")
				}
				select {
				case <-verified:
				case <-time.After(time.Second):
					t.Fatal("wake check did not refresh presence")
				}
				phone.Close()
				<-done
				return
			}
			focus <- struct{}{}
			if !expectStandby(phone, framePing, 0) {
				t.Fatal("no focus check")
			}
			switch scenario {
			case "stale":
				select {
				case err := <-done:
					var timeout net.Error
					if !errors.As(err, &timeout) || !timeout.Timeout() {
						t.Fatal("expected idle timeout", err)
					}
				case <-time.After(3 * time.Second):
					t.Fatal("silent phone still appears online")
				}
				return
			case "crossed":
				_, err := phone.Write(standbyBytes(framePing, 0))
				must(t, err)
				if !expectStandby(phone, framePong, 0) || len(verified) != 0 {
					t.Fatal("confused phone wake with desktop focus")
				}
				_, err = phone.Write(standbyBytes(framePong, 0))
				must(t, err)
				select {
				case <-verified:
				case <-time.After(time.Second):
					t.Fatal("missing verification")
				}
			}
			_, err := phone.Write(standbyBytes(frameOffer, tailUpload))
			must(t, err)
			if !expectStandby(phone, frameAccept, tailUpload) {
				t.Fatal("offer lost to focus check")
			}
			focus <- struct{}{}
			must(t, phone.SetReadDeadline(time.Now().Add(60*time.Millisecond)))
			if n, err := phone.Read(make([]byte, 1)); n != 0 || err == nil {
				t.Fatal("focus check during file", n, err)
			}
			phone.Close()
			if <-done == nil {
				t.Fatal("accepted incomplete file")
			}
		})
	}
}

func TestSelectedPhoneFocus(t *testing.T) {
	e := &Engine{phones: map[string]*controller{}}
	for _, pin := range []string{"selected", "other", "offline"} {
		e.phones[pin] = &controller{phone: device{Pin: pin}, focus: make(chan struct{}, 1), state: api.Presence{Online: pin != "offline", At: time.Now().Add(-31 * time.Second)}}
	}
	must(t, e.RefreshLAN("selected"))
	for pin, c := range e.phones {
		if (len(c.focus) != 0) != (pin != "other") {
			t.Fatal(pin)
		}
	}
}

func TestUnattendedStandbyLiveness(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, phone := net.Pipe()
		defer c.Close()
		defer phone.Close()
		focus := make(chan struct{}, 1)
		done := make(chan error, 1)
		verified := make(chan struct{}, 2)
		start := time.Now()
		go func() {
			done <- (&desktop{}).focusedOffer(t.Context(), c, device{}, "", nil, focus, func() { verified <- struct{}{} })
		}()
		for i := 1; i <= 2; i++ {
			must(t, phone.SetReadDeadline(time.Now().Add(61*time.Second)))
			if !expectStandby(phone, framePing, 0) || time.Since(start) != time.Duration(i)*time.Minute {
				t.Fatal("missing or early idle check", time.Since(start))
			}
			if i == 1 {
				focus <- struct{}{}
				_, err := phone.Write(standbyBytes(framePong, 0))
				must(t, err)
				<-verified
			}
		}
		err := <-done
		var timeout net.Error
		if !errors.As(err, &timeout) || !timeout.Timeout() || time.Since(start) != 2*time.Minute+focusTimeout || len(verified) != 0 {
			t.Fatal("dead socket renewed or did not expire promptly", err, time.Since(start))
		}
	})
}

func TestStandbySkipsLegacyAndResetsAfterWake(t *testing.T) {
	for _, legacy := range []bool{true, false} {
		synctest.Test(t, func(t *testing.T) {
			c, phone := net.Pipe()
			defer c.Close()
			defer phone.Close()
			var focus chan struct{}
			if !legacy {
				focus = make(chan struct{}, 1)
			}
			done := make(chan error, 1)
			go func() { done <- (&desktop{}).focusedOffer(t.Context(), c, device{}, "", nil, focus, nil) }()
			synctest.Wait()
			time.Sleep(45 * time.Second)
			_, err := phone.Write(standbyBytes(framePing, 0))
			must(t, err)
			if !expectStandby(phone, framePong, 0) {
				t.Fatal("phone wake check failed")
			}
			start := time.Now()
			must(t, phone.SetReadDeadline(start.Add(2*time.Minute)))
			if expectStandby(phone, framePing, 0) == legacy || !legacy && time.Since(start) != time.Minute {
				t.Fatal("legacy ping or obsolete timer after phone wake")
			}
			phone.Close()
			<-done
		})
	}
}

func TestRecoveryBackoff(t *testing.T) {
	now := time.Now()
	if inboxRetryDelay(20*time.Second, time.Time{}, now) != 40*time.Second ||
		inboxRetryDelay(5*time.Minute, time.Time{}, now) != time.Minute ||
		inboxRetryDelay(time.Minute, time.Time{}, now) != time.Minute ||
		inboxRetryDelay(20*time.Second, now.Add(-time.Second), now) != 5*time.Second ||
		inboxRetryDelay(20*time.Second, now.Add(-time.Minute), now) != 200*time.Millisecond {
		t.Fatal("only an established idle receiver should get a quick retry")
	}
}

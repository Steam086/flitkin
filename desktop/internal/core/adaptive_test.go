package core

import (
	"errors"
	"net"
	"testing"
	"testing/synctest"
	"time"

	"flitkin/internal/api"
)

func TestAdaptiveIdleBudgetAndTransfer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := &desktop{}
		c, phone := net.Pipe()
		defer c.Close()
		defer phone.Close()
		h := &inboxHealth{adaptive: true}
		d.standbys.Store("phone", h)
		focus := make(chan struct{}, 1)
		done := make(chan error, 1)
		verified := make(chan struct{}, 1)
		go func() {
			done <- d.readOffer(t.Context(), c, device{}, "", nil, focus, func() { verified <- struct{}{} }, h)
		}()
		poll := func(wait time.Duration, response byte) {
			t.Helper()
			start := time.Now()
			must(t, phone.SetReadDeadline(start.Add(wait+time.Second)))
			if !expectStandby(phone, framePing, 0) || time.Since(start) != wait {
				t.Fatal("unexpected poll time", time.Since(start), wait)
			}
			if response != 0 {
				_, err := phone.Write(pollResponse(response == 2))
				must(t, err)
				<-verified
			}
		}
		start := time.Now()
		for range 119 {
			poll(30*time.Second, 1)
		}
		poll(30*time.Second, 2)
		if time.Since(start) != time.Hour {
			t.Fatal("awake budget")
		}
		for range 59 {
			poll(time.Minute, 2)
		}
		poll(time.Minute, 1)
		if time.Since(start) != 2*time.Hour {
			t.Fatal("sleep budget")
		}

		finish := d.lanSend("phone")
		time.Sleep(35 * time.Second)
		finish(true)
		poll(30*time.Second, 1)
		d.lanSend("phone")(false)
		poll(30*time.Second, 0)
		sent := time.Now()
		var timeout net.Error
		if err := <-done; !errors.As(err, &timeout) || !timeout.Timeout() || time.Since(sent) != focusTimeout {
			t.Fatal("unanswered poll must retire the socket", err)
		}
	})
}

func TestAdaptiveRefreshSkipsOnlyOnlineQuietInbox(t *testing.T) {
	c := &controller{phone: device{Pin: "phone"}, focus: make(chan struct{}, 1), adaptive: true,
		state: api.Presence{Online: true, Standby: true, At: time.Now().Add(-time.Minute)}}
	e := &Engine{phones: map[string]*controller{"phone": c}}
	must(t, e.RefreshLAN("phone"))
	if len(c.focus) != 0 {
		t.Fatal("redundant GUI ping")
	}
	c.state.Online = false
	must(t, e.RefreshLAN("phone"))
	if len(c.focus) != 1 {
		t.Fatal("offline recovery suppressed")
	}
}

package ipc

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"flitkin/internal/api"
)

type installService struct {
	api.Service
	state api.Snapshot
	busy  bool
}

func (s installService) Snapshot() (api.Snapshot, error) { return s.state, nil }

func (s installService) WhileIdle(f func()) {
	if !s.busy {
		f()
	}
}

func installFixture(t *testing.T, s installService, managed bool) (*Listener, *Client) {
	t.Helper()
	dir, err := os.MkdirTemp("", "fk-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	l, err := Listen(dir)
	if err != nil {
		t.Fatal(err)
	}
	cl, err := New(dir)
	if err != nil {
		t.Fatal(err)
	}
	if managed {
		l.EnableRestart(func(context.Context) error { return nil })
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- l.Serve(ctx, s) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
		l.Close()
	})
	return l, cl
}

func TestSnapshotWaitsForIdleGateRelease(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		server, client := net.Pipe()
		defer server.Close()
		defer client.Close()
		c := connection{Conn: client, decoder: json.NewDecoder(client)}
		done := make(chan error, 1)
		go func() {
			_, err := c.read()
			done <- err
		}()
		state := idleSnapshot()
		if err := write(server, response{State: &state}, nil); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		select {
		case err := <-done:
			t.Fatal("snapshot returned while the server still held the session", err)
		default:
		}
		server.Close()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	})
}

func TestInstallHandoff(t *testing.T) {
	for _, busy := range []bool{true, false} {
		l, cl := installFixture(t, installService{busy: busy}, true)
		attempt := func(id string) (response, error) {
			return cl.call(request{Op: "prepare-update", ID: id})
		}
		if _, err := attempt("previous"); api.Code(err) != "UNSUPPORTED_CAPABILITY" {
			t.Fatal("stale instance", err)
		}
		l.sessions.RLock()
		_, err := attempt(l.instance)
		l.sessions.RUnlock()
		if api.Code(err) != "BUSY" {
			t.Fatal("IPC session not protected", err)
		}
		r, err := attempt(l.instance)
		if busy {
			if api.Code(err) != "BUSY" {
				t.Fatal("engine not protected", err)
			}
			continue
		}
		if err != nil || r.ID != l.instance {
			t.Fatal("missing handoff", err)
		}
		l.WhileIdle(func() { t.Fatal("work admitted before the manager stopped the service") })
	}
}

func TestInstallHandoffReleasesAfterAbandonedUpdate(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := &Listener{instance: "current"}
		client, server := net.Pipe()
		defer server.Close()
		defer client.Close()
		done := make(chan struct{})
		go func() {
			defer close(done)
			l.prepareUpdate(t.Context(), server, installService{}, l.instance)
		}()
		var r response
		if err := json.NewDecoder(client).Decode(&r); err != nil || r.ID != l.instance {
			t.Fatalf("no handoff: %v", err)
		}
		client.Close()
		synctest.Wait()
		time.Sleep(5*time.Second - time.Millisecond)
		l.WhileIdle(func() { t.Error("closing the check released the guard early") })
		time.Sleep(time.Millisecond)
		synctest.Wait()
		select {
		case <-done:
		default:
			t.Fatal("abandoned update still blocks service requests")
		}
		admitted := false
		l.WhileIdle(func() { admitted = true })
		if !admitted {
			t.Fatal("idle gate did not reopen")
		}
	})
}

func idleSnapshot() api.Snapshot {
	return api.Snapshot{LocalPin: strings.Repeat("a", 64), PID: 123, Version: "6.3.0",
		IPCVersion: 1, Capabilities: []string{"jobs", "inbox"}, States: map[string]api.Presence{}}
}

func TestInstallCheck(t *testing.T) {
	for name, change := range map[string]func(*api.Snapshot){
		"wrong pid":   func(s *api.Snapshot) { s.PID++ },
		"no identity": func(s *api.Snapshot) { s.LocalPin = "" },
		"incomplete":  func(s *api.Snapshot) { s.IPCVersion = 0 },
		"job":         func(s *api.Snapshot) { s.Running = "upload" },
		"offer":       func(s *api.Snapshot) { s.Offer = &api.Offer{} },
		"receiving":   func(s *api.Snapshot) { s.Receiving = &api.InboxNotice{} },
		"presence":    func(s *api.Snapshot) { s.States["peer"] = api.Presence{Receiving: "lan"} },
		"pair":        func(s *api.Snapshot) { s.TailPairRequests = []api.TailPairRequest{{}} },
	} {
		t.Run(name, func(t *testing.T) {
			state := idleSnapshot()
			change(&state)
			_, cl := installFixture(t, installService{state: state}, true)
			if _, err := cl.CheckService(t.Context(), 123, true); err == nil {
				t.Fatal("unsafe service accepted")
			}
		})
	}
	for _, caps := range [][]string{{"jobs", "inbox"}, {"prepare-update"}} {
		state := idleSnapshot()
		state.Capabilities = caps
		_, cl := installFixture(t, installService{state: state}, false)
		if _, err := cl.CheckService(t.Context(), 123, true); err == nil {
			t.Fatal("snapshot alone allowed shutdown")
		}
	}
	_, cl := installFixture(t, installService{state: idleSnapshot()}, true)
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	st, err := cl.CheckService(ctx, 123, true)
	if err != nil || st.PID != 123 {
		t.Fatal("idle service rejected", err)
	}
}

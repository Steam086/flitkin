package ipc

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"testing"
	"time"

	"flitkin/internal/api"
	"flitkin/internal/i18n"
)

func TestRequiredCapsBeforeDispatch(t *testing.T) {
	for _, op := range []string{"snapshot", prepareUpdate, api.RestartDaemon} {
		for _, missing := range []bool{false, true} {
			l := &Listener{instance: "instance"}
			restarted := false
			l.EnableRestart(func(context.Context) error { restarted = true; return nil })
			server, client := net.Pipe()
			ctx, cancel := context.WithCancel(t.Context())
			done := make(chan struct{})
			go func() { defer close(done); l.serve(ctx, server, installService{state: idleSnapshot()}) }()
			client.SetDeadline(time.Now().Add(3 * time.Second))
			caps := []string{"jobs", api.RestartDaemon, prepareUpdate}
			if missing {
				caps = append(caps, "future")
			}
			err := json.NewEncoder(client).Encode(map[string]any{"Op": op, "ID": l.instance, "RequiredCaps": caps})
			var r response
			if err == nil {
				err = json.NewDecoder(client).Decode(&r)
			}
			cancel()
			client.Close()
			<-done
			if err != nil || restarted != (op == api.RestartDaemon && !missing) ||
				missing && (r.ErrorCode != "UNSUPPORTED_CAPABILITY" || r.Error == "" || r.State != nil || r.ID != "") ||
				!missing && (r.Error != "" || op == "snapshot" && (r.State == nil || r.State.IPCVersion != 1) || op == prepareUpdate && r.ID != l.instance) {
				t.Errorf("%s missing=%v restart=%v code=%q error=%q transport=%v", op, missing, restarted, r.ErrorCode, r.Error, err)
			}
		}
	}
}

func TestRequiredCapsOnConfirmation(t *testing.T) {
	server, client := net.Pipe()
	defer client.Close()
	client.SetDeadline(time.Now().Add(3 * time.Second))
	go new(Listener).serve(t.Context(), server, &tailPairStub{})
	enc, dec := json.NewEncoder(client), json.NewDecoder(client)
	if err := enc.Encode(request{Op: "tail-join"}); err != nil {
		t.Fatal(err)
	}
	var prompt, result response
	if err := dec.Decode(&prompt); err != nil || prompt.TailPairRequest == nil {
		t.Fatal(err)
	}
	if err := enc.Encode(map[string]any{"Op": "confirm", "ID": prompt.TailPairRequest.Code, "Allow": true, "RequiredCaps": []string{"future"}}); err != nil {
		t.Fatal(err)
	}
	if err := dec.Decode(&result); err != nil || result.ErrorCode != "UNSUPPORTED_CAPABILITY" || result.Device != nil {
		t.Fatal(err, result.ErrorCode, result.Device)
	}
}

func TestDecodedRequestErrors(t *testing.T) {
	for _, op := range []string{"", "browse", "remote", "favorites", "submit-batch", "share", "grant-folder-write", "update-folder", "future", api.LiveSearch} {
		server, client := net.Pipe()
		go new(Listener).serve(t.Context(), server, installService{state: idleSnapshot()})
		client.SetDeadline(time.Now().Add(time.Second))
		if err := json.NewEncoder(client).Encode(request{Op: op}); err != nil {
			t.Fatal(err)
		}
		var r response
		err := json.NewDecoder(client).Decode(&r)
		client.Close()
		want := "INVALID_REQUEST"
		if op == "future" {
			want = "UNKNOWN_OPERATION"
		}
		if op == api.LiveSearch {
			want = "UNSUPPORTED_CAPABILITY"
		}
		if err != nil || r.ErrorCode != want || r.Error == "" {
			t.Errorf("%q: %v %q", op, err, r.ErrorCode)
		}
	}
}

func TestInvalidRequestFieldType(t *testing.T) {
	server, client := net.Pipe()
	defer client.Close()
	client.SetDeadline(time.Now().Add(time.Second))
	go new(Listener).serve(t.Context(), server, installService{})
	if err := json.NewEncoder(client).Encode(map[string]any{"Op": "browse", "Browse": false}); err != nil {
		t.Fatal(err)
	}
	var r response
	if err := json.NewDecoder(client).Decode(&r); err != nil || r.ErrorCode != "INVALID_REQUEST" {
		t.Fatal(err, r.ErrorCode)
	}
}

func TestClientUsesOperationCode(t *testing.T) {
	dir, err := os.MkdirTemp("", "ipc-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	l, err := Listen(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	client, err := New(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ code, message, want string }{
		{"UNKNOWN_OPERATION", "unrecognized request", i18n.Error("daemon.rename").Error()},
		{"INVALID_REQUEST", i18n.Wire("daemon.unknown"), i18n.Wire("daemon.unknown")},
	} {
		done := make(chan error, 1)
		go func() { done <- client.Rename("peer", "Desk") }()
		l.SetDeadline(time.Now().Add(time.Second))
		c, err := l.Accept()
		if err != nil {
			t.Fatal(err)
		}
		var q request
		if err = json.NewDecoder(c).Decode(&q); err == nil {
			err = write(c, response{}, api.Fail(tc.code, tc.message))
		}
		c.Close()
		if err != nil {
			t.Fatal(err)
		}
		if got := <-done; got == nil || got.Error() != tc.want {
			t.Fatal(tc.code, got)
		}
	}
}

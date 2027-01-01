package cli

import (
	"bytes"
	"context"
	"testing"

	"flitkin/internal/api"
)

type approvals struct {
	api.Service
	calls int
}

func (s *approvals) Snapshot() (api.Snapshot, error) {
	return api.Snapshot{IPCVersion: 1, Capabilities: []string{"folders", "pair", "inbox", "folder-write"}, Devices: []api.Device{{Pin: "abc", Name: "phone"}}}, nil
}
func (s *approvals) GrantFolder(pin string, g api.FolderGrant) error {
	s.calls++
	if g.Access != api.DropOnly || g.Until == 0 || g.Tail {
		panic("wrong permissions")
	}
	return nil
}

type endpointService struct {
	api.Service
	addr string
}

func (s *endpointService) Snapshot() (api.Snapshot, error) {
	return api.Snapshot{IPCVersion: 1, Capabilities: []string{api.ComputerLAN}, Devices: []api.Device{{Pin: "abc", Name: "host", Manual: true}, {Pin: "def", Name: "guest", Manual: true, Inviter: true}}, States: map[string]api.Presence{"def": {LANEndpoint: "192.168.1.8:40123"}, "abc": {LANPeer: "192.168.1.8", LANEvent: &api.LANEvent{Method: "notice", Endpoint: "192.168.1.8:40123"}}}}, nil
}
func (s *endpointService) Diagnose(context.Context, string, bool) (api.Diagnostic, error) {
	return api.Diagnostic{Origin: "fk:route.lan"}, nil
}

func (s *endpointService) SetComputerLAN(ctx context.Context, pin, addr string) error {
	if pin != "abc" {
		return context.Canceled
	}
	s.addr = addr
	return nil
}

func TestLANAddress(t *testing.T) {
	svc := &endpointService{}
	run := func(args ...string) result {
		c := command{ctx: t.Context(), Service: svc, out: result{}, flags: map[string]string{}}
		if err := c.parse(args); err != nil {
			t.Fatal(err)
		}
		if err := c.run(); err != nil {
			t.Fatal(err)
		}
		return c.out
	}
	diag := run("diagnose", "host")
	if diag["lan_event"].(*api.LANEvent).Method != "notice" || diag["policy"] != "lan" || diag["lan_peer"] != "192.168.1.8" {
		t.Fatal(diag)
	}
	out := run("lan-address", "guest")
	if out["endpoint"] != "192.168.1.8:40123" {
		t.Fatal(out)
	}
	run("lan-address", "host", "192.168.1.8:40123")
	if svc.addr != out["endpoint"] {
		t.Fatal("lost endpoint")
	}
}

func TestDefaultApproval(t *testing.T) {
	svc := &approvals{}
	grant := []string{"folder", "grant", "phone", t.TempDir(), "--access", "drop"}
	for _, a := range [][]string{grant, {"inbox", "accept", "id"}, {"trust", "phone", "trusted"}, {"pair", "join"}, {"pair"}} {
		c := command{ctx: t.Context(), Service: svc, out: result{}, flags: map[string]string{}}
		if err := c.parse(a); err != nil {
			t.Fatal(err)
		}
		if err := c.run(); api.Code(err) != "APPROVAL_REQUIRED" {
			t.Fatal(a, err)
		}
	}
	if svc.calls != 0 {
		t.Fatal("bypassed approval")
	}
	c := command{ctx: context.Background(), Service: svc, out: result{}, flags: map[string]string{}, tty: true, in: bytes.NewBufferString("yes\n"), log: new(bytes.Buffer)}
	if err := c.parse(grant); err != nil {
		t.Fatal(err)
	}
	if err := c.run(); err != nil || svc.calls != 1 {
		t.Fatal(err)
	}
	c.state.Capabilities = []string{"folders"}
	if err := c.folder(); api.Code(err) != "UNSUPPORTED_CAPABILITY" || svc.calls != 1 {
		t.Fatal("downgraded drop")
	}
}

func TestGrantWithExplicitConfirmation(t *testing.T) {
	svc := &approvals{}
	args := []string{"folder", "grant", "--json", "--yes", "--access", "drop", "--", "phone", t.TempDir()}
	if code, out, log := runTailCLI(t, svc, args, "", false); code != 0 || log != "" || svc.calls != 1 {
		t.Fatal(code, out, log, svc.calls)
	}
}

type retryService struct {
	approvals
	callsFor []string
	err      error
}

func (s *retryService) Reconnect(pin string) error {
	s.callsFor = append(s.callsFor, pin)
	return s.err
}

func TestReconnectRequestsOnlyResolvedDevice(t *testing.T) {
	svc := &retryService{}
	run := func(args ...string) (result, error) {
		c := command{ctx: t.Context(), Service: svc, out: result{}, flags: map[string]string{}}
		if err := c.parse(args); err != nil {
			return nil, err
		}
		err := c.run()
		return c.out, err
	}
	for _, args := range [][]string{{"reconnect"}, {"reconnect", "missing"}, {"reconnect", "phone", "--tailscale"}, {"reconnect", "phone", "extra"}} {
		if _, err := run(args...); err == nil {
			t.Fatal(args)
		}
	}
	out, err := run("reconnect", "phone", "--json")
	if err != nil || out["status"] != "reconnect_requested" || out["pin"] != "abc" || len(svc.callsFor) != 1 || svc.callsFor[0] != "abc" {
		t.Fatal(out, err, svc.callsFor)
	}
	svc.err = context.Canceled
	if out, err = run("reconnect", "abc"); err != svc.err || out["status"] != nil {
		t.Fatal(out, err)
	}
}

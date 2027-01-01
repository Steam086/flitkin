package ipc

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"flitkin/internal/api"
)

type tailPairStub struct {
	api.Service
	discoverable bool
	requests     []api.TailPairRequest
	discovered   api.TailscaleDiscovery
	joinedTarget string
	decidedID    string
	decidedCode  string
	decidedAllow bool
}

func (s *tailPairStub) Snapshot() (api.Snapshot, error) {
	return api.Snapshot{
		Version:          api.Version,
		IPCVersion:       1,
		Capabilities:     []string{"pair", api.TailPair},
		TailDiscoverable: s.discoverable,
		TailPairRequests: slices.Clone(s.requests),
	}, nil
}

func (s *tailPairStub) TailscaleDiscover(context.Context) (api.TailscaleDiscovery, error) {
	return s.discovered, nil
}

func (s *tailPairStub) TailscaleListen(ctx context.Context, show func(api.TailscaleDiscovery), confirm func(context.Context, api.TailPairRequest) bool) (api.Device, error) {
	d := s.discovered
	d.DiscoverableUntil = time.Now().Add(time.Minute)
	show(d)
	req := api.TailPairRequest{
		ID: "req-1", Name: "MacBook-Pro", PeerNode: "macbook-pro", PeerIP: "100.64.0.10",
		Code: "382196", SameUser: true, Until: time.Now().Add(time.Minute),
	}
	if !confirm(ctx, req) {
		return api.Device{}, context.Canceled
	}
	return api.Device{Pin: strings.Repeat("b", 64), Name: "MacBook-Pro", Policy: "auto", Manual: true, Inviter: true}, nil
}

func (s *tailPairStub) TailscaleJoin(ctx context.Context, target string, confirm func(context.Context, api.TailPairRequest) bool) (api.Device, error) {
	s.joinedTarget = target
	req := api.TailPairRequest{
		ID: "req-2", Name: "Ubuntu-Server", PeerNode: "ubuntu-server", PeerIP: "100.64.0.20",
		Code: "382196", SameUser: true, Until: time.Now().Add(time.Minute),
	}
	if !confirm(ctx, req) {
		return api.Device{}, context.Canceled
	}
	return api.Device{Pin: strings.Repeat("c", 64), Name: "Ubuntu-Server", Policy: "auto", Manual: true}, nil
}

func (s *tailPairStub) SetTailscaleDiscoverable(enabled bool) error {
	s.discoverable = enabled
	return nil
}

func (s *tailPairStub) DecideTailPair(id, code string, allow bool) error {
	s.decidedID, s.decidedCode, s.decidedAllow = id, code, allow
	return nil
}

func TestTailPairIPCRoundTrip(t *testing.T) {
	dir := t.TempDir()
	svc := &tailPairStub{
		discovered: api.TailscaleDiscovery{
			State: "running", CLIAvailable: true, Connected: true, SelfName: "MacBook-Pro", SelfIPs: []string{"100.64.0.10"},
			Peers: []api.TailPeer{{Name: "Ubuntu-Server", OS: "Linux", IP: "100.64.0.20", Discoverable: true, SameUser: true}},
		},
		requests: []api.TailPairRequest{{ID: "bg-1", Name: "Home-PC", PeerIP: "100.64.0.30", Code: "654321", Until: time.Now().Add(time.Minute)}},
	}
	l, err := Listen(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		l.Serve(ctx, svc)
		close(done)
	}()
	defer func() {
		cancel()
		l.Close()
		<-done
	}()

	cl, err := New(dir)
	if err != nil {
		t.Fatal(err)
	}
	// Discover
	d, err := cl.TailscaleDiscover(ctx)
	if err != nil || !d.Connected || len(d.Peers) != 1 || d.Peers[0].IP != "100.64.0.20" {
		t.Fatalf("discover failed: %+v %v", d, err)
	}
	// Discoverable toggle + Snapshot
	if err := cl.SetTailscaleDiscoverable(true); err != nil {
		t.Fatal(err)
	}
	snap, err := cl.Snapshot()
	if err != nil || !snap.TailDiscoverable || len(snap.TailPairRequests) != 1 || !slices.Contains(snap.Capabilities, api.TailPair) {
		t.Fatalf("unexpected snapshot: %+v %v", snap, err)
	}
	// Decide background request
	if err := cl.DecideTailPair("bg-1", "654321", true); err != nil {
		t.Fatal(err)
	}
	if svc.decidedID != "bg-1" || svc.decidedCode != "654321" || !svc.decidedAllow {
		t.Fatalf("decide mismatch: %q %q %v", svc.decidedID, svc.decidedCode, svc.decidedAllow)
	}
	// Listen
	var gotShow bool
	var gotReq api.TailPairRequest
	dev, err := cl.TailscaleListen(ctx, func(info api.TailscaleDiscovery) {
		gotShow = info.Connected
	}, func(_ context.Context, req api.TailPairRequest) bool {
		gotReq = req
		return true
	})
	if err != nil || !gotShow || gotReq.Code != "382196" || dev.Name != "MacBook-Pro" {
		t.Fatalf("listen failed: dev=%+v req=%+v err=%v", dev, gotReq, err)
	}
	// Join
	dev, err = cl.TailscaleJoin(ctx, "ubuntu-server", func(_ context.Context, req api.TailPairRequest) bool {
		return req.Code == "382196"
	})
	if err != nil || svc.joinedTarget != "ubuntu-server" || dev.Name != "Ubuntu-Server" {
		t.Fatalf("join failed: target=%q dev=%+v err=%v", svc.joinedTarget, dev, err)
	}
}

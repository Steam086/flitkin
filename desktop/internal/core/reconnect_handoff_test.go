package core

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"testing"
	"time"

	"flitkin/internal/api"
)

func TestNoticeHandoffCoalescesAndThrottles(t *testing.T) {
	for _, ip := range []string{"192.168.1.4", "2001:db8::4"} {
		c := &controller{}
		now := time.Now()
		announce := func(port uint16) *noticeGate {
			addr := netip.AddrPortFrom(netip.MustParseAddr(ip), port)
			return c.queueNotice(noticeProbe{src: net.ParseIP(ip), addr: addr, at: now})
		}
		g := announce(4100)
		assertProbe := func(port uint16) {
			t.Helper()
			p, delay := g.take(now)
			if p == nil || p.addr.Port() != port || delay != 0 {
				t.Fatalf("wanted %d immediately, got %v, %v", port, p, delay)
			}
		}
		assertProbe(4100)
		now = now.Add(500 * time.Millisecond)
		if announce(4101) != nil || announce(4102) != nil || announce(4100) != nil {
			t.Fatal("concurrent probes of the same family")
		}
		assertProbe(4102)
		now = now.Add(1500 * time.Millisecond)
		if announce(4103) != nil {
			t.Fatal("extra worker")
		}
		if p, delay := g.take(now); p != nil || delay != time.Second {
			t.Fatalf("burst not bounded: %v %v", p, delay)
		}
		announce(4104)
		now = now.Add(time.Second)
		assertProbe(4104)
		if p, delay := g.take(now); p != nil || delay != 0 || g.running {
			t.Fatal("worker retained without pending notices")
		}
		if announce(4104) != nil {
			t.Fatal("duplicate admitted")
		}
	}
}

func TestTrailingNoticeFollowsOnlyPreviousProbeCommit(t *testing.T) {
	for _, port := range []int{0, 41600} {
		old := device{IP: "192.168.1.2", Port: port, Policy: "auto"}
		candidate := netip.MustParseAddrPort("192.168.1.4:41602")
		g := &noticeGate{next: &noticeProbe{peer: lanPeer{p: old}, addr: candidate}}
		other := old
		other.IP = "192.168.1.9"
		first := netip.MustParseAddrPort("192.168.1.3:41601")
		g.committed(other, first)
		if g.next.peer.p.IP != old.IP {
			t.Fatal("unrelated address replaced the expected endpoint")
		}
		g.committed(old, first)
		next, delay := g.take(time.Now())
		if delay != 0 || next.addr != candidate || next.peer.p.IP != first.Addr().String() ||
			next.peer.p.Policy != old.Policy || port == 0 && next.peer.p.Port != 0 ||
			port != 0 && next.peer.p.Port != int(first.Port()) {
			t.Fatal("queued authenticated probe would compare against a stale cache")
		}
	}
}

func TestRecoveryRotatesOnlyOnNetworkChange(t *testing.T) {
	e, c := recoveryFixture(t)
	e.observeLAN("first")
	type ticket struct {
		ctx context.Context
		n   api.Nearby
	}
	started := make(chan ticket, 2)
	e.broadcast = func(ctx context.Context, n api.Nearby) error {
		started <- ticket{ctx, n}
		<-ctx.Done()
		return ctx.Err()
	}
	next := func() ticket {
		t.Helper()
		select {
		case v := <-started:
			return v
		case <-time.After(4 * time.Second):
			t.Fatal("no recovery ticket")
			return ticket{}
		}
	}
	b := &batch{pin: c.phone.Pin}
	e.mu.Lock()
	e.retryPhone(c, b)
	e.mu.Unlock()
	first := next()
	e.observeLAN("first")
	if first.ctx.Err() != nil {
		t.Fatal("credential or policy refresh rotated an unchanged LAN")
	}
	e.observeLAN("")
	select {
	case <-first.ctx.Done():
	case <-time.After(time.Second):
		t.Fatal("old ticket still live")
	}
	select {
	case <-started:
		t.Fatal("ticket issued between networks")
	case <-time.After(600 * time.Millisecond):
	}
	e.observeLAN("second")
	second := next()
	if first.n.Service == second.n.Service || !first.n.Until.Equal(second.n.Until) {
		t.Fatal("reused stale ticket or extended recovery deadline")
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.recovery == nil || e.recovery.batch != b || e.recovery.phone != c {
		t.Fatal("lost batch ownership across handoff")
	}
	e.recovery.cancel()
}

func TestReconnectPreservesSendOnlyTailUpload(t *testing.T) {
	e, p, _ := tailFixture(t)
	e.routesChanged = make(chan struct{}, 1)
	peer := e.d.tail(p.Pin)
	in := &incomingFile{pin: p.Pin, via: "Tailscale"}
	e.d.incoming.Store(in, struct{}{})
	if err := e.Reconnect(p.Pin); api.Code(err) != "TRANSFER_BUSY" {
		t.Fatalf("retry during upload: %v", err)
	}
	e.d.incoming.Delete(in)
	e.d.incoming.Store(&incomingFile{pin: "different", via: "Tailscale"}, struct{}{})
	must(t, e.Reconnect(p.Pin))
	if peer.ctx.Err() != nil || peer != e.d.tail(p.Pin) || len(e.routesChanged) != 1 {
		t.Fatal("retry interrupted a passive peer between files or did not reconcile listeners")
	}
}

func TestPairCommitRevokesWaitingSend(t *testing.T) {
	e, p, _ := tailFixture(t)
	path := filepath.Join(t.TempDir(), "old.txt")
	must(t, os.WriteFile(path, []byte("pending"), 0600))
	id, err := e.Submit(p.Pin, []api.File{{Path: path}}, true)
	must(t, err)
	must(t, e.Reconnect(p.Pin))
	job, err := e.Job(id, 0)
	must(t, err)
	if !job.Waiting || job.Done {
		t.Fatal("normal reconnect cancelled the queued file")
	}

	p.setTrust(false)
	p.Policy = ""
	p.IP = "192.0.2.1"
	p, err = e.d.saveConfirmed(t.Context(), p, true)
	must(t, err)
	_, err = e.finishPair(p, context.DeadlineExceeded)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	e.mu.Lock()
	e.phoneReady(e.phones[p.Pin])
	e.mu.Unlock()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	waitComputer(t, ctx, func() bool {
		job, err = e.Job(id, 0)
		return err != nil || job.Done
	})
	if err != nil || job.ErrorCode != "ACCESS_REVOKED" || job.Started || job.Sent != 0 {
		t.Fatalf("stale send: %+v %v", job, err)
	}
}

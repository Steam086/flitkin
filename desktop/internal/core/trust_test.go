package core

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"flitkin/internal/api"
)

func TestApprovalDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var r requests
		start := time.Now()
		c, sender := net.Pipe()
		defer c.Close()
		defer sender.Close()
		code, err := r.ask(t.Context(), c, device{}, []api.OfferedFile{{Name: "file"}})
		must(t, err)
		if code != timedOut || time.Since(start) != time.Minute || r.snapshot() != nil {
			t.Fatal("wrong timeout")
		}
	})
}

func TestExpiryRevokesAndPreservesHistory(t *testing.T) {
	dir := t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		d, err := loadDesktop(dir)
		must(t, err)
		p := device{Pin: strings.Repeat("a", 64), Name: "phone", IP: "192.168.2.1"}
		p.setTrust(false)
		must(t, d.save(p))
		must(t, d.saveTransfer(&transfer{At: time.Now(), Pin: p.Pin, Name: "keep", Direction: received, Path: filepath.Join(dir, "keep")}))
		ctx, cancel := context.WithCancel(t.Context())
		c := &controller{ctx: ctx, cancel: cancel, phone: p}
		e := &Engine{d: d, phones: map[string]*controller{p.Pin: c}}
		go e.expire(c, p)
		time.Sleep(24*time.Hour - time.Second)
		if !d.paired(p.Pin) {
			t.Fatal("premature expiry")
		}
		time.Sleep(time.Second)
		synctest.Wait()
		if ctx.Err() == nil || d.paired(p.Pin) || e.phones[p.Pin] != nil {
			t.Fatal("still paired")
		}
		rows, err := d.history()
		must(t, err)
		if len(rows) != 1 || rows[0].Name != "keep" {
			t.Fatal("lost history")
		}
		must(t, d.save(p))
		peers, err := d.devices()
		must(t, err)
		if len(peers) != 0 {
			t.Fatal("expired device restored")
		}
		if _, err = os.Stat(filepath.Join(d.dir, p.Pin+".json")); !os.IsNotExist(err) {
			t.Fatal("stale pairing")
		}
	})
}

func TestDowngradeClearsRemoteAndClipboard(t *testing.T) {
	e, p, _ := tailFixture(t)
	must(t, e.SetClipboard(p.Pin, true))
	must(t, e.SetImageClipboard(p.Pin, true))
	must(t, e.SetTrusted(p.Pin, false))
	temporary, err := e.d.readPair(p.Pin)
	must(t, err)
	if temporary.Expires == 0 || temporary.Policy != "" || temporary.Clipboard || temporary.ImageClipboard || e.SetImageClipboard(p.Pin, true) == nil || e.d.tail(p.Pin) != nil ||
		e.SetRoute(p.Pin, "auto") == nil || e.SetClipboard(p.Pin, true) == nil {
		t.Fatal("temporary capabilities")
	}
	must(t, e.Rename(p.Pin, "friend"))
	if e.d.latest(p).Expires != temporary.Expires {
		t.Fatal("rename extended trust")
	}
	must(t, e.SetTrusted(p.Pin, true))
	if e.d.latest(p).Expires != 0 || e.d.latest(p).Clipboard {
		t.Fatal("wrong grants on promotion")
	}
}

func TestContinuationBoundToManifest(t *testing.T) {
	var r requests
	p := device{Pin: "one"}
	p.setTrust(false)
	ctx := t.Context()
	first := &manifest{count: 2, items: []api.OfferedFile{{Name: "1"}, {Name: "2", Size: 3}}}
	second := manifest{count: 2, index: 1, items: first.items[1:]}
	if r.authorize(ctx, p, &second) == 1 {
		t.Fatal("no grant")
	}
	r.advance(ctx, p, first)
	bad := second
	bad.id[1] = 1
	if r.authorize(ctx, p, &bad) == 1 || r.authorize(ctx, device{Pin: "two"}, &second) == 1 {
		t.Fatal("wrong batch or peer")
	}
	bad = second
	bad.items = []api.OfferedFile{{Name: "2", Size: 4}}
	if r.authorize(ctx, p, &bad) == 1 {
		t.Fatal("changed size")
	}
	if r.authorize(ctx, p, &second) != 1 || r.authorize(ctx, p, &second) == 1 {
		t.Fatal("single use")
	}
	r.advance(ctx, p, first)
	r.clear(p.Pin)
	if r.authorize(ctx, p, &second) == 1 {
		t.Fatal("revoked grant reused")
	}
}

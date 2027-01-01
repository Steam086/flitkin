package core

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	cs "flitkin/internal/clipsync"
	"flitkin/internal/i18n"
)

func TestClipSyncPermissions(t *testing.T) {
	e, p, _ := tailFixture(t)
	e.clip = newClipHub(e.ctx)
	e.clip.watchClip = func(ctx context.Context, _ byte, _ func(clipEvent)) { <-ctx.Done() }
	must(t, e.SetClipboard(p.Pin, true))
	if e.d.latest(p).ClipSync != 0 {
		t.Fatal("write-only grant leaked")
	}
	must(t, e.SetClipSync(p.Pin, 0, true))
	must(t, e.SetClipSync(p.Pin, 2, true))
	must(t, e.SetClipSync(p.Pin, 4, true))
	must(t, e.d.updateRoute(e.ctx, p))
	if got := e.d.latest(p); got.ClipSync != 21 || !got.Clipboard {
		t.Fatal("stale address update changed permissions")
	}
	must(t, e.SetTrusted(p.Pin, false))
	if e.d.latest(p).ClipSync != 0 || e.SetClipSync(p.Pin, 0, true) == nil {
		t.Fatal("guest has sync permissions")
	}
	must(t, e.SetTrusted(p.Pin, true))
	if e.d.latest(p).ClipSync != 0 {
		t.Fatal("re-trust restored consent")
	}
}

func clipFixture(t *testing.T) (*clipHub, *clipLink) {
	h := newClipHub(t.Context())
	h.now = func() int64 { return 100_000 }
	h.version = 72
	h.grants["phone"] = cs.ReadText | cs.Auto | cs.ShareText | cs.ShareImage | cs.DirectSend
	conn, peer := net.Pipe()
	t.Cleanup(func() { conn.Close(); peer.Close() })
	l := &clipLink{conn: conn, pin: "phone", remoteEpoch: 7, remote: cs.ReadText | cs.Auto | cs.ShareText | cs.ReadImage, out: make(chan cs.Frame, 120)}
	h.links[l.pin] = l
	return h, l
}

func (h *clipHub) noticeToken(pin string) string {
	_, n := h.notice(pin)
	return n.token
}

func TestClipSyncNoticeDeadline(t *testing.T) {
	e, p, _ := tailFixture(t)
	h := newClipHub(e.ctx)
	e.clip = h
	now := int64(100_000)
	h.now = func() int64 { return now }
	h.grants[p.Pin] = cs.ReadText
	h.links[p.Pin] = &clipLink{pin: p.Pin, remote: cs.ShareText, remoteEpoch: 7}
	check := func(left int64) string {
		t.Helper()
		before := time.Now().UnixMilli()
		s, err := e.Snapshot()
		must(t, err)
		d := s.Devices[0]
		if left == 0 {
			if d.ClipNotice != "" || d.ClipNoticeExpires != 0 {
				t.Fatal("empty clipboard advertised a deadline")
			}
		} else if d.ClipNotice == "" || d.ClipNoticeExpires < before+left || d.ClipNoticeExpires > time.Now().UnixMilli()+left {
			t.Fatalf("expected %d ms left, got %d", left, d.ClipNoticeExpires-before)
		}
		return d.ClipNotice
	}
	check(0)
	shared := cs.NewSlot(cs.Key{Epoch: 7, Seq: 1}, cs.Text, now-30_000, []byte("shared"))
	h.prompt(cs.Candidate{Pin: p.Pin, Frame: shared.Offer(cs.Notify, 0, now, false), Born: shared.Born})
	check(cs.Retention - 30_000)
	direct := cs.NewSlot(cs.Key{Epoch: 7, Seq: 2}, cs.Text|cs.Private, now-75_000, []byte("direct"))
	h.prompt(cs.Candidate{Pin: p.Pin, Frame: direct.Offer(cs.Direct, 2, now, false), Born: direct.Born})
	token := check(cs.DirectRetention - 75_000)
	now = direct.Born + cs.DirectRetention - 1
	if check(1) != token {
		t.Fatal("reading remaining time rotated the confirmation token")
	}
	now++
	check(shared.Born + cs.Retention - now)
	now = shared.Born + cs.Retention
	check(0)
}

func TestClipSyncDismissRestoresOnlyValidMetadata(t *testing.T) {
	e, p, _ := tailFixture(t)
	h := newClipHub(e.ctx)
	e.clip = h
	h.grants[p.Pin] = cs.ReadText | cs.ReadImage
	l := &clipLink{pin: p.Pin, remote: cs.ShareText, remoteEpoch: 7, out: make(chan cs.Frame, 4)}
	h.links[p.Pin] = l
	now := h.now()
	shared := cs.NewSlot(cs.Key{Epoch: 7, Seq: 1}, cs.Text, now-10_000, []byte("shared"))
	direct := cs.NewSlot(cs.Key{Epoch: 7, Seq: 2}, cs.Image|cs.Private, now, []byte("\x89PNG\r\n\x1a\n"))
	h.prompt(cs.Candidate{Pin: p.Pin, Frame: shared.Offer(cs.Notify, 0, now, true), Born: shared.Born})
	old := h.pending[p.Pin].token
	h.prompt(cs.Candidate{Pin: p.Pin, Frame: direct.Offer(cs.Direct, 2, now, false), Born: now})
	s, err := e.Snapshot()
	must(t, err)
	d := s.Devices[0]
	if d.ClipNoticeSize != direct.Size || !d.ClipNoticeImage || !d.ClipNoticeDirect {
		t.Fatal("missing directed image details")
	}
	for _, token := range []string{"", old} {
		if e.ClipAction(p.Pin, "dismiss", token) == nil || h.pending[p.Pin].token != d.ClipNotice {
			t.Fatal("stale or empty dismissal affected the current copy")
		}
	}
	must(t, e.ClipAction(p.Pin, "dismiss", d.ClipNotice))
	s, err = e.Snapshot()
	must(t, err)
	next := s.Devices[0]
	if next.ClipNotice == "" || next.ClipNotice == old || next.ClipNoticeSize != shared.Size ||
		next.ClipNoticeDirect || next.ClipNoticeImage || h.pending[p.Pin].Born != shared.Born {
		t.Fatal("restored share lost its original metadata or reused an old action")
	}
	if e.ClipAction(p.Pin, "dismiss", d.ClipNotice) == nil {
		t.Fatal("stale dismissal succeeded")
	}
	must(t, e.ClipAction(p.Pin, "dismiss", next.ClipNotice))
	s, err = e.Snapshot()
	must(t, err)
	if d := s.Devices[0]; d.ClipNotice != "" || d.ClipNoticeSize != 0 || d.ClipNoticeExpires != 0 ||
		len(l.out) != 0 || h.applied.Seq != 0 {
		t.Fatal("dismissal left metadata, contacted the sender or wrote to the clipboard")
	}
}

func TestClipSyncDismissCancelsOnlyMatchingFetch(t *testing.T) {
	h, l := clipFixture(t)
	e := &Engine{clip: h}
	l.activeUntil = h.now() + cs.Lease
	h.write = func(context.Context, byte, []byte, uint64) error {
		t.Fatal("ignored content reached clipboard")
		return nil
	}
	slot := cs.NewSlot(cs.Key{Epoch: 7, Seq: 1}, cs.Text|cs.Private, h.now(), []byte("direct"))
	h.handle(l, slot.Offer(cs.Direct, 1, h.now(), false))
	<-l.out
	token := h.noticeToken(l.pin)
	done := make(chan error, 1)
	go func() { done <- e.ClipAction(l.pin, "pull", token) }()
	req := <-l.out
	if req.Op != cs.Fetch || e.ClipAction(l.pin, "dismiss", "stale") == nil {
		t.Fatal("unexpected fetch or stale dismissal")
	}
	must(t, e.ClipAction(l.pin, "dismiss", token))
	if <-done == nil {
		t.Fatal("cancelled fetch reported success")
	}
	h.handle(l, slot.Offer(cs.Data, req.ID, h.now(), false))
	if h.noticeToken(l.pin) != "" || l.result != nil || len(l.out) != 0 {
		t.Fatal("late delivery restored dismissed state")
	}
}

func TestClipSyncNoticeClockSkew(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h, l := clipFixture(t)
		slot := cs.NewSlot(cs.Key{Epoch: 7, Seq: 1}, cs.Text, h.now(), []byte("shared"))
		h.prompt(cs.Candidate{Pin: l.pin, Frame: slot.Offer(cs.Notify, 0, h.now(), false), Born: slot.Born})
		_, initial := h.notice(l.pin)
		time.Sleep(time.Millisecond)
		if _, got := h.notice(l.pin); got.displayUntil != initial.displayUntil {
			t.Fatal("clock sampling jitter changed the device snapshot")
		}
		time.Sleep(time.Minute)
		if _, got := h.notice(l.pin); got.token != initial.token || got.displayUntil != time.Now().UnixMilli()+cs.Retention {
			t.Fatal("clock adjustment changed the offer or left a stale countdown")
		}
	})
}

func TestClipSyncSleepAndSlot(t *testing.T) {
	h, l := clipFixture(t)
	state := cs.Frame{Op: cs.State, Meta: cs.Meta{Key: cs.Key{Epoch: 7}, Format: byte(l.remote)}}
	h.handle(l, state)
	for i := range 100 {
		h.publish(cs.Text, []byte{byte('a' + i%26)}, h.now())
	}
	if len(l.out) != 0 {
		t.Fatal("sent to sleeping phone")
	}
	state.Format |= cs.Active
	h.handle(l, state)
	h.handle(l, cs.Frame{Op: cs.Probe, ID: 1})
	f := <-l.out
	if f.Op != cs.Reply || f.Seq != 100 || len(f.Body) != 1 {
		t.Fatal("unlock probe missing")
	}
	for range 2 {
		h.handle(l, cs.Frame{Op: cs.Fetch, Meta: f.Meta})
		if reply := <-l.out; reply.Op != cs.Data || !bytes.Equal(reply.Body, f.Body) {
			t.Fatal("read destroyed slot")
		}
	}
	h.now = func() int64 { return 100_000 + cs.Lease }
	h.publish(cs.Text, []byte("new"), h.now())
	if len(l.out) > 0 {
		t.Fatal("lease outlived missing sleep notification")
	}
	h.handle(l, state)
	h.handle(l, cs.Frame{Op: cs.Fetch, Meta: f.Meta})
	if (<-l.out).Op != cs.Miss {
		t.Fatal("old notification fetched replacement")
	}
	h.now = func() int64 { return 100_000 + cs.Lease + cs.Retention }
	h.handle(l, state)
	h.handle(l, cs.Frame{Op: cs.Manual})
	if (<-l.out).Op != cs.Miss {
		t.Fatal("manual ignored GC")
	}
}
func TestClipSyncCommitFailureAndRace(t *testing.T) {
	h, l := clipFixture(t)
	h.publish(cs.Text, []byte("private local copy"), h.now())
	l.activeUntil = 999999
	f := cs.NewSlot(cs.Key{Epoch: 7, Seq: 1}, cs.Text, h.now()-10, []byte("A")).Offer(cs.Notify, 0, h.now(), true)
	writes := 0
	h.write = func(ctx context.Context, kind byte, b []byte, version uint64) error {
		writes++
		if string(b) != "A" || version != 72 {
			t.Fatal("unexpected commit")
		}
		if writes == 1 {
			return errors.New("busy")
		}
		return nil
	}
	h.waiting[l.pin] = cs.Candidate{Pin: l.pin, Frame: f, Born: h.now() - 10}
	h.resolve()
	token := h.noticeToken(l.pin)
	if token == "" || h.applied.Seq != 0 {
		t.Fatal("failure discarded retry or marked successful")
	}
	e := &Engine{clip: h}
	for _, race := range []bool{true, false} {
		result := make(chan error, 1)
		go func() { result <- e.ClipAction(l.pin, "pull", token) }()
		var request cs.Frame
		select {
		case request = <-l.out:
		case <-time.After(time.Second):
			t.Fatal("retry missing")
		}
		if request.Op != cs.Fetch || request.Meta != f.Meta {
			t.Fatal("unexpected key")
		}
		if race {
			h.version++
		}
		reply := f
		reply.Op = cs.Data
		reply.ID = request.ID
		h.handle(l, reply)
		if err := <-result; race && (err == nil || err.Error() != i18n.Wire("sync.changed")) || !race && err != nil {
			t.Fatal("race result", err)
		}
		if race {
			h.version--
		}
	}
	if writes != 2 || h.applied != f.Meta || string(h.slot.Body) != "private local copy" {
		t.Fatal("wrong result or remote copy re-published")
	}
}

func TestClipSyncAutoCopyRetiresOnlyOlderSharedOffers(t *testing.T) {
	for _, private := range []bool{false, true} {
		h, l := clipFixture(t)
		h.write = func(context.Context, byte, []byte, uint64) error { return nil }
		format, op := byte(cs.Text), byte(cs.Reply)
		if private {
			format |= cs.Private
			op = cs.Direct
		}
		old := cs.NewSlot(cs.Key{Epoch: 7, Seq: 1}, format, h.now()-20, []byte("old"))
		h.prompt(cs.Candidate{Pin: l.pin, Frame: old.Offer(op, 1, h.now(), false), Born: h.now() - 20})
		next := cs.NewSlot(cs.Key{Epoch: 7, Seq: 2}, cs.Text, h.now()-10, []byte("new"))
		h.waiting[l.pin] = cs.Candidate{Pin: l.pin, Frame: next.Offer(cs.Notify, 0, h.now(), true), Born: h.now() - 10}
		h.resolve()
		token := h.noticeToken(l.pin)
		if h.applied.Seq != 2 || (token != "") != private {
			t.Errorf("private=%t, applied=%d, pending=%t", private, h.applied.Seq, token != "")
		}
	}
}

func TestClipSyncDirectSurvivesDelayedSharedPrompt(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h, l := clipFixture(t)
		e := &Engine{clip: h}
		l.activeUntil = 999999
		h.write = func(context.Context, byte, []byte, uint64) error { return nil }
		shared := cs.NewSlot(cs.Key{Epoch: 7, Seq: 1}, cs.Text, h.now()-20, []byte("shared"))
		direct := cs.NewSlot(cs.Key{Epoch: 7, Seq: 2}, cs.Text|cs.Private, h.now()-10, []byte("direct"))
		next := cs.NewSlot(cs.Key{Epoch: 7, Seq: 3}, cs.Text, h.now(), []byte("latest"))
		h.handle(l, shared.Offer(cs.Reply, 0, h.now(), false))
		h.handle(l, direct.Offer(cs.Direct, 2, h.now(), false))
		if ack := <-l.out; ack.Op != cs.Ack || ack.ID != 2 {
			t.Fatal("missing direct receipt")
		}
		token := h.noticeToken(l.pin)
		time.Sleep(101 * time.Millisecond)
		if got := h.noticeToken(l.pin); token == "" || got != token {
			t.Fatal("delayed shared selection displaced the direct offer")
		}
		h.handle(l, next.Offer(cs.Notify, 0, h.now(), false))
		time.Sleep(101 * time.Millisecond)
		if got := h.noticeToken(l.pin); got != token {
			t.Fatal("new shared offer displaced the direct offer")
		}
		result := make(chan error, 1)
		go func() { result <- e.ClipAction(l.pin, "pull", token) }()
		req := <-l.out
		if req.Op != cs.Fetch || req.Meta != direct.Meta {
			t.Fatal("direct confirmation targeted the wrong copy")
		}
		h.handle(l, direct.Offer(cs.Data, req.ID, h.now(), false))
		must(t, <-result)
		restored := h.noticeToken(l.pin)
		if restored == "" || restored == token || h.applied != direct.Meta {
			t.Fatal("shared copy not offered for separate confirmation")
		}
		if err := e.ClipAction(l.pin, "pull", token); err == nil || len(l.out) != 0 {
			t.Fatal("used a stale confirmation for the shared copy")
		}
		go func() { result <- e.ClipAction(l.pin, "pull", restored) }()
		req = <-l.out
		if req.Op != cs.Fetch || req.Meta != next.Meta {
			t.Fatal("did not fetch the latest shared copy")
		}
		h.handle(l, cs.Frame{Op: cs.Miss, ID: req.ID})
		if err := <-result; err == nil {
			t.Fatal("accepted missing content")
		}
		if got := h.noticeToken(l.pin); got != "" {
			t.Fatal("older shared copy resurfaced")
		}
	})
}

func TestClipSyncSharedDuringDirectFetch(t *testing.T) {
	for _, latency := range []time.Duration{0, 101 * time.Millisecond} {
		synctest.Test(t, func(t *testing.T) {
			h, l := clipFixture(t)
			l.activeUntil = 999999
			h.write = func(context.Context, byte, []byte, uint64) error { return nil }
			direct := cs.NewSlot(cs.Key{Epoch: 7, Seq: 1}, cs.Text|cs.Private, h.now()-10, []byte("direct"))
			shared := cs.NewSlot(cs.Key{Epoch: 7, Seq: 2}, cs.Text, h.now(), []byte("shared"))
			h.handle(l, direct.Offer(cs.Direct, 1, h.now(), false))
			<-l.out
			l.result = make(chan error, 1)
			l.expected, l.fetchBorn, l.version = direct.Meta, direct.Born, h.version
			h.handle(l, shared.Offer(cs.Notify, 0, h.now(), true))
			time.Sleep(latency)
			h.handle(l, direct.Offer(cs.Data, l.request, h.now(), false))
			time.Sleep(101 * time.Millisecond)
			token := h.noticeToken(l.pin)
			if n := h.pending[l.pin]; token == "" || n.Meta != shared.Meta || n.Body != nil || h.applied != direct.Meta {
				t.Fatalf("share lost or automatically copied during a %v direct fetch", latency)
			}
		})
	}
}

func TestClipSyncRestoreSharedAfterDirect(t *testing.T) {
	for _, end := range []string{"expired", "expired on poll", "missing", "both expired", "revoked", "local grant removed", "auto-copied"} {
		t.Run(end, func(t *testing.T) {
			h, l := clipFixture(t)
			l.activeUntil = 999999
			now := h.now()
			h.now = func() int64 { return now }
			shared := cs.NewSlot(cs.Key{Epoch: 7, Seq: 1}, cs.Text, now-20, []byte("shared"))
			h.prompt(cs.Candidate{Pin: l.pin, Frame: shared.Offer(cs.Notify, 0, now, true), Born: shared.Born})
			old := h.noticeToken(l.pin)
			for _, seq := range []uint64{2, 3} {
				direct := cs.NewSlot(cs.Key{Epoch: 7, Seq: seq}, cs.Text|cs.Private, now, []byte("direct"))
				h.prompt(cs.Candidate{Pin: l.pin, Frame: direct.Offer(cs.Direct, seq, now, false), Born: now})
			}
			token := h.noticeToken(l.pin)
			switch end {
			case "expired":
				now += cs.DirectRetention
				if err := (&Engine{clip: h}).ClipAction(l.pin, "pull", token); err == nil || len(l.out) != 0 {
					t.Fatal("expired token triggered a fetch")
				}
			case "expired on poll":
				now += cs.DirectRetention
			case "missing":
				l.result = make(chan error, 1)
				l.expected = h.pending[l.pin].Meta
				h.handle(l, cs.Frame{Op: cs.Miss, ID: l.request})
			case "both expired":
				now += cs.Retention - 20
			case "revoked":
				h.handle(l, cs.Frame{Op: cs.State, Meta: cs.Meta{Key: cs.Key{Epoch: 7}, Format: cs.Active}})
			case "local grant removed":
				h.configure(l.pin, 0, false)
			case "auto-copied":
				h.write = func(context.Context, byte, []byte, uint64) error { return nil }
				next := cs.NewSlot(cs.Key{Epoch: 7, Seq: 4}, cs.Text, now, []byte("latest"))
				h.waiting[l.pin] = cs.Candidate{Pin: l.pin, Frame: next.Offer(cs.Notify, 0, now, true), Born: now}
				h.resolve()
				if got := h.noticeToken(l.pin); got != token || h.applied != next.Meta {
					t.Fatal("automatic copy changed direct confirmation")
				}
				now += cs.DirectRetention
			}
			got := h.noticeToken(l.pin)
			if end == "expired" || end == "expired on poll" || end == "missing" {
				n := h.pending[l.pin]
				if got == "" || got == old || got == token || n.Meta != shared.Meta || n.Born != shared.Born || n.Body != nil {
					t.Fatal("missing fresh confirmation for shared metadata")
				}
			} else if got != "" {
				t.Fatal("unavailable content still offered")
			}
		})
	}
}

func TestClipActionFailureReasons(t *testing.T) {
	h, l := clipFixture(t)
	e := &Engine{clip: h}
	want := func(err error, key string) {
		t.Helper()
		if err == nil || err.Error() != i18n.Wire(key) {
			t.Errorf("got %v, want %s", err, key)
		}
	}
	want(e.ClipAction(l.pin, "pull", ""), "sync.disconnected")
	l.activeUntil = 999999
	h.grants[l.pin] = cs.ReadText
	want(e.ClipAction(l.pin, "push", ""), "sync.allowDirect")
	slot := cs.NewSlot(cs.Key{Epoch: l.remoteEpoch, Seq: 2}, cs.Text|cs.Private, h.now(), []byte("sample"))
	offer := slot.Offer(cs.Direct, 2, h.now(), false)
	h.prompt(cs.Candidate{Pin: l.pin, Frame: offer, Born: h.now() - cs.DirectRetention})
	want(e.ClipAction(l.pin, "pull", h.pending[l.pin].token), "sync.expired")
	h.prompt(cs.Candidate{Pin: l.pin, Frame: offer, Born: h.now()})
	want(e.ClipAction(l.pin, "pull", "old"), "sync.expired")
	if h.pending[l.pin].token == "" || len(l.out) != 0 {
		t.Fatal("stale prompt fetched or dismissed another offer")
	}

	miss := func(token string, op byte) error {
		t.Helper()
		result := make(chan error, 1)
		go func() { result <- e.ClipAction(l.pin, "pull", token) }()
		select {
		case request := <-l.out:
			if request.Op != op {
				t.Fatal("unexpected request", request.Op)
			}
			h.handle(l, cs.Frame{Op: cs.Miss, ID: request.ID})
			return <-result
		case err := <-result:
			t.Fatal("no request", err)
		case <-time.After(time.Second):
			t.Fatal("no request")
		}
		return nil
	}
	l.remote = 0
	want(miss(h.pending[l.pin].token, cs.Fetch), "sync.noCopy")
	l.remote = cs.ShareText
	want(miss("", cs.Manual), "sync.noCopy")
	l.remote = cs.ShareImage
	want(e.ClipAction(l.pin, "pull", ""), "sync.noShare")
	if len(l.out) != 0 {
		t.Fatal("requested content without matching permissions")
	}
}

func TestClipSyncDirectOnly(t *testing.T) {
	h := newClipHub(t.Context())
	h.configure("phone", cs.DirectSend, false)
	g := h.grants["phone"]
	if !g.Enabled() || g.Advertised() != 0 || h.watchCancel != nil || g.Reads(cs.Text) || g.Shares(cs.Text) {
		t.Fatal("direct mode must not start capture or enable other permissions")
	}
	h.configure("phone", 0, false)
	if h.grants["phone"].Enabled() {
		t.Fatal("failed to revoke direct mode")
	}
}

func TestClipActionPushChecksBeforeAndAfterRead(t *testing.T) {
	h, l := clipFixture(t)
	e := &Engine{clip: h}
	push := func(key string) {
		t.Helper()
		if err := e.ClipAction(l.pin, "push", ""); err == nil || err.Error() != i18n.Wire(key) {
			t.Errorf("got %v, want %s", err, key)
		}
		if l.directed.Seq != 0 || len(l.out) != 0 {
			t.Fatal("failed push exposed a copy")
		}
	}
	h.read = func(context.Context) clipEvent {
		t.Error("read clipboard with no eligible receiver")
		return clipEvent{}
	}
	push("sync.disconnected")
	l.activeUntil = 999999
	l.remote = cs.ShareText
	push("sync.noReceiver")
	l.remote = cs.ReadText
	var ev clipEvent
	h.read = func(context.Context) clipEvent { return ev }
	push("sync.unreadable")
	ev = clipEvent{format: cs.Text, body: make([]byte, cs.Limit+1)}
	push("sync.tooLarge")
	l.remote = cs.ReadImage
	ev.body = []byte("example")
	push("sync.receiveText")
	l.remote = cs.ReadText
	ev = clipEvent{format: cs.Image, body: []byte("\x89PNG\r\n\x1a\n")}
	push("sync.receiveImage")
	h.read = func(context.Context) clipEvent {
		h.Lock()
		defer h.Unlock()
		h.grants[l.pin] &^= cs.DirectSend
		return clipEvent{format: cs.Text, body: []byte("example")}
	}
	push("sync.allowDirect")
}

func TestClipActionPushReceipt(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h, l := clipFixture(t)
		e := &Engine{clip: h}
		l.activeUntil = 999999
		h.read = func(context.Context) clipEvent { return clipEvent{format: cs.Text, body: []byte("example")} }
		res := make(chan error, 1)
		go func() { res <- e.ClipAction(l.pin, "push", "") }()
		offer := <-l.out
		if offer.Op != cs.Direct || len(offer.Body) != 0 || offer.Format != cs.Text|cs.Private {
			t.Fatal("expected a private offer without data")
		}
		h.handle(l, cs.Frame{Op: cs.Ack, ID: offer.ID + 1})
		if len(res) != 0 || l.result == nil {
			t.Fatal("wrong receipt accepted")
		}
		h.handle(l, cs.Frame{Op: cs.Ack, ID: offer.ID})
		must(t, <-res)
		go func() { res <- e.ClipAction(l.pin, "push", "") }()
		<-l.out
		if err := <-res; err == nil || err.Error() != i18n.Wire("sync.timeout") || l.result != nil || len(l.out) != 0 {
			t.Fatal("missing receipt was not reported or triggered an automatic retry", err)
		}
	})
}
func TestClipSyncDirectIsPrivate(t *testing.T) {
	h, l := clipFixture(t)
	h.publish(cs.Text, []byte("public"), h.now())
	l.activeUntil = 999999
	l.directed = cs.NewSlot(cs.Key{Epoch: h.epoch, Seq: 9}, cs.Text|cs.Private, h.now(), []byte("only phone"))
	h.handle(l, cs.Frame{Op: cs.Manual, ID: 3})
	if f := <-l.out; f.Meta != h.slot.Meta || len(f.Body) > 0 {
		t.Fatal("direct offer leaked into public slot")
	}
	other := &clipLink{pin: "other", remoteEpoch: 10, activeUntil: 999999, remote: cs.ReadText, out: make(chan cs.Frame, 1)}
	h.links[other.pin] = other
	h.grants[other.pin] = cs.ShareText
	req := cs.Frame{Op: cs.Fetch, Meta: l.directed.Meta, ID: 2}
	h.handle(other, req)
	if (<-other.out).Op != cs.Miss {
		t.Fatal("direct offer leaked to another peer")
	}
	h.handle(l, req)
	if string((<-l.out).Body) != "only phone" {
		t.Fatal("target could not fetch")
	}
	h.handle(other, cs.Frame{Op: cs.Manual, ID: 1})
	if (<-other.out).Op != cs.Miss {
		t.Fatal("grant exposed pre-consent content")
	}
}

func TestClipSyncRetryBudget(t *testing.T) {
	var retry clipRetry
	now := time.Now()
	check := func(established bool, duration, want time.Duration) {
		t.Helper()
		retry.finish(now, now.Add(duration), established)
		if got := retry.next.Sub(now.Add(duration)); got != want {
			t.Fatalf("retry delay = %v, want %v", got, want)
		}
		now = retry.next
	}
	check(false, 0, 30*time.Second)
	check(true, time.Second, time.Second)
	check(false, 0, 2*time.Second)
	check(true, time.Second, 4*time.Second)
	check(false, 0, 8*time.Second)
	check(false, 0, 30*time.Second)
	check(true, time.Second, 29*time.Second)
	check(true, time.Minute, time.Second)
}

func TestClipSyncRestartedWatcherLosesRoute(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := device{Pin: "fixture", Computer: true, ClipSync: uint8(cs.ReadText)}
		e, c := nearbyFixture(t.Context(), &desktop{}, p)
		defer e.Close()
		e.clip = newClipHub(e.ctx)
		// A replacement watcher inherits the controller's last published presence.
		c.state.Online = true
		e.wg.Go(func() { e.watchLink(c.ctx, c, false) })
		synctest.Wait()
		if c.state.Online || len(e.clip.changed) == 0 {
			t.Fatal("loss of a previously published LAN route did not wake clipboard management")
		}
	})
}

func TestClipSyncRetryAfterGrantChange(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := device{Pin: fingerprint([]byte("fixture")), Name: "Fixture", Computer: true, Policy: "tail", TailIP: "100.64.0.7", ClipSync: uint8(cs.ReadText)}
		var attempts atomic.Int32
		d := &desktop{dir: t.TempDir(), dialTail: func(context.Context, device) (*channel, error) {
			attempts.Add(1)
			return nil, io.EOF
		}}
		must(t, d.save(p))
		e, c := nearbyFixture(t.Context(), d, p)
		defer e.Close()
		c.state.TailPeer = p.TailIP
		e.clip = newClipHub(e.ctx)
		e.clip.watchClip = func(ctx context.Context, _ byte, _ func(clipEvent)) { <-ctx.Done() }
		e.wg.Go(e.clipConnections)
		grant := func(g cs.Grant) {
			e.mu.Lock()
			c.phone.ClipSync = uint8(g)
			e.clip.configure(p.Pin, g, false)
			e.mu.Unlock()
			synctest.Wait()
		}
		grant(cs.ReadText)
		time.Sleep(29 * time.Second)
		grant(cs.ReadText)
		if attempts.Load() != 1 {
			t.Fatal("spurious wake bypassed backoff")
		}
		time.Sleep(time.Second)
		synctest.Wait()
		if attempts.Load() != 2 {
			t.Fatal("ordinary failure stopped automatic retry")
		}
		grant(cs.ReadText | cs.ReadImage)
		if attempts.Load() != 3 {
			t.Fatal("new grant waited for the old retry deadline")
		}
		setRoute := func(ip string, asleep bool) {
			e.mu.Lock()
			c.state.TailPeer, c.state.Sleeping = ip, asleep
			e.clip.routeChanged(c)
			e.mu.Unlock()
			synctest.Wait()
		}
		setRoute("", false)
		time.Sleep(time.Hour)
		setRoute(p.TailIP, true)
		time.Sleep(time.Hour)
		if attempts.Load() != 3 {
			t.Fatal("retried while offline or asleep")
		}
		setRoute(p.TailIP, false)
		if attempts.Load() != 4 {
			t.Fatal("missing immediate retry on wake")
		}
		grant(0)
		time.Sleep(time.Hour)
		if attempts.Load() != 4 {
			t.Fatal("retried after revocation")
		}
	})
}

func TestClipSyncQuickReconnectAfterEstablishedChannelDrops(t *testing.T) {
	ip := manualTestIP(t)
	listener, err := net.ListenTCP("tcp", &net.TCPAddr{IP: net.ParseIP(ip)})
	must(t, err)
	defer listener.Close()
	d, err := loadDesktop(t.TempDir())
	must(t, err)
	cert, _, err := generate()
	must(t, err)
	p := device{Pin: fingerprint(cert.Certificate[0]), Name: "Fixture", IP: ip, Port: listener.Addr().(*net.TCPAddr).Port, ClipSync: uint8(cs.ReadText)}
	must(t, d.save(p))
	e, c := nearbyFixture(t.Context(), d, p)
	defer e.Close()
	c.state.Online = true
	e.clip = newClipHub(e.ctx)
	e.clip.grants[p.Pin] = cs.ReadText
	e.wg.Go(e.clipConnections)
	e.clip.changed <- struct{}{}
	accept := func() *tls.Conn {
		t.Helper()
		must(t, listener.SetDeadline(time.Now().Add(4*time.Second)))
		raw, err := listener.AcceptTCP()
		must(t, err)
		t.Cleanup(func() { raw.Close() })
		must(t, raw.SetDeadline(time.Now().Add(3*time.Second)))
		conn := tls.Server(raw, &tls.Config{Certificates: []tls.Certificate{cert}, NextProtos: []string{linkALPN}, ClientAuth: tls.RequireAnyClientCert})
		if !testOpen(conn, cs.Channel, capClip) {
			t.Fatal("not a clipboard channel")
		}
		state, err := cs.Read(conn)
		must(t, err)
		if state.Op != cs.State {
			t.Fatal("missing local permissions")
		}
		must(t, (cs.Frame{Op: cs.State, Meta: cs.Meta{Format: byte(cs.ShareText) | cs.Active, Key: cs.Key{Epoch: 1}}}).Write(conn))
		probe, err := cs.Read(conn)
		must(t, err)
		if probe.Op != cs.Probe {
			t.Fatal("missing probe after permission exchange")
		}
		return conn
	}
	first := accept()
	start := time.Now()
	first.Close()
	second := accept()
	if time.Since(start) < time.Second {
		t.Fatal("clipboard redialed without backoff")
	}
	second.Close()
}

func TestClipSyncDesktopFanOut(t *testing.T) {
	ctx, stop := context.WithTimeout(t.Context(), 5*time.Second)
	defer stop()
	producer := newClipHub(ctx)
	producer.grants["one"], producer.grants["two"] = cs.ShareText, cs.ShareText
	payload := bytes.Repeat([]byte("x"), cs.Inline+1)
	producer.publish(cs.Text, payload, producer.now())

	results := make(chan error, 2)
	writes := make(chan string, 2)
	for _, pin := range []string{"one", "two"} {
		receiver := newClipHub(ctx)
		receiver.grants["desktop"] = cs.ReadText | cs.Auto
		receiver.version = 100
		receiver.write = func(_ context.Context, format byte, body []byte, version uint64) error {
			if format != cs.Text || version != 100 || !bytes.Equal(body, payload) {
				return errors.New("wrong clipboard commit")
			}
			writes <- pin
			return nil
		}
		a, b := net.Pipe()
		t.Cleanup(func() { a.Close(); b.Close() })
		go producer.serve(ctx, a, pin, false, false)
		go receiver.serve(ctx, b, "desktop", false, false)
		go func() {
			for {
				token := receiver.noticeToken("desktop")
				if token != "" {
					e := &Engine{clip: receiver}
					results <- e.ClipAction("desktop", "pull", token)
					return
				}
				select {
				case <-ctx.Done():
					return
				case <-time.After(5 * time.Millisecond):
				}
			}
		}()
	}
	for range 2 {
		select {
		case err := <-results:
			must(t, err)
		case <-ctx.Done():
			t.Fatal("missing offer or fetch")
		}
	}
	if len(writes) != 2 || <-writes == <-writes {
		t.Fatal("expected one commit on each receiver")
	}
}

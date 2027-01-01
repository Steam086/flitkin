package core

import (
	"bytes"
	"context"
	"image"
	"image/png"
	"testing"

	cs "flitkin/internal/clipsync"
	"flitkin/internal/i18n"
)

func TestClipSyncFetchLifetime(t *testing.T) {
	for _, mode := range []string{"shared", "direct", "manual"} {
		for _, arrival := range []struct {
			name   string
			offset int64
		}{{"before", -1}, {"at", 0}, {"after poll", 200}} {
			t.Run(mode+"/"+arrival.name, func(t *testing.T) {
				h, l := clipFixture(t)
				now := h.now()
				h.now = func() int64 { return now }
				l.activeUntil = now + cs.Retention + cs.Lease
				writes := 0
				h.write = func(context.Context, byte, []byte, uint64) error { writes++; return nil }
				kind := cs.Text
				if mode == "direct" {
					kind |= cs.Private
					shared := cs.NewSlot(cs.Key{Epoch: 7, Seq: 1}, cs.Text, now, []byte("shared"))
					h.prompt(cs.Candidate{Pin: l.pin, Frame: shared.Offer(cs.Notify, 0, now, false), Born: now})
				}
				slot := cs.NewSlot(cs.Key{Epoch: 7, Seq: 2}, kind, now, []byte("copy"))
				if mode != "manual" {
					op := cs.Notify
					if mode == "direct" {
						op = cs.Direct
					}
					h.prompt(cs.Candidate{Pin: l.pin, Frame: slot.Offer(op, 0, now, false), Born: now})
				}
				now = slot.Born + slot.Lifetime() - 1000
				token := h.pending[l.pin].token
				done := make(chan error, 1)
				go func() { done <- (&Engine{clip: h}).ClipAction(l.pin, "pull", token) }()
				req := <-l.out
				if mode == "manual" {
					if req.Op != cs.Manual {
						t.Fatal("missing manual request")
					}
					h.handle(l, slot.Offer(cs.Selected, req.ID, now, false))
					req = <-l.out
				}
				if req.Op != cs.Fetch || req.Meta != slot.Meta {
					t.Fatal("unexpected fetch")
				}
				reply := slot.Offer(cs.Data, req.ID, now+100, false)
				now = slot.Born + slot.Lifetime() + arrival.offset
				if arrival.offset > 0 {
					h.notice(l.pin)
				}
				h.handle(l, reply)
				err := <-done
				if arrival.offset < 0 {
					if err != nil || writes != 1 || h.applied != slot.Meta {
						t.Fatal("valid copy lost", err)
					}
				} else if err == nil || err.Error() != i18n.Wire("sync.expired") || writes != 0 || h.applied.Seq != 0 {
					t.Fatalf("late delivery: writes=%d err=%v", writes, err)
				}
				if n := h.pending[l.pin]; mode == "direct" && n.Seq != 1 || mode != "direct" && n.token != "" {
					t.Fatal("incorrect pending offer")
				}
			})
		}
	}
}

func TestClipSyncExpiryBeforeImageWrite(t *testing.T) {
	h, l := clipFixture(t)
	h.grants[l.pin] |= cs.ReadImage
	l.remote |= cs.ShareImage
	l.activeUntil = 999999
	var buf bytes.Buffer
	must(t, png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 2, 2))))
	slot := cs.NewSlot(cs.Key{Epoch: 7, Seq: 1}, cs.Image, h.now(), buf.Bytes())
	done := make(chan error, 1)
	l.result, l.version = done, h.version
	h.fetch(l, cs.Candidate{Pin: l.pin, Frame: slot.Offer(cs.Selected, 0, h.now(), false), Born: slot.Born})
	req := <-l.out
	until := slot.Born + slot.Lifetime()
	now := until - 1
	h.now = func() int64 {
		current := now
		now++
		return current
	}
	h.write = func(context.Context, byte, []byte, uint64) error {
		t.Fatal("expired PNG reached clipboard")
		return nil
	}
	h.handle(l, slot.Offer(cs.Data, req.ID, until-1, false))
	if err := <-done; err == nil || err.Error() != i18n.Wire("sync.expired") {
		t.Fatal("missing expiration error", err)
	}
}

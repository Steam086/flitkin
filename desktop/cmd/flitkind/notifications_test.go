//go:build darwin || windows || linux

package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"flitkin/internal/api"
)

type noticeEvents struct {
	arrival func(api.InboxNotice)
	offer   func(context.Context)
	pair    func(api.TailPairRequest)
}

func (e *noticeEvents) OnArrival(f func(api.InboxNotice))             { e.arrival = f }
func (e *noticeEvents) OnOffer(f func(context.Context))               { e.offer = f }
func (e *noticeEvents) OnTailPairRequest(f func(api.TailPairRequest)) { e.pair = f }

func TestNotificationDelivery(t *testing.T) {
	dir := t.TempDir()
	var events noticeEvents
	var sent []systemNotice
	watchNotices(dir, &events, func(n systemNotice) { sent = append(sent, n) })
	change := func(prefs string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, "ui-prefs.json"), []byte(prefs), 0600); err != nil {
			t.Fatal(err)
		}
	}
	until := time.Now().Add(time.Minute)
	wait, cancel := context.WithDeadline(t.Context(), until)
	defer cancel()
	req := api.TailPairRequest{PeerNode: "private-tablet", Code: "012345", Until: until}
	trigger := func() {
		sent = nil
		events.arrival(api.InboxNotice{Saved: 2, Count: 3, Problem: "private error"})
		events.offer(wait)
		events.pair(req)
	}
	trigger()
	if desktopBusNotifications && len(sent) != 0 || !desktopBusNotifications && len(sent) != 3 {
		t.Fatal("wrong default notification policy", sent)
	}
	change(`{"linuxNotifications":true,"muteArrivals":true}`)
	trigger()
	if len(sent) != 2 || sent[0].OfferUntil != until.Unix() || sent[1].OfferUntil != until.Unix() {
		t.Fatal("expected only the two active prompts", sent)
	}
	if desktopBusNotifications && (strings.Contains(sent[1].Body, req.Code) || strings.Contains(sent[1].Body, req.PeerNode)) {
		t.Fatal("desktop bus notification exposed pairing details")
	}
	change(`{"linuxNotifications":true,"muteOffers":true}`)
	trigger()
	if len(sent) != 1 || sent[0].OfferUntil != 0 || strings.Contains(sent[0].Body, "private") {
		t.Fatal("expected only the receipt summary", sent)
	}
	change(`{"linuxNotifications":true}`)
	cancel()
	req.Until = time.Now().Add(-time.Second)
	trigger()
	if len(sent) != 1 || sent[0].OfferUntil != 0 {
		t.Fatal("posted a resolved or expired prompt")
	}
	change(`{"linuxNotifications":`)
	trigger()
	if len(sent) != 0 {
		t.Fatal("posted after a preference read failure")
	}
}

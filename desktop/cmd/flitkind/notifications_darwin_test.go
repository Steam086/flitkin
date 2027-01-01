package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"flitkin/internal/api"
	"flitkin/internal/i18n"
)

func TestNotificationPosterRecoversFromStalledHelper(t *testing.T) {
	dir := t.TempDir()
	agent := filepath.Join(dir, "helper")
	script := `#!/bin/bash
if [ ! -f "$0.started" ]; then
    IFS= read -r warmup
    echo ready > "$0.ready"
    IFS= read -r -n 1 byte
    echo first > "$0.started"
    exec /bin/sleep 30
fi
while IFS= read -r line; do echo "$line" >> "$0.received"; done
`
	if err := os.WriteFile(agent, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	post := notificationPoster(ctx, agent, 600*time.Millisecond)
	waitFor := func(suffix string) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			if _, err := os.Stat(agent + suffix); err == nil {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("helper did not reach %s", suffix)
	}
	post(systemNotice{Title: "warmup"})
	waitFor(".ready")
	sent := make(chan struct{})
	go func() {
		defer close(sent)
		post(systemNotice{Body: strings.Repeat("a", 1<<20)})
	}()
	select {
	case <-sent:
	case <-time.After(2 * time.Second):
		t.Fatal("blocked behind a stalled helper")
	}
	waitFor(".started")
	post(systemNotice{Title: "expired", OfferUntil: time.Now().Add(-time.Minute).Unix()})
	for range 100 {
		post(systemNotice{Title: "incoming"})
	}
	post(systemNotice{Title: "approval", OfferUntil: time.Now().Add(time.Minute).Unix()})
	post(systemNotice{Title: "latest"})
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		data, _ := os.ReadFile(agent + ".received")
		if strings.Contains(string(data), "approval") && strings.Contains(string(data), "latest") {
			if strings.Contains(string(data), "expired") || strings.Count(string(data), "incoming") > 8 {
				t.Fatal("expired or excess notifications delivered")
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("helper did not recover")
}

func TestArrivalNotice(t *testing.T) {
	for _, tc := range []struct {
		name string
		size int64
		copy bool
	}{
		{"photo.PNG", 10, true}, {"note.txt", 10, true}, {"book.pdf", 10, false}, {"large.txt", 1<<20 + 1, false}, {"empty.txt", 0, false},
	} {
		path := filepath.Join(t.TempDir(), tc.name)
		if err := os.WriteFile(path, nil, 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Truncate(path, tc.size); err != nil {
			t.Fatal(err)
		}
		file := api.Transfer{Direction: api.Received, Status: api.Confirmed, ID: "001.json", BatchID: "private-batch", Path: path, Name: tc.name, Size: tc.size, Peer: "private-peer"}
		n := api.InboxNotice{ID: file.BatchID, Peer: file.Peer, Saved: 1, Count: 1, Samples: []api.Transfer{file}}
		m := arrivalNotice(i18n.English, n)
		if m.Target == "" || (m.Copy == "Copy") != tc.copy {
			t.Fatal(tc.name, m)
		}
		data, err := json.Marshal(m)
		if err != nil || strings.Contains(string(data), "private-") || strings.Contains(string(data), file.Name) {
			t.Fatal("private payload", string(data))
		}
		n.Saved, n.Count = 2, 2
		if batch := arrivalNotice(i18n.English, n); batch.Target != "" || batch.Copy != "" {
			t.Fatal("batch acted on one sample")
		}
		n.Saved, n.Problem = 0, "private failure"
		if partial := arrivalNotice(i18n.English, n); partial.Target != "" || partial.Copy != "" || strings.Contains(partial.Body, "private") {
			t.Fatal("failed transfer has action or exposed details")
		}
	}
}

package share

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"flitkin/internal/diag"
)

type shareRecord struct {
	Event, Status, Reason       string
	Task, HTTPStatus, Completed int
}

func shareLog(t *testing.T, run func()) []shareRecord {
	t.Helper()
	dir := t.TempDir()
	diag.Run(dir, diag.Service, func() int { run(); return 0 })
	data, err := os.ReadFile(filepath.Join(dir, "Diagnostics-v1", "service-0.jsonl"))
	must(t, err)
	for _, secret := range []string{"private.txt", "127.0.0.1", "/s/", "/d/", "private-query"} {
		if strings.Contains(string(data), secret) {
			t.Fatal("leaked share request")
		}
	}
	var rows []shareRecord
	for line := range strings.Lines(string(data)) {
		var r shareRecord
		must(t, json.Unmarshal([]byte(line), &r))
		if r.Event == "share.session" || r.Event == "share.request" {
			rows = append(rows, r)
		}
	}
	return rows
}

func TestShareDiagnosticOutcome(t *testing.T) {
	for _, tc := range []struct{ reason, status string }{
		{"expired", "expired"}, {"no_progress", "failed"}, {"stopped", "cancelled"}, {"cancelled", "cancelled"}, {"completed", "ok"},
	} {
		t.Run(tc.reason, func(t *testing.T) {
			rows := shareLog(t, func() {
				s := testShare(t, false, "private.txt")
				if tc.reason == "no_progress" || tc.reason == "completed" {
					h, _ := requestShare(t, "POST", s.link(), "", 303)
					if tc.reason == "completed" {
						requestShare(t, "GET", "http://"+s.host+h.Get("Location"), "", 200)
					}
				}
				switch tc.reason {
				case "stopped":
					s.Close()
				case "cancelled":
					s.server.Close()
				case "expired", "no_progress":
					s.mu.Lock()
					s.expireLocked(s.status.until.Add(time.Second))
					s.mu.Unlock()
					s.server.Close()
				}
				waitClosed(t, s)
				s.Close()
			})
			if len(rows) != 2 || rows[0].Status != "begin" || rows[0].Task == 0 || rows[0].Task != rows[1].Task || rows[1].Status != tc.status || rows[1].Reason != tc.reason || (rows[1].Completed == 1) != (tc.status == "ok") {
				t.Fatalf("incorrect share outcome: %+v", rows)
			}
		})
	}
}

func TestShareDiagnosticRequest(t *testing.T) {
	rows := shareLog(t, func() {
		s := testShare(t, true, "private.txt")
		s.server.ErrorLog.Print("http: panic serving 127.0.0.1: private-query")
		for range 20 {
			requestShare(t, "GET", s.link()+"?private-query", "", 404)
		}
		requestShare(t, "PUT", s.link(), "", 403)
		req := httptest.NewRequest("POST", s.link(), nil)
		req.RemoteAddr = "127.0.0.1:1200"
		w := httptest.NewRecorder()
		done := make(chan struct{})
		go func() { defer close(done); s.ServeHTTP(w, req) }()
		for deadline := time.Now().Add(time.Second); s.snapshot().answer == nil; {
			if time.Now().After(deadline) {
				t.Fatal("no approval")
			}
			time.Sleep(time.Millisecond)
		}
		s.approve(s.snapshot(), false)
		<-done
		if w.Code != 409 || s.snapshot().result != "" {
			t.Fatal("denial must not close a retryable share")
		}
		s.mu.Lock()
		s.status.peer = "127.0.0.1"
		s.mu.Unlock()
		requestShare(t, "GET", s.link(), "", 410)
		requestShare(t, "GET", "http://"+s.host+s.session+"0", "200-", 416)
		s.Close()
		waitClosed(t, s)
	})
	got := map[int]int{}
	for _, r := range rows {
		if r.Event != "share.request" {
			continue
		}
		if r.Task != rows[0].Task || r.Reason == "" || r.HTTPStatus == 0 && r.Reason != "handler_panic" || r.HTTPStatus == 409 && r.Reason != "declined" {
			t.Fatalf("missing request context: %+v", r)
		}
		got[r.HTTPStatus]++
	}
	for _, status := range []int{0, 403, 404, 409, 410, 416} {
		if got[status] < 1 || got[status] > 3 {
			t.Fatalf("missing or unbounded request logs: %+v", rows)
		}
	}
}

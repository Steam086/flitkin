package core

import (
	"encoding/json"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"flitkin/internal/api"
	"flitkin/internal/diag"
)

type oneShotRecord struct {
	Event, Status, Stage, Reason string
	Task, Completed              int
	Published                    bool
}

func oneShotLog(t *testing.T, run func()) []oneShotRecord {
	t.Helper()
	dir := t.TempDir()
	diag.Run(dir, diag.Service, func() int { run(); return 0 })
	data, err := os.ReadFile(filepath.Join(dir, "Diagnostics-v1", "service-0.jsonl"))
	must(t, err)
	for _, private := range []string{"private.txt", "127.0.0.1", "FKT1|", "note.txt", "private-data"} {
		if strings.Contains(string(data), private) {
			t.Fatal("leaked OneShot metadata")
		}
	}
	var rows []oneShotRecord
	for line := range strings.Lines(string(data)) {
		var row oneShotRecord
		must(t, json.Unmarshal([]byte(line), &row))
		if row.Event == string(diag.OneShotSend) || row.Event == string(diag.OneShotReceive) {
			rows = append(rows, row)
		}
	}
	return rows
}

func TestOneShotDiagnosticOutcome(t *testing.T) {
	for _, outcome := range []string{"ok", "denied", "cancelled", "expired"} {
		t.Run(outcome, func(t *testing.T) {
			rows := oneShotLog(t, func() {
				if outcome == "expired" {
					qr := formatOneShotQR(netip.MustParseAddrPort("127.0.0.1:41000"), nil, strings.Repeat("a", 64), [32]byte{}, time.Now().Add(-time.Minute))
					if _, err := startOneShotReceive(t.Context(), nil, api.OneShotReceiveRequest{QR: qr}); err == nil {
						t.Fatal("expired QR was accepted")
					}
					return
				}
				path := filepath.Join(t.TempDir(), "private.txt")
				must(t, os.WriteFile(path, []byte("private-data"), 0600))
				s, err := startOneShotSend(t.Context(), newTestDesktop(t), loopbackNet(), nil, api.OneShotSendRequest{Paths: []string{path}})
				must(t, err)
				defer s.Close()
				if outcome == "cancelled" {
					s.Close()
					return
				}
				st, _ := s.Status()
				r, err := startOneShotReceive(t.Context(), newTestDesktop(t), api.OneShotReceiveRequest{QR: st.QR})
				must(t, err)
				defer r.Close()
				offer := waitRecvStage(t, r, "offer")
				must(t, r.Approve(offer.Prompt, outcome == "ok"))
				waitRecvStage(t, r, "done")
				waitSendDone(t, s)
			})
			want := 2
			if outcome == "expired" || outcome == "cancelled" {
				want = 1
			}
			if len(rows) != want*2 {
				t.Fatalf("wrong number of task events: %+v", rows)
			}
			pending := map[int]string{}
			for _, r := range rows {
				if r.Status == "begin" {
					pending[r.Task] = r.Event
					continue
				}
				if r.Task == 0 || pending[r.Task] != r.Event || r.Status != outcome || r.Stage == "" || r.Reason == "" || (r.Completed == 1) != (outcome == "ok") {
					t.Fatalf("incorrect OneShot outcome: %+v", rows)
				}
				delete(pending, r.Task)
			}
			if len(pending) != 0 {
				t.Fatal("missing terminal event")
			}
		})
	}
}

func TestOneShotDiagnosticRejectedClaim(t *testing.T) {
	logs := oneShotLog(t, func() {
		path := filepath.Join(t.TempDir(), "private.txt")
		must(t, os.WriteFile(path, []byte("private-data"), 0600))
		s, err := startOneShotSend(t.Context(), newTestDesktop(t), loopbackNet(), nil, api.OneShotSendRequest{Paths: []string{path}})
		must(t, err)
		defer s.Close()
		st, _ := s.Status()
		q, err := parseOneShotQR(st.QR, time.Now())
		must(t, err)
		q.Token[0] ^= 1
		bad := formatOneShotQR(q.Endpoints[0], nil, q.Pin, q.Token, q.Expires)
		r, err := startOneShotReceive(t.Context(), newTestDesktop(t), api.OneShotReceiveRequest{QR: bad})
		must(t, err)
		defer r.Close()
		if got := waitRecvStage(t, r, "error"); got.Stage != "error" {
			t.Fatal("bad claim accepted")
		}
		if st, _ := s.Status(); st.Result != "" {
			t.Fatal("rejected claim ended sender")
		}
	})
	var rejected, warned, stopped bool
	for _, row := range logs {
		switch row.Event {
		case string(diag.OneShotSend):
			if row.Status == "warning" && row.Stage == "authenticate" && row.Reason == "auth_failed" {
				warned = true
			}
			if row.Status == "cancelled" {
				stopped = true
			}
		case string(diag.OneShotReceive):
			if row.Status == "failed" && row.Reason == "rejected" {
				rejected = true
			}
		}
	}
	if !rejected || !warned || !stopped {
		t.Fatalf("wrong claim outcomes: %+v", logs)
	}
}

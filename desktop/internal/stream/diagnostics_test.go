package stream

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"flitkin/internal/diag"
)

type streamRecord struct {
	Event, Status, Stage, Reason string
	HTTPStatus, Task, Retries    int
}

func streamLog(t *testing.T, run func() string) []streamRecord {
	t.Helper()
	dir := t.TempDir()
	var token string
	diag.Run(dir, diag.Service, func() int { token = run(); return 0 })
	data, err := os.ReadFile(filepath.Join(dir, "Diagnostics-v1", "service-0.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{token, "private movie", "127.0.0.1", "private-route"} {
		if strings.Contains(string(data), secret) {
			t.Fatal("leaked media request")
		}
	}
	var rows []streamRecord
	for line := range strings.Lines(string(data)) {
		var r streamRecord
		if err := json.Unmarshal([]byte(line), &r); err != nil {
			t.Fatal(err)
		}
		if r.Task != 0 {
			rows = append(rows, r)
		}
	}
	return rows
}

func TestStreamDiagnosticInvalidFrame(t *testing.T) {
	rows := streamLog(t, func() string {
		s, start, done := startSession(t, 100, func(context.Context) (net.Conn, string, error) {
			c, peer := net.Pipe()
			go func() { defer peer.Close(); io.CopyN(io.Discard, peer, 12); peer.Write([]byte{0, 0, 0, 0}) }()
			return c, "private-route", nil
		})
		for range 10 {
			request(t, "GET", start.URL, "Range", "bytes=100-")
		}
		for range cap(s.slots) {
			s.slots <- struct{}{}
		}
		request(t, "GET", start.URL)
		for range cap(s.slots) {
			<-s.slots
		}
		r := httptest.NewRequest("GET", s.path, nil)
		r.RemoteAddr, r.Host = "127.0.0.1:1234", s.host
		s.ServeHTTP(httptest.NewRecorder(), r)
		<-done
		return strings.Split(s.path, "/")[1]
	})
	if len(rows) < 5 || rows[0].Status != "begin" || rows[len(rows)-1].Status != "failed" || rows[len(rows)-1].Reason != "invalid_frame" {
		t.Fatalf("incorrect stream lifecycle: %+v", rows)
	}
	counts := map[int]int{}
	for _, r := range rows[1:] {
		if r.Task != rows[0].Task || r.Reason == "" {
			t.Fatalf("unclassified stream event: %+v", r)
		}
		counts[r.HTTPStatus]++
	}
	if counts[416] < 1 || counts[416] > 3 || counts[503] != 1 || counts[502] != 1 {
		t.Fatalf("wrong stream requests: %+v", rows)
	}
}

type brokenPlayer struct {
	*httptest.ResponseRecorder
	short bool
}

func (w brokenPlayer) Write(b []byte) (int, error) {
	if w.short {
		return len(b) - 1, nil
	}
	return len(b), nil
}
func (w brokenPlayer) FlushError() error { return io.ErrClosedPipe }

func TestStreamDiagnosticReconnectAndPlayer(t *testing.T) {
	rows := streamLog(t, func() string {
		first := true
		s, start, done := startSession(t, 100, func(context.Context) (net.Conn, string, error) {
			if first {
				first = false
				return nil, "", io.ErrUnexpectedEOF
			}
			c, peer := net.Pipe()
			go sendBlocks(t, peer, 100, nil)
			return c, "private-route", nil
		})
		for _, short := range []bool{true, false} {
			r := httptest.NewRequest("GET", s.path, nil)
			r.RemoteAddr, r.Host = "127.0.0.1:1234", s.host
			s.ServeHTTP(brokenPlayer{httptest.NewRecorder(), short}, r)
		}
		for range 10 {
			request(t, "GET", start.URL, "Range", "bytes=1-2")
		}
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		r := httptest.NewRequestWithContext(ctx, "GET", s.path, nil)
		r.RemoteAddr, r.Host = "127.0.0.1:1234", s.host
		s.ServeHTTP(httptest.NewRecorder(), r)
		s.Stop()
		<-done
		return strings.Split(s.path, "/")[1]
	})
	if len(rows) != 6 || rows[0].Status != "begin" || rows[len(rows)-1].Status != "cancelled" || rows[len(rows)-1].Retries != 1 {
		t.Fatalf("wrong stream diagnostics: %+v", rows)
	}
	seen := map[string]bool{}
	for _, r := range rows {
		seen[r.Reason] = true
	}
	if !seen["write_failed"] || !seen["flush_failed"] || !seen["retry"] || !seen["reconnected"] {
		t.Fatalf("missing stream failure: %+v", rows)
	}
}

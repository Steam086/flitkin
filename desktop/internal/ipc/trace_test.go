package ipc

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"flitkin/internal/api"
	"flitkin/internal/diag"
)

type tracedSubmission struct{ fixture }

func (tracedSubmission) SubmitBatch(pin string, b api.Batch) (string, error) {
	diag.BeginContext(diag.WithTrace(context.Background(), b.DiagnosticTrace), diag.Send, 1, 0).End(os.ErrPermission)
	return "example", nil
}
func TestSubmissionTraceReachesDetachedWorker(t *testing.T) {
	dir, err := os.MkdirTemp("", "trace-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	l, err := Listen(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	c, err := New(dir)
	if err != nil {
		t.Fatal(err)
	}
	diag.Run(dir, diag.Desktop, func() int {
		done := make(chan error, 1)
		go func() {
			l.SetDeadline(time.Now().Add(3 * time.Second))
			conn, e := l.Accept()
			if e == nil {
				l.serve(t.Context(), conn, tracedSubmission{})
			}
			done <- e
		}()
		_, err := c.SubmitBatch("privatePeer", api.Batch{Kind: api.Send, Files: []api.File{{Path: "privatePath"}}})
		if err != nil {
			t.Fatal(err)
		}
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		return 0
	})
	raw, err := os.ReadFile(filepath.Join(dir, "Diagnostics-v1", "desktop-0.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	traces := map[string]uint64{}
	dec := json.NewDecoder(bytes.NewReader(raw))
	for dec.More() {
		var row struct {
			Event string
			Trace uint64
		}
		if err := dec.Decode(&row); err != nil {
			t.Fatal(err)
		}
		traces[row.Event] = row.Trace
	}
	if traces["ipc.request"] == 0 || traces["ipc.request"] != traces["transfer.send"] || bytes.Contains(raw, []byte("private")) {
		t.Fatalf("unexpected diagnostic correlation: %v", traces)
	}
}

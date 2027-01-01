package ipc

import (
	"encoding/json"
	"net"
	"os"
	"testing"
	"time"

	"flitkin/internal/api"
)

func TestSubmissionOutcome(t *testing.T) {
	dir, err := os.MkdirTemp("", "ll-")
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
	files := []api.File{{Path: "/example/notes.txt"}}
	for _, op := range []string{"submit", "submit-batch"} {
		for _, tc := range []struct {
			name, reply, id, code string
		}{
			{"accepted", `{"ID":"example-job"}`, "example-job", ""},
			{"refused", `{"Error":"busy","ErrorCode":"TRANSFER_BUSY"}`, "", "TRANSFER_BUSY"},
			{"legacy refusal", `{"Error":"busy"}`, "", "REQUEST_FAILED"},
			{"closed", "", "", "SUBMISSION_UNKNOWN"},
			{"truncated", `{"ID":"example-job"`, "", "SUBMISSION_UNKNOWN"},
			{"missing ID", `{}`, "", "SUBMISSION_UNKNOWN"},
		} {
			t.Run(op+"/"+tc.name, func(t *testing.T) {
				type result struct {
					id  string
					err error
				}
				done := make(chan result, 1)
				go func() {
					var r result
					if op == "submit" {
						r.id, r.err = c.Submit("phone", files, true)
					} else {
						r.id, r.err = c.SubmitBatch("phone", api.Batch{Kind: api.Send, Files: files, Wait: true})
					}
					done <- r
				}()

				l.SetDeadline(time.Now().Add(2 * time.Second))
				conn, err := l.Accept()
				if err != nil {
					t.Fatal(err)
				}
				var q request
				err = json.NewDecoder(conn).Decode(&q)
				if err == nil && tc.reply != "" {
					_, err = conn.Write([]byte(tc.reply))
				}
				conn.Close()
				if err != nil || q.Op != op || q.Pin != "phone" {
					t.Fatalf("unexpected request %q, %q: %v", q.Op, q.Pin, err)
				}
				r := <-done
				if r.id != tc.id || (r.err == nil) != (tc.code == "") || r.err != nil && api.Code(r.err) != tc.code {
					t.Fatalf("got id %q, err %v (%s); want %q, %q", r.id, r.err, api.Code(r.err), tc.id, tc.code)
				}
			})
		}
	}
}

type capturedBatch struct {
	api.Service
	batch chan api.Batch
}

func (s capturedBatch) SubmitBatch(_ string, b api.Batch) (string, error) {
	s.batch <- b
	return "test", nil
}

func TestTracedSubmitConnectionMode(t *testing.T) {
	for _, wait := range []bool{false, true} {
		client, server := net.Pipe()
		defer client.Close()
		s := capturedBatch{batch: make(chan api.Batch, 1)}
		go new(Listener).serve(t.Context(), server, s)
		q := request{Op: "submit", Pin: "phone", Files: []api.File{{Path: "test.txt"}}, Trace: 13, Wait: wait}
		if err := json.NewEncoder(client).Encode(q); err != nil {
			t.Fatal(err)
		}
		var r response
		if err := json.NewDecoder(client).Decode(&r); err != nil || r.ID != "test" {
			t.Fatal("submission failed", err)
		}
		b := <-s.batch
		if b.Kind != api.Send || b.DiagnosticTrace != q.Trace || b.Wait != wait || b.QuickConnect == wait {
			t.Fatal("traced submission lost its connection mode", b)
		}
	}
}

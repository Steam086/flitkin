package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"flitkin/internal/api"
	"flitkin/internal/ipc"
)

type batchService struct {
	api.Service
	job    api.Job
	device api.Device
	data   []byte
	batch  api.Batch
	calls  int
}

func (s *batchService) Snapshot() (api.Snapshot, error) {
	return api.Snapshot{IPCVersion: 1, Capabilities: []string{"jobs", api.ComputerLAN}, Devices: []api.Device{s.device}}, nil
}

func (s *batchService) SubmitBatch(pin string, b api.Batch) (string, error) {
	data, err := os.ReadFile(b.Files[0].Path)
	s.data = data
	s.batch = b
	s.calls++
	return "id", err
}
func (s *batchService) Job(id string, off int) (api.Job, error) { return s.job, nil }

func TestSendInputs(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	d := t.TempDir()
	p := filepath.Join(d, "中 文.txt")
	if err := os.WriteFile(p, nil, 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		args  []string
		input string
	}{
		{[]string{"send", "phone", p, "--dry-run"}, ""},
		{[]string{"send", "phone", d, "--dry-run"}, ""},
		{[]string{"send", "phone", "--files-from", "-", "--null", "--dry-run"}, p + "\x00"},
		{[]string{"send", "phone", "-", "--name", "中文.txt", "--detach"}, "payload"},
	} {
		svc := &batchService{}
		c := command{ctx: t.Context(), Service: svc, flags: map[string]string{}, out: result{}, in: bytes.NewBufferString(tc.input), state: api.Snapshot{IPCVersion: 1, Capabilities: []string{"jobs"}, Devices: []api.Device{{Name: "phone", Pin: "abc"}}}}
		if err := c.parse(tc.args); err != nil {
			t.Fatal(err)
		}
		if err := c.jobs(); err != nil {
			t.Fatal(err)
		}
		if c.has("dry-run") {
			if c.out["count"] != 1 || svc.data != nil {
				t.Fatal(c.out)
			}
		} else if string(svc.data) != "payload" || c.out["status"] != "submitted" {
			t.Fatal(c.out)
		}
	}
}

func TestJobOutcomes(t *testing.T) {
	svc := &batchService{job: api.Job{ID: "abc", Count: 3, Manifest: make([]api.OfferedFile, 3)}}
	c := command{ctx: t.Context(), Service: svc, out: result{}, flags: map[string]string{"json": ""}}
	if err := c.inspect("abc", true, 1); api.Code(err) != "WAIT_TIMEOUT" || c.out["job_id"] != "abc" {
		t.Fatal(err)
	}
	svc.job.Done = true
	svc.job.ErrorCode, svc.job.Error = "RECEIPT_UNCERTAIN", "missing"
	svc.job.Results = []api.Transfer{{Status: api.Confirmed, Route: "Tailscale"}, {Status: api.Uncertain}}
	if err := c.inspect("abc", true, 0); api.Code(err) != "RECEIPT_UNCERTAIN" {
		t.Fatal(err)
	}
	rows := c.out["files"].([]result)
	if rows[0]["route"] != "tailscale" || rows[1]["status"] != api.Uncertain || rows[2]["status"] != "not_started" {
		t.Fatal(rows)
	}
}

func TestBlockedJobReadHonorsWait(t *testing.T) {
	dir, err := os.MkdirTemp("", "fk-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	listener, err := ipc.Listen(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	client, err := ipc.New(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ op, code string }{
		{"job", "WAIT_TIMEOUT"}, {"job", "WAIT_INTERRUPTED"}, {"snapshot", "WAIT_TIMEOUT"},
	} {
		t.Run(tc.op+"/"+tc.code, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			c := command{ctx: ctx, Service: client, out: result{}, flags: map[string]string{"json": ""}}
			done := make(chan error, 1)
			go func() {
				if tc.op == "snapshot" {
					c.args = []string{"job", "wait", "running"}
					c.flags["timeout"] = "250ms"
					done <- c.run()
					return
				}
				done <- c.inspect("running", true, 250*time.Millisecond)
			}()
			listener.SetDeadline(time.Now().Add(2 * time.Second))
			conn, err := listener.Accept()
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			var q struct{ Op, ID string }
			if err := json.NewDecoder(conn).Decode(&q); err != nil || q.Op != tc.op || tc.op == "job" && q.ID != "running" {
				t.Fatal("wrong query", err, q)
			}
			if tc.code == "WAIT_INTERRUPTED" {
				cancel()
			}
			select {
			case err := <-done:
				if api.Code(err) != tc.code || c.out["job_id"] != "running" {
					t.Fatal(err, c.out)
				}
			case <-time.After(time.Second):
				conn.Close()
				t.Fatal("wait blocked in job query", <-done)
			}
		})
	}
}

func TestInvalidSendLeavesInputUnread(t *testing.T) {
	for _, flags := range []string{"--timeout invalid", "--timeout 10s --dry-run", "--timeout 10s --detach", "--detach --dry-run"} {
		in := bytes.NewBufferString("payload")
		svc := &batchService{device: api.Device{Name: "phone", Pin: "abc"}}
		c := command{ctx: t.Context(), in: in, Service: svc, out: result{}, flags: map[string]string{}}
		if err := c.parse(strings.Fields("send phone - --name note.txt " + flags)); err != nil {
			t.Fatal(err)
		}
		if err := c.run(); api.Code(err) != "INVALID_ARGUMENT" || in.String() != "payload" {
			t.Errorf("%s consumed input or returned the wrong error: %v", flags, err)
		}
	}
}

func TestWaitInterruptPreservesJobID(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	svc := &batchService{job: api.Job{ID: "still-running"}}
	c := command{ctx: ctx, Service: svc, out: result{}, flags: map[string]string{"json": ""}}
	if err := c.inspect("still-running", true, 0); api.Code(err) != "WAIT_INTERRUPTED" || c.out["job_id"] != "still-running" {
		t.Fatal(err, c.out)
	}
}

func TestCLISendRecoveryPolicy(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.txt")
	if err := os.WriteFile(path, []byte("demo"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name        string
		device      api.Device
		flags       []string
		quick, wait bool
	}{
		{"lan", api.Device{}, nil, true, false},
		{"wait", api.Device{}, []string{"--wait-online"}, false, true},
		{"single", api.Device{}, []string{"--no-wait"}, false, false},
		{"conflict", api.Device{}, []string{"--wait-online", "--no-wait"}, false, false},
		{"computer", api.Device{Manual: true}, nil, false, false},
		{"temporary", api.Device{Expires: time.Now().Add(time.Hour).Unix()}, nil, false, false},
		{"tail", api.Device{Policy: "tail"}, nil, false, false},
		{"auto", api.Device{Policy: "auto"}, nil, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc := &batchService{device: tc.device}
			svc.device.Name, svc.device.Pin = "phone", "abc"
			c := command{ctx: t.Context(), Service: svc, flags: map[string]string{}, out: result{}}
			if err := c.parse(append([]string{"send", "phone", path, "--detach"}, tc.flags...)); err != nil {
				t.Fatal(err)
			}
			err := c.run()
			if tc.name == "conflict" {
				if api.Code(err) != "INVALID_ARGUMENT" || svc.calls != 0 {
					t.Fatal("submitted contradictory flags")
				}
				return
			}
			if err != nil || svc.calls != 1 || svc.batch.Wait != tc.wait || svc.batch.QuickConnect != tc.quick {
				t.Fatal(err, svc.calls, svc.batch)
			}
		})
	}
}

func TestCLIWaitingProgressAndReceipt(t *testing.T) {
	svc := &batchService{job: api.Job{ID: "id", Count: 1, Waiting: true, ConnectAttempts: 3, ConnectRemaining: 75, ConnectIssue: "not_found"}}
	var log bytes.Buffer
	c := command{ctx: t.Context(), Service: svc, flags: map[string]string{}, out: result{}, log: &log}
	if err := c.inspect("id", true, time.Millisecond); api.Code(err) != "WAIT_TIMEOUT" || c.out["status"] != "waiting" ||
		c.out["connect_attempts"] != 3 || c.out["remaining_seconds"] != 75 || c.out["connect_issue"] != "not_found" ||
		!strings.Contains(log.String(), "等待设备上线") || strings.Contains(log.String(), "0 B / 0 B") {
		t.Fatal(err, c.out, log.String())
	}
	svc.job = api.Job{ID: "id", Count: 1, Done: true, ConnectAttempts: 4, Manifest: []api.OfferedFile{{Name: "foo"}}, Results: []api.Transfer{{Status: api.Confirmed}}}
	if err := c.inspect("id", true, 0); err != nil || c.out["status"] != api.Confirmed || c.out["connect_attempts"] != 4 || c.out["remaining_seconds"] != nil || c.out["connect_issue"] != nil {
		t.Fatal(err, c.out)
	}
}

func TestPipedBatchConfirmation(t *testing.T) {
	s := &batchService{device: api.Device{Name: "desk", Pin: "abc"}}
	var input strings.Builder
	dir := t.TempDir()
	for i := range 50 {
		path := filepath.Join(dir, fmt.Sprintf("%d.txt", i))
		if err := os.WriteFile(path, []byte("test"), 0600); err != nil {
			t.Fatal(err)
		}
		input.WriteString(path + "\x00")
	}
	for _, tc := range []struct {
		flags, want string
		code, calls int
	}{
		{"--dry-run --yes", `"approval_required":true`, 0, 0},
		{"--detach", "APPROVAL_REQUIRED", 1, 0},
		{"--detach --yes", `"status":"submitted"`, 0, 1},
	} {
		args := strings.Fields("send desk --json --files-from - --null " + tc.flags)
		code, out, log := runTailCLI(t, s, args, input.String(), false)
		if code != tc.code || !strings.Contains(out, tc.want) || log != "" || s.calls != tc.calls {
			t.Fatal(code, out, log, s.calls)
		}
	}
}

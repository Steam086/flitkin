package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"flitkin/internal/api"
	"flitkin/internal/core"
	"flitkin/internal/ipc"
)

func TestHeadless(t *testing.T) {
	t.Setenv("DISPLAY", "")
	t.Setenv("WAYLAND_DISPLAY", "")
	if runtime.GOOS == "darwin" {
		t.Setenv("TMPDIR", "/private/tmp")
	}
	root := t.TempDir()
	for _, key := range []string{"HOME", "USERPROFILE", "XDG_CONFIG_HOME", "AppData"} {
		t.Setenv(key, root)
	}
	dir, err := ipc.ConfigDir()
	if err != nil || !strings.HasPrefix(dir, root+string(filepath.Separator)) {
		t.Fatal("non-isolated config path", err)
	}
	check := func(cmd string, exit int) string {
		t.Helper()
		var b bytes.Buffer
		n := Run(t.Context(), []string{cmd, "--json"}, nil, &b, &b, false)
		var v result
		if n != exit || json.Unmarshal(b.Bytes(), &v) != nil || v["schema_version"] != float64(1) {
			t.Fatalf("%s %d %s", cmd, n, b.String())
		}
		return b.String()
	}
	check("version", 0)
	check("--version", 0)
	check("--help", 0)
	check("--unknown-option", 2)
	for _, args := range [][]string{{"pair", "--help"}, {"help", "pair"}} {
		var text bytes.Buffer
		if Run(t.Context(), args, nil, &text, &text, false) != 0 || !strings.Contains(text.String(), "pair --nearby") || !strings.Contains(text.String(), "Ctrl+C") {
			t.Fatal("pairing help must work offline")
		}
	}
	if !strings.Contains(check("status", 1), "DAEMON_UNAVAILABLE") || !strings.Contains(check("devices", 1), "DAEMON_UNAVAILABLE") {
		t.Fatal("missing error")
	}
	ctx, stop := context.WithCancel(t.Context())
	l, err := ipc.Listen(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	e, err := core.Start(ctx, dir, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	done := make(chan error, 1)
	go func() { done <- l.Serve(ctx, e) }()
	defer func() { stop(); <-done }()
	if !strings.Contains(check("devices", 0), `"devices":[]`) {
		t.Fatal("empty device list must be an array")
	}
	check("status", 0)
	check("history", 0)
	for _, args := range [][]string{{"pair", "--nearby", "--json"}, {"pair", "--nearby", "--non-interactive"}} {
		var out, log bytes.Buffer
		if Run(t.Context(), args, nil, &out, &log, true) != 1 || !strings.Contains(out.String()+log.String(), "APPROVAL_REQUIRED") {
			t.Fatal("discovery requires an interactive terminal")
		}
		if MachineOutput(args) && (!json.Valid(out.Bytes()) || log.Len() != 0) {
			t.Fatal("interactive text in machine output")
		}
	}
	stats := check("stats", 0)
	if !strings.Contains(stats, `"directory_cache"`) || !strings.Contains(stats, `"metadata_cache_implemented":true`) || !strings.Contains(stats, `"process_slots"`) || !strings.Contains(stats, `"stream_limit":8`) || !strings.Contains(stats, `"fstatat_calls"`) || strings.Contains(stats, root) || strings.Contains(stats, "LocalPin") {
		t.Fatal("missing or unsafe stats")
	}
	var b bytes.Buffer
	if Run(t.Context(), []string{"stats"}, nil, &b, &b, false) != 0 || !strings.Contains(b.String(), "统一目录元数据缓存：目录") || !strings.Contains(b.String(), "进程扫描槽") || !strings.Contains(b.String(), "树流会话") || !strings.Contains(b.String(), "不适用") {
		t.Fatal("missing stats summary")
	}
	t.Log("\n" + b.String())
}

func TestResolution(t *testing.T) {
	c := command{out: result{}, state: api.Snapshot{Aliases: map[string]string{"one": "abc"}, Devices: []api.Device{{Pin: "abc", Name: "phone"}, {Pin: "abd", Name: "phone"}}}}
	for _, q := range []string{"phone", "ab"} {
		if _, err := c.device(q); api.Code(err) != "DEVICE_AMBIGUOUS" {
			t.Fatal(q)
		}
	}
	if d, err := c.device("one"); err != nil || d.Pin != "abc" {
		t.Fatal(d, err)
	}
	c.state.Devices = []api.Device{{Pin: "abd", Name: "one"}}
	if _, err := c.device("one"); err == nil {
		t.Fatal("alias retargeted")
	}
}

type legacy struct{ api.Service }

func (legacy) Snapshot() (api.Snapshot, error) {
	return api.Snapshot{Devices: []api.Device{{Name: "phone", Pin: "abc"}, {Name: "phone", Pin: "abd"}}}, nil
}
func (legacy) History() ([]api.Transfer, error) { return nil, nil }

func TestLegacyCommands(t *testing.T) {
	for _, args := range [][]string{{"history"}, {"devices"}, {"status"}, {"send", "phone", "file"}, {"remote", "mkdir", "phone:/x/y"}, {"folder", "grant", "abc", "/tmp", "--access", "drop"}} {
		c := command{ctx: t.Context(), Service: legacy{}, out: result{}, flags: map[string]string{}}
		if err := c.parse(args); err != nil {
			t.Fatal(err)
		}
		err := c.run()
		if len(args) == 1 && err != nil || len(args) > 1 && api.Code(err) != "UNSUPPORTED_CAPABILITY" {
			t.Fatal(args, err)
		}
	}
}

type ambiguous struct{ legacy }

func (ambiguous) Snapshot() (api.Snapshot, error) {
	s, _ := legacy{}.Snapshot()
	s.IPCVersion = 1
	s.Capabilities = []string{"jobs"}
	return s, nil
}
func TestAmbiguousSendStopsBeforeSubmission(t *testing.T) {
	c := command{ctx: t.Context(), Service: ambiguous{}, out: result{}, args: []string{"send", "phone", "file"}}
	if err := c.run(); api.Code(err) != "DEVICE_AMBIGUOUS" || len(c.out["candidates"].([]api.Device)) != 2 {
		t.Fatal(err, c.out)
	}
}

func TestStatsAvailableOperations(t *testing.T) {
	stats := api.ServerStats{Operations: map[string]api.OperationStats{
		"browse": {}, "name_tree": {}, "future_2": {}, "another": {}, "bad\nlabel": {},
	}}
	var out bytes.Buffer
	printStats(&out, stats)
	display := out.String()
	last := -1
	for _, label := range []string{"browse:", "name_tree:", "another:", "future_2:"} {
		at := strings.Index(display, label)
		if at <= last {
			t.Fatal("missing or unordered operation", label, display)
		}
		last = at
	}
	if strings.Contains(display, "sorted:") || strings.Contains(display, "bad\nlabel") {
		t.Fatal(display)
	}
}

func TestStatsLegacy(t *testing.T) {
	c := command{ctx: t.Context(), Service: legacy{}, out: result{}, args: []string{"stats"}}
	if err := c.run(); api.Code(err) != "UNSUPPORTED_CAPABILITY" || !strings.Contains(err.Error(), "flitkind") {
		t.Fatal(err)
	}
	c.flags = map[string]string{"reset": ""}
	if api.Code(c.run()) != "INVALID_ARGUMENT" {
		t.Fatal("reset accepted")
	}
}

package main

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"flitkin/internal/api"
	"flitkin/internal/i18n"
	"flitkin/internal/ipc"
)

func TestCLILanguageSelection(t *testing.T) {
	if runtime.GOOS == "darwin" {
		t.Setenv("TMPDIR", "/private/tmp")
	}
	bin := filepath.Join(t.TempDir(), "flitkinctl")
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	build := exec.Command("go", "build", "-o", bin, ".")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build flitkinctl: %v\n%s", err, out)
	}

	home := t.TempDir()
	baseEnv := []string{
		"HOME=" + home,
		"USERPROFILE=" + home,
		"XDG_CONFIG_HOME=" + filepath.Join(home, ".config"),
		"AppData=" + filepath.Join(home, "AppData"),
		"PATH=" + os.Getenv("PATH"),
	}
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("AppData", filepath.Join(home, "AppData"))
	dir, err := ipc.ConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := i18n.Chinese.Save(dir); err != nil {
		t.Fatal(err)
	}

	run := func(env []string, args ...string) (string, int) {
		t.Helper()
		cmd := exec.Command(bin, args...)
		cmd.Env = append(append([]string(nil), baseEnv...), env...)
		out, err := cmd.CombinedOutput()
		code := 0
		if exitErr, ok := err.(*exec.ExitError); ok {
			code = exitErr.ExitCode()
		} else if err != nil {
			t.Fatalf("exec %v: %v", args, err)
		}
		return string(out), code
	}

	if out, code := run(nil, "--help"); code != 0 || !strings.Contains(out, "单个远端路径可用 @收藏ID") {
		t.Fatalf("expected Chinese help from saved preference, code=%d out=%s", code, out)
	}
	for _, env := range [][]string{
		{"LANG=en_US.UTF-8"},
		{"LC_ALL=en_US.UTF-8"},
		{"LANGUAGE=en"},
		{"LANG=zh_CN.UTF-8", "LANGUAGE=en:zh_CN"},
		{"LC_ALL=zh_CN.UTF-8", "FLITKIN_LANG=en"},
	} {
		if out, code := run(env, "--help"); code != 0 || !strings.Contains(out, "Use @favoriteID") {
			t.Fatalf("env %v did not switch CLI to English: code=%d out=%s", env, code, out)
		}
	}
	if out, code := run([]string{"FLITKIN_LANG=zh-CN", "LC_ALL=zh_CN.UTF-8"}, "--lang", "en", "--help"); code != 0 || !strings.Contains(out, "Use @favoriteID") {
		t.Fatalf("--lang en did not override env vars: code=%d out=%s", code, out)
	}
	if out, code := run([]string{"FLITKIN_LANG=en", "LC_ALL=en_US.UTF-8"}, "--language=zh-CN", "--help"); code != 0 || !strings.Contains(out, "单个远端路径可用 @收藏ID") {
		t.Fatalf("--language=zh-CN did not override env vars: code=%d out=%s", code, out)
	}
	for _, tc := range []struct {
		env  []string
		lang string
		want string
	}{
		{[]string{"LANG=en_US.UTF-8"}, "", "Invalid arguments."},
		{[]string{"LANG=zh_CN.UTF-8"}, "", "参数无效"},
		{[]string{"LANG=zh_CN.UTF-8", "LC_ALL=C"}, "", "Invalid arguments."},
		{[]string{"LANG=zh_CN.UTF-8", "FLITKIN_LANG=en"}, "", "Invalid arguments."},
		{[]string{"LANG=zh_CN.UTF-8"}, "en", "Invalid arguments."},
		{[]string{"LANG=en_US.UTF-8"}, "zh-CN", "参数无效"},
	} {
		args := []string{"--json", "--unknown"}
		if tc.lang != "" {
			args = append(args, "--lang", tc.lang)
		}
		if out, code := run(tc.env, args...); code != 2 || !strings.Contains(out, tc.want) {
			t.Errorf("env=%v args=%v: code=%d out=%s", tc.env, args, code, out)
		}
	}

	listener, err := ipc.Listen(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- listener.Serve(ctx, localeService{}) }()
	defer func() { cancel(); <-done }()
	for _, tc := range []struct {
		args string
		code int
		want string
	}{
		{"ready 123", 0, strings.Repeat("b", 64) + " true\n"},
		{"ready 456", 1, ""},
		{"prepare 123", 1, ""},
		{"prepare", 1, ""},
		{"unknown 123", 1, ""},
	} {
		out, code := run(nil, append([]string{"--service-check"}, strings.Fields(tc.args)...)...)
		if code != tc.code || out != tc.want {
			t.Errorf("--service-check %s: code=%d out=%q", tc.args, code, out)
		}
	}
	for _, tc := range []struct {
		cmd  string
		code int
		want []string
	}{
		{"devices", 0, []string{
			`"schema_version":1`, `"name":"局域网"`, `"connection_state":"offline"`, `"os":"android"`,
			`"lan_issue":"Check Wi-Fi on both devices or try a mobile hotspot."`, `"tail_issue":"On your phone`,
			`"receiving":true`, `"sending":true`,
		}},
		{"--lang zh-CN devices", 0, []string{`"connection_state":"offline"`, `"os":"android"`, `"lan_issue":"局域网未连通`, `"tail_issue":"请在手机`}},
		{"devices --schema-version 1", 2, []string{`"code":"INVALID_ARGUMENT"`, `"hint":`}},
		{"diagnose @android", 0, []string{`"origin":"Automatic"`, `"tail_warning":"A Tailscale`, `"peer_ip":`, `"peer_node":`}},
		{"--lang zh-CN diagnose abc", 0, []string{`"origin":"自动获取"`}},
		{"ping abc", 1, []string{`"code":"UNAVAILABLE"`, `"message":"Connect to a LAN."`}},
		{"history", 0, []string{`"name":"下载"`, `"route":"lan"`, `"reason":"Connection lost.`, `"status":"failed"`, `"peer":"Temp transfer"`, `"peer":"临时传输"`, `"peer":"fk:route.lan"`}},
		{"--lang zh-CN history --search 临时传输", 0, []string{`"name":"out.bin"`, `"route":"lan"`, `"peer":"临时传输"`}},
		{"history --search Temp", 0, []string{`"name":"out.bin"`, `"peer":"Temp transfer"`}},
		{"folder activity abc", 0, []string{`"name":"下载"`, `"action":"Download"`, `"route":"lan"`}},
		{"job status test", 0, []string{`"active":{`, `"reason":"Connection lost.`, `"route":"lan"`, `"summary":`}},
	} {
		out, code := run([]string{"LANG=en_US.UTF-8"}, append(strings.Fields(tc.cmd), "--json")...)
		if code != tc.code || !json.Valid([]byte(out)) {
			t.Errorf("%s: code=%d out=%s", tc.cmd, code, out)
			continue
		}
		for _, want := range tc.want {
			if !strings.Contains(out, want) {
				t.Errorf("%s: missing %s in %s", tc.cmd, want, out)
			}
		}
	}
}

type localeService struct{ api.Service }

func (localeService) Snapshot() (api.Snapshot, error) {
	return api.Snapshot{
		PID: 123, Version: "6.3.0", LocalPin: strings.Repeat("b", 64), TailAvailable: true,
		IPCVersion: 1, Capabilities: []string{"jobs", "folders", "inbox", api.ComputerLAN},
		Devices: []api.Device{{Pin: "abc", Name: "局域网"}},
		States: map[string]api.Presence{"abc": {
			Offline: true, Text: i18n.Wire("status.retryIn", "1m0s"),
			LANIssue: i18n.Wire("phone.lan"), TailIssue: i18n.Wire("tail.setupPhone"),
			Receiving: i18n.Wire("route.lan"), Sending: i18n.Wire("route.both"),
			LastTest: &api.Diagnostic{Origin: i18n.Wire("diagnostics.auto"), TailWarning: i18n.Wire("tail.keySoon")},
		}},
	}, nil
}

func (localeService) Probe(context.Context, string) error {
	return api.Fail("UNAVAILABLE", i18n.Wire("lan.required"))
}

func (localeService) Diagnose(context.Context, string, bool) (api.Diagnostic, error) {
	return api.Diagnostic{Origin: i18n.Wire("diagnostics.auto"), TailWarning: i18n.Wire("tail.keySoon")}, nil
}

func (localeService) FolderActivity(string, bool) ([]api.FolderAccess, error) {
	return []api.FolderAccess{{Name: "下载", Action: i18n.Wire("action.download"), Route: i18n.Wire("route.lan")}}, nil
}

func (localeService) History() ([]api.Transfer, error) {
	return []api.Transfer{
		{Name: "下载", Peer: "临时传输", Route: i18n.Wire("route.lan"), Reason: i18n.Wire("history.network"), Status: api.Failed},
		{Name: "out.bin", Direction: api.Sent, OneShot: true, Route: i18n.Wire("route.lan")},
		{Name: "in.bin", Direction: api.Received, OneShot: true, Peer: "fk:route.lan"},
	}, nil
}

func (s localeService) Job(string, int) (api.Job, error) {
	rows, _ := s.History()
	return api.Job{ID: "test", Manifest: []api.OfferedFile{{Name: "下载"}}, Results: rows, Active: &api.Transfer{Route: i18n.Wire("route.lan")}}, nil
}

package tray

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"flitkin/internal/diag"
)

func TestTrayFailureDiagnostics(t *testing.T) {
	t.Setenv("INVOCATION_ID", "")
	dir := t.TempDir()
	helper := filepath.Join(dir, "private-name")
	diag.Run(dir, diag.Service, func() int {
		if cmd := command(click{id: inboxID}, "", func() (string, error) { return helper, nil }); cmd != nil {
			t.Error("opened missing inbox")
		}
		for _, result := range []string{"exit 0", "echo private-name >&2; exit 2"} {
			if err := os.WriteFile(helper, []byte("#!/bin/sh\n"+result+"\n"), 0700); err != nil {
				t.Fatal(err)
			}
			if confirmQuit(t.Context(), "", helper) {
				t.Error("quit without confirmation")
			}
		}
		return 0
	})
	data, err := os.ReadFile(filepath.Join(dir, "Diagnostics-v1", "service-0.jsonl"))
	if err != nil || bytes.Contains(data, []byte("private-name")) ||
		bytes.Count(data, []byte(`"Stage":"inbox_path"`)) != 1 ||
		bytes.Count(data, []byte(`"Stage":"helper_exit"`)) != 1 {
		t.Fatal("missing or spurious tray diagnostics", err)
	}
}

func TestSystemToolLookup(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	if systemTool("systemd-run") != "" {
		t.Fatal("missing tool reported available")
	}
	path := filepath.Join(dir, "systemd-run")
	if err := os.WriteFile(path, []byte("#!/bin/sh\nexit 0\n"), 0700); err != nil {
		t.Fatal(err)
	}
	if systemTool("systemd-run") != "" {
		t.Fatal("accepted a user-writable tool")
	}
	t.Setenv("PATH", "/usr/bin:/bin")
	if systemTool("true") == "" {
		t.Fatal("could not find a system executable via PATH")
	}
}

func TestTrayCommands(t *testing.T) {
	t.Setenv("INVOCATION_ID", "")
	dir := t.TempDir()
	gui := filepath.Join(dir, "flitkin-desktop")
	if err := os.WriteFile(gui, nil, 0700); err != nil {
		t.Fatal(err)
	}
	cmd := command(click{openID, "sample"}, gui, nil)
	if cmd == nil || cmd.Path != gui || !slices.Contains(cmd.Env, "XDG_ACTIVATION_TOKEN=sample") {
		t.Fatal(cmd)
	}
	path := gui
	inbox := func() (string, error) { return path, nil }
	if command(click{id: inboxID}, gui, inbox) != nil {
		t.Fatal("opened a file rather than a directory")
	}
	path = dir
	cmd = command(click{id: inboxID}, gui, inbox)
	if cmd == nil || !slices.Equal(cmd.Args, []string{"xdg-open", dir + "/"}) {
		t.Fatal(cmd)
	}
	if err := os.Remove(gui); err != nil {
		t.Fatal(err)
	}
	if command(click{id: openID}, gui, nil) != nil {
		t.Fatal("missing desktop companion")
	}
}

func TestQuitRequiresExplicitConfirmation(t *testing.T) {
	t.Setenv("INVOCATION_ID", "")
	helper := filepath.Join(t.TempDir(), "flitkin-desktop")
	for _, tc := range []struct {
		script string
		want   bool
	}{
		{"exit 0", false}, {"echo quit; exit 1", false}, {"echo unrelated", false}, {"echo quit", true},
	} {
		if err := os.WriteFile(helper, []byte("#!/bin/sh\n[ \"$1\" = --confirm-quit ] || exit 1\n"+tc.script+"\n"), 0700); err != nil {
			t.Fatal(err)
		}
		if got := confirmQuit(t.Context(), "", helper); got != tc.want {
			t.Errorf("%s: quit=%t", tc.script, got)
		}
	}
}

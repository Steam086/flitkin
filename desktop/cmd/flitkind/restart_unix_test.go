//go:build unix

package main

import (
	"context"
	"os"
	"os/exec"
	"slices"
	"testing"
	"time"

	"flitkin/internal/api"
	"flitkin/internal/ipc"
)

func TestDaemonRestart(t *testing.T) {
	if os.Getenv("FLITKIN_TEST_RESTART") == "1" {
		dir, err := ipc.ConfigDir()
		if err != nil {
			t.Fatal(err)
		}
		if err := run(dir, new(bool)); err != nil {
			t.Fatal(err)
		}
		return
	}
	home, err := os.MkdirTemp("/tmp", "fk-restart-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(home)
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", home)
	t.Setenv("XDG_CACHE_HOME", home)
	dir, err := ipc.ConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	client, err := ipc.New(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestDaemonRestart$")
	cmd.Env = append(os.Environ(), "FLITKIN_TEST_RESTART=1")
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		cmd.Process.Signal(os.Interrupt)
		if err := cmd.Wait(); err != nil {
			t.Error(err)
		}
	}()
	var before api.Snapshot
	for {
		before, err = client.Snapshot()
		if err == nil {
			break
		}
		if ctx.Err() != nil {
			t.Fatal(err)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if before.PID != cmd.Process.Pid || before.DaemonInstance == "" || !slices.Contains(before.Capabilities, api.RestartDaemon) {
		t.Fatal("missing restart capability on test process")
	}
	after, err := client.RestartDaemon(ctx, before.DaemonInstance)
	if err != nil || before.DaemonInstance == after.DaemonInstance || before.LocalPin == "" || before.LocalPin != after.LocalPin || before.PID != after.PID {
		t.Fatal("restart did not replace the process image in place", err)
	}
	if _, err := client.RestartDaemon(ctx, before.DaemonInstance); err == nil {
		t.Fatal("old request restarted the new instance")
	}
	if current, err := client.Snapshot(); err != nil || current.DaemonInstance != after.DaemonInstance {
		t.Fatal("stale request disturbed the new instance", err)
	}
}

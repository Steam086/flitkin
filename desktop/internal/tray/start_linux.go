package tray

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/godbus/dbus/v5"

	"flitkin/internal/desktopbus"
	"flitkin/internal/diag"
	"flitkin/internal/ipc"
)

func systemTool(name string) string {
	found, err := exec.LookPath(name)
	if err != nil || !filepath.IsAbs(found) {
		return ""
	}
	path, err := filepath.EvalSymlinks(found)
	if err != nil || filepath.Base(path) != filepath.Base(name) || !regular(path) {
		return ""
	}
	for p := path; p != "/"; p = filepath.Dir(p) {
		info, err := os.Lstat(p)
		if err != nil || info.Mode().Perm()&0022 != 0 || info.Sys().(*syscall.Stat_t).Uid != 0 {
			return ""
		}
	}
	return path
}

// A login service can predate the graphical session. Start a separate unit
// with the user manager's current display environment, not the daemon's.
func launch(ctx context.Context, token, program string, args ...string) *exec.Cmd {
	var runner string
	if os.Getenv("INVOCATION_ID") != "" {
		runner = systemTool("/usr/bin/systemd-run")
		if runner == "" {
			runner = systemTool("systemd-run")
		}
	}
	if runner != "" {
		options := []string{"--user", "--collect", "--quiet"}
		if len(args) == 1 && args[0] == "--confirm-quit" {
			options = append(options, "--wait", "--pipe")
		}
		if token != "" {
			options = append(options, "--setenv=XDG_ACTIVATION_TOKEN")
		}
		// systemd expands dollars in ExecStart, even without a shell.
		for _, value := range append([]string{"--", program}, args...) {
			options = append(options, strings.ReplaceAll(value, "$", "$$"))
		}
		program, args = runner, options
		diag.Notice(diag.Helper, diag.Detail{Stage: "exec", Reason: "systemd_run"})
	} else {
		diag.Notice(diag.Helper, diag.Detail{Stage: "exec", Reason: "direct"})
	}
	cmd := exec.CommandContext(ctx, program, args...)
	if token != "" {
		cmd.Env = append(os.Environ(), "XDG_ACTIVATION_TOKEN="+token)
	}
	return cmd
}

func confirmQuit(ctx context.Context, _, path string) bool {
	if !regular(path) {
		return false
	}
	cmd := launch(ctx, "", path, "--confirm-quit")
	cmd.WaitDelay = time.Second
	reply, err := cmd.Output()
	if err != nil && ctx.Err() == nil {
		stage := "helper_start"
		if _, ok := err.(*exec.ExitError); ok {
			stage = "helper_exit"
		}
		diag.Note(diag.Helper, err, diag.Detail{Stage: stage})
	}
	return err == nil && string(reply) == "quit\n"
}

func openDesktop(path, token string) *exec.Cmd { return launch(context.Background(), token, path) }
func openFolder(path string) *exec.Cmd         { return launch(context.Background(), "", "xdg-open", path+"/") }

func NotificationOpener() func(string) {
	exe, err := os.Executable()
	desktop := ipc.DesktopPath(exe)
	if err != nil || !regular(desktop) {
		return nil
	}
	return func(token string) {
		cmd := command(click{openID, token}, desktop, nil)
		if cmd == nil {
			return
		}
		startAction(cmd)
	}
}

func run(ctx context.Context, dir, _ string, action func(int32, string)) {
	address := desktopbus.Address()
	if address == "" {
		return
	}
	for ctx.Err() == nil {
		if conn, err := dbus.Connect(address, dbus.WithContext(ctx)); err == nil {
			serve(ctx, conn, dir, action)
			conn.Close()
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(5 * time.Second):
		}
	}
}

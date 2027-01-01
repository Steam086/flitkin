//go:build unix

package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"
)

func managed(exe string) (bool, error) {
	if runtime.GOOS == "linux" {
		home, err := os.UserHomeDir()
		if err != nil {
			return false, err
		}
		root, err := os.UserConfigDir()
		if err != nil {
			return false, err
		}
		return startLinuxService(exe, home, root)
	}
	return runtime.GOOS == "darwin" && exec.Command("/bin/launchctl", "kickstart", "gui/"+strconv.Itoa(os.Getuid())+"/com.flitkin.daemon").Run() == nil, nil
}

func startLinuxService(exe, home, config string) (bool, error) {
	if exe != filepath.Join(home, ".local", "bin", "flitkin-desktop") {
		return false, nil
	}
	unit := filepath.Join(config, "systemd", "user", "flitkind.service")
	info, err := os.Lstat(unit)
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil || !info.Mode().IsRegular() {
		return true, os.ErrInvalid
	}
	data, err := os.ReadFile(unit)
	if err != nil || !strings.Contains("\n"+string(data)+"\n", "\nExecStart=%h/.local/bin/flitkind\n") {
		return true, os.ErrInvalid
	}
	systemctl, err := exec.LookPath("systemctl")
	if err != nil {
		return false, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if exec.CommandContext(ctx, systemctl, "--user", "show-environment").Run() != nil {
		return false, ctx.Err()
	}
	out, err := exec.CommandContext(ctx, systemctl, "--user", "show", "-p", "FragmentPath", "--value", "flitkind").Output()
	if err != nil {
		return true, err
	}
	if strings.TrimSpace(string(out)) != unit {
		return true, os.ErrInvalid
	}
	return true, exec.CommandContext(ctx, systemctl, "--user", "start", "flitkind").Run()
}

func detach(c *exec.Cmd) { c.SysProcAttr = &syscall.SysProcAttr{Setsid: true} }

func focusDesktop() bool { return false }

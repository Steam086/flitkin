package tray

import (
	"path/filepath"
	"testing"

	"flitkin/internal/ipc"
)

func TestDesktopCompanion(t *testing.T) {
	dir := t.TempDir()
	for daemon, gui := range map[string]string{
		"flitkind-windows-amd64.exe": "flitkin-windows-amd64.exe",
		"flitkind-windows-arm64.exe": "flitkin-windows-arm64.exe",
		"flitkind-linux-arm64":       "flitkin-linux-arm64",
		"flitkind":                   "flitkin-desktop",
		"flitkind.exe":               "flitkin.exe",
	} {
		if got := ipc.DesktopPath(filepath.Join(dir, daemon)); got != filepath.Join(dir, gui) || regular(got) || ipc.DaemonPath(got) != filepath.Join(dir, daemon) {
			t.Fatalf("unexpected companion %s", got)
		}
	}
	if ipc.DesktopPath(filepath.Join(dir, "other")) != "" {
		t.Fatal("unrecognized launcher")
	}
}

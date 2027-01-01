//go:build unix

package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLinuxManagedReopen(t *testing.T) {
	home := t.TempDir()
	config := filepath.Join(home, "custom config")
	unit := filepath.Join(config, "systemd", "user", "flitkind.service")
	desktop := filepath.Join(home, ".local", "bin", "flitkin-desktop")
	t.Setenv("PATH", home)
	t.Setenv("UNIT", unit)
	t.Setenv("STARTED", filepath.Join(home, "started"))
	script := `#!/bin/sh
case "$*" in
  "--user show-environment") test "$MODE" != absent ;;
  "--user show -p FragmentPath --value flitkind") echo "$UNIT" ;;
  "--user start flitkind") test "$MODE" != failed && echo managed > "$STARTED" ;;
  *) exit 2 ;;
esac
`
	if err := os.WriteFile(filepath.Join(home, "systemctl"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	check := func(path string, wantManaged, wantFailure bool) {
		t.Helper()
		managed, err := startLinuxService(path, home, config)
		if managed != wantManaged || (err != nil) != wantFailure {
			t.Fatalf("managed %t, error %v", managed, err)
		}
	}
	check(desktop, false, false)
	if err := os.MkdirAll(filepath.Dir(unit), 0700); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile("linux/flitkind.service")
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(unit, raw, 0600); err != nil {
		t.Fatal(err)
	}
	check(filepath.Join(home, "portable", "flitkin-desktop"), false, false)
	t.Setenv("MODE", "absent")
	check(desktop, false, false)
	t.Setenv("MODE", "failed")
	check(desktop, true, true)
	t.Setenv("MODE", "")
	t.Setenv("UNIT", "/other/flitkind.service")
	check(desktop, true, true)
	if _, err := os.Stat(os.Getenv("STARTED")); !os.IsNotExist(err) {
		t.Fatal("started a foreign service")
	}
	t.Setenv("UNIT", unit)
	check(desktop, true, false)
	if raw, err := os.ReadFile(os.Getenv("STARTED")); err != nil || string(raw) != "managed\n" {
		t.Fatal("did not start the managed daemon", err)
	}
}

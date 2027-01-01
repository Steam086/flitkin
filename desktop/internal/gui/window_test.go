package gui

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo"

	"flitkin/internal/ipc"
)

func TestWindowSettingsUseDaemonProfile(t *testing.T) {
	home := t.TempDir()
	for _, name := range []string{"HOME", "XDG_CONFIG_HOME", "AppData"} {
		t.Setenv(name, home)
	}
	base, err := os.UserConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	profile := filepath.Join(base, "FlitKin")
	if err := os.MkdirAll(profile, 0700); err != nil {
		t.Fatal(err)
	}
	dir, err := ipc.ConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	var app mygo.Application
	var s panel
	s.loadAppSettings(&app, dir)
	if got, err := app.Path(mygo.PathUserData); err != nil || got != profile {
		t.Fatalf("window data directory = %q, %v", got, err)
	}
	if err := s.appearance.save(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(profile, "appearance")); err != nil {
		t.Fatal(err)
	}
	if got, err := ipc.ConfigDir(); err != nil || got != profile {
		t.Fatalf("profile on next launch = %q, %v", got, err)
	}
}

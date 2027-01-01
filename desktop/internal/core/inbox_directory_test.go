package core

import (
	"os"
	"path/filepath"
	"testing"
)

func TestInboxDirectoryForTray(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	e := Engine{d: &desktop{}}
	got, err := e.InboxDirectory()
	if err != nil || got != filepath.Join(home, "Downloads", "FlitKin") {
		t.Fatal(got, err)
	}
	if info, err := os.Stat(got); err != nil || !info.IsDir() {
		t.Fatal("default inbox missing", err)
	}
	custom := filepath.Join(home, "offline mount", "files")
	e.d.inbox.Store(&custom)
	if got, err := e.InboxDirectory(); err != nil || got != custom {
		t.Fatal(got, err)
	}
	if _, err := os.Stat(custom); !os.IsNotExist(err) {
		t.Fatal("recreated a missing custom inbox", err)
	}
}

package core

import (
	"os"
	"path/filepath"
	"testing"
)

func TestWaylandClipboard(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	t.Setenv("WAYLAND_DISPLAY", "wayland-test")
	body := []byte("  文字 🌙\r\n--help\n")
	if systemClipboard(t.Context(), body) == nil {
		t.Fatal("accepted missing wl-copy")
	}
	script := `#!/bin/sh
[ "$#" = 2 ] && [ "$1" = --type ] && [ "$2" = 'text/plain;charset=utf-8' ] || exit 1
/bin/cat > "$OUTPUT"
`
	if err := os.WriteFile(filepath.Join(dir, "wl-copy"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "stdin")
	t.Setenv("OUTPUT", out)
	if err := systemClipboard(t.Context(), body); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(out); err != nil || string(got) != string(body) {
		t.Fatalf("stdin: %q %v", got, err)
	}
	t.Setenv("WAYLAND_DISPLAY", "")
	if systemClipboard(t.Context(), body) == nil {
		t.Fatal("accepted missing Wayland session")
	}
}

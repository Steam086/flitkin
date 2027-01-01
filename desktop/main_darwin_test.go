package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestBeaconFailureIsDiagnosed(t *testing.T) {
	if os.Getenv("FLITKIN_TEST_INVALID_BEACON") == "1" {
		os.Args = []string{os.Args[0], "--reconnect-beacon"}
		main()
		return
	}
	dir := t.TempDir()
	cmd := exec.Command(os.Args[0], "-test.run=^TestBeaconFailureIsDiagnosed$")
	cmd.Env = append(os.Environ(), "HOME="+dir, "FLITKIN_TEST_INVALID_BEACON=1")
	cmd.Stdin = strings.NewReader("private-fixture")
	if err := cmd.Run(); err == nil || cmd.ProcessState.ExitCode() != 1 {
		t.Fatalf("invalid worker exit: %v", err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "Library", "Application Support", "FlitKin", "Diagnostics-v1", "desktop-0.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(raw, []byte(`"Stage":"beacon"`)) || bytes.Contains(raw, []byte("private-fixture")) {
		t.Fatal("missing or unsafe worker diagnostics")
	}
}

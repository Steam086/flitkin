package diag_test

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"flitkin/internal/diag"
)

func TestCrashIsPrivateAndPreservesExit(t *testing.T) {
	const marker = "panicValueMustNeverAppear"
	if dir := os.Getenv("FLITKIN_TEST_CRASH_DIR"); dir != "" {
		diag.Run(dir, diag.Desktop, func() int {
			if os.Getenv("FLITKIN_TEST_WORKER") == "yes" {
				go func() { defer diag.Catch(); panic(errors.New(marker)) }()
				select {}
			}
			panic(marker)
		})
		return
	}
	for _, worker := range []string{"no", "yes"} {
		dir := t.TempDir()
		cmd := exec.Command(os.Args[0], "-test.run=^TestCrashIsPrivateAndPreservesExit$")
		cmd.Env = append(os.Environ(), "FLITKIN_TEST_CRASH_DIR="+dir, "FLITKIN_TEST_WORKER="+worker)
		output, err := cmd.CombinedOutput()
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != 2 || bytes.Contains(output, []byte(marker)) {
			t.Fatalf("wrong or unsafe panic status: %v", err)
		}
		data, err := os.ReadFile(filepath.Join(dir, "Diagnostics-v1", "desktop-last-crash.jsonl"))
		if err != nil || bytes.Contains(data, []byte(marker)) || bytes.Contains(data, []byte(dir)) || !bytes.Contains(data, []byte("crash_test.go:")) ||
			!bytes.Contains(data, []byte("app.crash")) || !bytes.Contains(data, []byte("Environment")) {
			t.Fatalf("missing or unsafe crash report: %v", err)
		}
	}
}

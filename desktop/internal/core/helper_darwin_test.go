package core

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"flitkin/internal/diag"
)

func TestMissingClipboardHelperReported(t *testing.T) {
	dir := t.TempDir()
	diag.Run(dir, diag.Service, func() int { readClip(t.Context()); return 0 })
	raw, err := os.ReadFile(filepath.Join(dir, "Diagnostics-v1", "service-0.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(raw, []byte(`"Stage":"helper_start"`)) || !bytes.Contains(raw, []byte(`"not_found"`)) || bytes.Contains(raw, []byte("FlitKinClipboard")) {
		t.Fatal(string(raw))
	}
}

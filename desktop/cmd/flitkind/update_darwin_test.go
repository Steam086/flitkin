package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"flitkin/internal/diag"
)

func TestUpdateVerificationFailureIsStructured(t *testing.T) {
	dir := t.TempDir()
	diag.Run(dir, diag.Service, func() int {
		if validUpdate(t.Context(), filepath.Join(dir, "privateMarker.app"), "unused") {
			t.Fatal("accepted missing app")
		}
		return 0
	})
	data, err := os.ReadFile(filepath.Join(dir, "Diagnostics-v1", "service-0.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(data, []byte(`"Event":"app.update"`)) || !bytes.Contains(data, []byte(`"Stage":"verify"`)) || !bytes.Contains(data, []byte(`"ExitCode":`)) || bytes.Contains(data, []byte("privateMarker")) {
		t.Fatal("missing or unsafe update diagnostics")
	}
}

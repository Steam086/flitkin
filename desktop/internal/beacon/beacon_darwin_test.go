package beacon

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"flitkin/internal/diag"
)

func TestScanReportsOneFailure(t *testing.T) {
	original := loadBeacon
	t.Cleanup(func() { loadBeacon = original })
	loadBeacon = func() (uintptr, error) { return 0, os.ErrPermission }
	dir := t.TempDir()
	diag.Run(dir, diag.Desktop, func() int {
		if err := ScanPairs(t.Context(), "", nil); err == nil {
			t.Error("scan failure lost")
		}
		return 0
	})
	data, err := os.ReadFile(filepath.Join(dir, "Diagnostics-v1", "desktop-0.jsonl"))
	if err != nil || bytes.Count(data, []byte(`"Stage":"gatt_scan"`)) != 1 ||
		bytes.Count(data, []byte(`"Event":"lan.bluetooth"`)) != 1 {
		t.Fatal("expected a single scan event", err)
	}
}

func TestNearbySwiftTypeChecks(t *testing.T) {
	const source = "../../mac/Nearby.swift"
	// Go's test cache cannot see files opened by swiftc.
	if _, err := os.Stat(source); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), "xcrun", "swiftc", "-typecheck", "-parse-as-library", source)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("type-check Nearby.swift: %v\n%s", err, out)
	}
}

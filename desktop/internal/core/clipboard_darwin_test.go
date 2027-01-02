package core

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	cs "flitkin/internal/clipsync"
)

func TestMacClipboardSnapshot(t *testing.T) {
	source, err := os.ReadFile("../../mac/Clipboard.swift")
	must(t, err)
	// Exercise the actual snapshot code without reading or replacing the user's pasteboard.
	general := []byte("let board = NSPasteboard.general")
	if bytes.Count(source, general) != 1 {
		t.Fatal("cannot isolate pasteboard")
	}
	source = bytes.Replace(source, general, []byte(`let board = NSPasteboard.withUniqueName()
board.clearContents()
guard board.setData(FileHandle.standardInput.readDataToEndOfFile(), forType: .png) else { exit(1) }`), 1)
	dir := t.TempDir()
	path := filepath.Join(dir, "Clipboard.swift")
	helper := filepath.Join(dir, "FlitKinClipboard")
	must(t, os.WriteFile(path, source, 0600))
	if out, err := exec.CommandContext(t.Context(), "xcrun", "swiftc", path, "-o", helper).CombinedOutput(); err != nil {
		t.Fatalf("swiftc: %v\n%s", err, out)
	}
	var buf bytes.Buffer
	must(t, png.Encode(&buf, image.NewNRGBA(image.Rect(0, 0, 16, 16))))
	for _, tc := range []struct {
		raw  bool
		data []byte
		kind byte
	}{
		{true, buf.Bytes(), macPNGInput},
		{false, buf.Bytes(), cs.Image},
		{true, append(bytes.Clone(buf.Bytes()), 1), cs.Image},
	} {
		args := []string{"--read"}
		if tc.raw {
			args = append([]string{"--validate-png"}, args...)
		}
		cmd := exec.CommandContext(t.Context(), helper, args...)
		cmd.Stdin = bytes.NewReader(tc.data)
		out, err := cmd.Output()
		must(t, err)
		if len(out) < 13 || out[8] != tc.kind || int(binary.BigEndian.Uint32(out[9:])) != len(out)-13 {
			t.Fatalf("unexpected snapshot, kind %d wanted, %d bytes", tc.kind, len(out))
		}
		if tc.kind == macPNGInput && !bytes.Equal(out[13:], tc.data) {
			t.Fatal("changed candidate")
		}
		if _, err := png.Decode(bytes.NewReader(out[13:])); err != nil {
			t.Fatal(err)
		}
	}
}

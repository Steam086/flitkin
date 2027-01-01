package gui

import (
	"net"
	"path/filepath"
	"testing"
)

func TestLinuxBeaconFallbackPreservesPairDialog(t *testing.T) {
	testBeaconFallbackPreservesPairDialog(t, func() func() {
		path := filepath.Join(t.TempDir(), "bus")
		l, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
		must(t, err)
		t.Cleanup(func() { l.Close() })
		t.Setenv("DBUS_SYSTEM_BUS_ADDRESS", "unix:path="+path)
		return func() { l.Close() }
	})
}

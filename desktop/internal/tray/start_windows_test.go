package tray

import (
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

func TestTrayTipLanguageChanges(t *testing.T) {
	var data notifyIcon
	for _, title := range []string{"FlitKin · Running in the background", "互联桥 · 后台运行中", "FlitKin · Running in the background"} {
		if !data.updateTip(title) || windows.UTF16ToString(data.tip[:]) != title || data.updateTip(title) {
			t.Fatal("stale or redundant tray update", title)
		}
	}
}

func TestShellStructuresAndActivation(t *testing.T) {
	if unsafe.Sizeof(notifyIcon{}) != 976 || unsafe.Sizeof(windowClass{}) != 72 || unsafe.Sizeof(message{}) != 48 {
		t.Fatal("incorrect 64-bit shell layout")
	}
	const exe = `C:\Example Apps\flitkin-windows-amd64.exe`
	cmd := openDesktop(exe, "")
	if cmd.Path != exe || len(cmd.Args) != 2 || cmd.Args[1] != "--notification" {
		t.Fatal(cmd.Args)
	}
}

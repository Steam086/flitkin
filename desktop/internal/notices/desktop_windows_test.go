package notices

import (
	"crypto/rand"
	"errors"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows/registry"
)

func TestPortableRegistration(t *testing.T) {
	path := `Software\FlitKin-test-` + rand.Text()
	root, exists, err := registry.CreateKey(registry.CURRENT_USER, path, registry.ALL_ACCESS)
	if err != nil || exists {
		t.Fatal(exists, err)
	}
	defer func() {
		for _, name := range []string{scheme + `\` + command, scheme + `\shell\open`, scheme + `\shell`, scheme, sender, `Software\Classes\AppUserModelId`, `Software\Classes`, `Software`} {
			if err := registry.DeleteKey(root, name); err != nil && !errors.Is(err, registry.ErrNotExist) {
				t.Error(err)
			}
		}
		root.Close()
		if err := registry.DeleteKey(registry.CURRENT_USER, path); err != nil {
			t.Error(err)
		}
	}()
	const exe = `C:\Example Apps\flitkin-windows-amd64.exe`
	if registered(root, exe) {
		t.Fatal("query created a registration")
	}
	foreign, _, err := registry.CreateKey(root, scheme, registry.ALL_ACCESS)
	if err != nil {
		t.Fatal(err)
	}
	foreign.Close()
	if !errors.Is(register(root, exe), os.ErrExist) {
		t.Fatal("overwrote unrelated handler")
	}
	if err := registry.DeleteKey(root, scheme); err != nil {
		t.Fatal(err)
	}
	if err := register(root, exe); err != nil || !registered(root, exe) {
		t.Fatal("registration failed", err)
	}
	if activationCommand(exe) != `"C:\Example Apps\flitkin-windows-amd64.exe" --notification` {
		t.Fatal("unsafe protocol handler")
	}
	moved := `C:\New\flitkin-windows-amd64.exe`
	if registered(root, moved) || register(root, moved) != nil || registered(root, exe) || !registered(root, moved) {
		t.Fatal("portable relocation did not require re-enabling")
	}
}

func TestToastSettingsAndPayload(t *testing.T) {
	for setting, want := range []string{"allowed", "denied", "denied", "restricted", "restricted", "unknown"} {
		if toastStatus(uint32(setting)) != want {
			t.Fatal(setting)
		}
	}
	xml := toastXML("Example", `A & B </text><action/>`)
	if strings.Contains(xml, "<action") || !strings.Contains(xml, `launch="flitkin-notice:open"`) {
		t.Fatal(xml)
	}
	// Exercise the real WinRT interfaces without registering or showing an alert.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	hr, _, _ := roInit.Call(1)
	if err := result(hr); err != nil {
		t.Fatal(err)
	}
	defer roUninit.Call()
	msg, err := newToast(xml)
	if err != nil {
		t.Fatal(err)
	}
	defer msg.release()
	if err := msg.expires(time.Now().Add(time.Minute).Unix()); err != nil {
		t.Fatal(err)
	}
}

package core

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"flitkin/internal/api"
)

func TestRenameKeepsLiveConnectionsAndPairing(t *testing.T) {
	e, p, _ := tailFixture(t)
	ctrl, tail := e.phones[p.Pin], e.d.tail(p.Pin)
	p.IPv4, p.IPv6, p.Discovery = "192.168.1.8", "2001:db8::7", strings.Repeat("bc", 32)
	must(t, e.d.updateRoute(t.Context(), p))
	const name = "备用手机 📱"
	must(t, e.SetDeviceDisplay(p.Pin, "  "+name+"  ", api.IconLinux))
	state, err := e.Snapshot()
	must(t, err)
	want := p
	want.Name, want.Icon = name, api.IconLinux
	if len(state.Devices) != 1 || state.Devices[0] != public(want) || e.d.latest(p) != want {
		t.Fatal("rename lost pairing data or was not visible")
	}
	if ctrl != e.phones[p.Pin] || ctrl.ctx.Err() != nil || tail != e.d.tail(p.Pin) {
		t.Fatal("rename restarted a live controller")
	}
	p.IP = "192.168.1.9"
	must(t, e.d.updateRoute(t.Context(), p))
	must(t, e.Reconnect(p.Pin))
	state, err = e.Snapshot()
	must(t, err)
	if state.Devices[0].Name != name || state.Devices[0].Icon != api.IconLinux {
		t.Fatal("reconnect lost the new name or icon")
	}
	reloaded, err := loadDesktop(filepath.Dir(e.d.dir))
	must(t, err)
	list, err := reloaded.devices()
	must(t, err)
	want.IP = p.IP
	if len(list) != 1 || list[0] != want {
		t.Fatal("stale connection overwrote the new name or lost its route")
	}
}

func TestDeviceIconSurvivesRenameAndPairRefresh(t *testing.T) {
	e, p, _ := tailFixture(t)
	must(t, e.SetDeviceDisplay(p.Pin, p.Name, api.IconMac))
	must(t, e.Rename(p.Pin, "Office"))
	paired, err := e.d.saveConfirmed(t.Context(), p, true)
	must(t, err)
	if paired.Name != "Office" || paired.Icon != api.IconMac || e.phones[p.Pin].phone.Icon != api.IconMac {
		t.Fatal("name-only change or pairing refresh lost local display preferences")
	}
	if e.SetDeviceDisplay(p.Pin, "Rejected", "bad-id") == nil || e.d.latest(p) != paired {
		t.Fatal("an invalid icon must not change the name or icon")
	}
	must(t, e.SetDeviceDisplay(p.Pin, paired.Name, api.IconDefault))
	if e.d.latest(p).Icon != api.IconDefault || e.phones[p.Pin].phone.Icon != api.IconDefault {
		t.Fatal("could not restore default icon")
	}
}

func TestRenameValidationAndFailedSave(t *testing.T) {
	e, p, _ := tailFixture(t)
	for _, name := range []string{"", "  \t", "a\nb", "a\x00b", "a\u202eb", "\xff", strings.Repeat("名", 65)} {
		if e.Rename(p.Pin, name) == nil {
			t.Fatalf("accepted %q", name)
		}
	}
	if e.d.latest(p) != p {
		t.Fatal("invalid name changed stored device")
	}
	path := filepath.Join(e.d.dir, p.Pin+".json")
	must(t, os.WriteFile(path, []byte("{"), 0600))
	if e.SetDeviceDisplay(p.Pin, "新名称", api.IconLaptop) == nil || readText(path) != "{" || e.phones[p.Pin].phone != p {
		t.Fatal("replaced unreadable data or changed the UI after an error")
	}
	must(t, e.Forget(p.Pin))
	if !errors.Is(e.Rename(p.Pin, "已移除"), errUnknown) || e.d.paired(p.Pin) {
		t.Fatal("rename resurrected a removed phone")
	}
}

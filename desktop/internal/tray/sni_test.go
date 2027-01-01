//go:build !windows

package tray

import (
	"bufio"
	"context"
	"os/exec"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"

	"flitkin/internal/i18n"
)

type testWatcher chan string

func (w testWatcher) RegisterStatusNotifierItem(service string) *dbus.Error {
	w <- service
	return nil
}

func TestStatusNotifierSession(t *testing.T) {
	binary, err := exec.LookPath("dbus-daemon")
	if err != nil {
		t.Skip("dbus-daemon not installed")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	bus := exec.CommandContext(ctx, binary, "--session", "--nofork", "--address=unix:tmpdir=/tmp", "--print-address=1")
	out, err := bus.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err = bus.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { bus.Process.Kill(); bus.Wait() }()
	scanner := bufio.NewScanner(out)
	if !scanner.Scan() {
		t.Fatal("private D-Bus did not start")
	}
	connect := func() *dbus.Conn {
		conn, err := dbus.Connect(scanner.Text(), dbus.WithContext(ctx))
		if err != nil {
			t.Fatal(err)
		}
		return conn
	}
	host, client := connect(), connect()
	defer host.Close()
	defer client.Close()
	registrations := make(testWatcher, 4)
	if err := host.Export(registrations, "/StatusNotifierWatcher", watcher); err != nil {
		t.Fatal(err)
	}
	own := func() {
		if _, err := host.RequestName(watcher, dbus.NameFlagDoNotQueue); err != nil {
			t.Fatal(err)
		}
	}
	registered := func() string {
		select {
		case name := <-registrations:
			return name
		case <-ctx.Done():
			t.Fatal("no registration")
		}
		return ""
	}
	own()
	dir := t.TempDir()
	if err := i18n.English.Save(dir); err != nil {
		t.Fatal(err)
	}
	actions := make(chan int32, 8)
	tokens := make(chan string, 8)
	done := make(chan struct{})
	go func() {
		defer close(done)
		serve(ctx, client, dir, func(id int32, token string) { actions <- id; tokens <- token })
	}()
	name := registered()
	item, menu := host.Object(name, itemPath), host.Object(name, menuPath)
	checkTitle := func(want string) {
		t.Helper()
		title, err := item.GetProperty(itemInterface + ".Title")
		if err != nil || title.Value() != want {
			t.Fatalf("tray title %q, want %q: %v", title.Value(), want, err)
		}
	}
	checkTitle("FlitKin · Running in the background")
	changes := make(chan *dbus.Signal, 4)
	host.Signal(changes)
	defer host.RemoveSignal(changes)
	if err := host.AddMatchSignalContext(ctx, dbus.WithMatchInterface(itemInterface), dbus.WithMatchMember("NewTitle")); err != nil {
		t.Fatal(err)
	}
	for key, expected := range map[string]any{"Status": "Active", "Menu": menuPath, "ItemIsMenu": false, "IconName": "flitkin-desktop"} {
		v, err := item.GetProperty(itemInterface + "." + key)
		if err != nil || v.Value() != expected {
			t.Fatalf("%s: %v %v", key, v, err)
		}
	}
	checkLayout := func(want, quit string) {
		t.Helper()
		var revision uint32
		var root layout
		call := menu.Call(menuInterface+".GetLayout", 0, int32(0), int32(-1), []string{})
		if err := call.Store(&revision, &root); err != nil {
			t.Fatal(err)
		}
		if len(root.Children) != 5 || revision == 0 {
			t.Fatalf("bad menu: %+v", root)
		}
		for i, v := range root.Children {
			var row layout
			if err := v.Store(&row); err != nil {
				t.Fatal(err)
			}
			if row.ID != int32(i+1) {
				t.Fatalf("out-of-order item: %+v", row)
			}
			if row.ID == separatorID {
				if row.Properties["type"].Value() != "separator" {
					t.Fatal("missing separator")
				}
				continue
			}
			if row.Properties["enabled"].Value() != (i != 0) || row.ID == openID && row.Properties["label"].Value() != want || row.ID == quitID && row.Properties["label"].Value() != quit {
				t.Fatalf("unexpected item: %+v", row)
			}
		}
	}
	checkLayout("Open FlitKin", "Quit")
	if err := i18n.Chinese.Save(dir); err != nil {
		t.Fatal(err)
	}
	var refresh bool
	if err := menu.Call(menuInterface+".AboutToShow", 0, int32(0)).Store(&refresh); err != nil || !refresh {
		t.Fatal("language not refreshed", err)
	}
	checkLayout("打开互联桥", "退出")
	checkTitle("互联桥 · 后台运行中")
	select {
	case sig := <-changes:
		if sig.Name != itemInterface+".NewTitle" {
			t.Fatal(sig.Name)
		}
	case <-ctx.Done():
		t.Fatal("shell was not notified about the new title")
	}
	if err := item.Call(itemInterface+".ProvideXdgActivationToken", 0, "example").Err; err != nil {
		t.Fatal(err)
	}
	if err := item.Call(itemInterface+".Activate", 0, int32(0), int32(0)).Err; err != nil {
		t.Fatal(err)
	}
	if token := <-tokens; token != "example" {
		t.Fatal(token)
	}
	if err := item.Call(itemInterface+".Activate", 0, int32(0), int32(0)).Err; err != nil || <-tokens != "" {
		t.Fatal("token reused", err)
	}
	for _, id := range []int32{statusID, separatorID, 99, openID, quitID} {
		if err := menu.Call(menuInterface+".Event", 0, id, "clicked", dbus.MakeVariant("ignored"), uint32(0)).Err; err != nil {
			t.Fatal(err)
		}
	}
	events := []menuEvent{{inboxID, "clicked", dbus.MakeVariant(int32(0)), 0}}
	if err := menu.Call(menuInterface+".EventGroup", 0, events).Err; err != nil {
		t.Fatal(err)
	}
	for _, want := range []int32{openID, openID, openID, quitID, inboxID} {
		select {
		case got := <-actions:
			if got != want {
				t.Fatalf("action %d, want %d", got, want)
			}
		default:
			t.Fatal("missing action")
		}
	}
	if len(actions) != 0 {
		t.Fatal("extra actions")
	}
	if _, err := host.ReleaseName(watcher); err != nil {
		t.Fatal(err)
	}
	if err := i18n.English.Save(dir); err != nil {
		t.Fatal(err)
	}
	own()
	if registered() != name {
		t.Fatal("watcher restart lost item")
	}
	checkTitle("FlitKin · Running in the background")
	checkLayout("Open FlitKin", "Quit")
	client.Close()
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal("did not stop after bus disconnect")
	}
}

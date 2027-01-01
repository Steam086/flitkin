//go:build !windows

package desktopbus

import (
	"bufio"
	"context"
	"os/exec"
	"slices"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
)

type posted struct {
	title, body string
	actions     []string
	lifetime    int32
}

type testServer chan posted

func (testServer) GetCapabilities() ([]string, *dbus.Error) {
	return []string{"body", "body-markup", "actions"}, nil
}

func (s testServer) Notify(_ string, _ uint32, _ string, title, body string, actions []string, _ map[string]dbus.Variant, lifetime int32) (uint32, *dbus.Error) {
	s <- posted{title, body, actions, lifetime}
	return 42, nil
}

func TestUnavailableWithoutSession(t *testing.T) {
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", "")
	t.Setenv("XDG_RUNTIME_DIR", "")
	if Available(t.Context()) || Notify(t.Context(), "FlitKin", "example", 0, nil) == nil {
		t.Fatal("claimed success without a desktop bus")
	}
}

func TestDesktopNotificationSession(t *testing.T) {
	bin, err := exec.LookPath("dbus-daemon")
	if err != nil {
		t.Skip("dbus-daemon not installed")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	bus := exec.CommandContext(ctx, bin, "--session", "--nofork", "--address=unix:tmpdir=/tmp", "--print-address=1")
	out, err := bus.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := bus.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { bus.Process.Kill(); bus.Wait() }()
	addr := bufio.NewScanner(out)
	if !addr.Scan() {
		t.Fatal("private bus did not start")
	}
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", addr.Text())
	if Available(ctx) {
		t.Fatal("notification service not running")
	}
	connect := func() *dbus.Conn {
		conn, err := dbus.Connect(addr.Text(), dbus.WithContext(ctx))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { conn.Close() })
		return conn
	}
	server, other := connect(), connect()
	posts := make(testServer, 4)
	if err := server.Export(posts, path, service); err != nil {
		t.Fatal(err)
	}
	if _, err := server.RequestName(service, dbus.NameFlagDoNotQueue); err != nil || !Available(ctx) {
		t.Fatal("notification service was not detected", err)
	}
	if err := Notify(ctx, "FlitKin", "First <file> & second", 0, nil); err != nil {
		t.Fatal(err)
	}
	if got := <-posts; got.title != "FlitKin" || got.body != "First &lt;file&gt; &amp; second" || len(got.actions) != 0 || got.lifetime != -1 {
		t.Fatalf("bad test notification: %+v", got)
	}
	if err := Notify(ctx, "Expired", "Too late", time.Now().Unix()-1, nil); err != nil || len(posts) > 0 {
		t.Fatal("posted an expired prompt", err)
	}
	opened := make(chan string, 1)
	done := make(chan error, 1)
	go func() {
		done <- Notify(ctx, "Transfer request", "Check the sender", time.Now().Unix()+7, func(token string) { opened <- token })
	}()
	select {
	case got := <-posts:
		if !slices.Equal(got.actions, []string{"default", ""}) || got.lifetime <= 0 || got.lifetime > 7000 {
			t.Fatal("bad expiration or action", got)
		}
	case err := <-done:
		t.Fatal("missing prompt", err)
	case <-ctx.Done():
		t.Fatal("notification timeout")
	}
	emit := func(conn *dbus.Conn, event string, id uint32, value string) {
		t.Helper()
		if err := conn.Emit(path, service+"."+event, id, value); err != nil {
			t.Fatal(err)
		}
	}
	emit(other, "ActionInvoked", 42, "default")
	emit(server, "ActionInvoked", 99, "default")
	emit(server, "ActionInvoked", 42, "accept")
	emit(server, "ActivationToken", 42, "desktop-focus")
	emit(server, "ActionInvoked", 42, "default")
	select {
	case token := <-opened:
		if token != "desktop-focus" {
			t.Fatal("wrong action or activation token", token)
		}
	case <-ctx.Done():
		t.Fatal("click did not reach the desktop")
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

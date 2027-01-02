package core

import (
	"bytes"
	"context"
	"image"
	"image/jpeg"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"syscall"
	"testing"
	"time"

	cs "flitkin/internal/clipsync"
)

func TestWaylandSyncRequiresDataControl(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	t.Setenv("XDG_RUNTIME_DIR", dir)
	must(t, os.WriteFile(filepath.Join(dir, "wl-copy"), []byte("#!/bin/sh\nexit 0\n"), 0700))
	for _, display := range []string{"", "wayland-missing"} {
		t.Setenv("WAYLAND_DISPLAY", display)
		e, p, _ := tailFixture(t)
		e.clip = newDesktopClipHub(e.ctx, e.d)
		s, err := e.Snapshot()
		must(t, err)
		if s.ClipboardAvailable != (display != "") || slices.Contains(s.Capabilities, "clip-sync") || e.SetClipSync(p.Pin, 0, true) == nil {
			t.Fatal("manual write support implied clipboard sync")
		}
	}
}

func TestWaylandSelectionPermissions(t *testing.T) {
	types := []string{"image/jpeg", "text/plain", "image/png", "text/plain;charset=UTF-8"}
	for _, tc := range []struct {
		mask, kind byte
		mime       string
	}{
		{0, 0, ""},
		{cs.Text, cs.Text, types[3]},
		{cs.Image, cs.Image, "image/png"},
		{cs.Text | cs.Image, cs.Text, types[3]},
	} {
		if mime, kind := waylandFormat(types, tc.mask); mime != tc.mime || kind != tc.kind {
			t.Fatalf("mask %d selected %q (%d)", tc.mask, mime, kind)
		}
	}
	for _, blocked := range []string{waylandRemote, "x-kde-passwordManagerHint", "text/uri-list", "x-special/gnome-copied-files", "application/vnd.portal.filetransfer"} {
		if _, kind := waylandFormat(append(types, blocked), cs.Text|cs.Image); kind != 0 {
			t.Fatalf("accepted selection containing %s", blocked)
		}
	}
}

func TestWaylandRead(t *testing.T) {
	read := func(kind byte, body []byte) clipEvent {
		t.Helper()
		r, w, err := os.Pipe()
		must(t, err)
		go func() {
			defer w.Close()
			w.Write(body)
		}()
		return readWayland(t.Context(), r, kind)
	}
	text := []byte("  文字 🌙\r\n--help\n")
	if ev := read(cs.Text, text); ev.format != cs.Text || !bytes.Equal(ev.body, text) {
		t.Fatal("clipboard text changed")
	}
	for _, invalid := range [][]byte{{0xff}, {'x', 0}, {' '}, bytes.Repeat([]byte{'a'}, cs.Limit+1)} {
		if read(cs.Text, invalid).format != 0 {
			t.Fatal("accepted invalid or oversized text")
		}
	}
	var jpg bytes.Buffer
	must(t, jpeg.Encode(&jpg, image.NewRGBA(image.Rect(0, 0, 2, 3)), nil))
	ev := read(cs.Image, jpg.Bytes())
	cfg, err := png.DecodeConfig(bytes.NewReader(ev.body))
	if err != nil || cfg.Width != 2 || cfg.Height != 3 || ev.format != cs.Image || read(cs.Image, ev.body[:8]).format != 0 {
		t.Fatal("did not normalize and validate images")
	}
	var clean bytes.Buffer
	must(t, png.Encode(&clean, image.NewNRGBA(image.Rect(0, 0, 23, 19))))
	if ev := read(cs.Image, clean.Bytes()); ev.format != cs.Image || !bytes.Equal(ev.body, clean.Bytes()) {
		t.Fatal("Wayland changed a validated PNG")
	}
	bad := bytes.Clone(clean.Bytes())
	bad[len(bad)-1] ^= 1
	if read(cs.Image, bad).format != 0 {
		t.Fatal("Wayland accepted a damaged PNG")
	}
	r, w, err := os.Pipe()
	must(t, err)
	defer w.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	start := time.Now()
	if readWayland(ctx, r, cs.Text).format != 0 || ctx.Err() == nil || time.Since(start) > time.Second {
		t.Fatal("stalled clipboard owner ignored cancellation")
	}
}

func TestWaylandSyncKWin(t *testing.T) {
	if testing.Short() || os.Getenv("FLITKIN_TEST_WAYLAND") != "1" {
		t.Skip("set FLITKIN_TEST_WAYLAND=1 with KWin, dbus-run-session and wl-clipboard")
	}
	// Never connect a test writer to the caller's desktop or session bus.
	dir := t.TempDir()
	const socket = "flitkin-test"
	env := []string{"PATH=" + os.Getenv("PATH"), "HOME=" + dir, "XDG_RUNTIME_DIR=" + dir,
		"DBUS_SYSTEM_BUS_ADDRESS=unix:path=" + dir + "/no-bus", "LIBGL_ALWAYS_SOFTWARE=1", "KWIN_COMPOSE=Q"}
	kwin := exec.Command("dbus-run-session", "--", "kwin_wayland", "--virtual", "--no-lockscreen", "--no-global-shortcuts", "--no-kactivities", "--socket", socket)
	kwin.Env = env
	kwin.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	must(t, kwin.Start())
	defer func() {
		syscall.Kill(-kwin.Process.Pid, syscall.SIGTERM)
		kwin.Wait()
	}()
	t.Setenv("XDG_RUNTIME_DIR", dir)
	t.Setenv("WAYLAND_DISPLAY", socket)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	waitComputer(t, ctx, func() bool {
		info, err := os.Stat(filepath.Join(dir, socket))
		return err == nil && info.Mode()&os.ModeSocket != 0
	})
	command := func(name string, args ...string) *exec.Cmd {
		cmd := exec.CommandContext(ctx, name, args...)
		cmd.Env = append(env, "WAYLAND_DISPLAY="+socket)
		return cmd
	}
	copyText := func(text string) {
		t.Helper()
		cmd := command("wl-copy", "--foreground", "--type", "text/plain;charset=utf-8")
		cmd.Stdin = bytes.NewBufferString(text)
		must(t, cmd.Start())
		t.Cleanup(func() { cmd.Wait() })
		waitComputer(t, ctx, func() bool { return string(readClip(ctx).body) == text })
	}
	copyText("before grant")
	h := newDesktopClipHub(ctx, new(desktop))
	if h == nil {
		t.Fatal("missing Wayland sync")
	}
	h.configure("phone", cs.ReadText|cs.ShareText, false)
	waitComputer(t, ctx, func() bool {
		h.Lock()
		defer h.Unlock()
		return h.version != 0
	})
	time.Sleep(500 * time.Millisecond)
	remote := cs.NewSlot(cs.Key{Epoch: 2, Seq: 1}, cs.Text, h.now(), []byte("from phone"))
	frame := remote.Offer(cs.Data, 1, h.now(), false)
	until := remote.Born + remote.Lifetime()
	func() {
		h.Lock()
		defer h.Unlock()
		if h.slot.Seq != 0 {
			t.Fatal("shared pre-grant contents")
		}
		copyText("new local copy")
		if h.apply(frame, h.version, until) == nil {
			t.Fatal("stale reply overwrote new selection while hub was locked")
		}
	}()
	waitComputer(t, ctx, func() bool {
		h.Lock()
		defer h.Unlock()
		return string(h.slot.Body) == "new local copy"
	})
	h.Lock()
	local := h.slot.Meta
	err := h.apply(frame, h.version, until)
	h.Unlock()
	must(t, err)
	for range 2 {
		got, err := command("wl-paste", "--no-newline", "--type", "text/plain").Output()
		if err != nil || !bytes.Equal(got, remote.Body) || readClip(ctx).format != 0 {
			t.Fatal("remote selection missing or eligible for forwarding", err)
		}
	}
	time.Sleep(500 * time.Millisecond)
	h.Lock()
	defer h.Unlock()
	if h.slot.Meta != local || h.version == 0 {
		t.Fatal("remote write echoed or watcher stopped")
	}
}

package core

import (
	"context"
	"io"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/AvengeMedia/dankgo/wayland/client"
	"golang.org/x/sys/unix"

	cs "flitkin/internal/clipsync"
	"flitkin/internal/diag"
	"flitkin/internal/files"
)

func clipClock() int64 {
	var ts unix.Timespec
	if unix.ClockGettime(unix.CLOCK_BOOTTIME, &ts) != nil {
		panic("continuous clock unavailable")
	}
	return ts.Nano() / 1e6
}

func newDesktopClipHub(ctx context.Context, d *desktop) *clipHub {
	s, err := openWayland(ctx)
	if err != nil {
		return nil
	}
	s.Context().Close()
	// Mark manual deliveries too, so a share grant cannot relay them to other peers.
	d.writeClipboard = func(write context.Context, body []byte) error {
		return putWayland(write, ctx, cs.Text, body, nil)
	}
	d.writeImage = func(write context.Context, body []byte) error {
		return putWayland(write, ctx, cs.Image, body, nil)
	}
	return newClipHub(ctx)
}

type waylandSync struct {
	mu      sync.Mutex
	version uint64
	display *client.Display
}

func (h *clipHub) initClipboard() {
	w := new(waylandSync)
	h.watchClip = w.watch
	h.write = func(ctx context.Context, kind byte, body []byte, expected uint64) error {
		return putWayland(ctx, h.ctx, kind, body, func() bool { return w.unchanged(ctx, expected) })
	}
}

// Drain selection changes queued at the compositor before replacing the clipboard.
// The dispatch loop must not require the hub lock held by the writer.
func (w *waylandSync) unchanged(ctx context.Context, expected uint64) bool {
	w.mu.Lock()
	d := w.display
	if d == nil || expected == 0 || expected != w.version || ctx.Err() != nil {
		w.mu.Unlock()
		return false
	}
	done := make(chan struct{})
	cb := new(client.Callback)
	cb.SetDoneHandler(func(client.CallbackDoneEvent) { close(done) })
	d.Context().Register(cb)
	err := d.SyncWithProxy(cb)
	w.mu.Unlock()
	if err != nil {
		return false
	}
	select {
	case <-ctx.Done():
		return false
	case <-time.After(time.Second):
		return false
	case <-done:
		w.mu.Lock()
		defer w.mu.Unlock()
		return d == w.display && expected == w.version
	}
}

func (w *waylandSync) watch(ctx context.Context, mask byte, send func(clipEvent)) {
	s, err := openWayland(ctx)
	if err != nil {
		return
	}
	defer s.Context().Close()
	w.mu.Lock()
	if ctx.Err() != nil {
		w.mu.Unlock()
		return
	}
	w.display = s.Display
	w.version++
	version := w.version
	w.mu.Unlock()
	send(clipEvent{version: version, baseline: true})

	changed := make(chan struct{}, 1)
	var offer *waylandOffer
	s.changed = func(o *waylandOffer) {
		w.mu.Lock()
		defer w.mu.Unlock()
		if w.display == s.Display {
			w.version++
			offer = o
			select {
			case changed <- struct{}{}:
			default:
			}
		}
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stopped := make(chan struct{})
	go func() {
		defer diag.CatchWorker("clipboard")
		defer close(stopped)
		s.dispatch(ctx)
		w.mu.Lock()
		if w.display == s.Display {
			w.display = nil
		}
		w.mu.Unlock()
		cancel()
	}()
	var capture <-chan time.Time
	for {
		select {
		case <-ctx.Done():
			<-stopped
			return
		case <-changed:
			w.mu.Lock()
			version = w.version
			w.mu.Unlock()
			send(clipEvent{version: version})
			if mask != 0 {
				capture = time.After(300 * time.Millisecond)
			}
		case <-capture:
			capture = nil
			w.mu.Lock()
			var pipe *os.File
			var kind byte
			if w.display == s.Display && version == w.version && ctx.Err() == nil {
				pipe, kind = offer.receive(mask)
			}
			w.mu.Unlock()
			ev := readWayland(ctx, pipe, kind)
			if ev.format != 0 && w.unchanged(ctx, version) {
				ev.version = version
				send(ev)
			}
		}
	}
}

func readClip(ctx context.Context) clipEvent {
	s, err := openWayland(ctx)
	if err != nil {
		return clipEvent{}
	}
	defer s.Context().Close()
	selected := s.selection
	pipe, kind := selected.receive(cs.Text | cs.Image)
	ev := readWayland(ctx, pipe, kind)
	if until, ok := ctx.Deadline(); ok {
		s.Context().SetReadDeadline(until)
	}
	if ev.format == 0 || s.Roundtrip() != nil || s.finished || s.selection != selected {
		return clipEvent{}
	}
	return ev
}

func waylandFormat(types []string, mask byte) (string, byte) {
	var text, image string
	for _, mime := range types {
		switch strings.ToLower(mime) {
		case waylandRemote, "x-kde-passwordmanagerhint", "application/x-kde-onlyreplaceempty", "application/x-kde-syncselection",
			"text/uri-list", "x-special/gnome-copied-files", "application/vnd.portal.filetransfer", "application/x-kde-cutselection":
			return "", 0
		case "text/plain;charset=utf-8", "text/plain; charset=utf-8", "utf8_string":
			text = mime
		case "text/plain", "text", "string":
			if text == "" {
				text = mime
			}
		case "image/png":
			image = mime
		case "image/jpeg", "image/bmp", "image/webp", "image/gif":
			if image == "" {
				image = mime
			}
		}
	}
	if mask&cs.Text != 0 && text != "" {
		return text, cs.Text
	}
	if mask&cs.Image != 0 && image != "" {
		return image, cs.Image
	}
	return "", 0
}

func (o *waylandOffer) receive(mask byte) (*os.File, byte) {
	if o == nil {
		return nil, 0
	}
	mime, kind := waylandFormat(o.types, mask)
	if kind == 0 {
		return nil, 0
	}
	r, w, err := os.Pipe()
	if err != nil {
		return nil, 0
	}
	defer w.Close()
	if o.id.Receive(mime, int(w.Fd())) != nil {
		r.Close()
		return nil, 0
	}
	return r, kind
}

func readWayland(ctx context.Context, pipe *os.File, kind byte) clipEvent {
	if pipe == nil {
		return clipEvent{}
	}
	defer pipe.Close()
	stop := context.AfterFunc(ctx, func() { pipe.Close() })
	defer stop()
	pipe.SetReadDeadline(time.Now().Add(3 * time.Second))
	body, err := io.ReadAll(io.LimitReader(pipe, cs.Limit+1))
	if err != nil || len(body) > cs.Limit || ctx.Err() != nil {
		return clipEvent{}
	}
	if kind == cs.Image {
		body, err = files.ClipboardPNG(body, nil)
	}
	if err != nil || !cs.Content(kind, body) {
		return clipEvent{}
	}
	return clipEvent{format: kind, body: body}
}

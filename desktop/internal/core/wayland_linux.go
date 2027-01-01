package core

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/AvengeMedia/dankgo/wayland/client"
	dc "github.com/AvengeMedia/dankgo/wayland/ext_data_control"
	"golang.org/x/sys/unix"

	cs "flitkin/internal/clipsync"
	"flitkin/internal/diag"
)

const (
	waylandRemote = "application/x-flitkin-remote"
	waylandSecret = "x-kde-passwordManagerHint"
)

type waylandOffer struct {
	id    *dc.ExtDataControlOfferV1
	types []string
}

type waylandSession struct {
	*client.Display
	manager   *dc.ExtDataControlManagerV1
	device    *dc.ExtDataControlDeviceV1
	selection *waylandOffer
	changed   func(*waylandOffer)
	finished  bool
}

func openWayland(ctx context.Context) (*waylandSession, error) {
	path := os.Getenv("WAYLAND_DISPLAY")
	if path == "" || ctx.Err() != nil {
		return nil, errClipMissing
	}
	if !filepath.IsAbs(path) {
		dir := os.Getenv("XDG_RUNTIME_DIR")
		if !filepath.IsAbs(dir) {
			return nil, errClipMissing
		}
		path = filepath.Join(dir, path)
	}
	display, err := client.Connect(path)
	if err != nil {
		return nil, err
	}
	s := &waylandSession{Display: display}
	deadline := time.Now().Add(time.Second)
	if until, ok := ctx.Deadline(); ok && until.Before(deadline) {
		deadline = until
	}
	s.Context().SetReadDeadline(deadline)
	if err := s.bind(); err != nil || s.finished || ctx.Err() != nil {
		s.Context().Close()
		return nil, errClipMissing
	}
	return s, nil
}

func (s *waylandSession) bind() error {
	c := s.Context()
	s.SetDeleteIdHandler(func(e client.DisplayDeleteIdEvent) { c.DeleteID(e.Id) })
	registry, err := s.GetRegistry()
	if err != nil {
		return err
	}
	var seat, manager client.RegistryGlobalEvent
	registry.SetGlobalHandler(func(e client.RegistryGlobalEvent) {
		switch e.Interface {
		case client.SeatInterfaceName:
			if seat.Name == 0 {
				seat = e
			}
		case dc.ExtDataControlManagerV1InterfaceName:
			manager = e
		case "zwlr_data_control_manager_v1":
			// The regular selection uses the same v1 messages on both interfaces.
			if manager.Name == 0 {
				manager = e
			}
		}
	})
	if err := s.Roundtrip(); err != nil || seat.Name == 0 || manager.Name == 0 {
		return errClipMissing
	}
	input := client.NewSeat(c)
	s.manager = dc.NewExtDataControlManagerV1(c)
	if registry.Bind(seat.Name, seat.Interface, 1, input) != nil || registry.Bind(manager.Name, manager.Interface, 1, s.manager) != nil {
		return errClipMissing
	}
	s.device, err = s.manager.GetDataDevice(input)
	if err != nil {
		return err
	}
	var pending *waylandOffer
	s.device.SetDataOfferHandler(func(e dc.ExtDataControlDeviceV1DataOfferEvent) {
		o := &waylandOffer{id: e.Id}
		pending = o
		e.Id.SetOfferHandler(func(t dc.ExtDataControlOfferV1OfferEvent) {
			o.types = append(o.types, t.MimeType)
		})
	})
	s.device.SetPrimarySelectionHandler(func(e dc.ExtDataControlDeviceV1PrimarySelectionEvent) {
		if e.Id != nil {
			e.Id.Destroy()
			c.Unregister(e.Id)
			pending = nil
		}
	})
	s.device.SetSelectionHandler(func(e dc.ExtDataControlDeviceV1SelectionEvent) {
		old := s.selection
		s.selection = nil
		if pending != nil && pending.id == e.Id {
			s.selection = pending
		}
		pending = nil
		if s.changed != nil {
			s.changed(s.selection)
		}
		if old != nil {
			old.id.Destroy()
			c.Unregister(old.id)
		}
	})
	s.device.SetFinishedHandler(func(dc.ExtDataControlDeviceV1FinishedEvent) { s.finished = true })
	return s.Roundtrip()
}

func (s *waylandSession) dispatch(ctx context.Context) {
	c := s.Context()
	c.SetReadDeadline(time.Time{})
	stop := context.AfterFunc(ctx, func() { c.SetReadDeadline(time.Now()) })
	defer stop()
	for ctx.Err() == nil && !s.finished && c.Dispatch() == nil {
	}
}

// Wayland asks the owner for data at paste time, after the write has returned.
func putWayland(ctx, owner context.Context, kind byte, body []byte, check func() bool) error {
	s, err := openWayland(ctx)
	if err != nil {
		return err
	}
	source, err := s.manager.CreateDataSource()
	if err != nil {
		s.Context().Close()
		return err
	}
	types := []string{"text/plain;charset=utf-8", "text/plain", "UTF8_STRING", "TEXT", "STRING"}
	if kind == cs.Image {
		types = []string{"image/png"}
	}
	for _, mime := range append(types, waylandRemote, waylandSecret) {
		if err := source.Offer(mime); err != nil {
			s.Context().Close()
			return err
		}
	}
	source.SetCancelledHandler(func(dc.ExtDataControlSourceV1CancelledEvent) { s.finished = true })
	source.SetSendHandler(func(e dc.ExtDataControlSourceV1SendEvent) {
		if e.Fd < 0 {
			return
		}
		data := body
		switch {
		case e.MimeType == waylandSecret:
			data = []byte("secret")
		case !slices.Contains(types, e.MimeType):
			unix.Close(e.Fd)
			return
		}
		if unix.SetNonblock(e.Fd, true) != nil {
			unix.Close(e.Fd)
			return
		}
		out := os.NewFile(uintptr(e.Fd), "clipboard")
		go func() {
			defer diag.CatchWorker("clipboard")
			defer out.Close()
			out.SetWriteDeadline(time.Now().Add(3 * time.Second))
			out.Write(data)
		}()
	})
	if check != nil && !check() || ctx.Err() != nil || owner.Err() != nil {
		s.Context().Close()
		return errClipMissing
	}
	if until, ok := ctx.Deadline(); ok {
		s.Context().SetReadDeadline(until)
	}
	if s.device.SetSelection(source) != nil || s.Roundtrip() != nil || s.finished {
		s.Context().Close()
		return errClipMissing
	}
	go func() {
		defer diag.CatchWorker("clipboard")
		defer s.Context().Close()
		s.dispatch(owner)
	}()
	return nil
}

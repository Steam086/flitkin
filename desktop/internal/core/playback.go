package core

import (
	"context"
	"encoding/binary"
	"io"
	"net"
	"time"

	"flitkin/internal/api"
	"flitkin/internal/diag"
	"flitkin/internal/files"
	"flitkin/internal/i18n"
	"flitkin/internal/stream"
)

type playback struct {
	session *stream.Session
	done    chan struct{}
	state   api.Playback
}

func (e *Engine) StartPlayback(pin string, item api.FolderItem) (api.PlaybackStart, error) {
	return e.StartPlaybackContext(context.Background(), pin, item)
}

func (e *Engine) StartPlaybackContext(request context.Context, pin string, item api.FolderItem) (api.PlaybackStart, error) {
	if !folderHandle(item.ID) || !item.Video() || item.Modified < 0 || files.ValidateName(item.Name, files.MaxNameBytes) != nil {
		return api.PlaybackStart{}, errManifest
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	ctrl := e.phones[pin]
	if ctrl == nil || ctrl.phone.Expires != 0 || ctrl.ctx.Err() != nil || e.ctx.Err() != nil {
		return api.PlaybackStart{}, errUnknown
	}
	if e.playback != nil && e.playback.session != nil {
		return api.PlaybackStart{}, api.Fail("BUSY", i18n.Wire("playback.busy"))
	}
	// The playback outlives its launch request, but not the paired controller.
	parent := diag.WithTrace(ctrl.ctx, diag.FromContext(request).Trace())
	session, launch, err := stream.New(parent, pin, item, func(ctx context.Context) (net.Conn, string, error) {
		e.mu.Lock()
		if e.phones[pin] != ctrl || ctrl.phone.Expires != 0 || ctx.Err() != nil {
			e.mu.Unlock()
			return nil, "", errAccess
		}
		p := ctrl.phone
		e.mu.Unlock()
		c, err := e.d.browseChannel(ctx, p)
		if err != nil {
			return nil, "", err
		}
		if err = beginPlayback(ctx, c, item); err != nil {
			c.Close()
			return nil, "", err
		}
		route := i18n.Wire("route.lan")
		if c.overlay {
			route = "Tailscale"
		}
		return c, route, nil
	})
	if err != nil {
		return api.PlaybackStart{}, err
	}
	v := &playback{session: session, done: make(chan struct{}), state: launch.Playback}
	e.playback = v
	e.wg.Go(func() {
		defer diag.Catch()
		session.Run()
		e.mu.Lock()
		v.state = session.Status()
		v.session = nil
		if v.state.Problem == "" || ctrl.ctx.Err() != nil {
			e.playback = nil
		}
		close(v.done)
		e.mu.Unlock()
	})
	return launch, nil
}

func (e *Engine) StopPlayback(id string) error {
	e.mu.Lock()
	v := e.playback
	if v == nil || id != v.state.ID {
		e.mu.Unlock()
		return nil
	}
	if v.session != nil {
		v.session.Stop()
		e.mu.Unlock()
		<-v.done
		e.mu.Lock()
	}
	if e.playback == v {
		e.playback = nil
	}
	e.mu.Unlock()
	return nil
}

func beginPlayback(ctx context.Context, c net.Conn, item api.FolderItem) error {
	stop := context.AfterFunc(ctx, func() { c.Close() })
	defer stop()
	c.SetDeadline(time.Now().Add(15 * time.Second))
	msg := binary.BigEndian.AppendUint32(append([]byte{streamFile, byte(len(item.ID))}, item.ID...), 0)
	if _, err := c.Write(msg); err != nil {
		return err
	}
	var h [17]byte
	if _, err := io.ReadFull(c, h[:1]); err != nil {
		return err
	}
	if h[0] == 0 {
		return api.Fail("ACCESS_LOST", i18n.Wire("folder.unavailable"))
	}
	if h[0] != streamFile {
		return api.Fail("INVALID_STREAM", i18n.Wire("playback.invalid"))
	}
	if _, err := io.ReadFull(c, h[1:]); err != nil {
		return err
	}
	if int64(binary.BigEndian.Uint64(h[1:])) != item.Size || int64(binary.BigEndian.Uint64(h[9:])) != item.Modified {
		return api.Fail("FILE_CHANGED", i18n.Wire("file.changed"))
	}
	return ctx.Err()
}

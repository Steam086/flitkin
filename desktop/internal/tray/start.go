//go:build windows || linux

package tray

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"sync/atomic"
	"time"

	"flitkin/internal/diag"
	"flitkin/internal/ipc"
)

type click struct {
	id    int32
	token string
}

func Start(parent context.Context, dir string, inbox func() (string, error), quit func()) func() {
	exe, err := os.Executable()
	desktop := ipc.DesktopPath(exe)
	if err != nil || !regular(desktop) {
		return func() {}
	}
	ctx, cancel := context.WithCancel(parent)
	done := make(chan struct{})
	clicks := make(chan click, 1)
	go func() {
		defer close(done)
		defer cancel()
		defer diag.Catch()
		run(ctx, dir, desktop, func(id int32, token string) {
			select {
			case clicks <- click{id, token}:
			default:
			}
		})
	}()
	// A custom inbox may be on a slow mount. Never block the shell callback.
	go func() {
		defer diag.Catch()
		var lastOpen time.Time
		var confirming atomic.Bool
		for {
			select {
			case <-ctx.Done():
				return
			case c := <-clicks:
				if c.id == quitID {
					if confirming.CompareAndSwap(false, true) {
						go func() {
							defer diag.Catch()
							defer confirming.Store(false)
							if confirmQuit(ctx, dir, desktop) && ctx.Err() == nil {
								quit()
							}
						}()
					}
					continue
				}
				if c.id == openID && time.Since(lastOpen) < time.Second {
					continue
				}
				cmd := command(c, desktop, inbox)
				if cmd == nil || ctx.Err() != nil {
					continue
				}
				if startAction(cmd) && c.id == openID {
					lastOpen = time.Now()
				}
			}
		}
	}()
	return func() {
		cancel()
		select {
		case <-done:
		case <-time.After(time.Second):
		}
	}
}

func startAction(cmd *exec.Cmd) bool {
	if err := cmd.Start(); err != nil {
		diag.Note(diag.Helper, err, diag.Detail{Stage: "helper_start"})
		return false
	}
	go func() {
		defer diag.Catch()
		if err := cmd.Wait(); err != nil {
			diag.Note(diag.Helper, err, diag.Detail{Stage: "helper_exit"})
		}
	}()
	return true
}

func command(c click, desktop string, inbox func() (string, error)) *exec.Cmd {
	switch c.id {
	case openID:
		if regular(desktop) {
			return openDesktop(desktop, c.token)
		}
	case inboxID:
		path, err := inbox()
		if err == nil && !filepath.IsAbs(path) {
			err = os.ErrInvalid
		}
		if err == nil {
			var info os.FileInfo
			info, err = os.Stat(path)
			if err == nil && !info.IsDir() {
				err = os.ErrInvalid
			}
		}
		if err != nil {
			diag.Note(diag.Helper, err, diag.Detail{Stage: "inbox_path"})
			return nil
		}
		return openFolder(path)
	}
	return nil
}

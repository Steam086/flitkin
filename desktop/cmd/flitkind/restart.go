package main

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"flitkin/internal/api"
	"flitkin/internal/core"
	"flitkin/internal/diag"
	"flitkin/internal/files"
	"flitkin/internal/i18n"
	"flitkin/internal/ipc"
)

func restartDaemon(ctx context.Context, dir string, l *ipc.Listener, engine *core.Engine, stopTray func()) error {
	failed := api.Fail("RESTART_FAILED", i18n.Wire("service.restartFailed"))
	path, err := os.Executable()
	if err != nil {
		return failed
	}
	before, err := os.Lstat(path)
	if err != nil || !before.Mode().IsRegular() {
		return failed
	}
	app := filepath.Dir(filepath.Dir(filepath.Dir(path)))
	if runtime.GOOS == "darwin" && filepath.Ext(app) == ".app" {
		verify, cancel := context.WithTimeout(ctx, 8*time.Second)
		defer cancel()
		if path != filepath.Join(app, "Contents/MacOS/flitkind") || !validUpdate(verify, app, path) {
			return failed
		}
	}
	result := api.Fail("BUSY", i18n.Wire("service.restartBusy"))
	l.WhileIdle(func() {
		engine.WhileIdle(func() {
			result = failed
			if current, err := ipc.ConfigDir(); err != nil || current != dir || ctx.Err() != nil {
				return
			}
			if now, err := os.Lstat(path); err != nil || !files.SameSource(before, now) {
				return
			}
			if err := replaceProcess(path, stopTray); err != nil {
				diag.Failure(diag.LocalService, err, diag.Detail{Stage: "exec"})
			}
		})
	})
	return result
}

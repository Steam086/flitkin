//go:build windows || linux

package main

import (
	"context"

	"flitkin/internal/core"
	"flitkin/internal/tray"
)

func startTray(ctx context.Context, dir string, engine *core.Engine, quit func()) func() {
	return tray.Start(ctx, dir, engine.InboxDirectory, quit)
}

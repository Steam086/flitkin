package main

import (
	"context"
	"errors"
	"os"

	"flitkin/internal/api"
	"flitkin/internal/core"
	"flitkin/internal/diag"
	"flitkin/internal/i18n"
	"flitkin/internal/ipc"
	"flitkin/internal/notices"
)

const desktopBusNotifications = false

func arrivalNotice(locale i18n.Locale, n api.InboxNotice) systemNotice {
	return arrivalSummary(locale, n)
}

func installNotifications(ctx context.Context, dir string, engine *core.Engine) {
	exe, err := os.Executable()
	if err != nil {
		return
	}
	desktop := ipc.DesktopPath(exe)
	if desktop == "" {
		return
	}
	watchNotices(dir, engine, func(m systemNotice) {
		if ctx.Err() != nil || m.OfferUntil == 0 && notices.Foreground(desktop) {
			return
		}
		if err := notices.Send(desktop, m.Title, m.Body, m.OfferUntil); err != nil && !errors.Is(err, os.ErrNotExist) && !errors.Is(err, os.ErrPermission) {
			diag.Warn(diag.Notification, err)
		}
	})
}

func notificationAction(string, string) error { return os.ErrInvalid }

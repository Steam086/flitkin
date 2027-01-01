package main

import (
	"context"
	"os"

	"flitkin/internal/api"
	"flitkin/internal/core"
	"flitkin/internal/desktopbus"
	"flitkin/internal/diag"
	"flitkin/internal/i18n"
	"flitkin/internal/tray"
)

const desktopBusNotifications = true

func arrivalNotice(locale i18n.Locale, n api.InboxNotice) systemNotice {
	return arrivalSummary(locale, n)
}

func installNotifications(ctx context.Context, dir string, engine *core.Engine) {
	open := tray.NotificationOpener()
	if open == nil {
		return
	}
	watchNotices(dir, engine, func(m systemNotice) {
		if ctx.Err() != nil {
			return
		}
		if err := desktopbus.Notify(ctx, m.Title, m.Body, m.OfferUntil, open); err != nil && ctx.Err() == nil {
			diag.Note(diag.Notification, err, diag.Detail{Stage: "send"})
		}
	})
}

func notificationAction(string, string) error { return os.ErrInvalid }

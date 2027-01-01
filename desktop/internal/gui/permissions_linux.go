package gui

import (
	"context"

	"flitkin/internal/desktopbus"
	"flitkin/internal/i18n"
)

func (s *panel) initPermissions() {
	s.notifications.query = func(ctx context.Context, mode string) string {
		if mode == "--test" {
			if desktopbus.Notify(ctx, "FlitKin", i18n.Text("notice.example"), 0, nil) == nil {
				return "sent"
			}
			return ""
		}
		if desktopbus.Available(ctx) {
			return "available"
		}
		return "unavailable"
	}
}

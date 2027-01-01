package gui

import (
	"context"
	"os"

	"flitkin/internal/diag"
	"flitkin/internal/i18n"
	"flitkin/internal/notices"
	"golang.org/x/sys/windows"
)

func (s *panel) initPermissions() {
	s.notifications.query = queryNotificationPermission
}

func openNotificationSettings() string {
	uri, _ := windows.UTF16PtrFromString("ms-settings:notifications")
	if windows.ShellExecute(0, nil, uri, nil, nil, windows.SW_SHOWNORMAL) != nil {
		return ""
	}
	return "opened"
}

func queryNotificationPermission(ctx context.Context, mode string) string {
	if ctx.Err() != nil {
		return ""
	}
	if mode == "--open" {
		return openNotificationSettings()
	}
	status, err := notices.Permission(mode == "--authorize")
	if err != nil {
		diag.Warn(diag.Notification, err)
		return ""
	}
	if mode == "--authorize" && status == "denied" {
		openNotificationSettings()
	}
	if status == "allowed" && (mode == "--test" || mode == "--authorize") {
		exe, err := os.Executable()
		if err == nil {
			err = notices.Send(exe, "FlitKin", i18n.Text("notice.example"), 0)
		}
		if err != nil {
			diag.Warn(diag.Notification, err)
		} else if mode == "--test" {
			return "sent"
		}
	}
	return status
}

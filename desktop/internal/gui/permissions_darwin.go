package gui

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"flitkin/internal/beacon"
	"flitkin/internal/i18n"
)

func (s *panel) initPermissions() {
	s.notifications.query = queryNotificationPermission
	s.bluetooth.query = queryBluetoothPermission
}

func openPrivacy(ctx context.Context, url string) string {
	if exec.CommandContext(ctx, "/usr/bin/open", url).Run() != nil {
		return ""
	}
	return "opened"
}

func permissionContext(ctx context.Context, mode string) (context.Context, context.CancelFunc) {
	timeout := 5 * time.Second
	if mode == "--authorize" {
		timeout = 2 * time.Minute
	}
	return context.WithTimeout(ctx, timeout)
}

func queryBluetoothPermission(ctx context.Context, mode string) string {
	ctx, cancel := permissionContext(ctx, mode)
	defer cancel()
	if mode == "--open" {
		return openPrivacy(ctx, "x-apple.systempreferences:com.apple.settings.PrivacySecurity.extension?Privacy_Bluetooth")
	}
	if mode == "--power" {
		return openPrivacy(ctx, "x-apple.systempreferences:com.apple.BluetoothSettings")
	}
	return beacon.BluetoothPermission(ctx, mode == "--authorize")
}

func queryNotificationPermission(ctx context.Context, mode string) string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	helper := filepath.Join(filepath.Dir(exe), "../Helpers/FlitKin Notifications.app/Contents/MacOS/FlitKinNotifications")
	ctx, cancel := permissionContext(ctx, mode)
	defer cancel()
	if mode == "--open" {
		return openPrivacy(ctx, "x-apple.systempreferences:com.apple.Notifications-Settings.extension?id=com.flitkin.notifications")
	}
	args := []string{mode}
	if mode == "--test" {
		args = append(args, i18n.Text("notice.example"))
	}
	data, err := exec.CommandContext(ctx, helper, args...).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}

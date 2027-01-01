package core

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"

	"flitkin/internal/i18n"
)

func systemClipboard(ctx context.Context, body []byte) error {
	return waylandClipboard(ctx, body, "text/plain;charset=utf-8")
}

func systemImageClipboard(ctx context.Context, body []byte) error {
	return waylandClipboard(ctx, body, "image/png")
}

func waylandClipboard(ctx context.Context, body []byte, mime string) error {
	if os.Getenv("WAYLAND_DISPLAY") == "" {
		return errors.New(i18n.Wire("clipboard.wayland"))
	}
	cmd := exec.CommandContext(ctx, "wl-copy", "--type", mime)
	cmd.Stdin = bytes.NewReader(body)
	return cmd.Run()
}

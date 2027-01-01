package gui

import (
	"context"
	"errors"
	"testing"

	"flitkin/internal/api"
	"flitkin/internal/i18n"
)

func TestWindowsBeaconFallbackPreservesPairDialog(t *testing.T) {
	old := advertise
	defer func() { advertise = old }()
	testBeaconFallbackPreservesPairDialog(t, func() func() {
		fail := make(chan struct{})
		advertise = func(ctx context.Context, n api.Nearby, ready func()) error {
			select {
			case <-fail:
				return errors.New(i18n.Text("bluetooth.discovery"))
			case <-ctx.Done():
				return nil
			}
		}
		return func() { close(fail) }
	})
}

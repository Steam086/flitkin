//go:build linux || windows

package gui

import (
	"context"

	"flitkin/internal/api"
	"flitkin/internal/beacon"
)

var hasBeacon = beacon.Available()

var advertise = func(ctx context.Context, n api.Nearby, ready func()) error {
	return beacon.Advertise(ctx, n, ready, false)
}

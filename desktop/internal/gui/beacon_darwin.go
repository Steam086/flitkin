package gui

import (
	"context"

	"flitkin/internal/api"
	"flitkin/internal/beacon"
)

const hasBeacon = true

var advertise = func(ctx context.Context, n api.Nearby, ready func()) error {
	return beacon.Advertise(ctx, n, ready, false)
}

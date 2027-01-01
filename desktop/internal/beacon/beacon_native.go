//go:build linux || windows

package beacon

import (
	"context"

	"flitkin/internal/api"
	"flitkin/internal/diag"
)

func Background() func(context.Context, api.Nearby) error {
	if !Available() {
		return nil
	}
	return func(ctx context.Context, n api.Nearby) error {
		return Advertise(ctx, n, func() { diag.Info(diag.LANBluetooth) }, true)
	}
}

var radio = make(chan struct{}, 1)

func Advertise(ctx context.Context, n api.Nearby, ready func(), _ bool) error {
	ctx, cancel := context.WithDeadline(ctx, n.Until)
	defer cancel()
	select {
	case radio <- struct{}{}:
		defer func() { <-radio }()
	case <-ctx.Done():
		return nil
	}
	if ctx.Err() != nil {
		return nil
	}
	err := advertise(ctx, n, ready)
	if err == nil || ctx.Err() != nil {
		return nil
	}
	return discoveryError(err)
}

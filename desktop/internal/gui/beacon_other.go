//go:build !darwin && !linux && !windows

package gui

import (
	"context"
	"flitkin/internal/api"
)

const hasBeacon = false

func advertise(context.Context, api.Nearby, func()) error { return nil }

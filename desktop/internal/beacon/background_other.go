//go:build !darwin && !linux && !windows

package beacon

import (
	"context"

	"flitkin/internal/api"
)

func Background() func(context.Context, api.Nearby) error { return nil }

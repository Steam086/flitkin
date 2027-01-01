//go:build !windows && !linux

package main

import (
	"context"

	"flitkin/internal/core"
)

func startTray(context.Context, string, *core.Engine, func()) func() { return func() {} }

//go:build !darwin && !windows && !linux

package main

import (
	"context"
	"os"

	"flitkin/internal/core"
)

func installNotifications(context.Context, string, *core.Engine) {}
func notificationAction(string, string) error                    { return os.ErrInvalid }

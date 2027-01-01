//go:build !darwin && !linux

package core

import (
	"context"
	"os"
)

func verifyDirectory(context.Context, *os.File, *directoryData, *scanRequest, func(directoryRow) error) (bool, error) {
	return false, nil
}

func restampDirectory(f *os.File) directoryVersion { return directoryStamp(f) }

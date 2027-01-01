//go:build !darwin && !windows

package core

import "os"

func thumbnailAvailable(os.FileInfo) bool { return true }

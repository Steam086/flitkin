//go:build !darwin && !linux && !windows

package core

import "os"

type mediaVersion struct{}

func mediaFileVersion(*os.File) mediaVersion { return mediaVersion{} }

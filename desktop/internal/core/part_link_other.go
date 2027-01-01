//go:build !linux && !darwin

package core

import "os"

func sameDisk(*os.File, *os.Root) bool { return false }

func linkPart(*os.File, *os.Root, string) error { return os.ErrInvalid }

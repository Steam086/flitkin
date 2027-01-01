//go:build unix

package main

import (
	"os"
	"syscall"
)

func replaceProcess(path string, _ func()) error {
	return syscall.Exec(path, os.Args, os.Environ())
}

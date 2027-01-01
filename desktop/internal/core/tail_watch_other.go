//go:build !windows

package core

import "syscall"

var tailWatchAttrs *syscall.SysProcAttr

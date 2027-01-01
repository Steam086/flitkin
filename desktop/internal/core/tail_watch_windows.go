package core

import (
	"syscall"

	"golang.org/x/sys/windows"
)

var tailWatchAttrs = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW}

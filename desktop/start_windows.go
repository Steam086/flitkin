package main

import (
	"os/exec"
	"syscall"

	"flitkin/internal/notices"
)

func managed(string) (bool, error) { return false, nil }

func detach(c *exec.Cmd) { c.SysProcAttr = &syscall.SysProcAttr{CreationFlags: 0x08000000} }

func focusDesktop() bool { return notices.FocusDesktop() }

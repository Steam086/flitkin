package main

import (
	"os"
	"os/exec"
	"runtime"
	"syscall"
)

func replaceProcess(path string, stopTray func()) error {
	// The child waits for EOF before competing for the configuration lock.
	reader, writer, err := os.Pipe()
	if err != nil {
		return err
	}
	defer reader.Close()
	defer writer.Close()
	cmd := exec.Command(path, "--handoff")
	cmd.Stdin = reader
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: 0x08000000}
	if err := cmd.Start(); err != nil {
		return err
	}
	stopTray()
	runtime.KeepAlive(writer)
	os.Exit(0)
	return nil
}

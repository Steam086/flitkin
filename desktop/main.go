package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"runtime"
	"time"

	"flitkin/internal/beacon"
	"flitkin/internal/diag"
	"flitkin/internal/gui"
	"flitkin/internal/i18n"
	"flitkin/internal/ipc"
)

func main() {
	if len(os.Args) == 2 && os.Args[1] == "--notification" && focusDesktop() {
		return
	}
	dir, err := ipc.ConfigDir()
	if runtime.GOOS == "linux" && len(os.Args) == 2 && os.Args[1] == "--confirm-quit" {
		if err == nil && gui.ConfirmQuit(dir) {
			fmt.Println("quit")
		}
		return
	}
	os.Exit(diag.Run(dir, diag.Desktop, func() int {
		if beacon.IsWorker(os.Args) {
			defer diag.CatchWorker("beacon")
			if failure := beacon.Worker(); failure != nil {
				diag.Note(diag.Helper, failure, diag.Detail{Stage: "beacon"})
				return 1
			}
			return 0
		}
		if err == nil {
			err = run(dir)
		}
		if err != nil {
			diag.Error(diag.FailedStart, err)
			key := "diagnostics.launchFailed"
			if config, ok := err.(ipc.ConfigError); ok {
				key = string(config)
			}
			fmt.Fprintln(os.Stderr, i18n.Load(dir).Text(key))
			return 1
		}
		return 0
	}))
}

func run(dir string) error {
	i18n.SetLanguage(i18n.Load(dir))
	client, err := ipc.New(dir)
	if err != nil {
		return err
	}
	state, err := client.Snapshot()
	if err != nil {
		diag.Warn(diag.LocalService, err)
		var op *net.OpError
		if !errors.As(err, &op) || op.Op != "dial" || op.Timeout() || errors.Is(err, os.ErrPermission) {
			return fmt.Errorf(i18n.Text("daemon.connect"), err)
		}
		if err = startDaemon(); err != nil {
			return err
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		for ctx.Err() == nil {
			select {
			case <-ctx.Done():
				err = ctx.Err()
				continue
			case <-time.After(100 * time.Millisecond):
			}
			if state, err = client.SnapshotContext(ctx); err == nil {
				break
			}
		}
		if err != nil {
			return fmt.Errorf(i18n.Text("daemon.connect"), err)
		}
	}
	diag.Info(diag.LocalService)
	return gui.Run(client, state, dir)
}

func startDaemon() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if handled, err := managed(exe); handled || err != nil {
		return err
	}
	cmd := exec.Command(ipc.DaemonPath(exe))
	detach(cmd)
	if err = cmd.Start(); err != nil {
		return fmt.Errorf(i18n.Text("daemon.start"), err)
	}
	return cmd.Process.Release()
}

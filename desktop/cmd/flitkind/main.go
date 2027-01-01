package main

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"runtime"
	"syscall"

	"flitkin/internal/api"
	"flitkin/internal/core"
	"flitkin/internal/diag"
	"flitkin/internal/i18n"
	"flitkin/internal/ipc"
)

//go:embed search-licenses.txt
var searchLicenses string

func main() {
	if runtime.GOOS == "windows" && len(os.Args) == 2 && os.Args[1] == "--handoff" {
		if _, err := os.Stdin.Read(make([]byte, 1)); err != io.EOF {
			os.Exit(1)
		}
		os.Args = os.Args[:1]
	}
	dir, err := ipc.ConfigDir()
	if len(os.Args) > 1 {
		if len(os.Args) == 3 && os.Args[1] == "--notification-action" && err == nil {
			if notificationAction(dir, os.Args[2]) != nil {
				os.Exit(1)
			}
			return
		}
		if len(os.Args) == 2 {
			switch os.Args[1] {
			case "--search-licenses":
				fmt.Print(searchLicenses)
				return
			case "-h", "--help", "help":
				fmt.Println(i18n.LoadCLI(dir).Text("daemon.help"))
				return
			case "--version", "version":
				fmt.Println(api.Version)
				return
			}
		}
		fmt.Fprintln(os.Stderr, i18n.LoadCLI(dir).Text("daemon.help"))
		os.Exit(2)
	}
	os.Exit(diag.Run(dir, diag.Service, func() int {
		ready := false
		if err == nil {
			err = run(dir, &ready)
		}
		if err != nil {
			if ready {
				diag.Failure(diag.LocalService, err, diag.Detail{Stage: "serve", Reason: "serve_failed"})
			} else {
				diag.Failure(diag.FailedStart, err, diag.Detail{Stage: "startup", Reason: "startup_failed"})
			}
			locale := i18n.LoadCLI(dir)
			if config, ok := err.(ipc.ConfigError); ok {
				fmt.Fprintln(os.Stderr, locale.Text(string(config)))
			} else if errors.Is(err, syscall.EWOULDBLOCK) {
				fmt.Fprintln(os.Stderr, locale.Text("daemon.locked"))
			} else {
				fmt.Fprintln(os.Stderr, locale.Text("daemon.launchFailed"))
			}
			return 1
		}
		return 0
	}))
}

func run(dir string, ready *bool) error {
	cache, err := os.UserCacheDir()
	if err != nil {
		return err
	}
	diag.Configuration(i18n.Load(dir), false)
	l, err := ipc.Listen(dir)
	if err != nil {
		return err
	}
	defer l.Close()
	signals, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ctx, shutdown := context.WithCancel(signals)
	defer shutdown()
	engine, err := core.Start(ctx, dir, cache)
	if err != nil {
		return err
	}
	defer engine.Close()
	diag.Info(diag.Preferences)
	*ready = true
	diag.Notice(diag.LocalService, diag.Detail{Stage: "ready"})
	installNotifications(ctx, dir, engine)
	var stopTray func()
	l.EnableRestart(func(ctx context.Context) error { return restartDaemon(ctx, dir, l, engine, stopTray) })
	stopTray = startTray(ctx, dir, engine, func() {
		if err := l.MarkQuit(); err != nil {
			diag.Warn(diag.LocalService, err)
			return
		}
		shutdown()
	})
	defer stopTray()
	go watchUpdate(ctx, l, engine)
	err = l.Serve(ctx, engine)
	if ctx.Err() != nil {
		reason := "stopped"
		if signals.Err() != nil {
			reason = "signal"
		}
		diag.Notice(diag.LocalService, diag.Detail{Stage: "shutdown", Reason: reason})
	}
	return err
}

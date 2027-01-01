package main

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"flitkin/internal/api"
	"flitkin/internal/core"
	"flitkin/internal/diag"
	"flitkin/internal/i18n"
)

const desktopBusNotifications = false

func arrivalNotice(locale i18n.Locale, n api.InboxNotice) systemNotice {
	m := arrivalSummary(locale, n)
	if n.Saved == 1 && len(n.Samples) == 1 {
		target, copyable := core.NotificationTarget(n.Samples[0])
		m.Target = target
		if copyable {
			m.Copy = locale.Text("notice.copy")
		}
	}
	return m
}

func installNotifications(ctx context.Context, dir string, engine *core.Engine) {
	exe, err := os.Executable()
	if err != nil {
		diag.Note(diag.Notification, err, diag.Detail{Stage: "inspect"})
		return
	}
	agent := filepath.Join(filepath.Dir(exe), "../Helpers/FlitKin Notifications.app/Contents/MacOS/FlitKinNotifications")
	watchNotices(dir, engine, notificationPoster(ctx, agent, 2*time.Second))
}

func notificationPoster(ctx context.Context, agent string, timeout time.Duration) func(systemNotice) {
	arrivals, requests := make(chan systemNotice, 8), make(chan systemNotice, 8)
	go func() {
		defer diag.Catch()
		deliverNotices(ctx, agent, timeout, arrivals, requests)
	}()
	return func(m systemNotice) {
		if ctx.Err() != nil {
			return
		}
		queue := arrivals
		if m.OfferUntil != 0 {
			if m.OfferUntil <= time.Now().Unix() {
				return
			}
			queue = requests
		}
		select {
		case queue <- m:
			return
		default:
		}
		// Keep the latest alerts during a burst, with separate space for approvals.
		select {
		case <-queue:
		default:
		}
		select {
		case queue <- m:
		default:
		}
	}
}

func deliverNotices(ctx context.Context, agent string, timeout time.Duration, arrivals, requests <-chan systemNotice) {
	var pipe io.WriteCloser
	var stop context.CancelFunc
	post := func(m systemNotice) {
		for range 2 {
			if ctx.Err() != nil || m.OfferUntil != 0 && m.OfferUntil <= time.Now().Unix() {
				return
			}
			if pipe == nil {
				child, cancel := context.WithCancel(ctx)
				cmd := exec.CommandContext(child, agent, "--listen")
				input, err := cmd.StdinPipe()
				if err != nil {
					cancel()
					diag.Note(diag.Notification, err, diag.Detail{Stage: "helper_pipe"})
					return
				}
				if err = cmd.Start(); err != nil {
					input.Close()
					cancel()
					diag.Note(diag.Notification, err, diag.Detail{Stage: "helper_start"})
					return
				}
				go func() {
					defer diag.Catch()
					defer cancel()
					if err := cmd.Wait(); err != nil && child.Err() == nil {
						diag.Note(diag.Notification, err, diag.Detail{Stage: "helper_exit"})
					}
				}()
				pipe, stop = input, cancel
			}
			timer := time.AfterFunc(timeout, stop)
			err := json.NewEncoder(pipe).Encode(m)
			expired := !timer.Stop()
			if err == nil && !expired {
				return
			}
			stop()
			pipe.Close()
			pipe = nil
			if ctx.Err() != nil {
				return
			}
			if expired {
				diag.Note(diag.Notification, context.DeadlineExceeded, diag.Detail{Stage: "helper_pipe", Reason: "timeout"})
				return
			}
			diag.Note(diag.Notification, err, diag.Detail{Stage: "helper_pipe"})
		}
	}
	for {
		select {
		case <-ctx.Done():
			return
		case m := <-requests:
			post(m)
		case m := <-arrivals:
			post(m)
		}
	}
}

func notificationAction(dir, action string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	i18n.SetLanguage(i18n.Load(dir))
	err := core.RunNotificationAction(ctx, dir, action)
	if err != nil {
		_, _ = io.WriteString(os.Stdout, i18n.Display(err.Error()))
	}
	return err
}

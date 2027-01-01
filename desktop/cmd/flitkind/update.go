package main

import (
	"context"
	"crypto/sha256"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"syscall"
	"time"

	"flitkin/internal/core"
	"flitkin/internal/diag"
	"flitkin/internal/files"
	"flitkin/internal/ipc"
)

// The daemon binary can change before the enclosing app is signed.
func watchUpdate(ctx context.Context, l *ipc.Listener, e *core.Engine) {
	defer diag.CatchWorker("update_watch")
	if runtime.GOOS != "darwin" {
		return
	}
	path, err := os.Executable()
	if err != nil {
		diag.Note(diag.Update, err, diag.Detail{Stage: "inspect"})
		return
	}
	app := filepath.Dir(filepath.Dir(filepath.Dir(path)))
	if filepath.Ext(app) != ".app" || path != filepath.Join(app, "Contents/MacOS/flitkind") {
		return
	}
	seen, err := os.Lstat(path)
	if err != nil || !seen.Mode().IsRegular() {
		diag.Note(diag.Update, err, diag.Detail{Stage: "inspect"})
		return
	}
	running, err := digest(path)
	if err != nil {
		diag.Note(diag.Update, err, diag.Detail{Stage: "inspect"})
		return
	}
	idle := func(f func()) { l.WhileIdle(func() { e.WhileIdle(f) }) }
	tick := time.NewTicker(5 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		next, err := os.Lstat(path)
		if err != nil || !next.Mode().IsRegular() || next.Mode()&0111 == 0 || files.SameSource(seen, next) {
			continue
		}
		ready := false
		idle(func() { ready = true })
		if !ready {
			continue
		}
		sum, err := digest(path)
		if err != nil {
			diag.Note(diag.Update, err, diag.Detail{Stage: "inspect"})
			continue
		}
		if sum == running {
			seen = next
			continue
		}
		if !validUpdate(ctx, app, path) {
			continue
		}
		idle(func() {
			if now, err := os.Lstat(path); err != nil || !files.SameSource(next, now) {
				return
			}
			if err := syscall.Exec(path, os.Args, os.Environ()); err != nil {
				diag.Failure(diag.Update, err, diag.Detail{Stage: "exec"})
			}
		})
	}
}

func digest(path string) ([sha256.Size]byte, error) {
	var sum [sha256.Size]byte
	f, err := os.Open(path)
	if err != nil {
		return sum, err
	}
	defer f.Close()
	h := sha256.New()
	_, err = io.Copy(h, f)
	h.Sum(sum[:0])
	return sum, err
}

func validUpdate(parent context.Context, app, path string) bool {
	ctx, cancel := context.WithTimeout(parent, 10*time.Second)
	defer cancel()
	verify := func(path, id string) bool {
		err := exec.CommandContext(ctx, "/usr/bin/codesign", "--verify", "--deep", "--strict",
			`-R=identifier "`+id+`"`, path).Run()
		if err != nil && parent.Err() == nil {
			diag.Note(diag.Update, err, diag.Detail{Stage: "verify", TimeoutMS: 10000})
		}
		return err == nil
	}
	return verify(app, "com.flitkin.desktop") && verify(path, "com.flitkin.daemon")
}

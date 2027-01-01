package ipc

import (
	"context"
	"crypto/rand"
	"errors"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"sync"

	"flitkin/internal/api"
	"flitkin/internal/diag"
	"flitkin/internal/i18n"
)

// ConfigError contains a localizable instruction, never a filesystem path.
type ConfigError string

func (e ConfigError) Error() string { return i18n.Wire(string(e)) }

func ConfigDir() (string, error) {
	base, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(base, "FlitKin")
	current, err := os.Lstat(dir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	if current != nil && (!current.IsDir() || !owned(current)) {
		return "", os.ErrPermission
	}
	return dir, nil
}

func endpoint(dir string) (string, error) {
	path := filepath.Join(dir, "run")
	if err := os.MkdirAll(path, 0700); err != nil {
		return "", err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return "", err
	}
	if !owned(info) || !info.IsDir() || runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0 {
		return "", i18n.Error("daemon.private")
	}
	return filepath.Join(path, "v1.sock"), nil
}

// Lock before opening the identity store or unlinking a stale socket.
type Listener struct {
	*net.UnixListener
	lock     *os.File
	sessions sync.RWMutex
	instance string
	restart  func(context.Context) error
}

func Listen(dir string) (*Listener, error) {
	path, err := endpoint(dir)
	if err != nil {
		return nil, err
	}
	lock, err := exclusive(path + ".lock")
	if err != nil {
		return nil, err
	}
	if st, err := os.Lstat(path); err == nil && st.Mode()&os.ModeSocket != 0 {
		os.Remove(path)
	}
	l, err := net.ListenUnix("unix", &net.UnixAddr{Net: "unix", Name: path})
	if err != nil {
		lock.Close()
		return nil, err
	}
	if runtime.GOOS != "windows" {
		if err = os.Chmod(path, 0600); err != nil {
			l.Close()
			lock.Close()
			return nil, err
		}
	}
	return &Listener{UnixListener: l, lock: lock}, nil
}

func (l *Listener) Close() error { l.UnixListener.Close(); return l.lock.Close() }

// EnableRestart binds requests to this process image, even across a same-PID exec.
func (l *Listener) EnableRestart(restart func(context.Context) error) {
	l.instance, l.restart = rand.Text(), restart
}

func (l *Listener) WhileIdle(update func()) {
	if l.sessions.TryLock() {
		defer l.sessions.Unlock()
		update()
	}
}

func (l *Listener) Serve(ctx context.Context, s api.Service) error {
	sessions, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(ctx, func() { l.UnixListener.Close() })
	defer stop()
	var wg sync.WaitGroup
	defer wg.Wait()
	defer cancel()
	for {
		c, err := l.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		wg.Go(func() {
			defer diag.Catch()
			l.serve(sessions, c, s)
		})
	}
}

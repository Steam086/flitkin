// Package player discovers and launches desktop players from the graphical session.
package player

import (
	"context"
	"errors"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
)

type App struct {
	ID, Name string
	program  string
	args     []string
}

var unavailable = errors.New("player unavailable")

func FromPath(path string) (App, error) {
	if !filepath.IsAbs(path) {
		return App{}, unavailable
	}
	info, err := os.Stat(path)
	if err != nil {
		return App{}, unavailable
	}
	name := filepath.Base(path)
	if runtime.GOOS == "darwin" && info.IsDir() && strings.EqualFold(filepath.Ext(name), ".app") {
		return App{path, strings.TrimSuffix(name, filepath.Ext(name)), "/usr/bin/open", []string{"-a", path}}, nil
	}
	if !info.Mode().IsRegular() || (runtime.GOOS == "windows" && !strings.EqualFold(filepath.Ext(name), ".exe")) ||
		runtime.GOOS != "windows" && info.Mode().Perm()&0111 == 0 {
		return App{}, unavailable
	}
	return App{ID: path, Name: name, program: path}, nil
}

func Installed(ctx context.Context, preferred string) []App {
	var apps []App
	add := func(id, name string, paths ...string) {
		for _, path := range paths {
			a, err := FromPath(path)
			if err != nil {
				continue
			}
			a.ID, a.Name = id, name
			apps = append(apps, a)
			return
		}
	}
	discover(ctx, add)
	if filepath.IsAbs(preferred) {
		if a, err := FromPath(preferred); err == nil {
			apps = append([]App{a}, slices.DeleteFunc(apps, func(v App) bool { return a.program == v.program && slices.Equal(a.args, v.args) })...)
		}
	}
	return apps
}

func find(name string) string {
	path, err := exec.LookPath(name)
	if err != nil {
		return ""
	}
	return path
}

func ValidURL(link string) bool {
	u, err := url.Parse(link)
	if err != nil || u.Scheme != "http" || u.Hostname() != "127.0.0.1" ||
		u.Path == "" || u.User != nil || u.ForceQuery || u.RawQuery != "" || u.Fragment != "" {
		return false
	}
	port, err := strconv.ParseUint(u.Port(), 10, 16)
	return err == nil && port != 0
}

func (a App) command(link string) (*exec.Cmd, error) {
	if a.program == "" || !ValidURL(link) {
		return nil, unavailable
	}
	args := slices.Clone(a.args)
	if strings.HasPrefix(a.ID, "flatpak:") {
		args = append(args, "run", strings.TrimPrefix(a.ID, "flatpak:"))
	}
	if a.ID == "mpv" && len(a.args) == 0 || a.ID == "flatpak:io.mpv.Mpv" {
		args = append(args, "--no-ytdl", "--no-save-position-on-quit", "--no-resume-playback", "--")
	}
	return exec.Command(a.program, append(args, link)...), nil
}

func (a App) Launch(link string) error {
	cmd, err := a.command(link)
	if err != nil || cmd.Start() != nil {
		return unavailable
	}
	// Launchers may exit after handing the URL to an existing process.
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		if err != nil {
			return unavailable
		}
	case <-time.After(250 * time.Millisecond):
	}
	return nil
}

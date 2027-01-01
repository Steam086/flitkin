package player

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
)

const localVideo = "http://127.0.0.1:12345/anonymous/video.mp4"

func TestPlayerCommand(t *testing.T) {
	for _, tc := range []struct {
		id   string
		args []string
		want []string
	}{
		{"vlc", nil, []string{localVideo}},
		{"iina", []string{"-a", "/Applications/An App.app"}, []string{"-a", "/Applications/An App.app", localVideo}},
		{"mpv", nil, []string{"--no-ytdl", "--no-save-position-on-quit", "--no-resume-playback", "--", localVideo}},
		{"flatpak:org.videolan.VLC", nil, []string{"run", "org.videolan.VLC", localVideo}},
		{"flatpak:io.mpv.Mpv", nil, []string{"run", "io.mpv.Mpv", "--no-ytdl", "--no-save-position-on-quit", "--no-resume-playback", "--", localVideo}},
	} {
		a := App{ID: tc.id, program: "Player Path", args: tc.args}
		cmd, err := a.command(localVideo)
		if err != nil || !slices.Equal(cmd.Args[1:], tc.want) {
			t.Fatal(tc.id, err)
		}
		for _, link := range []string{"", "--flag", "http://localhost:80/movie", "https://127.0.0.1:1234/movie", "file:///movie", "http://127.0.0.1/movie", "http://a@127.0.0.1:80/movie", localVideo + "?q=1", localVideo + "#a", "http://127.0.0.1:80", "http://127.0.0.1:0/movie", "http://127.0.0.1:65536/movie"} {
			if _, err := a.command(link); err == nil {
				t.Error("invalid launch accepted", link)
			}
		}
	}
}

func TestManualPlayerPath(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "测试 player & (1).exe")
	if err := os.WriteFile(path, []byte("#!/bin/sh\nexit 1\n"), 0700); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{dir, "player.exe", path + " --flag", path + "-missing"} {
		if _, err := FromPath(bad); err == nil {
			t.Fatal("invalid path accepted")
		}
	}
	a, err := FromPath(path)
	if err != nil || a.ID != path || a.Name != filepath.Base(path) {
		t.Fatal(a, err)
	}
	cmd, err := a.command(localVideo)
	if err != nil || cmd.Path != path || !slices.Equal(cmd.Args, []string{path, localVideo}) {
		t.Fatal("expected separate executable and URL arguments")
	}
	if err := a.Launch(localVideo); err != unavailable {
		t.Error("launch failure was hidden or exposed arguments")
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(path, 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := FromPath(path); err == nil {
			t.Fatal("non-executable path accepted")
		}
	}
}

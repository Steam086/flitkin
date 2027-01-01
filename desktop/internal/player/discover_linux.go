package player

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

func discover(ctx context.Context, add func(string, string, ...string)) {
	home, _ := os.UserHomeDir()
	for _, name := range []string{"mpv", "VLC"} {
		id := strings.ToLower(name)
		add(id, name, find(id), filepath.Join(home, ".local", "bin", id), "/usr/bin/"+id, "/snap/bin/"+id)
	}
	flatpak := find("flatpak")
	if flatpak == "" {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 700*time.Millisecond)
	defer cancel()
	output, _ := exec.CommandContext(ctx, flatpak, "list", "--app", "--columns=application").Output()
	for _, id := range strings.Fields(string(output)) {
		switch id {
		case "io.mpv.Mpv":
			add("flatpak:"+id, "mpv · Flatpak", flatpak)
		case "org.videolan.VLC":
			add("flatpak:"+id, "VLC · Flatpak", flatpak)
		}
	}
}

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
	ctx, cancel := context.WithTimeout(ctx, 750*time.Millisecond)
	defer cancel()
	paths, _ := exec.CommandContext(ctx, "/usr/bin/mdfind", "-0", "kMDItemCFBundleIdentifier == 'com.colliderli.iina' || kMDItemCFBundleIdentifier == 'org.videolan.vlc' || kMDItemCFBundleIdentifier == 'io.mpv'").Output()
	for _, name := range []string{"IINA", "VLC", "mpv"} {
		bundle := name + ".app"
		candidates := []string{filepath.Join("/Applications", bundle), filepath.Join(home, "Applications", bundle)}
		for path := range strings.SplitSeq(string(paths), "\x00") {
			if strings.EqualFold(filepath.Base(path), bundle) {
				candidates = append(candidates, path)
			}
		}
		if name == "mpv" {
			candidates = append(candidates, find("mpv"), "/opt/homebrew/bin/mpv", "/usr/local/bin/mpv")
		}
		add(strings.ToLower(name), name, candidates...)
	}
}

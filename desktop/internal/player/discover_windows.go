package player

import (
	"context"
	"os"
	"path/filepath"

	"golang.org/x/sys/windows/registry"
)

func discover(_ context.Context, add func(string, string, ...string)) {
	for _, app := range []struct{ id, name, dir, exe string }{
		{"vlc", "VLC", `VideoLAN\VLC`, "vlc.exe"},
		{"potplayer", "PotPlayer", `DAUM\PotPlayer`, "PotPlayerMini64.exe"},
		{"potplayer32", "PotPlayer (32-bit)", `DAUM\PotPlayer`, "PotPlayerMini.exe"},
		{"mpv", "mpv", "mpv", "mpv.exe"},
	} {
		var paths []string
		for _, hive := range []registry.Key{registry.CURRENT_USER, registry.LOCAL_MACHINE} {
			k, err := registry.OpenKey(hive, `Software\Microsoft\Windows\CurrentVersion\App Paths\`+app.exe, registry.QUERY_VALUE)
			if err == nil {
				path, _, _ := k.GetStringValue("")
				k.Close()
				paths = append(paths, path)
			}
		}
		for _, root := range []string{"ProgramFiles", "ProgramFiles(x86)", "LOCALAPPDATA"} {
			dir := os.Getenv(root)
			if root == "LOCALAPPDATA" {
				dir = filepath.Join(dir, "Programs")
			}
			paths = append(paths, filepath.Join(dir, app.dir, app.exe))
		}
		add(app.id, app.name, append(paths, find(app.exe))...)
	}
}

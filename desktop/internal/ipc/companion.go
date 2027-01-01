package ipc

import (
	"path/filepath"
	"strings"
)

func DaemonPath(exe string) string {
	name := "flitkind"
	if suffix, ok := strings.CutPrefix(filepath.Base(exe), "flitkin-"); ok && suffix != "desktop" && suffix != "desktop.exe" {
		name += "-" + suffix
	}
	if filepath.Ext(exe) == ".exe" && filepath.Ext(name) != ".exe" {
		name += ".exe"
	}
	return filepath.Join(filepath.Dir(exe), name)
}

func DesktopPath(daemon string) string {
	base := filepath.Base(daemon)
	name := "flitkin-desktop"
	if suffix, ok := strings.CutPrefix(base, "flitkind-"); ok {
		name = "flitkin-" + suffix
	} else if base == "flitkind.exe" {
		name = "flitkin.exe"
	} else if base != "flitkind" {
		return ""
	}
	return filepath.Join(filepath.Dir(daemon), name)
}

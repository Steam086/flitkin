package tray

import (
	"os"
	"time"

	"flitkin/internal/i18n"
)

const (
	labelRefresh = 5 * time.Second
	statusID     = 1
	openID       = 2
	inboxID      = 3
	separatorID  = 4
	quitID       = 5
)

type labels struct{ status, open, inbox, quit string }

func menuLabels(dir string) labels {
	locale := i18n.Load(dir)
	return labels{locale.Text("tray.running"), locale.Text("tray.open"), locale.Text("tray.inbox"), locale.Text("tray.quit")}
}

func regular(path string) bool {
	info, err := os.Lstat(path)
	return err == nil && info.Mode().IsRegular()
}

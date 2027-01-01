package notices

import (
	"encoding/json"
	"os"
	"path/filepath"

	"flitkin/internal/files"
)

// The window writes these fields atomically with the rest of ui-prefs.json.
type Preferences struct {
	LinuxNotifications bool `json:"linuxNotifications,omitempty"`
	MuteArrivals       bool `json:"muteArrivals,omitempty"`
	MuteOffers         bool `json:"muteOffers,omitempty"`
}

func PreferencesPath(dir string) string { return filepath.Join(dir, "ui-prefs.json") }

func Load(dir string) Preferences {
	data, err := files.ReadMetadata(PreferencesPath(dir), 64<<10)
	if os.IsNotExist(err) {
		return Preferences{}
	}
	var p *Preferences
	if err != nil || json.Unmarshal(data, &p) != nil || p == nil {
		return Preferences{MuteArrivals: true, MuteOffers: true}
	}
	return *p
}

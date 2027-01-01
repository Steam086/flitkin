package gui

import (
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/egoist/mygo/ui"

	"flitkin/internal/diag"
	fileops "flitkin/internal/files"
)

// Exclude graphite from automatic assignment so online devices don't look offline by default.
const autoFolderPaletteCount = 7

type folderColorStore struct {
	path    string
	peers   map[string]string
	unsaved bool
}

func loadFolderColors(dir string) folderColorStore {
	store := folderColorStore{peers: map[string]string{}}
	if dir == "" {
		return store
	}
	store.path = filepath.Join(dir, "folder-colors.json")
	data, err := fileops.ReadMetadata(store.path, folderColorBytes)
	if err != nil {
		if !os.IsNotExist(err) {
			diag.Warn(diag.Preferences, err)
		}
		return store
	}
	var raw map[string]string
	if err := json.Unmarshal(data, &raw); err != nil {
		diag.Warn(diag.Preferences, err)
		return store
	}
	for pin, id := range raw {
		p := folderPaletteByID(id)
		if pin != "" && p.id == id {
			store.peers[pin] = p.id
		}
	}
	return store
}

func (f folderColorStore) palette(pin string) folderPalette {
	if f.peers == nil {
		return folderPalettes[0]
	}
	return folderPaletteByID(f.peers[pin])
}

func (f *folderColorStore) ensure(pins []string) bool {
	if len(pins) == 0 {
		return false
	}
	if f.peers == nil {
		f.peers = map[string]string{}
	}
	var counts [autoFolderPaletteCount]int
	for _, pin := range pins {
		id, ok := f.peers[pin]
		if !ok {
			continue
		}
		for i := range autoFolderPaletteCount {
			if folderPalettes[i].id == id {
				counts[i]++
				break
			}
		}
	}
	changed := false
	for _, pin := range pins {
		if pin == "" {
			continue
		}
		if id, ok := f.peers[pin]; ok && folderPaletteByID(id).id == id {
			continue
		}
		best := 0
		for i := 1; i < autoFolderPaletteCount; i++ {
			if counts[i] < counts[best] {
				best = i
			}
		}
		f.peers[pin] = folderPalettes[best].id
		counts[best]++
		changed = true
	}
	return changed
}

func (s *panel) ensureDeviceColors() {
	if len(s.list) == 0 {
		return
	}
	missing := false
	for _, p := range s.list {
		if p.Pin == "" {
			continue
		}
		if id, ok := s.folderColors.peers[p.Pin]; !ok || folderPaletteByID(id).id != id {
			missing = true
			break
		}
	}
	if !missing {
		return
	}
	pins := make([]string, len(s.list))
	for i, p := range s.list {
		pins[i] = p.Pin
	}
	if s.folderColors.ensure(pins) && s.folderColors.path != "" {
		s.saveFolderColors()
	}
}

func (s *panel) setFolderColor(pin, id string) {
	f := &s.folderColors
	if f.peers == nil {
		f.peers = map[string]string{}
	}
	f.peers[pin] = folderPaletteByID(id).id
	s.saveFolderColors()
}

func (s *panel) forgetFolderColor(pin string) {
	f := &s.folderColors
	if f.peers == nil {
		return
	}
	if _, ok := f.peers[pin]; !ok {
		return
	}
	delete(f.peers, pin)
	s.saveFolderColors()
}

func (f *folderColorStore) save() error {
	data, err := json.Marshal(f.peers)
	if err != nil {
		return err
	}
	return saveSetting(f.path, data, folderColorBytes)
}

func (s *panel) peerPalette(pin string) folderPalette {
	return s.folderColors.palette(pin)
}

func (s *panel) peerFolderColor(t *ui.Theme, pin string) ui.Color {
	return s.folderColors.palette(pin).icon(t.Dark)
}

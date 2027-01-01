package gui

import (
	"maps"
	"os"
	"path/filepath"
	"sync"

	"github.com/egoist/mygo"

	"flitkin/internal/diag"
	"flitkin/internal/privatefile"
)

const (
	smallSettingBytes = 64 << 10
	folderColorBytes  = 4 << 20
)

func saveSetting(path string, data []byte, limit int) error {
	if path == "" {
		return os.ErrNotExist
	}
	if len(data) >= limit {
		return os.ErrInvalid
	}
	file, err := privatefile.CreateTemp(filepath.Dir(path), ".settings-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, err = file.Write(append(data, '\n'))
	closeErr := file.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(file.Name(), path)
}

type settingsWriter struct {
	mu       sync.Mutex
	running  bool
	pending  func() error
	sequence uint64

	restore func()
}

func (w *settingsWriter) enqueue(save func() error) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.pending = save
	w.sequence++
	if w.running {
		return false
	}
	w.running = true
	return true
}

func (w *settingsWriter) drain(update func(func()), failed *bool) {
	for {
		w.mu.Lock()
		save, sequence := w.pending, w.sequence
		if save == nil {
			w.running = false
			w.mu.Unlock()
			return
		}
		w.pending = nil
		w.mu.Unlock()

		err := save()
		if err != nil {
			diag.Warn(diag.Preferences, err)
		}
		restore := w.restore
		update(func() {
			w.mu.Lock()
			defer w.mu.Unlock()
			if sequence == w.sequence {
				if err != nil && restore != nil {
					restore()
				}
				*failed = err != nil
			}
		})
	}
}

func (s *panel) writeSetting(w *settingsWriter, save func() error, failed *bool, restore func()) {
	if w.enqueue(func() error {
		if err := save(); err != nil {
			return err
		}
		w.restore = restore
		return nil
	}) {
		s.fileTask(func(update func(func())) { w.drain(update, failed) })
	}
}

func (s *panel) loadSettings(dir string) {
	s.appearance = loadAppearance(dir)
	s.prefs = loadUIPrefs(dir)
	s.offlineOpen = s.prefs.ExpandOffline
	if dir != "" {
		s.appearanceWriter.restore = s.restoreAppearance(s.appearance.mode)
		s.prefsWriter.restore = s.restoreUIPrefs(s.prefs)
	}
}

func (s *panel) restoreAppearance(mode mygo.ThemeSource) func() {
	return func() {
		s.appearance.mode = mode
		if s.win != nil {
			mygo.Theme.SetSource(mode)
		}
	}
}

func (s *panel) restoreUIPrefs(prefs uiPrefs) func() {
	return func() {
		if prefs.ExpandOffline != s.prefs.ExpandOffline {
			s.offlineOpen = prefs.ExpandOffline
		}
		s.prefs = prefs
	}
}

func (s *panel) saveAppearance() {
	snapshot := s.appearance
	s.writeSetting(&s.appearanceWriter, snapshot.save, &s.appearance.unsaved, s.restoreAppearance(snapshot.mode))
}

func (s *panel) saveUIPrefs() {
	snapshot := s.prefs
	s.writeSetting(&s.prefsWriter, snapshot.save, &s.prefs.unsaved, s.restoreUIPrefs(snapshot))
}

func (s *panel) saveFolderColors() {
	snapshot := s.folderColors
	snapshot.peers = maps.Clone(snapshot.peers)
	s.writeSetting(&s.colorsWriter, snapshot.save, &s.folderColors.unsaved, nil)
}

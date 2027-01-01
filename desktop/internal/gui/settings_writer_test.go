package gui

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"flitkin/internal/notices"
)

func TestPreferenceRecoveryKeepsNoticeChoices(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "ui-prefs.json")
	for _, raw := range []string{`{"muteArrivals":`, `null`, `{"inboxSeconds":"bad","muteOffers":true}`} {
		if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
		p := loadUIPrefs(dir)
		if !p.unsaved || p.Preferences != notices.Load(dir) || !p.MuteOffers {
			t.Fatalf("GUI and notification settings diverged for %q: %+v", raw, p)
		}
		p.reset()
		p.Density = densityCompact
		if p.save() == nil {
			t.Fatal("overwrote unreadable preferences")
		}
		if saved, err := os.ReadFile(path); err != nil || string(saved) != raw {
			t.Fatal("changed original", err)
		}
	}
	const original = `{"muteArrivals":true,"future":{"v":42},"density":"compact"}`
	if err := os.WriteFile(path, []byte(original), 0600); err != nil {
		t.Fatal(err)
	}
	p := loadUIPrefs(dir)
	for _, reset := range []bool{false, true} {
		p.Player = "vlc"
		if reset {
			p.reset()
		}
		if err := p.save(); err != nil {
			t.Fatal(err)
		}
		var fields map[string]json.RawMessage
		data, err := os.ReadFile(path)
		if err != nil || json.Unmarshal(data, &fields) != nil || string(fields["future"]) != `{"v":42}` ||
			notices.Load(dir).MuteArrivals == reset || loadUIPrefs(dir).compact() == reset {
			t.Fatal("unknown or notification fields changed", string(data), err)
		}
	}
}

func TestSettingsWriterCoalescesAndReportsOnlyCurrentSnapshot(t *testing.T) {
	var writer settingsWriter
	var failed bool
	var saved []int
	var updates []func()
	started, release := make(chan struct{}), make(chan struct{})
	if !writer.enqueue(func() error {
		close(started)
		<-release
		saved = append(saved, 0)
		return errors.New("disk unavailable")
	}) {
		t.Fatal("first write did not schedule a worker")
	}
	var tasks sync.WaitGroup
	tasks.Go(func() {
		writer.drain(func(update func()) { updates = append(updates, update) }, &failed)
	})
	<-started
	for i := 1; i <= 1000; i++ {
		if writer.enqueue(func() error { saved = append(saved, i); return nil }) {
			t.Error("concurrent worker")
		}
	}
	close(release)
	tasks.Wait()
	if !slices.Equal(saved, []int{0, 1000}) || len(updates) != 2 {
		t.Fatalf("saved %v, callbacks %d", saved, len(updates))
	}
	updates[1]()
	updates[0]()
	if failed || !writer.enqueue(func() error { return errors.New("disk full") }) {
		t.Fatal("stale write changed the newest result or worker did not stop")
	}
	writer.drain(func(f func()) { f() }, &failed)
	if !failed {
		t.Fatal("current write error was lost")
	}
}

func TestSettingsBoundReadsAndKeepLastGoodFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "ui-prefs.json")
	raw := []byte(`{"density":"compact"}` + strings.Repeat(" ", smallSettingBytes-len(`{"density":"compact"}`)-1))
	if err := saveSetting(path, raw, smallSettingBytes); err != nil {
		t.Fatal(err)
	}
	if err := saveSetting(path, append(raw, ' '), smallSettingBytes); !errors.Is(err, os.ErrInvalid) {
		t.Fatal("oversized setting accepted")
	}
	if !loadUIPrefs(dir).compact() {
		t.Fatal("failed write replaced valid preferences")
	}
	if err := os.WriteFile(path, append(raw, ' ', ' '), 0600); err != nil {
		t.Fatal(err)
	}
	if loadUIPrefs(dir).compact() {
		t.Fatal("oversized preferences loaded")
	}
	if err := os.WriteFile(filepath.Join(dir, "appearance"), []byte("dark"+strings.Repeat(" ", smallSettingBytes)), 0600); err != nil {
		t.Fatal(err)
	}
	if loadAppearance(dir).mode != loadAppearance("").mode {
		t.Fatal("oversized theme loaded")
	}
	store := loadFolderColors(dir)
	store.peers[strings.Repeat("a", folderColorBytes)] = folderPalettes[1].id
	if err := store.save(); !errors.Is(err, os.ErrInvalid) {
		t.Fatal("oversized palette persisted")
	}
}

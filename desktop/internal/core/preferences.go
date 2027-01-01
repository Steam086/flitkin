package core

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"strings"

	"flitkin/internal/api"
	"flitkin/internal/diag"
	fileops "flitkin/internal/files"
	"flitkin/internal/i18n"
	"flitkin/internal/privatefile"
)

type preferences struct {
	Favorites        favoritesList `json:",omitempty"`
	Aliases          map[string]string
	Inbox            string
	TailDiscoverable bool `json:",omitempty"`
}

func (e *Engine) loadPreferences() error {
	b, err := fileops.ReadMetadata(filepath.Join(e.d.dir, "preferences"), maxPreferences)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := checkStorageSchema(b, false); err != nil {
		return err
	}
	var next preferences
	if err := json.Unmarshal(b, &next); err != nil {
		return err
	}
	e.settings = next
	if path := next.Inbox; path != "" {
		e.d.inbox.Store(&path)
	} else {
		e.d.inbox.Store(nil)
	}
	return nil
}

func (e *Engine) savePreferences(p preferences) error {
	if len(p.Favorites) > maxFavorites {
		return errMetadataSize
	}
	path := filepath.Join(e.d.dir, "preferences")
	b, err := fileops.ReadMetadata(path, maxPreferences)
	if err == nil {
		if err = checkStorageSchema(b, false); err != nil {
			return err
		}
		if err = json.Unmarshal(b, new(preferences)); err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	fields, err := mergeRecord(b, struct {
		SchemaVersion int `json:"schemaVersion"`
		preferences
	}{storageSchema, p})
	if err != nil {
		return err
	}
	f, err := privatefile.CreateTemp(e.d.dir, ".prefs-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = writeMetadata(f, fields, maxPreferences)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if err = os.Rename(f.Name(), path); err == nil {
		e.settings = p
	}
	return err
}

func (e *Engine) SetAlias(name, pin string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if n, err := api.DeviceName(name); err != nil || n != name || strings.ContainsAny(name, ":/") {
		return errors.New(i18n.Wire("alias.invalid"))
	}
	p := e.settings
	p.Aliases = maps.Clone(p.Aliases)
	if p.Aliases == nil {
		p.Aliases = map[string]string{}
	}
	if pin == "" {
		if p.Aliases[name] == "" {
			return errors.New(i18n.Wire("alias.missing"))
		}
		delete(p.Aliases, name)
	} else {
		if c := e.phones[pin]; c == nil || c.phone.expired() {
			return errUnknown
		}
		if old := p.Aliases[name]; old != "" && old != pin {
			return errors.New(i18n.Wire("alias.exists"))
		}
		p.Aliases[name] = pin
	}
	return e.savePreferences(p)
}

func (d *desktop) inboxDir() string {
	if p := d.inbox.Load(); p != nil {
		return *p
	}
	return defaultInboxDir()
}

func defaultInboxDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, "Downloads", "FlitKin")
}

// Only create the default inbox. A missing custom folder may be an unmounted drive.
func (e *Engine) InboxDirectory() (string, error) {
	if path := e.d.inbox.Load(); path != nil {
		return *path, nil
	}
	dir := defaultInboxDir()
	return dir, os.MkdirAll(dir, 0700)
}

func (e *Engine) SetInbox(path string) (result error) {
	ctx := e.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	task := diag.BeginContext(ctx, diag.Destination, 0, 0)
	defer task.Complete(&result)
	ctx = diag.WithTask(ctx, task)
	if !filepath.IsAbs(path) {
		return inboxFailure("inbox_path", nil)
	}
	probe, err := e.d.prepareTarget(ctx, folderTarget{dir: path}, func(ctx context.Context, f *preparedDownload) error {
		f.phase.Store("inbox_path")
		real, err := filepath.EvalSymlinks(path)
		if err != nil {
			return inboxFailure("inbox_path", err)
		}
		f.target.dir = real
		f.phase.Store("inbox_open")
		f.target.root, err = e.d.preparation.open(real)
		if err != nil {
			return inboxFailure("inbox_open", err)
		}
		if fileops.Overlaps(real, e.d.dir) {
			return inboxFailure("inbox_overlap", nil)
		}
		return f.openTarget(ctx, &e.d.preparation, false)
	})
	if err != nil {
		if errors.Is(err, errInboxUnwritable) {
			return err
		}
		return inboxFailure("inbox_prepare", err)
	}
	real := probe.target.dir
	probe.close(e.d)
	e.mu.Lock()
	defer e.mu.Unlock()
	p := e.settings
	p.Inbox = real
	if err = e.savePreferences(p); err != nil {
		return atStage("inbox_save", err)
	}
	e.d.inbox.Store(&real)
	return nil
}

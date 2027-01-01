package core

import (
	"os"
	"path/filepath"
	"time"

	"flitkin/internal/api"
	"flitkin/internal/diag"
	fileops "flitkin/internal/files"
	"flitkin/internal/i18n"
	"flitkin/internal/privatefile"
)

func (d *desktop) noteAccess(pin string, tail bool, action, alias, relative string) {
	if !validPin(pin) {
		return
	}
	d.accessMu.Lock()
	defer d.accessMu.Unlock()
	route := i18n.Wire("route.lan")
	if tail {
		route = "Tailscale"
	}
	row := api.FolderAccess{At: time.Now(), Route: route, Action: action, Name: filepath.Join(alias, relative)}
	path := d.accessPath(pin)
	rows, err := readAccess(path)
	if err != nil {
		diag.Warn(diag.History, err)
		return
	}
	if action == i18n.Wire("action.thumbnail") && len(rows) > 0 {
		prev := rows[0]
		age := row.At.Sub(prev.At)
		if prev.Action == action && prev.Name == row.Name && prev.Route == route && age >= 0 && age <= time.Minute {
			return
		}
	}
	rows = append([]api.FolderAccess{row}, rows[:min(maxAccessRows-1, len(rows))]...)
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		diag.Warn(diag.History, err)
		return
	}
	f, err := privatefile.CreateTemp(dir, ".access-")
	if err != nil {
		diag.Warn(diag.History, err)
		return
	}
	defer os.Remove(f.Name())
	err = writeMetadata(f, rows, maxAccessLog)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Rename(f.Name(), path)
	}
	if err != nil {
		diag.Warn(diag.History, err)
	}
}

func (d *desktop) accessPath(pin string) string {
	return filepath.Join(d.dir, "folder-access", pin+".json")
}

func readAccess(path string) ([]api.FolderAccess, error) {
	data, err := fileops.ReadMetadata(path, maxAccessLog)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return metadataRows[api.FolderAccess](data, maxAccessRows)
}

func (e *Engine) FolderActivity(pin string, clear bool) ([]api.FolderAccess, error) {
	if !validPin(pin) {
		return nil, errUnknown
	}
	e.d.accessMu.Lock()
	defer e.d.accessMu.Unlock()
	path := e.d.accessPath(pin)
	if clear {
		err := os.Remove(path)
		if os.IsNotExist(err) {
			err = nil
		}
		return nil, err
	}
	return readAccess(path)
}

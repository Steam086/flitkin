package core

import (
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"flitkin/internal/api"
	"flitkin/internal/files"
	"flitkin/internal/i18n"
)

type folderGrant struct {
	api.FolderGrant
	Directory string
}
type folderGrants []folderGrant

func (p device) shared() folderGrants {
	if p.Expires != 0 {
		return nil
	}
	var active folderGrants
	for i, group := range []*folderGrants{p.Folders, p.Deposits} {
		if group == nil {
			continue
		}
		for _, g := range *group {
			if g.Frozen || !validAccess(g.Access) || (i == 1) != (g.Access == api.DropOnly) {
				continue
			}
			if g.Until == 0 || time.Now().UnixMilli() < g.Until {
				active = append(active, g)
			}
		}
	}
	return active
}

func (p device) managedFolders() folderGrants {
	list := p.shared()
	if p.Expires == 0 && p.FrozenFolders != nil {
		now := time.Now().UnixMilli()
		for _, g := range *p.FrozenFolders {
			if g.Frozen && validAccess(g.Access) && (g.Until == 0 || g.Until > now) {
				list = append(list, g)
			}
		}
	}
	return list
}

func (d *desktop) folderPeer(pin string) (device, error) {
	p, err := d.readPair(pin)
	if err != nil || p.Expires != 0 {
		return device{}, errors.New(i18n.Wire("grant.trusted"))
	}
	return p, nil
}

func (e *Engine) Folders(pin string) ([]api.FolderGrant, error) {
	e.d.pairs.Lock()
	defer e.d.pairs.Unlock()
	p, err := e.d.folderPeer(pin)
	if err != nil {
		return nil, err
	}
	var out []api.FolderGrant
	for _, g := range p.managedFolders() {
		out = append(out, g.FolderGrant)
	}
	return out, nil
}

func validAccess(s string) bool { return s == "" || s == api.AddFiles || s == api.DropOnly }

func (e *Engine) GrantFolder(pin string, g api.FolderGrant) error {
	if g.Frozen || !validAccess(g.Access) || !filepath.IsAbs(g.Path) || g.Until != 0 && g.Until <= time.Now().UnixMilli() || files.ValidateName(g.Name, files.MaxNameBytes) != nil {
		return errors.New(i18n.Wire("grant.invalid"))
	}
	g.Path = filepath.Clean(g.Path)
	info, err := files.Snapshot(g.Path)
	if err != nil || !info.IsDir() || !files.Shareable(info) || filepath.Dir(g.Path) == g.Path {
		return errors.New(i18n.Wire("grant.folder"))
	}
	path, err := filepath.EvalSymlinks(g.Path)
	if err != nil || filepath.Dir(path) == path {
		return errors.New(i18n.Wire("grant.location"))
	}
	if files.Overlaps(path, e.d.dir) {
		return errors.New(i18n.Wire("grant.private"))
	}
	f, err := os.Open(path)
	if err != nil {
		return errors.New(i18n.Wire("grant.unreadable"))
	}
	defer f.Close()
	opened, err := files.SourceInfo(f)
	if err != nil || !files.SameIdentity(info, opened) {
		return errors.New(i18n.Wire("grant.changed"))
	}
	key, err := files.DirectoryID(f)
	if err != nil {
		return errors.New(i18n.Wire("grant.identity"))
	}
	g.Path, g.ID = path, rand.Text()
	return e.changeFolders(pin, func(p device, list folderGrants) (folderGrants, error) {
		if len(list) >= maxGrants {
			return nil, errors.New(i18n.Wire("grant.limit"))
		}
		if err := checkFolderSettings(p, list, g); err != nil {
			return nil, err
		}
		for _, v := range list {
			if v.Name == g.Name || v.Directory == key {
				return nil, errors.New(i18n.Wire("grant.duplicate"))
			}
		}
		return append(list, folderGrant{g, key}), nil
	})
}

func checkFolderSettings(p device, list folderGrants, g api.FolderGrant) error {
	if g.Tail && p.Policy == "" {
		return errors.New(i18n.Wire("grant.enableTail"))
	}
	if !g.Tail && p.Policy == "tail" {
		return errors.New(i18n.Wire("grant.tailOnly"))
	}
	for _, v := range list {
		if v.ID != g.ID && (v.Access == api.DropOnly) != (g.Access == api.DropOnly) && files.Overlaps(g.Path, v.Path) {
			return errors.New(i18n.Wire("grant.nested"))
		}
	}
	return nil
}

func (e *Engine) UpdateFolder(pin string, before, after api.FolderGrant) error {
	next := before
	next.Access, next.Tail, next.Frozen, next.Until = after.Access, after.Tail, after.Frozen, after.Until
	if next != after || !validAccess(next.Access) {
		return errors.New(i18n.Wire("grant.restricted"))
	}
	return e.changeFolders(pin, func(p device, list folderGrants) (folderGrants, error) {
		for i := range list {
			if list[i].FolderGrant != before {
				continue
			}
			if next.Until != 0 && next.Until <= time.Now().UnixMilli() {
				return nil, errors.New(i18n.Wire("grant.invalid"))
			}
			if !next.Frozen || next.Access != before.Access || next.Tail != before.Tail || next.Until != before.Until {
				if err := checkFolderSettings(p, list, next); err != nil {
					return nil, err
				}
			}
			list[i].FolderGrant = next
			return list, nil
		}
		return nil, errors.New(i18n.Wire("grant.expired"))
	})
}

func (e *Engine) RevokeFolder(pin, id string) error {
	id = strings.TrimPrefix(id, sortPrefix)
	return e.changeFolders(pin, func(p device, list folderGrants) (folderGrants, error) {
		for i, g := range list {
			if g.ID == id {
				return append(list[:i], list[i+1:]...), nil
			}
		}
		return list, nil
	})
}

func (e *Engine) changeFolders(pin string, change func(device, folderGrants) (folderGrants, error)) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.d.pairs.Lock()
	defer e.d.pairs.Unlock()
	c := e.phones[pin]
	p, err := e.d.folderPeer(pin)
	if c == nil || err != nil || c.phone.Expires != 0 {
		return errUnknown
	}
	previous := p.shared()
	next, err := change(p, p.managedFolders())
	if err != nil {
		return err
	}
	p.Folders, p.Deposits, p.FrozenFolders = nil, nil, nil
	for _, g := range next {
		group := &p.Folders
		if g.Frozen {
			group = &p.FrozenFolders
		} else if g.Access == api.DropOnly {
			group = &p.Deposits
		}
		if *group == nil {
			*group = new(folderGrants)
		}
		**group = append(**group, g)
	}
	if err = e.d.save(p); err != nil {
		return errors.New(i18n.Wire("grant.save"))
	}
	c.phone.Folders, c.phone.Deposits, c.phone.FrozenFolders = p.Folders, p.Deposits, p.FrozenFolders
	active := p.shared()
	e.d.browser.prune(pin, slices.DeleteFunc(previous, func(g folderGrant) bool {
		if slices.Contains(active, g) {
			return false
		}
		e.d.browser.invalidateGrants(folderGrants{g})
		return true
	}))
	return nil
}

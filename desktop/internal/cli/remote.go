package cli

import (
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"

	"flitkin/internal/api"
	"flitkin/internal/files"
	"flitkin/internal/i18n"
)

func (c *command) remote() error {
	if err := c.require("remote"); err != nil {
		return err
	}
	if len(c.args) < 3 {
		return usage()
	}
	op, paths := c.args[1], c.args[2:]
	b := api.Batch{Kind: op, Recursive: c.has("recursive")}
	q := api.RemoteRequest{Op: op, Recursive: b.Recursive}
	if op == "favorite" || op == "search" || b.Recursive {
		if err := c.require(api.RemoteTree); err != nil {
			return err
		}
	}
	switch op {
	case "favorite":
		return c.favorite()
	case "search":
		if !c.valid(4, 4) || strings.TrimSpace(paths[1]) == "" {
			return usage()
		}
		q.Query = paths[1]
		paths = paths[:1]
	case "ls", "mkdir":
		if !c.valid(3, 3) {
			return usage()
		}
	case api.Download, api.Upload:
		maxArgs := api.MaxBatchFiles + 2
		if op == api.Upload {
			maxArgs++
		}
		if !c.valid(3, maxArgs, "dry-run", "wait-online", "no-wait", "timeout", "detach", "recursive", "tree-hash") ||
			b.Recursive && (op != api.Download || len(paths) != 1) {
			return usage()
		}
		if c.has("tree-hash") {
			b.TreeHash = strings.ToLower(c.flags["tree-hash"])
			if !b.Recursive || len(b.TreeHash) != 64 {
				return usage()
			}
			if _, err := hex.DecodeString(b.TreeHash); err != nil {
				return usage()
			}
		}
		if err := c.require("jobs"); err != nil {
			return err
		}
		if _, err := c.timeout(); err != nil {
			return err
		}
	default:
		return usage()
	}
	if op == api.Upload {
		if len(paths) < 2 {
			return usage()
		}
		for _, src := range paths[:len(paths)-1] {
			path, err := filepath.Abs(src)
			if err != nil {
				return err
			}
			st, err := os.Lstat(path)
			if err != nil || !st.Mode().IsRegular() {
				return api.Fail("FILE_CHANGED", i18n.Text("remote.uploadFiles"))
			}
			if _, err = files.Metadata(st.Name(), st.Size()); err != nil {
				return err
			}
			b.Files = append(b.Files, api.File{Path: path})
		}
		paths = paths[len(paths)-1:]
	}
	var d api.Device
	for _, raw := range paths {
		target, path, grant, err := c.remotePath(raw, op, b.Recursive)
		if err != nil {
			return err
		}
		if grant != "" && len(paths) != 1 {
			return api.Fail("INVALID_ARGUMENT", i18n.Text("remote.favoritePath"))
		}
		if d.Pin != "" && d.Pin != target.Pin {
			return api.Fail("INVALID_ARGUMENT", i18n.Text("remote.singleDevice"))
		}
		d, b.GrantID = target, grant
		b.Remote = append(b.Remote, path)
	}
	if d.Expires != 0 {
		return api.Fail("TRUST_REQUIRED", i18n.Text("remote.trusted"))
	}
	c.out["paths"] = b.Remote
	if op == api.Download || op == api.Upload {
		if !c.has("dry-run") {
			return c.submit(d, b)
		}
	}
	q.Paths, q.GrantID = b.Remote, b.GrantID
	page, err := c.Remote(c.ctx, d.Pin, q)
	if err != nil {
		return err
	}
	switch op {
	case "search":
		rows := []result{}
		for _, m := range page.Matches {
			row := result{"path": m.Path, "grant_id": m.GrantID, "type": "directory"}
			if m.Size >= 0 {
				row["bytes"], row["type"] = m.Size, "file"
			}
			if m.Modified > 0 {
				row["modified_ms"] = m.Modified
			}
			rows = append(rows, row)
		}
		c.out["matches"], c.out["truncated"], c.out["route"] = rows, page.More, route(page.Route)
		c.out["target"] = c.deviceOutput(d)
		return nil
	case "ls":
		items := []result{}
		for _, item := range page.Items {
			row := result{"name": item.Name, "directory": item.Size < 0}
			if item.Size >= 0 {
				row["bytes"] = item.Size
			}
			if b.Remote[0] == "/" {
				access := item.Access()
				if access == "" {
					access = "read"
				}
				row["access"] = access
			} else {
				row["modified_ms"] = item.Modified
			}
			items = append(items, row)
		}
		c.out["items"], c.out["route"] = items, route(page.Route)
		return nil
	case "mkdir":
		c.out["name"], c.out["route"] = page.Saved, route(page.Route)
		return c.receipt(nil, "created", d.Pin, "")
	case api.Download:
		b.Items = page.Items
		if b.Recursive {
			if page.Tree == nil || len(page.Tree.Files) != len(b.Items) {
				return api.Fail("UNSUPPORTED_CAPABILITY", i18n.Text("daemon.update"))
			}
			c.out["tree_hash"] = page.Tree.Hash
			c.out["directories"] = page.Tree.Directories
			c.out["recursive"] = true
			for i, path := range page.Tree.Files {
				b.Items[i].Name = path
			}
		}
	}
	return c.submit(d, b)
}

// A saved fingerprint must bypass alias and prefix matching.
func (c *command) remotePath(raw, op string, recursive bool) (api.Device, string, string, error) {
	if token, path, ok := strings.Cut(raw, ":/"); ok && token != "" {
		d, err := c.device(token)
		return d, "/" + path, "", err
	}
	if !strings.HasPrefix(raw, "@") {
		return api.Device{}, "", "", usage()
	}
	if err := c.require(api.RemoteTree); err != nil {
		return api.Device{}, "", "", err
	}
	id, child, sub := strings.Cut(raw[1:], "/")
	if id == "" || sub && child == "" {
		return api.Device{}, "", "", usage()
	}
	list, err := c.Favorites(c.ctx, api.FavoriteRequest{Op: "list"})
	if err != nil {
		return api.Device{}, "", "", err
	}
	for _, f := range list {
		if f.ID != id {
			continue
		}
		path := f.Path
		if sub {
			if !f.Directory {
				return api.Device{}, "", "", usage()
			}
			path += "/" + child
		} else {
			wantDirectory := op != api.Download || recursive
			if wantDirectory != f.Directory || op == "mkdir" {
				return api.Device{}, "", "", api.Fail("WRONG_TYPE", i18n.Text("remote.favoriteType"))
			}
		}
		for _, d := range c.state.Devices {
			if d.Pin == f.Pin && f.GrantID != "" {
				return d, path, f.GrantID, nil
			}
		}
		return api.Device{}, "", "", api.Fail("DEVICE_NOT_FOUND", i18n.Text("remote.favoriteDevice"))
	}
	return api.Device{}, "", "", api.Fail("FAVORITE_NOT_FOUND", i18n.Text("remote.favoriteMissing"))
}

func (c *command) favorite() error {
	q := api.FavoriteRequest{Op: c.args[2]}
	switch {
	case q.Op == "list" && c.valid(3, 4):
		if len(c.args) == 4 {
			d, err := c.device(c.args[3])
			if err != nil {
				return err
			}
			q.Pin = d.Pin
		}
	case q.Op == "remove" && c.valid(4, 4):
		q.ID = strings.TrimPrefix(c.args[3], "@")
	case q.Op == "add" && c.valid(4, 4):
		token, path, ok := strings.Cut(c.args[3], ":/")
		if !ok || path == "" {
			return usage()
		}
		d, err := c.device(token)
		if err != nil {
			return err
		}
		if d.Expires != 0 {
			return api.Fail("TRUST_REQUIRED", i18n.Text("remote.trusted"))
		}
		q.Pin, q.Path = d.Pin, "/"+path
	default:
		return usage()
	}
	list, err := c.Favorites(c.ctx, q)
	if err != nil {
		return err
	}
	rows := []result{}
	for _, f := range list {
		rows = append(rows, result{"id": f.ID, "pin": f.Pin, "path": f.Path, "grant_id": f.GrantID, "directory": f.Directory})
	}
	c.out["favorites"] = rows
	return nil
}

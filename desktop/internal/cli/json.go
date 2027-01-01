package cli

import (
	"flitkin/internal/api"
	"flitkin/internal/i18n"
)

func (c *command) diagnosticOutput(d api.Diagnostic) any {
	d = displayDiagnostic(d)
	if !c.has("json") {
		return d
	}
	r := result{"at": d.At, "micros": d.Micros, "origin": d.Origin, "path": d.Path,
		"peer_ip": d.PhoneIP, "peer_node": d.PhoneNode, "desktop_ip": d.DesktopIP, "desktop_node": d.DesktopNode}
	if d.TailWarning != "" {
		r["tail_warning"] = d.TailWarning
	}
	return r
}

func transferJSON(t api.Transfer) result {
	r := result{"id": t.ID, "batch_id": t.BatchID, "at": t.At, "pin": t.Pin, "peer": t.Peer,
		"name": t.Name, "bytes": t.Size, "direction": t.Direction, "route": route(t.Route),
		"status": t.Status, "elapsed_ms": t.ElapsedMillis, "one_shot": t.OneShot,
		"temporary": t.Temporary, "missing": t.Missing, "history_saved": !t.Unsaved}
	if t.Path != "" && !t.Temporary {
		r["path"] = t.Path
	}
	if t.Reason != "" {
		r["reason"] = i18n.Display(t.Reason)
	}
	if t.Digest != "" {
		r["sha256"] = t.Digest
	}
	return r
}

func (c *command) activeOutput(t *api.Transfer) any {
	if t == nil {
		return t
	}
	if !c.has("json") {
		display := displayTransfer(*t)
		return &display
	}
	r := transferJSON(*t)
	r["status"], r["history_saved"] = "running", false
	return r
}

func (c *command) offerOutput(o *api.Offer) any {
	if !c.has("json") || o == nil {
		return o
	}
	files := make([]result, len(o.Files))
	for i, f := range o.Files {
		files[i] = result{"name": f.Name, "bytes": f.Size}
	}
	return result{"id": o.ID, "name": o.Name, "pin": o.Pin, "until": o.Until, "files": files}
}

func (c *command) folderOutput(grants []api.FolderGrant) any {
	if !c.has("json") {
		return grants
	}
	rows := make([]result, len(grants))
	for i, g := range grants {
		access := g.Access
		if access == "" {
			access = "read"
		}
		rows[i] = result{"id": g.ID, "name": g.Name, "path": g.Path, "access": access,
			"paused": g.Frozen, "tail": g.Tail, "until": g.Until}
	}
	return rows
}

func (c *command) activityOutput(activity []api.FolderAccess) any {
	if !c.has("json") {
		rows := make([]api.FolderAccess, len(activity))
		for i, f := range activity {
			f.Action, f.Route = i18n.Display(f.Action), i18n.Display(f.Route)
			rows[i] = f
		}
		return rows
	}
	rows := make([]result, len(activity))
	for i, f := range activity {
		rows[i] = result{"at": f.At, "name": f.Name, "action": i18n.Display(f.Action), "route": route(f.Route)}
	}
	return rows
}

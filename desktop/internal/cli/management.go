package cli

import (
	"context"
	"fmt"
	"net/netip"
	"slices"
	"strconv"
	"strings"

	"flitkin/internal/api"
	"flitkin/internal/i18n"
	"github.com/skip2/go-qrcode"
)

func (c *command) manageDevice() error {
	a := c.args
	switch a[0] {
	case "rename":
		if !c.valid(3, 3, "icon") {
			return usage()
		}
	case "tail-address":
		if !c.valid(2, 3) {
			return usage()
		}
	case "rediscover":
		if !c.valid(2, 2) {
			return usage()
		}
		if !c.tty {
			return approval()
		}
	}
	d, err := c.device(a[1])
	if err != nil {
		return err
	}
	switch a[0] {
	case "rename":
		name, err := api.DeviceName(a[2])
		if err != nil {
			return api.Fail("INVALID_ARGUMENT", err.Error())
		}
		if !c.has("icon") {
			return c.receipt(c.Rename(d.Pin, name), "renamed", d.Pin, "")
		}
		icon := api.DeviceIcon(c.flags["icon"])
		if icon == "default" {
			icon = api.IconDefault
		}
		if !icon.Valid() {
			return usage()
		}
		return c.receipt(c.SetDeviceDisplay(d.Pin, name, icon), "renamed", d.Pin, "")
	case "tail-address":
		if len(a) == 3 {
			if _, err := netip.ParseAddr(strings.TrimSpace(a[2])); err != nil {
				if err := c.require(api.TailAuto); err != nil {
					return err
				}
			}
			return c.receipt(c.SetComputerTailIP(c.ctx, d.Pin, a[2]), "updated", d.Pin, "")
		}
		if !d.Inviter || d.Policy == "" {
			return api.Fail("UNAVAILABLE", i18n.Text("cli.tailInviter"))
		}
		if len(c.state.TailIPs) == 0 {
			return api.Fail("UNAVAILABLE", i18n.Text("address.waitTail"))
		}
		c.out["addresses"] = c.state.TailIPs
		return nil
	default:
		ctx, cancel := context.WithCancel(c.ctx)
		defer cancel()
		var qrErr error
		_, err = c.Rediscover(ctx, d.Pin, func(info api.Nearby) {
			qr, e := qrcode.New(info.Code, qrcode.Medium)
			if e != nil {
				qrErr = e
				cancel()
				return
			}
			fmt.Fprintln(c.log, qr.ToSmallString(false))
		})
		if qrErr != nil {
			return qrErr
		}
		if err == nil {
			c.out["status"] = "reachable"
		}
		return err
	}
}

func (c *command) history() error {
	a := c.args
	remove := len(a) == 3 && a[1] == "delete" && c.valid(3, 3, "yes")
	if remove && !c.canConfirm() {
		return confirmationRequired()
	}
	direction, status := c.flags["direction"], c.flags["status"]
	if !remove && !c.valid(1, 2, "search", "direction", "status", "limit", "all") ||
		!slices.Contains([]string{"", api.Sent, api.Received}, direction) ||
		!slices.Contains([]string{"", api.Confirmed, api.Failed, api.Uncertain, api.Stopped}, status) {
		return usage()
	}
	limit := 50
	if c.has("limit") {
		n, err := strconv.Atoi(c.flags["limit"])
		if err != nil || n <= 0 {
			return api.Fail("INVALID_ARGUMENT", i18n.Text("cli.badLimit"))
		}
		limit = n
	}
	pin := ""
	if len(a) == 2 {
		d, err := c.device(a[1])
		if err != nil {
			return err
		}
		pin = d.Pin
	}
	rows, err := c.History()
	if err != nil {
		return err
	}
	query := strings.ToLower(c.flags["search"])
	list := []api.Transfer{}
	total := 0
	for _, r := range rows {
		if r.OneShot && r.Peer == "" {
			r.Peer = i18n.Text("oneshot.peer")
		}
		if remove {
			if r.ID == "" || r.ID != a[2] {
				continue
			}
			if !c.confirm(i18n.Text("cli.removeRecord", r.ID, r.Name, r.Peer)) {
				return confirmationRequired()
			}
			removed, err := c.Delete([]string{r.ID})
			if err != nil {
				return err
			}
			if !removed[r.ID] {
				return api.Fail("DELETE_FAILED", i18n.Text("history.deleteFailed", 1))
			}
			return c.receipt(nil, "removed", r.Pin, r.ID)
		}
		if pin != "" && r.Pin != pin || direction != "" && direction != r.Direction || status != "" && status != r.Status {
			continue
		}
		if query == "" || strings.Contains(strings.ToLower(r.Name), query) || strings.Contains(strings.ToLower(r.Peer), query) {
			total++
			if c.has("all") || len(list) < limit {
				list = append(list, r)
			}
		}
	}
	if remove {
		return api.Fail("RECORD_NOT_FOUND", i18n.Text("history.invalid"))
	}
	c.out["total"], c.out["truncated"] = total, total > len(list)
	if c.has("json") {
		items := make([]result, len(list))
		for i, t := range list {
			items[i] = transferJSON(t)
		}
		c.out["history"] = items
	} else {
		for i, t := range list {
			list[i] = displayTransfer(t)
		}
		c.out["history"] = list
	}
	return nil
}

func (c *command) updateFolder(d api.Device, op, id string) error {
	if err := c.require("update-folder"); err != nil {
		return err
	}
	access := c.flags["access"]
	ttl := c.flags["ttl"]
	if op == "update" && access == "" && !c.has("lan-only") && !c.has("tailscale") && !c.has("ttl") ||
		c.has("ttl") && !validGrantTTL(ttl) {
		return usage()
	}
	switch access {
	case "", "read":
	case api.AddFiles, api.DropOnly:
		if err := c.require("folder-write"); err != nil {
			return err
		}
	default:
		return usage()
	}
	if !c.canConfirm() {
		return confirmationRequired()
	}
	if d.Expires != 0 {
		return api.Fail("TRUST_REQUIRED", i18n.Text("cli.shareTrusted"))
	}
	grants, err := c.Folders(d.Pin)
	if err != nil {
		return err
	}
	for _, g := range grants {
		if g.ID != id {
			continue
		}
		next := g
		if op != "update" {
			next.Frozen = op == "pause"
		}
		if access != "" {
			next.Access = access
			if access == "read" {
				next.Access = ""
			}
		}
		if c.has("lan-only") || c.has("tailscale") {
			next.Tail = c.has("tailscale")
		}
		expiry := i18n.Text("grant.keepExpiry")
		if ttl != "" {
			expiry = valueLabel(ttl)
		}
		if next == g && ttl == "" {
			return c.receipt(nil, "set", d.Pin, id)
		}
		label := next.Access
		if label == "" {
			label = "read"
		}
		if c.tty && g.Access == api.DropOnly && next.Access != api.DropOnly {
			fmt.Fprintln(c.log, i18n.Text("grant.visibility"))
		}
		if !c.confirm(i18n.Text("cli.updateGrant", d.Name, d.Pin, g.Name, g.Path, valueLabel(label), yesNo(next.Tail), yesNo(next.Frozen), expiry)) {
			return confirmationRequired()
		}
		if ttl != "" {
			next.Until = grantExpiry(ttl)
		}
		return c.receipt(c.UpdateFolder(d.Pin, g, next), "updated", d.Pin, id)
	}
	return api.Fail("GRANT_NOT_FOUND", i18n.Text("grant.expired"))
}

// The order matches the daemon's ClipSync permission bits.
var syncFields = []struct{ name, label string }{
	{"share-text", "sync.outText"}, {"share-image", "sync.outImage"},
	{"receive-text", "sync.inText"}, {"receive-image", "sync.inImage"},
	{"auto-copy", "sync.auto"}, {"direct", "sync.direct"},
}

func (c *command) clipboard() error {
	a := c.args
	if len(a) < 3 {
		return usage()
	}
	op := a[1]
	field := -1
	switch {
	case op == "allow" && c.valid(5, 5, "yes") && (a[4] == "on" || a[4] == "off"):
		for i, f := range syncFields {
			if f.name == a[3] {
				field = i
				break
			}
		}
		if field < 0 && a[3] != "write-text" && a[3] != "write-image" {
			return usage()
		}
	case op == "status" && c.valid(3, 3), (op == "push" || op == "pull") && c.valid(3, 3, "yes"):
	default:
		return usage()
	}
	if op != "status" && !c.canConfirm() {
		return confirmationRequired()
	}
	d, err := c.device(a[2])
	if err != nil {
		return err
	}
	if op == "status" {
		permissions := map[string]bool{"write-text": d.Clipboard, "write-image": d.ImageClipboard}
		for i, k := range syncFields {
			permissions[k.name] = d.ClipSync&(1<<i) != 0
		}
		if c.has("json") {
			fields := make(map[string]bool, len(permissions))
			for k, v := range permissions {
				fields[strings.ReplaceAll(k, "-", "_")] = v
			}
			permissions = fields
		}
		c.out["permissions"], c.out["ready"], c.out["pending"] = permissions, d.ClipReady, d.ClipNotice != ""
		c.out["clipboard_available"] = c.state.ClipboardAvailable
		return nil
	}
	if d.Expires != 0 {
		return api.Fail("TRUST_REQUIRED", i18n.Text("cli.clipTrusted"))
	}
	if op != "allow" || field >= 0 {
		if err := c.require("clip-sync"); err != nil {
			return err
		}
	}
	if op != "allow" {
		prompt := "cli.clipPush"
		if op == "pull" {
			prompt = "cli.clipPull"
		}
		if !c.confirm(i18n.Text(prompt, d.Name, d.Pin)) {
			return confirmationRequired()
		}
		if err := c.ClipAction(d.Pin, op, d.ClipNotice); err != nil {
			return err
		}
		if !c.tty {
			status := api.Received
			if op == "push" {
				status = api.Sent
			}
			return c.receipt(nil, status, d.Pin, "")
		}
		if op == "push" {
			fmt.Fprintln(c.log, i18n.Text("sync.sent"))
		} else {
			fmt.Fprintln(c.log, i18n.Text("sync.done"))
		}
		return nil
	}
	enable := a[4] == "on"
	if enable && a[3] == "auto-copy" && d.ClipSync&4 == 0 {
		return api.Fail("ACCESS_DENIED", i18n.Text("cli.needReceive"))
	}
	label := "clipboard.allowPC"
	if field >= 0 {
		label = syncFields[field].label
	} else if a[3] == "write-image" {
		label = "clipboard.allowImage"
	} else if !d.Manual {
		label = "clipboard.allowPhone"
	}
	if !c.confirm(i18n.Text("cli.clipPermission", d.Name, d.Pin, i18n.Text(label), yesNo(enable))) {
		return confirmationRequired()
	}
	switch a[3] {
	case "write-text":
		err = c.SetClipboard(d.Pin, enable)
	case "write-image":
		err = c.SetImageClipboard(d.Pin, enable)
	default:
		err = c.SetClipSync(d.Pin, field, enable)
	}
	return c.receipt(err, "updated", d.Pin, "")
}

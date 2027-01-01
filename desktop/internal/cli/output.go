package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"slices"
	"time"

	"flitkin/internal/api"
	"flitkin/internal/i18n"
)

var fieldLabels = map[string]string{
	"addresses": "cli.tailAddresses", "peer": "history.device", "saved": "cli.saved", "permissions": "cli.permissions", "ready": "cli.clipReady", "pending": "cli.clipPending",
	"connect_attempts": "cli.connectAttempts", "connect_issue": "cli.connectIssue",
	"active": "cli.active", "activity": "folder.activity", "aliases": "cli.aliases",
	"approval_required": "cli.approval", "bytes": "cli.bytes", "candidates": "cli.candidates",
	"capabilities": "cli.capabilities", "clipboard_available": "cli.clipboard", "count": "cli.count",
	"daemon_version": "cli.daemonVersion", "destination": "cli.destination", "device": "history.device",
	"devices": "nav.devices", "directories": "cli.directories", "discoverable": "cli.tailDiscoverable", "endpoint": "diagnostics.endpoint",
	"favorites": "favorite.title", "files": "cli.files", "folders": "folder.title", "history": "history.title",
	"inbox": "cli.inboxPath", "index": "cli.index", "ipc_version": "cli.ipcVersion", "items": "cli.items",
	"job_id": "cli.jobId", "jobs": "cli.jobs", "kind": "cli.kind", "lan_event": "cli.lanEvent",
	"lan_listener": "diagnostics.endpoint", "lan_peer": "diagnostics.peerLAN", "local_pin": "cli.localPin",
	"matches": "cli.matches", "name": "cli.name", "offer": "offer.title", "paths": "cli.paths", "pid": "cli.pid",
	"pin": "device.fingerprint", "policy": "route.preference", "receiving": "diagnostics.receiving",
	"recursive": "cli.recursive", "remaining_seconds": "cli.remaining", "requests": "cli.tailRequests", "route": "device.connection",
	"sample": "diagnostics.heading", "sending": "diagnostics.sending", "skipped": "cli.skipped",
	"status": "cli.historyStatus", "tail_available": "cliTail.available", "tail_peer": "diagnostics.peerTail", "target": "cli.target", "total": "cli.total",
	"transferred": "cli.transferred", "tree_hash": "cli.treeHash", "truncated": "cli.truncated", "version": "cli.version",
}

var valueLabels = map[string]string{
	"no_lan": "lan.required", "not_found": "phone.notFound", "handshake": "cli.handshake",
	"timeout": "cli.connectTimeout", "unreachable": "cli.unreachable",
	api.Sent: "history.sent", api.Received: "history.received", api.Send: "cli.send",
	api.Download: "action.download", api.Upload: "action.upload", api.Failed: "cli.failed",
	api.Stopped: "status.stopped", api.Confirmed: "cli.confirmed", api.Uncertain: "status.unconfirmed",
	"preview": "action.preview", "running": "cli.running", "submitted": "cli.submitted",
	"waiting": "cli.waiting", "not_started": "cli.notStarted", "cancel_requested": "cli.cancel",
	"reconnect_requested": "cli.reconnectRequested",
	"granted":             "cli.granted", "reachable": "cli.reachable", "file": "cli.file", "directory": "folder.label",
	"accepted": "cli.accepted", "rejected": "cli.rejected",
	"set": "cli.set", "removed": "cli.removed", "updated": "cli.updated", "created": "cli.created",
	"renamed": "cli.renamed", "revoked": "cli.revoked",
	"read": "access.read", api.AddFiles: "access.add", api.DropOnly: "access.drop",
	"trusted": "trust.trusted", "temporary": "trust.guest",
	"10m": "grant.tenMinutes", "1h": "grant.hour", "24h": "grant.day", "forever": "grant.forever",
	"auto": "route.auto", "tail": "route.tailOnly", "lan": "route.lan", "both": "route.both", "unknown": "status.unknown",
}

func valueLabel(value any) string {
	code, _ := value.(string)
	if code == "tailscale" {
		return "Tailscale"
	}
	if key, ok := valueLabels[code]; ok {
		return i18n.Text(key)
	}
	return i18n.Text("status.unknown")
}

func yesNo(value bool) string {
	if value {
		return i18n.Text("cli.yes")
	}
	return i18n.Text("cli.no")
}

func policyLabel(policy string) string {
	switch policy {
	case "", "lan":
		return i18n.Text("route.lanOnly")
	case "auto":
		return i18n.Text("route.preferLAN")
	default:
		return valueLabel(policy)
	}
}

func trustLabel(expires int64) string {
	if expires != 0 {
		return i18n.Text("trust.guest")
	}
	return i18n.Text("trust.trusted")
}

func displayDiagnostic(d api.Diagnostic) api.Diagnostic {
	d.Origin = i18n.Display(d.Origin)
	d.TailWarning = i18n.Display(d.TailWarning)
	return d
}

func displayPresence(p api.Presence) api.Presence {
	p.Text = i18n.Display(p.Text)
	p.TailIssue = i18n.Display(p.TailIssue)
	return p
}

func displayTransfer(t api.Transfer) api.Transfer {
	if t.OneShot && t.Peer == "" {
		t.Peer = i18n.Text("oneshot.peer")
	}
	t.Route = i18n.Display(t.Route)
	t.Reason = i18n.Display(t.Reason)
	return t
}

func printResult(w io.Writer, r result) {
	printDevice := func(d api.Device) {
		fmt.Fprintf(w, "%q  %s  %s\n", d.Name, d.Pin, trustLabel(d.Expires))
	}
	for _, key := range slices.Sorted(maps.Keys(r)) {
		label := key
		if k, ok := fieldLabels[key]; ok {
			label = i18n.Text(k)
		}
		if key == "total" && r["history"] != nil {
			label = i18n.Text("cli.totalRecords")
		}
		switch v := r[key].(type) {
		case fileSummary:
			fmt.Fprintln(w, i18n.Text("cli.fileSummary", v.Total, v.Confirmed, v.Failed, v.Uncertain, v.Stopped, v.NotStarted, v.Running))
		case []result:
			fmt.Fprintf(w, "%s (%d)\n", label, len(v))
			for _, item := range v {
				switch key {
				case "devices":
					presence, _ := item["presence"].(api.Presence)
					status := presence.Text
					switch {
					case item["online"] == true && presence.LANPeer != "" && presence.TailPeer != "":
						status = i18n.Text("status.onlineVia", i18n.Text("route.both"))
					case status == "" && item["online"] == true && presence.TailPeer != "":
						status = i18n.Text("status.onlineTail")
					case status == "" && item["online"] == true:
						status = i18n.Text("status.online")
					case status == "":
						status = i18n.Text("status.offline")
					}
					policy, _ := item["policy"].(string)
					expires, _ := item["expires"].(int64)
					kind := i18n.Text("status.unknown")
					switch item["os"] {
					case "android":
						kind = i18n.Text("rename.android")
					case "macos":
						kind = "macOS"
					case "linux":
						kind = "Linux"
					case "windows":
						kind = "Windows"
					default:
						if item["device_type"] == "computer" {
							kind = i18n.Text("device.computer")
						}
					}
					fmt.Fprintf(w, "  %q", item["name"])
					if aliases, _ := item["aliases"].([]string); len(aliases) > 0 {
						fmt.Fprintf(w, " %q", aliases)
					}
					fmt.Fprintf(w, "  %s  %s  %s  %s  %s\n", item["pin"], kind, status, policyLabel(policy), trustLabel(expires))
					if presence.TailIssue != "" {
						fmt.Fprintf(w, "    Tailscale: %s\n", presence.TailIssue)
					}
				case "jobs":
					fmt.Fprintf(w, "  %s  %s  %s\n", item["job_id"], valueLabel(item["kind"]), valueLabel(item["status"]))
				case "files":
					name := item["name"]
					if path, ok := item["relative_path"]; ok {
						name = path
					}
					fmt.Fprintf(w, "  %q  %d B  %s  %s\n", name, item["bytes"], valueLabel(item["status"]), valueLabel(item["route"]))
				case "favorites":
					fmt.Fprintf(w, "  @%s  %s  %q\n", item["id"], item["pin"], item["path"])
				case "matches":
					fmt.Fprintf(w, "  %q  %s\n", item["path"], valueLabel(item["type"]))
				case "requests":
					name := item["name"]
					if node, ok := item["peer_node"].(string); ok && node != "" {
						name = node
					}
					fmt.Fprintf(w, "  %s  %q  %s", item["id"], name, item["peer_ip"])
					if code, ok := item["code"].(string); ok {
						fmt.Fprintf(w, "  %s", formatTailCode(code))
					}
					fmt.Fprintf(w, "  %ds\n", item["remaining_seconds"])
				case "items":
					detail := i18n.Text("folder.label")
					if item["directory"] != true {
						detail = fmt.Sprintf("%d B", item["bytes"])
					}
					if access, ok := item["access"]; ok {
						detail += "  " + valueLabel(access)
					}
					if ms, ok := item["modified_ms"].(int64); ok && ms > 0 {
						detail += "  " + time.UnixMilli(ms).Local().Format(i18n.Text("date.long"))
					}
					fmt.Fprintf(w, "  %q  %s\n", item["name"], detail)
				}
			}
		case api.ServerStats:
			printStats(w, v)
		case []api.Transfer:
			fmt.Fprintf(w, "%s (%d)\n", label, len(v))
			for _, f := range v {
				fmt.Fprintf(w, "  %s  %q  %q  %d B  %s  %s  %s  %q\n", f.At.Local().Format(i18n.Text("date.long")), f.Peer, f.Name, f.Size, valueLabel(f.Direction), f.Route, valueLabel(f.Status), f.ID)
			}
		case []api.FolderAccess:
			fmt.Fprintf(w, "%s (%d)\n", label, len(v))
			for _, f := range v {
				fmt.Fprintf(w, "  %s  %q  %s  %s\n", f.At.Local().Format(i18n.Text("date.long")), f.Name, f.Action, f.Route)
			}
		case []api.FolderGrant:
			fmt.Fprintf(w, "%s (%d)\n", label, len(v))
			for _, g := range v {
				access := i18n.Text("access.read")
				if g.Access != "" {
					access = valueLabel(g.Access)
				}
				if g.Frozen {
					access = i18n.Text("grant.paused")
				}
				expiry := i18n.Text("grant.permanent")
				if g.Until != 0 {
					expiry = time.UnixMilli(g.Until).Local().Format(i18n.Text("date.long"))
				}
				fmt.Fprintf(w, "  %q  %q  %q  %s  Tailscale=%s  %s\n", g.ID, g.Name, g.Path, access, yesNo(g.Tail), expiry)
			}
		case api.Device:
			fmt.Fprintf(w, "%s: ", label)
			printDevice(v)
		case []api.Device:
			fmt.Fprintf(w, "%s (%d)\n", label, len(v))
			for _, d := range v {
				printDevice(d)
			}
		case *api.Offer:
			if v == nil {
				fmt.Fprintf(w, "%s: %s\n", label, i18n.Text("cli.none"))
				continue
			}
			fmt.Fprintf(w, "%s: %q  %q  %s  %s\n", label, v.ID, v.Name, v.Pin, v.Until.Local().Format(i18n.Text("date.details")))
			for _, f := range v.Files {
				fmt.Fprintf(w, "  %q  %d B\n", f.Name, f.Size)
			}
		case *api.Transfer:
			if v == nil {
				fmt.Fprintf(w, "%s: %s\n", label, i18n.Text("cli.none"))
			} else {
				fmt.Fprintf(w, "%s: %q  %d B  %s\n", label, v.Name, v.Size, v.Route)
			}
		case api.Diagnostic:
			path := v.Path
			switch path {
			case "direct":
				path = i18n.Text("diagnostics.direct")
			case "derp":
				path = i18n.Text("diagnostics.derp")
			case "peer":
				path = i18n.Text("diagnostics.peerRelay")
			}
			fmt.Fprintf(w, "%s: %s  %.1f ms  %q  %q  %q  %q  %q  %q\n", label, v.At.Local().Format(i18n.Text("date.details")), float64(v.Micros)/1000, v.Origin, path, v.DesktopNode, v.DesktopIP, v.PhoneNode, v.PhoneIP)
			if v.TailWarning != "" {
				fmt.Fprintln(w, v.TailWarning)
			}
		case *api.LANEvent:
			method := v.Method
			if m, ok := map[string]string{
				"listen":    i18n.Text("diagnostics.listener"),
				"inbound":   i18n.Text("diagnostics.inboundVerified"),
				"cache":     i18n.Text("diagnostics.cache"),
				"manual":    i18n.Text("diagnostics.manual"),
				"udp":       i18n.Text("diagnostics.broadcast"),
				"mdns":      "Bonjour / mDNS",
				"tailscale": i18n.Text("diagnostics.tail"),
				"notice":    i18n.Text("diagnostics.notice"),
				"nearby":    i18n.Text("diagnostics.nearby"),
			}[method]; ok {
				method = m
			}
			fmt.Fprintf(w, "%s: %s  %q  %q  %q  %d ms\n", label, v.At.Local().Format(i18n.Text("date.details")), method, v.Previous, v.Endpoint, v.ElapsedMS)
		case map[string]bool:
			fmt.Fprintln(w, label+":")
			for _, name := range slices.Sorted(maps.Keys(v)) {
				fmt.Fprintf(w, "  %s: %s\n", name, yesNo(v[name]))
			}
		case bool:
			if key == "active" {
				label = i18n.Text("cli.incomingActive")
			}
			fmt.Fprintf(w, "%s: %s\n", label, yesNo(v))
		default:
			switch key {
			case "policy":
				fmt.Fprintf(w, "%s: %s\n", label, policyLabel(fmt.Sprint(v)))
			case "connect_issue", "kind", "status", "route", "receiving", "sending":
				fmt.Fprintf(w, "%s: %s\n", label, valueLabel(v))
			default:
				b, _ := json.Marshal(v)
				fmt.Fprintf(w, "%s: %s\n", label, b)
			}
		}
	}
}

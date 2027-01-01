package cli

import (
	"slices"
	"strings"

	"flitkin/internal/api"
	"flitkin/internal/i18n"
)

var platforms = map[string]string{"android": "mobile", "macos": "computer", "windows": "computer", "linux": "computer"}

func (c *command) platform(d api.Device) (os, kind string) {
	if d.Manual {
		if platforms[d.OS] == "computer" {
			return d.OS, "computer"
		}
		return "unknown", "computer"
	}
	// Older snapshots may omit Manual, so false alone does not identify Android.
	if c.state.IPCVersion == 1 && (slices.Contains(c.state.Capabilities, api.TailAuto) || slices.Contains(c.state.Capabilities, api.ComputerLAN)) {
		return "android", "mobile"
	}
	return "unknown", "unknown"
}

func (c *command) deviceSummary(d api.Device) result {
	names := []string{}
	for name, pin := range c.state.Aliases {
		if pin == d.Pin {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	os, kind := c.platform(d)
	v := c.state.States[d.Pin]
	tailAuto := c.state.IPCVersion == 1 && slices.Contains(c.state.Capabilities, api.TailAuto)
	trust, policy := "trusted", d.Policy
	if d.Expires != 0 {
		trust = "temporary"
	}
	if policy == "" {
		policy = "lan"
	}
	return result{"name": d.Name, "pin": d.Pin, "aliases": names, "os": os, "device_type": kind,
		"trust": trust, "online": v.Online, "connection_state": connectionState(d, v, tailAuto), "policy": policy}
}

func (c *command) deviceOutput(d api.Device) any {
	if c.has("json") {
		return c.deviceSummary(d)
	}
	return d
}

func (c *command) deviceList() []result {
	list := make([]result, 0, len(c.state.Devices))
	for _, d := range c.state.Devices {
		v := c.state.States[d.Pin]
		if c.has("online") && !v.Online {
			continue
		}
		item := c.deviceSummary(d)
		if c.has("os") && item["os"] != c.flags["os"] || c.has("type") && item["device_type"] != c.flags["type"] {
			continue
		}
		item["icon"], item["expires"] = d.Icon, d.Expires
		list = append(list, item)
		if !c.has("json") {
			if item["connection_state"] == "on_demand" && c.tty {
				v.Text = i18n.Text("cliTail.onDemand")
			}
			item["presence"] = displayPresence(v)
			continue
		}
		routes := []string{}
		if v.Online && v.LANPeer != "" {
			routes = append(routes, "lan")
		}
		if v.Online && v.TailPeer != "" {
			routes = append(routes, "tailscale")
		}
		item["active_routes"] = routes
		item["activity"] = result{"sending": v.Sending != "", "receiving": v.Receiving != ""}
		presence := result{"standby": v.Standby, "sleeping": v.Sleeping, "parked": v.Parked}
		if v.LANIssue != "" {
			presence["lan_issue"] = i18n.Display(v.LANIssue)
		}
		if v.TailIssue != "" {
			presence["tail_issue"] = i18n.Display(v.TailIssue)
		}
		item["presence"] = presence
	}
	return list
}

func (c *command) device(q string) (api.Device, error) {
	var matches, unknown []api.Device
	if selector, ok := strings.CutPrefix(q, "@"); ok {
		kind := platforms[selector]
		if selector == "mobile" || selector == "computer" {
			kind = selector
		}
		if kind != "" {
			for _, d := range c.state.Devices {
				os, typ := c.platform(d)
				if selector == os || selector == typ {
					matches = append(matches, d)
				} else if os == "unknown" && (typ == kind || typ == "unknown") {
					unknown = append(unknown, d)
				}
			}
		}
	} else if q != "" {
		matches = c.namedDevices(q, false)
		if len(matches) == 0 && c.state.Aliases[q] == "" {
			matches = c.namedDevices(q, true)
		}
	}
	switch {
	case len(matches) > 1:
		c.candidates(matches)
		return api.Device{}, api.Fail("DEVICE_AMBIGUOUS", i18n.Text("cli.ambiguousDevice"))
	case len(matches) == 1:
		return matches[0], nil
	case len(unknown) > 0:
		c.candidates(unknown)
		return api.Device{}, api.Fail("DEVICE_PLATFORM_UNKNOWN", i18n.Text("cli.unknownPlatform"))
	default:
		return api.Device{}, api.Fail("DEVICE_NOT_FOUND", i18n.Text("cli.unknownDevice"))
	}
}

func (c *command) namedDevices(q string, fold bool) []api.Device {
	equal := func(name string) bool { return name == q || fold && strings.EqualFold(name, q) }
	var aliases []string
	for name, pin := range c.state.Aliases {
		if equal(name) {
			aliases = append(aliases, pin)
		}
	}
	var matches []api.Device
	prefix := strings.ToLower(q)
	for _, d := range c.state.Devices {
		if equal(d.Name) || slices.Contains(aliases, d.Pin) || strings.HasPrefix(d.Pin, prefix) {
			matches = append(matches, d)
		}
	}
	// An alias survives unpairing. Never redirect it to a different identity.
	if len(matches) == 1 && slices.ContainsFunc(aliases, func(pin string) bool { return pin != matches[0].Pin }) {
		return nil
	}
	return matches
}

func (c *command) candidates(devices []api.Device) {
	if !c.has("json") {
		c.out["candidates"] = devices
		return
	}
	rows := make([]result, len(devices))
	for i, d := range devices {
		rows[i] = c.deviceSummary(d)
	}
	c.out["candidates"] = rows
}

func connectionState(d api.Device, v api.Presence, tailAuto bool) string {
	switch {
	case v.Sleeping:
		return "sleeping"
	case v.Online && v.Standby:
		return "standby"
	case v.Online:
		return "online"
	case v.Parked:
		return "parked"
	case tailAuto && !d.Manual && d.Expires == 0 && d.Policy != "" && v.TailIssue == "" && (v.HintSent || v.LastTest != nil):
		return "on_demand"
	case v.Offline:
		return "offline"
	default:
		return "unknown"
	}
}

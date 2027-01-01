package gui

import "flitkin/internal/i18n"

type channelState int

const (
	unconnected channelState = iota
	connected
	transferring
	needsSetup
	disallowed
)

type routeChannel struct {
	name           string
	state          channelState
	status, detail string
	flow           int
}

type routeMap struct {
	lan, tail       routeChannel
	peer, summary   string
	online, warning bool
	unavailable     bool
	samples         routeSamples
}

func channel(route string, allowed bool, peer string, st presence) routeChannel {
	name := i18n.Display(route)
	has := func(routes string) bool {
		return routes == route || routes == i18n.Wire("route.both")
	}
	send, receive := has(st.sending), has(st.receiving)
	if !allowed {
		return routeChannel{name, disallowed, i18n.Text("status.disabled"), i18n.Text("route.disabledHint"), 0}
	}
	switch {
	case send && receive:
		return routeChannel{name, transferring, i18n.Text("route.duplex"), i18n.Text("route.duplexHint"), 0}
	case send:
		return routeChannel{name, transferring, i18n.Text("route.sending"), i18n.Text("route.sendHint"), 1}
	case receive:
		return routeChannel{name, transferring, i18n.Text("route.receiving"), i18n.Text("route.receiveHint"), -1}
	case st.online && peer != "":
		if route == i18n.Wire("route.lan") && st.standby {
			return routeChannel{name, connected, i18n.Text("status.connected"), i18n.Text("route.standby"), 0}
		}
		return routeChannel{name, connected, i18n.Text("status.connected"), i18n.Text("route.idle"), 0}
	default:
		return routeChannel{name, unconnected, i18n.Text("status.disconnected"), i18n.Text("route.unverified"), 0}
	}
}

func connectionMap(p device, st presence, listening, disconnected bool) routeMap {
	if disconnected {
		st = presence{}
	}
	m := routeMap{
		lan:  channel(i18n.Wire("route.lan"), p.Policy != "tail", st.lan, st),
		tail: channel("Tailscale", p.Expires == 0 && p.Policy != "", st.tail, st),
		peer: i18n.Text("status.unknown"),
	}
	m.online = st.online || m.lan.state == transferring || m.tail.state == transferring
	switch {
	case disconnected:
		m.summary, m.warning, m.unavailable = i18n.Text("daemon.reconnecting"), true, true
		for _, ch := range []*routeChannel{&m.lan, &m.tail} {
			if ch.state != disallowed {
				ch.status, ch.detail = m.peer, m.summary
			}
		}
		return m
	case st.sleeping && m.lan.state != transferring && m.tail.state != transferring:
		m.peer = i18n.Text("status.sleeping")
	case m.online:
		m.peer = i18n.Text("status.online")
	case st.offline:
		m.peer = i18n.Text("status.offline")
	case st.text != "":
		m.peer = i18n.Text("status.pending")
	}
	switch {
	case m.tail.state == disallowed:
		if p.Expires != 0 {
			m.tail.detail = i18n.Text("route.guestHint")
		}
		m.summary = i18n.Text("route.tailOff")
	case m.tail.state == transferring || m.tail.state == connected:
		m.summary = i18n.Text("route.tailConnected")
	case !listening && (!p.Manual || p.Inviter):
		m.summary, m.warning = i18n.Text("route.notListening"), true
		m.tail.state, m.tail.status, m.tail.detail = needsSetup, i18n.Text("route.noListener"), i18n.Text("route.checkTail")
	case !p.Manual && st.hintSent:
		m.summary = i18n.Text("route.synced")
		m.tail.detail = i18n.Text("route.syncedHint")
	case !p.Manual && p.Policy == "auto":
		m.summary, m.warning = i18n.Text("route.syncPending"), true
		m.tail.state, m.tail.status, m.tail.detail = needsSetup, i18n.Text("route.pending"), i18n.Text("route.syncHint")
	case !p.Manual:
		m.summary = i18n.Text("route.remoteOff")
		m.tail.detail = i18n.Text("route.checkRemote")
	case p.Inviter:
		m.summary = i18n.Text("route.waitPeer")
	default:
		m.summary = i18n.Text("route.tailDisconnected")
		m.tail.detail = i18n.Text("route.verifyTail")
	}
	return m
}

func (s *panel) routeStatus(p device, st presence) routeMap {
	m := connectionMap(p, st, len(s.tailIPs) != 0, s.disconnected)
	if s.disconnected {
		return m
	}
	m.samples = s.localTests[p.Pin]
	if d := st.lastTest; d != nil {
		last := &m.samples.tail
		if d.Origin == i18n.Wire("route.lan") {
			last = &m.samples.lan
		}
		if *last == nil || d.At.After((*last).At) {
			*last = d
		}
	}
	if m.lan.state == disallowed {
		m.samples.lan = nil
	}
	if m.tail.state == disallowed {
		m.samples.tail = nil
	}
	if !s.tailAutoCap || m.tail.state == disallowed || m.tail.state == connected || m.tail.state == transferring {
		return m
	}
	// System connectivity and a verified FlitKin channel are separate states.
	switch {
	case st.tailIssue != "":
		m.summary, m.warning = i18n.Text("route.tailDisconnected"), true
		m.tail.state, m.tail.status, m.tail.detail = needsSetup, i18n.Text("status.disconnected"), i18n.Display(st.tailIssue)
	case !s.tailAvailable && len(s.tailIPs) == 0:
		m.summary, m.warning = i18n.Text("tailpair.disconnected"), true
		m.tail.state, m.tail.status, m.tail.detail = needsSetup, i18n.Text("status.disconnected"), i18n.Text("guiTail.offline")
	case !p.Manual && (st.hintSent || st.lastTest != nil && st.lastTest.Origin != i18n.Wire("route.lan")):
		m.summary, m.warning = i18n.Text("guiTail.onDemand"), false
		m.tail.state, m.tail.status, m.tail.detail = unconnected, m.summary, i18n.Text("guiTail.phoneHint")
	case len(s.tailIPs) == 0 && (!p.Manual || p.Inviter):
		m.tail.detail = i18n.Text("guiTail.port")
	case p.Manual:
		m.summary, m.tail.detail = i18n.Text("route.tailDisconnected"), i18n.Text("guiTail.autoHint")
	default:
		m.summary, m.warning = i18n.Text("route.remoteOff"), false
		m.tail.state, m.tail.status, m.tail.detail = unconnected, i18n.Text("status.disconnected"), i18n.Text("route.phoneHelp")
	}
	return m
}

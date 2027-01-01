package gui

import (
	"net/netip"
	"strconv"
	"strings"

	"flitkin/internal/api"
	"flitkin/internal/files"
	"flitkin/internal/i18n"
	"github.com/egoist/mygo/ui"
)

func pairShortID(id string) string {
	return strings.ToUpper(id[:min(len(id), 6)])
}

func pairAlias(id string) string {
	return i18n.Text("nearby.computer", pairShortID(id))
}

func candidateAlias(p api.PairCandidate) string {
	if p.Phone.IsValid() {
		return i18n.Text("nearby.phone", pairShortID(p.ID))
	}
	return pairAlias(p.ID)
}

func (s *panel) nearbyButton(c *ui.Context, style buttonStyle, available float32) {
	title := i18n.Text("nearby.title")
	label, icon := title, nearbyIcon
	if available != 0 && labelWidth(c, title, bodySize, 500)+toolLabelPadding > available {
		icon = nil
		if labelWidth(c, title, bodySize, 500)+2*spaceS > available {
			label = i18n.Text("nearby.short")
			if labelWidth(c, label, bodySize, 500)+2*spaceS > available {
				label, icon = "", nearbyIcon
			}
		}
	}
	hint := i18n.Text("pair.discoveryHint")
	if hasBeacon {
		hint = i18n.Text("pair.bluetoothHint")
	}
	locked := s.discoveryLocked()
	if style.tool(c, icon, label, s.discoveryDimmed()).Disabled(locked).Label(title).Tooltip(hint).Clicked() {
		s.startLocalPair(c)
	}
}

func (s *panel) startLocalPair(c *ui.Context) {
	s.stopNearby()
	s.closeTailPair()
	old := s.pairing
	s.closePair()
	s.listNote = feedback{}
	nets := files.PairingInterfaces()
	v := &pairingView{discover: true, nets: nets}
	if old != nil {
		v.index = old.refreshIndex(nets)
	}
	s.pairing = v
	c.Invalidate()
	if len(nets) == 0 {
		v.failure = i18n.Wire("nearby.offline")
		return
	}
	if s.welcome != nil {
		v.handoff(c, old)
	}
	s.runPair(v)
}

func (s *panel) stopLocalPair() {
	if v := s.pairing; v != nil && v.discover && v.check == "" {
		s.closePair()
	}
}

func (s *panel) localPairView(c *ui.Context, v *pairingView) {
	t := c.Theme()
	inv := v.invite
	seconds := secondsLeft(c, inv.Until)
	s.pairSheet(c, pairTabNearby, func() {
		var candidates []api.PairCandidate
		if v.failure == "" && inv.LocalID != "" && seconds > 0 {
			ui.Text(c, i18n.Text("nearby.visible", seconds, pairAlias(inv.LocalID))).TextColor(t.TextMuted)
			ui.Text(c, inv.Code).Font("monospace").LetterSpacing(2).FontSize(codeSize).Bold().TextColor(t.Accent)
			ui.Text(c, i18n.Text("nearby.instructions")).MaxWidth(dialogWidth).TextAlign(ui.Center)
			if v.beaconHint != "" {
				ui.Text(c, i18n.Display(v.beaconHint)).Width(dialogWidth).Height(36).MaxLines(2).Tooltip(i18n.Display(v.beaconHint)).
					TextAlign(ui.Center).FontSize(captionSize).TextColor(t.TextMuted)
			}
			candidates = v.beacons.Candidates(inv.Candidates, c.Now())
		}
		s.pairResults(c, len(candidates) > 0, func() {
			switch {
			case v.failure != "":
				ui.Text(c, i18n.Display(v.failure)).MaxWidth(dialogWidth).TextColor(t.Danger)
			case inv.LocalID == "":
				ui.Text(c, i18n.Text("nearby.starting"))
			case seconds == 0:
				ui.Text(c, i18n.Text("nearby.ended"))
			case len(candidates) == 0:
				ui.Text(c, i18n.Text("nearby.searching")).TextColor(t.TextMuted)
			}
			for _, p := range candidates {
				ui.Row(c.Key(p.ID)).Width(dialogWidth).Gap(spaceS).AlignItems(ui.Center).Children(func() {
					ui.Text(c, candidateAlias(p)).Bold()
					ui.Spacer(c)
					s.candidateActions(c, p)
				})
			}
		})
		ui.Row(c).Gap(spaceS).Children(func() {
			if secondary.button(c, i18n.Text("nearby.stop"), false).Clicked() {
				s.closePair()
			}
			if seconds == 0 && (v.failure != "" || inv.LocalID != "") && primary.button(c, i18n.Text("nearby.retry"), false).Clicked() {
				s.startLocalPair(c)
			}
			if ghost.button(c, i18n.Text("nearby.qr"), false).Clicked() {
				nets := files.PairingInterfaces()
				s.inviteDevice(c, nets, v.refreshIndex(nets), false)
			}
		})
	})
}

func (s *panel) candidateActions(c *ui.Context, p api.PairCandidate) {
	if p.Phone.IsValid() {
		label := i18n.Text("nearby.invitePhone")
		if p.Requested {
			label = i18n.Text("nearby.invited")
		}
		if secondary.compact(c, label, p.Requested).Tooltip(p.Phone.String()).Clicked() {
			select {
			case s.pairing.phoneRequests <- p.ID:
			default:
			}
		}
		return
	}
	for _, a := range []netip.AddrPort{p.V4, p.V6} {
		if !a.IsValid() {
			continue
		}
		label := i18n.Text("pair.action")
		if p.V4.IsValid() && p.V6.IsValid() {
			if a.Addr().Is4() {
				label = i18n.Text("pair.ipv4")
			} else {
				label = i18n.Text("pair.ipv6")
			}
		}
		if secondary.compact(c, label, false).Tooltip(a.String()).Clicked() {
			s.closePair()
			s.pairing = &pairingView{joining: true, draft: api.JoinRequest{
				LocalID: p.ID, IP: a.Addr().String(), Port: strconv.Itoa(int(a.Port())),
			}}
		}
	}
}

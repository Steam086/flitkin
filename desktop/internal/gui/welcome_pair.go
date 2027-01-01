package gui

import (
	"strconv"

	"github.com/egoist/mygo/ui"

	"flitkin/internal/api"
	"flitkin/internal/files"
	"flitkin/internal/i18n"
)

func (s *panel) welcomePair(c *ui.Context, width float32) {
	title := i18n.Text("welcome.pair")
	if len(s.list) != 0 {
		title = i18n.Text("device.add")
	}
	if s.welcome.firstRun && s.localName != "" {
		ui.Column(c).FillWidth().Gap(5).Children(func() {
			titleText(c, title, headingSize+2)
			name := i18n.Text("welcome.name") + " · " + s.localName
			ui.Text(c, name).FillWidth().SingleLine().TruncateMiddle().Tooltip(name).TextColor(c.Theme().TextMuted)
		})
	} else {
		welcomeHeading(c, title, i18n.Text("welcome.pairHint"))
	}
	if s.supportsTailPair() {
		tab := pairTabNearby
		switch {
		case s.tailPair != nil:
			tab = pairTabTailscale
		case s.pairing != nil && !s.pairing.discover:
			tab = pairTabQR
		}
		s.pairModeBar(c, tab)
	} else {
		qr := s.pairing != nil && !s.pairing.discover
		choiceStrip(c, title, &qr, []segmentChoice[bool]{
			{false, i18n.Text("nearby.title")},
			{true, i18n.Text("welcome.qr")},
		}, func(useQR bool) {
			if useQR {
				s.inviteDevice(c, files.PairingInterfaces(), 0, false)
			} else {
				s.closePair()
			}
		})
	}
	if s.tailPair != nil {
		s.tailPairContent(c, s.tailPair)
		return
	}

	v := s.pairing
	var display *pairingView
	if v != nil {
		v.background = false
		display = v.display(c)
	}
	if v != nil && display == v && v.failure == "" && v.invite.Until.IsZero() && c.Now().Before(v.holdUntil) {
		c.After(v.holdUntil.Sub(c.Now()))
		display = nil
	}
	ui.Column(c).FillWidth().Gap(spaceS).Disabled(display != v).DimDisabled(false).Children(func() {
		switch {
		case display == nil:
			s.welcomeDiscover(c)
		case display.discover:
			s.welcomeCandidates(c, display)
		default:
			s.welcomeCode(c, v, display, width)
		}
	})
}

func (s *panel) welcomeDiscover(c *ui.Context) {
	t := c.Theme()
	ui.Column(c).FillWidth().Padding(40, spaceL).AlignItems(ui.Center).Gap(spaceM).
		Radius(14).Border(1, surfaces(t).borderSubtle).Children(func() {
		medallion(c, nearbyIcon, 52, t.Success)
		ui.Column(c).FillWidth().AlignItems(ui.Center).Gap(spaceXS).Children(func() {
			titleText(c, i18n.Text("welcome.discover"), deviceSize).TextAlign(ui.Center)
			ui.Text(c, i18n.Text("welcome.visible")).TextColor(t.TextMuted).TextAlign(ui.Center).Balance()
		})
		if primary.button(c, i18n.Text("welcome.search"), false).Clicked() {
			s.startLocalPair(c)
		}
	})
}

func (s *panel) welcomeCandidates(c *ui.Context, v *pairingView) {
	t, inv := c.Theme(), v.invite
	seconds := secondsLeft(c, inv.Until)
	live := seconds > 0 && inv.LocalID != "" && v.failure == ""
	ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(spaceS).Children(func() {
		text, color := i18n.Text("nearby.starting"), t.TextMuted
		switch {
		case v.failure != "":
			text, color = i18n.Display(v.failure), t.Danger
		case live:
			text = i18n.Text("nearby.visible", seconds, pairAlias(inv.LocalID))
			statusDotMark(c, t.Success, true)
		case inv.LocalID != "":
			text = i18n.Text("nearby.ended")
		}
		ui.Text(c, text).Grow(1).MinWidth(0).MaxLines(2).Tooltip(text).FontSize(captionSize).TextColor(color)
		if live && ghost.compact(c, i18n.Text("nearby.stop"), false).Clicked() {
			s.closePair()
		}
		if ghost.compact(c, i18n.Text("action.refresh"), false).Clicked() {
			s.startLocalPair(c)
		}
	})
	if !live {
		return
	}
	ui.Row(c).FillWidth().Radius(cardRadius).Padding(spaceM).Gap(spaceM).
		AlignItems(ui.Center).Background(accents(t).selected).Children(func() {
		ui.Text(c, pairCodeText(inv.Code)).Font("monospace").Bold().FontSize(22).TextColor(accents(t).onSelected)
		ui.Text(c, i18n.Text("nearby.instructions")).Grow(1).MinWidth(0).FontSize(captionSize).TextColor(accents(t).onSelected)
	})
	candidates := v.beacons.Candidates(inv.Candidates, c.Now())
	if len(candidates) == 0 {
		ui.Text(c, i18n.Text("nearby.searching")).TextColor(t.TextMuted)
	}
	for _, p := range candidates {
		s.welcomeCandidate(c, p)
	}
	if v.beaconHint != "" {
		ui.Text(c, i18n.Display(v.beaconHint)).FillWidth().Height(36).MaxLines(2).Tooltip(i18n.Display(v.beaconHint)).FontSize(captionSize).TextColor(t.TextMuted)
	}
}

func (s *panel) welcomeCandidate(c *ui.Context, p api.PairCandidate) {
	t := c.Theme()
	addr := p.V4
	if !addr.IsValid() {
		addr = p.V6
	}
	icon, ip := computerIcon, addr.Addr().String()
	if p.Phone.IsValid() {
		icon, ip = phoneIcon, p.Phone.String()
	}
	ui.Row(c.Key(p.ID)).FillWidth().Padding(10, spaceM).Gap(spaceS).AlignItems(ui.Center).
		Radius(12).Border(1, surfaces(t).borderSubtle).Children(func() {
		medallion(c, icon, 36, t.Success)
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			name := candidateAlias(p)
			if w, _ := c.Size(); w < 500 && p.V4.IsValid() && p.V6.IsValid() {
				name = pairShortID(p.ID)
			}
			titleText(c, name, detailSize).SingleLine().Tooltip(candidateAlias(p))
			ui.Text(c, ip).SingleLine().TruncateMiddle().Tooltip(ip).FontSize(captionSize).TextColor(t.TextMuted)
		})
		s.candidateActions(c, p)
	})
}

func (s *panel) welcomeCode(c *ui.Context, v, display *pairingView, width float32) {
	t, inv := c.Theme(), display.invite
	seconds := secondsLeft(c, inv.Until)
	live := display.qr != nil && seconds > 0
	ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(spaceXS).Children(func() {
		s.pairAddressBar(c, v, display, 0)
		ui.Spacer(c)
		s.refreshPairButton(c, v)
	})
	if display.failure != "" {
		ui.Text(c, i18n.Display(display.failure)).TextColor(t.Danger)
	} else {
		side := 196
		if _, h := c.Size(); width < 460 || h < 590 {
			side = 144
		}
		ui.Row(c).FillWidth().Height(float32(max(164, side))).Gap(spaceL).AlignItems(ui.Center).Children(func() {
			code := qrDisplay{label: i18n.Text("pair.qr"), caption: i18n.Text("pair.scan")}
			if live {
				code.bitmap = display.qr
				if v == display {
					code.zoomed = &v.zoomed
				}
			}
			code.frame(c, side)
			ui.Column(c).MinWidth(0).Grow(1).Gap(6).Children(func() {
				switch {
				case display.qr == nil:
					ui.Text(c, i18n.Text("pair.creating")).TextColor(t.TextMuted)
				case !live:
					ui.Text(c, i18n.Text("pair.scanExpired")).TextColor(t.TextMuted)
				default:
					display.scanHint(c, i18n.Text("pair.scan"))
					if inv.Code != "" && inv.Port != 0 {
						titleText(c, pairCodeText(inv.Code), 24).Font("monospace").Label(i18n.Text("pair.codeValue", pairCodeText(inv.Code)))
						ip := display.nets[display.index].IP.String()
						ui.Text(c, pairEndpointText(ip)).MaxLines(2).Tooltip(ip).FontFeatures("tnum").LineHeight(1.2)
						ui.Text(c, i18n.Text("pair.port")+"  "+strconv.Itoa(inv.Port))
					}
					ui.Text(c, i18n.Text("pair.expires", seconds/60, seconds%60)).TextColor(t.TextMuted).FontSize(captionSize).FontFeatures("tnum")
				}
			})
		})
	}
	s.pairActions(c, v, live && inv.Code != "" && inv.Port != 0)
}

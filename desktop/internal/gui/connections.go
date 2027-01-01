package gui

import (
	"fmt"

	"github.com/egoist/mygo/ui"

	"flitkin/internal/i18n"
)

func (s *panel) connectionsView(c *ui.Context) {
	w, _ := c.Size()
	t := c.Theme()
	a := mapColors(t.Dark)
	width, columns := min(w-2*spaceM, 860), 1
	if width >= 740 && len(s.list) > 1 {
		columns = 2
	} else {
		width = min(width, 520)
	}
	dialogSurface(t, ui.Column(c)).Width(width).MaxHeightPercent(100).Padding(spaceM).Gap(spaceS).Children(func() {
		ui.Row(c).FillWidth().Shrink(0).AlignItems(ui.Center).Gap(spaceS).Children(func() {
			icon(c, networkIcon, iconSize, t.TextMuted)
			titleText(c, i18n.Text("connections.title"), titleSize)
			ui.Spacer(c)
			if secondary.button(c, i18n.Text("nav.backDevices"), false).Clicked() {
				s.connections = false
			}
		})
		guide, color := i18n.Text("connections.guide"), t.TextMuted
		if s.disconnected {
			guide, color = i18n.Text("daemon.reconnecting"), t.Warning
		} else if len(s.list) == 0 {
			guide = i18n.Text("device.empty")
		}
		ui.Text(c, guide).FillWidth().Shrink(0).FontSize(bodySize).TextColor(color)
		ui.Column(c).FillWidth().Shrink(1).MinHeight(0).AlignItems(ui.Center).Padding(spaceM).Background(a.canvas).
			Radius(panelRadius).Border(1, t.Border).Children(func() {
			ui.Row(c).Width(240).Height(58).Shrink(0).PaddingX(spaceM).Gap(spaceS).AlignItems(ui.Center).
				Radius(cardRadius).Background(a.node).Border(1, t.Accent).Children(func() {
				medallion(c, computerIcon, 34, t.Accent)
				ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
					titleText(c, i18n.Text("diagnostics.local"), detailSize)
					if s.localName != "" {
						metadata(c, s.localName).FillWidth().TruncateMiddle().Tooltip(s.localName)
					}
				})
			})
			if len(s.list) == 0 {
				return
			}
			ui.Box(c).FillWidth().Height(18).Shrink(0).Draw(func(p *ui.Painter, r ui.Rect) {
				x := r.X + r.W/2
				var path ui.Path
				path.MoveTo(x, r.Y)
				if columns == 1 {
					path.LineTo(x, r.Y+10).LineTo(r.X+2, r.Y+10)
					x = r.X + 2
				}
				p.StrokePath(path.LineTo(x, r.Y+r.H), 1.5, a.line)
			})
			ui.Scroll(c).FillWidth().Shrink(1).MinHeight(0).Children(func() {
				for i := 0; i < len(s.list); i += columns {
					s.connectionRow(c.Key(s.list[i].Pin), a, i, columns)
				}
			})
		})
	})
}

const (
	connectionRowHeight  = 116
	connectionCardHeight = 104
	connectionLaneHeight = 20
)

func (s *panel) connectionRow(c *ui.Context, a mapPalette, start, columns int) {
	peers := s.list[start:min(start+columns, len(s.list))]
	var routes [2]routeMap
	for i, p := range peers {
		routes[i] = s.routeStatus(p, s.states[p.Pin])
	}
	node := func(i int) {
		// Equal slots keep the trunk centered even when the last row has just one peer.
		ui.Box(c).Basis(0).Grow(1).MinWidth(0).Children(func() {
			if i < len(peers) {
				s.connectionNode(c, a, peers[i], routes[i])
			}
		})
	}
	last := start+columns >= len(s.list)
	ui.Row(c).FillWidth().Height(connectionRowHeight).Shrink(0).AlignItems(ui.Center).Children(func() {
		if columns == 2 {
			node(0)
		}
		ui.Box(c).Width(22 * float32(columns)).Height(connectionRowHeight).Shrink(0).Draw(func(p *ui.Painter, r ui.Rect) {
			x, end := r.X+2, r.Y+r.H
			if columns == 2 {
				x = r.X + r.W/2
			}
			const step = connectionLaneHeight + spaceXS
			bottom := r.Y + r.H/2 + connectionCardHeight/2 - 10 - connectionLaneHeight/2
			if last {
				end = bottom
			}
			p.Fill(ui.Rect{X: x - .75, Y: r.Y, W: 1.5, H: end - r.Y}, a.line, 0)
			for i := range peers {
				to := r.X + r.W
				if i == 0 && columns == 2 {
					to = r.X
				}
				for k, ch := range []routeChannel{routes[i].lan, routes[i].tail} {
					y := bottom - step*float32(1-k)
					var path ui.Path
					drawChannel(p, path.MoveTo(x, y).LineTo(to, y), ch.state, a, false)
				}
			}
		})
		node(columns - 1)
	})
}

func (s *panel) connectionNode(c *ui.Context, a mapPalette, peer device, m routeMap) {
	t := c.Theme()
	title := i18n.Text("connections.open", peer.Name)
	desc := i18n.Text("format.deviceStatus", peer.Name, peer.Pin, m.peer)
	b := ui.ButtonBase(c.Key(peer.Pin)).Label(title).FillWidth().Height(connectionCardHeight).Column().Padding(10).Gap(spaceXS).
		Radius(cardRadius).Disabled(s.preparing).DimDisabled(false)
	bg, border := a.node, a.edge
	if b.Hovered() || b.FocusVisible() {
		bg, border = t.SurfaceHover, t.Accent
	}
	b.Background(bg).Border(1, border).Children(func() {
		ui.Row(c).FillWidth().Height(36).Gap(spaceS).AlignItems(ui.Center).Children(func() {
			deviceMedallion(c, peerShape(peer), 34, s.peerPalette(peer.Pin))
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				titleText(c, peer.Name, detailSize).FillWidth().SingleLine().TruncateMiddle().Tooltip(peer.Name)
				identity := fmt.Sprintf("%.12s", peer.Pin)
				if peer.Expires != 0 {
					identity += " · " + i18n.Text("trust.guest")
					desc += " · " + i18n.Text("trust.guest")
				}
				metadata(c, identity).FillWidth().TruncateMiddle()
			})
			fg := t.TextMuted
			if m.online {
				fg = t.Success
			}
			ui.Text(c, m.peer).SingleLine().Shrink(0).FontSize(captionSize).TextColor(fg)
			icon(c, forwardIcon, 16, t.TextMuted)
		})
		for i, ch := range []routeChannel{m.lan, m.tail} {
			sample := m.samples.lan
			if i == 1 {
				sample = m.samples.tail
			}
			caption, detail := testCaption(c, sample, i == 1)
			label := ch.name + " · " + ch.status
			desc += "\n" + label + " · " + ch.detail
			ui.Row(c).FillWidth().Height(connectionLaneHeight).AlignItems(ui.Center).Gap(spaceS).Children(func() {
				fg := t.TextMuted
				switch ch.state {
				case connected:
					fg = t.Text
				case transferring:
					fg = t.Success
				case needsSetup:
					fg = t.Warning
				}
				ui.Text(c, label).SingleLine().Shrink(0).FontSize(captionSize).TextColor(fg).Tooltip(ch.detail)
				if caption != "" {
					desc += " · " + detail
					ui.Text(c, caption).Grow(1).MinWidth(0).SingleLine().TextAlign(ui.End).FontSize(11).TextColor(t.TextMuted).Tooltip(detail)
				}
			})
		}
	})
	if b.Description(desc).Clicked() {
		s.openConnection(peer)
	}
}

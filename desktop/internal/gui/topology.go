package gui

import (
	"runtime"
	"time"

	"github.com/egoist/mygo/ui"

	"flitkin/internal/api"
	"flitkin/internal/i18n"
)

func routeTheme(dark bool) *ui.Theme {
	if dark {
		t := *darkTheme
		return &t
	}
	t := *lightTheme
	return &t
}

type mapPalette struct {
	canvas, dot, node, edge, line, active, warning ui.Color
}

func mapColors(dark bool) mapPalette {
	if dark {
		return mapPalette{
			canvas:  ui.Hex("#141518"),
			dot:     ui.Hex("#26292E"),
			node:    ui.Hex("#1E2024"),
			edge:    ui.Hex("#383B42"),
			line:    ui.Hex("#828794"),
			active:  ui.Hex("#22C58B"),
			warning: ui.Hex("#FFCA7A"),
		}
	}
	return mapPalette{
		canvas:  daySurfaces.pane,
		dot:     ui.Hex("#E0E3E5"),
		node:    ui.Hex("#FFFFFF"),
		edge:    daySurfaces.borderStrong,
		line:    ui.Hex("#82858B"),
		active:  ui.Hex("#059669"),
		warning: ui.Hex("#B35E00"),
	}
}

func (a mapPalette) stroke(s channelState) (ui.Color, float32) {
	switch s {
	case transferring:
		return a.active, 2
	case connected:
		return a.line, 1.8
	case needsSetup:
		return a.warning, 1.6
	case disallowed:
		return a.line.Mix(a.canvas, .58), 1.2
	default:
		return a.line.Mix(a.canvas, .25), 1.3
	}
}

func drawChannel(p *ui.Painter, path *ui.Path, s channelState, a mapPalette, hover bool) {
	color, width := a.stroke(s)
	if s == unconnected || s == needsSetup {
		path.Dash(0, 4, 4)
	}
	if hover {
		width += .7
	}
	p.StrokePath(path, width, color)
}

func mapNode(c *ui.Context, a mapPalette, local, compact bool, shape *ui.SVG, name, status string, online bool) {
	t := c.Theme()
	dot := a.line
	if online {
		dot = a.active
	}
	if compact {
		ui.Column(c).WidthPercent(27).Height(54).Center().PaddingX(5).Gap(4).
			Radius(10).Background(a.node).Border(1, a.edge).Tooltip(name).Children(func() {
			titleText(c, name, captionSize).Height(18).SingleLine().TruncateMiddle().FillWidth().TextAlign(ui.Center).Tooltip(name)
			ui.Row(c).Height(18).AlignItems(ui.Center).Gap(4).Children(func() {
				roomForIcon := labelWidth(c, status, 11, 400) <= 54
				if roomForIcon {
					icon(c, shape, 15, t.TextMuted)
				}
				ui.Text(c, status).FontSize(11).TextColor(t.TextMuted).SingleLine().Tooltip(status)
				if roomForIcon || !local {
					ui.Box(c).Size(6, 6).Radius(3).Background(dot)
				}
			})
		})
		return
	}
	node := ui.Row(c).WidthPercent(27).Height(58).Shrink(0).PaddingX(10).Gap(7).
		AlignItems(ui.Center).Radius(panelRadius).Background(a.node).Border(1, a.edge).Tooltip(name)
	node.Children(func() {
		ui.Box(c).Size(28, 28).Shrink(0).Center().Radius(buttonRadius).Background(a.canvas).Draw(func(p *ui.Painter, r ui.Rect) {
			x, y := r.X+r.W-2, r.Y+r.H-2
			p.Fill(ui.Rect{X: x - 5, Y: y - 5, W: 10, H: 10}, a.node, 5)
			p.Fill(ui.Rect{X: x - 3.5, Y: y - 3.5, W: 7, H: 7}, dot, 3.5)
		}).Children(func() { icon(c, shape, 17, t.TextMuted) })
		ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
			titleText(c, name, bodySize).Height(20).SingleLine().TruncateMiddle().FillWidth().Tooltip(name)
			ui.Text(c, status).Height(18).FontSize(captionSize).TextColor(t.TextMuted).SingleLine().Tooltip(status)
		})
	})
}

// Test timings describe one measurement, never current connection state.
const routeSampleLifetime = 5 * time.Minute

func testCaption(c *ui.Context, d *api.Diagnostic, tail bool) (string, string) {
	if d == nil || d.At.IsZero() || d.At.After(c.Now()) {
		return "", ""
	}
	value := ""
	if tail && d.Path != "" {
		value = diagnosticPath(d.Path)
	}
	if d.Micros > 0 {
		if value != "" {
			value += " · "
		}
		value += i18n.Text("format.elapsed", float64(d.Micros)/1000)
	}
	if value == "" {
		return "", ""
	}
	at := d.At.Local()
	detail := i18n.Text("connections.last", at.Format(i18n.Text("date.details"))) + " · " + value
	if left := d.At.Add(routeSampleLifetime).Sub(c.Now()); left > 0 {
		c.After(left)
		return value + " · " + at.Format(i18n.Text("date.time")), detail
	}
	return i18n.Text("connections.last", at.Format(i18n.Text("date.short"))), detail
}

func channelLane(c *ui.Context, a mapPalette, ch routeChannel, test *api.Diagnostic, top, compact bool, h float32) {
	t := c.Theme()
	font, width, sign := float32(captionSize), float32(116), float32(1)
	if compact {
		font, width = 11, 102
	}
	label := ch.name + " · " + ch.status
	width = max(width, labelWidth(c, label, font, 400)+2*spaceS)
	if top {
		sign = -1
	}
	row := ui.Row(c.Key(ch.name)).FillWidth().Height(h).Center()
	row.Draw(func(p *ui.Painter, r ui.Rect) {
		y := r.Y + r.H/2
		port := y - sign*(r.H/2-6)
		end := (r.W - width) / 2
		moving := ch.state == transferring && !motionDisabled(p)
		if moving {
			p.After(time.Second / 20)
		}
		for _, side := range []float32{-1, 1} {
			x := r.X + r.W/2 + side*r.W/2
			dx := -side * end
			var path ui.Path
			path.MoveTo(x, port).CubeTo(x+dx*.48, port, x+dx*.52, y, x+dx, y)
			drawChannel(p, &path, ch.state, a, row.Hovered())
			if moving {
				const period = 1800 * time.Millisecond
				at := float32(p.Now().UnixNano()%int64(period)) / float32(period)
				if side*float32(ch.flow) > 0 {
					at = 1 - at
				}
				at = .1 + .8*at
				pulse := a.active.Mix(ui.Hex("#FFFFFF"), .46)
				p.StrokePath(path.Trim(at-.055, at+.055), 3, pulse)
				if ch.flow == 0 {
					p.StrokePath(path.Trim(1-at-.055, 1-at+.055), 3, pulse)
				}
			}
		}
	}).Children(func() {
		line, _ := a.stroke(ch.state)
		fg, bg := t.Text, a.canvas
		switch ch.state {
		case transferring:
			bg = a.canvas.Mix(a.active, .07)
		case needsSetup:
			fg = t.Warning
		case disallowed, unconnected:
			fg = t.TextMuted
		}
		if row.Hovered() {
			bg = a.canvas.Mix(line, .12)
		}
		pill := ui.Row(c).Width(width).Height(24).Radius(badgeRadius).Center().Background(bg).Border(1, line).
			Tooltip(label + "\n" + ch.detail)
		pill.Children(func() {
			ui.Text(c, label).FontSize(font).TextColor(fg).SingleLine().Description(ch.detail)
		})
		if caption, detail := testCaption(c, test, !top); caption != "" {
			text := ui.Text(c, caption).Absolute().FillWidth().Height(14).TextAlign(ui.Center).SingleLine().FontSize(11).
				TextColor(t.TextMuted).Tooltip(detail).Description(detail)
			if top {
				text.Bottom(h/2 + 13)
			} else {
				text.Top(h/2 + 13)
			}
		}
	})
}

func topology(c *ui.Context, m routeMap, local string, peer device, compact bool) {
	t := c.Theme()
	a := mapColors(t.Dark)
	localShape, remoteShape := computerIcon, peerShape(peer)
	if runtime.GOOS == "darwin" {
		localShape = laptopIcon
	}
	if local == "" {
		local = i18n.Text("brand.name")
	}
	pad, gap := float32(20), float32(20)
	lane, legend := float32(80), float32(34)
	if compact {
		pad, lane = 8, 66
		if i18n.Language() == i18n.Chinese {
			gap = 10
		}
	}
	if _, h := c.Size(); h < 646 {
		lane, legend = min(lane, 54+(h-560)/4), 28
	}
	ui.Column(c).FillWidth().Shrink(0).Radius(panelRadius).Background(a.canvas).Border(1, t.Border).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).PaddingX(pad).Draw(func(p *ui.Painter, r ui.Rect) {
			const step = 20
			for y := r.Y + 10; y < r.Y+r.H-5; y += step {
				for x := r.X + 10; x < r.X+r.W-5; x += step {
					p.Fill(ui.Rect{X: x - 1, Y: y - 1, W: 2, H: 2}, a.dot, 1)
				}
			}
		}).Children(func() {
			mapNode(c, a, true, compact, localShape, local, i18n.Text("diagnostics.local"), !m.unavailable)
			ui.Column(c).Grow(1).MinWidth(0).Children(func() {
				channelLane(c, a, m.lan, m.samples.lan, true, compact, lane)
				channelLane(c, a, m.tail, m.samples.tail, false, compact, lane)
			})
			mapNode(c, a, false, compact, remoteShape, peer.Name, m.peer, m.online)
		})
		ui.Divider(c)
		ui.Row(c).FillWidth().MinHeight(legend).Center().Wrap().PaddingY(6).GapX(gap).GapY(5).Children(func() {
			for _, sample := range []struct {
				state channelState
				label string
			}{{transferring, i18n.Text("status.transferring")}, {connected, i18n.Text("status.connected")}, {unconnected, i18n.Text("status.disconnected")}, {needsSetup, i18n.Text("status.pendingAction")}, {disallowed, i18n.Text("status.disabled")}} {
				ui.Row(c).Shrink(0).AlignItems(ui.Center).Gap(5).Children(func() {
					ui.Box(c).Size(16, 8).Draw(func(p *ui.Painter, r ui.Rect) {
						var path ui.Path
						drawChannel(p, path.MoveTo(r.X, r.Y+4).LineTo(r.X+r.W, r.Y+4), sample.state, a, false)
					})
					ui.Text(c, sample.label).SingleLine().FontSize(11).TextColor(t.TextMuted)
				})
			}
		})
	})
}

package gui

import (
	"time"

	"github.com/egoist/mygo/ui"

	"flitkin/internal/i18n"
)

func (s *panel) routeView(c *ui.Context) {
	p, t := s.routePhone, routeTheme(c.Theme().Dark)
	w, h := c.Size()
	width, pad, gap := min(w-24, float32(624)), float32(20), float32(16)
	compact := width < 590
	if compact {
		pad = 12
	}
	header, footer := float32(54), float32(58)
	if h < 646 {
		gap, header, footer = min(16, 9+(h-560)/10), 48, 50
	}
	st := s.states[p.Pin]
	m := s.routeStatus(*p, st)
	closeSheet := false
	dialogSurface(t, ui.Themed(c.Key("route:"+p.Pin), t).Column()).Width(width).MaxHeightPercent(100).Children(func() {
		ui.Row(c).FillWidth().Shrink(0).Height(header).PaddingX(pad).AlignItems(ui.Center).Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Children(func() {
				titleText(c, i18n.Text("device.connection"), titleSize)
				if s.routeFailure != "" {
					text := i18n.Display(s.routeFailure)
					ui.Text(c, text).FillWidth().SingleLine().FontSize(captionSize).TextColor(t.Danger).Tooltip(text)
				}
			})
			closeButton := ui.ButtonBase(c).Label(i18n.Text("route.close")).Tooltip(i18n.Text("action.closeEsc")).Size(28, 28).Radius(7)
			if closeButton.Hovered() || closeButton.FocusVisible() {
				closeButton.Background(t.SurfaceHover)
			}
			closeButton.Children(func() { icon(c, closeRouteIcon, 18, t.TextMuted) })
			closeSheet = closeButton.Clicked()
		})
		ui.Scroll(c).FillWidth().Shrink(1).MinHeight(0).PaddingX(pad).PaddingBottom(gap).Gap(gap).Children(func() {
			topology(c, m, s.localName, *p, compact)
			if hint := s.recoveryHint(c, *p); hint != "" {
				ui.Text(c, hint).FillWidth().FontSize(bodySize).TextColor(t.Warning)
			}
			if p.Expires == 0 {
				s.routePreference(c, p, st, m)
			}
			ui.Column(c).FillWidth().Shrink(0).Gap(7).Children(func() {
				titleText(c, i18n.Text("route.permissions"), detailSize)
				ui.Column(c).FillWidth().Radius(panelRadius).Border(1, t.Border).PaddingX(spaceM).Children(func() {
					s.trustControl(c, *p)
					subtleDivider(c)
					if p.Expires == 0 {
						s.clipboardGrant(c, p)
						if s.clipEnabled {
							s.clipPermissions(c, p)
						}
					} else {
						ui.Text(c, i18n.Text("route.guest")).PaddingY(10).TextColor(t.TextMuted)
					}
				})
			})
			s.networkDetails(c, p, m)
		})
		ui.Divider(c)
		ui.Row(c).FillWidth().Height(footer).Shrink(0).PaddingX(pad).AlignItems(ui.Center).Children(func() {
			if ghost.iconButton(c, pulseIcon, i18n.Text("diagnostics.heading"), false).PaddingX(4).Clicked() {
				s.diagnostics = &diagnosticView{}
			}
			ui.Spacer(c)
			back := i18n.Text("nav.backDevices")
			if s.connections {
				back = i18n.Text("connections.back")
			}
			if primary.button(c, back, false).Radius(7).MinWidth(96).Clicked() {
				closeSheet = true
			}
		})
	})
	if closeSheet {
		s.routePhone, s.diagnostics = nil, nil
	}
}

type routeOption struct{ mode, label, description string }

func routeOptions() []routeOption {
	return []routeOption{
		{"", i18n.Text("route.lanOnly"), i18n.Text("route.localHint")},
		{"auto", i18n.Text("route.auto"), i18n.Text("route.autoHint")},
		{"tail", i18n.Text("route.tailOnly"), i18n.Text("route.tailHint")},
	}
}

type routePillMatch struct{}

func (s *panel) routePreference(c *ui.Context, p *device, st presence, m routeMap) {
	t := c.Theme()
	sf := surfaces(t)
	transferring := s.sendingTo(p.Pin) || st.sending != "" || st.receiving != ""
	inert := s.deviceBusy(p.Pin)
	locked := transferring || inert
	selected, description := p.Policy, ""
	ui.Column(c).FillWidth().Shrink(0).Gap(7).Children(func() {
		header := ui.Row(c).FillWidth().AlignItems(ui.Center)
		if s.tailAutoCap {
			header.Height(compactHeight)
		}
		header.Children(func() {
			titleText(c, i18n.Text("route.preference"), detailSize)
			ui.Spacer(c)
			switch {
			case transferring:
				ui.Text(c, i18n.Text("route.locked")).FontSize(captionSize).TextColor(t.TextMuted)
			case !s.tailAutoCap || s.disconnected:
				return
			case p.Policy == "":
				if secondary.compact(c, i18n.Text("guiTail.enable"), false).Tooltip(i18n.Text("route.autoHint")).Disabled(inert).DimDisabled(false).Clicked() {
					s.setRoutePolicy(p, "auto")
				}
			case p.Manual && m.tail.state != connected:
				s.tailRepair(c, p)
			}
		})
		ui.Row(c).FillWidth().Height(36).Radius(10).Padding(3).Gap(3).Background(sf.subtle).Border(1, sf.borderSubtle).Children(func() {
			for _, o := range routeOptions() {
				b := ui.RadioBase(c.Key(o.label), &selected, o.mode).Label(o.label).Disabled(locked).
					Center().Height(30).DimDisabled(false).Grow(1).Basis(0).MinWidth(0).Radius(7).Gap(5)
				active := p.Policy == o.mode
				fg := t.TextMuted
				if transferring {
					fg = fg.Mix(t.Surface, .2)
				}
				if active {
					description, fg = o.description, t.Text
				} else if b.Hovered() && !locked {
					b.Background(t.SurfaceHover)
				}
				b.Children(func() {
					if active {
						pill := ui.Box(c.Key("route-pill")).Absolute().Fill().PassThrough().ZIndex(-1).Radius(7).
							Background(sf.elevated).Border(1, sf.borderSubtle).
							Transition(sharedPillTransition(routePillMatch{}))
						if t.Dark {
							pill.InsetShadow(0, 1, 0, 0, sf.rimHighlight)
						} else {
							pill.Shadow(0, 1, 3, 0, sf.shadowCard)
						}
					}
					if active {
						icon(c, checkIcon, 15, t.Success)
					}
					ui.Text(c, o.label).FontWeight(500).TextColor(b.AnimateColor("rfg", fg, motionQuick)).SingleLine()
				})
				if b.Changed() && !locked && p.Policy != o.mode {
					s.setRoutePolicy(p, o.mode)
				}
			}
		})
		if !s.tailAutoCap {
			ui.Text(c, description).FontSize(captionSize).TextColor(t.TextMuted)
			return
		}
		color := t.TextMuted
		switch {
		case s.disconnected:
			description, color = i18n.Text("daemon.reconnecting"), t.Warning
		case p.Policy == "":
			description = i18n.Text("guiTail.optIn")
		case st.tailIssue != "":
			description, color = i18n.Display(st.tailIssue), t.Warning
		case m.warning:
			description, color = m.tail.detail, t.Warning
		case m.tail.state == unconnected && p.Manual && p.Policy == "auto":
			description = i18n.Text("guiTail.autoHint")
		case m.tail.state == unconnected && !p.Manual:
			description = i18n.Text("guiTail.phoneHint")
		}
		ui.Text(c, description).FillWidth().Height(36).FontSize(captionSize).MaxLines(2).Tooltip(description).TextColor(color)
	})
}

func (s *panel) tailRepair(c *ui.Context, p *device) {
	pending := s.commands[commandKey{"reconnect", p.Pin}]
	label := i18n.Text("guiTail.retry")
	v := &s.computerAddress
	if pending {
		if delay := v.retryAt.Sub(c.Now()); delay > 0 {
			c.After(delay)
		} else {
			label = i18n.Text("device.recovering")
		}
	} else if left := v.retryAt.Add(3 * time.Second).Sub(c.Now()); left > 0 {
		c.After(left)
		label = i18n.Text("guiTail.requested")
	}
	busy := s.reconnectLocked(p.Pin) || s.diagnostics != nil && s.diagnostics.running
	if secondary.compact(c, label, false).Disabled(busy).DimDisabled(false).Clicked() {
		if s.diagnostics != nil {
			s.diagnostics.message = ""
		}
		s.routeFailure = ""
		v.retryAt = c.Now().Add(120 * time.Millisecond)
		policy := p.Policy
		s.requestReconnect(p.Pin, func(reason string) {
			if reason != "" && s.routePhone == p && p.Policy == policy {
				v.retryAt = time.Time{}
				s.routeProblem(p, reason)
			}
		})
	}
}

func (s *panel) setRoutePolicy(p *device, mode string) {
	pin, prev := p.Pin, p.Policy
	discovery := s.tailPair
	patch := func(v string) func(*device) {
		return func(target *device) { target.Policy = v }
	}
	if s.routePhone == p {
		s.computerAddress = computerAddress{}
	}
	s.writeDeviceField(pin, deviceFieldRoute, patch(prev), deviceFieldWrite{
		apply: patch(mode),
		work:  func() error { return s.d.SetRoute(pin, mode) },
		onDone: func() {
			if s.routePhone == p {
				s.computerAddress = computerAddress{}
			}
		},
		onError: func(err error) {
			if discovery != nil && s.tailPair == discovery && s.routePhone != p {
				if discovery.routeErrors == nil {
					discovery.routeErrors = make(map[string]string)
				}
				discovery.routeErrors[pin] = err.Error()
				return
			}
			s.routeProblem(p, err.Error())
		},
	})
}

func (s *panel) networkDetails(c *ui.Context, p *device, m routeMap) {
	t, st := c.Theme(), s.states[p.Pin]
	summary, fg, shape := m.summary, t.TextMuted, networkIcon
	if m.warning {
		fg, shape = t.Warning, warningIcon
	}
	v := &s.computerAddress
	if v.failed || v.failedLAN {
		summary, fg, shape = i18n.Text("route.failed"), t.Danger, warningIcon
	} else if v.checking || v.checkingLAN {
		summary = i18n.Text("address.verifying")
	}
	ui.Column(c).FillWidth().Shrink(0).Radius(10).Border(1, t.Border).Children(func() {
		toggle := ui.ButtonBase(c).Label(i18n.Text("route.details")).Expanded(s.routeExpanded).FillWidth().Height(44).PaddingX(spaceM).Gap(spaceS).Radius(10)
		if toggle.Hovered() {
			toggle.Background(t.SurfaceHover)
		}
		toggle.Children(func() {
			icon(c, shape, 17, fg)
			titleText(c, i18n.Text("route.details"), bodySize)
			ui.Spacer(c)
			ui.Text(c, summary).FontSize(captionSize).TextColor(fg).SingleLine().MinWidth(0).Tooltip(summary)
			rot := float32(0)
			if s.routeExpanded {
				rot = 90
			}
			ui.Icon(c, forwardIcon).Size(16, 16).Shrink(0).TextColor(t.TextMuted).
				AnimatePose(ui.Pose{Rotate: rot}, motionQuick).AccessHidden(true)
		})
		clicked := toggle.Clicked()
		if clicked {
			s.routeExpanded = !s.routeExpanded
		}
		if !s.routeExpanded {
			return
		}
		subtleDivider(c)
		details := ui.Column(c.Key("route-details")).FillWidth().Padding(spaceM).Gap(spaceS).Transition(collapseTransition)
		if clicked {
			details.ScrollIntoView()
		}
		details.Children(func() {
			if p.Expires == 0 && !s.disconnected {
				ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
					titleText(c, i18n.Text("brand.tailscale"), bodySize)
					if !p.Manual && p.Policy != "" && s.tailAutoCap && s.deviceWrites[deviceWriteKey{p.Pin, deviceFieldRoute}] == nil {
						ui.Spacer(c)
						s.phoneRouteQR(c)
					}
				})
				if p.Policy != "" && st.tailIssue != "" {
					ui.Text(c, i18n.Display(st.tailIssue)).FillWidth().TextColor(t.Warning)
				}
				if p.Manual {
					s.computerRoute(c, p)
				} else {
					if st.hintSent {
						ui.Text(c, i18n.Text("route.phoneSynced")).TextColor(t.TextMuted)
					}
					ui.Text(c, i18n.Text("route.phoneHelp")).FillWidth().LineHeight(1.4).TextColor(t.TextMuted)
					if len(s.tailIPs) == 0 && !s.tailAvailable && st.tailIssue == "" {
						ui.Text(c, i18n.Text("route.enableTail")).TextColor(t.Warning)
					} else {
						for _, ip := range s.tailIPs {
							routeAddress(c, ip)
						}
					}
				}
				ui.Divider(c)
			}
			if !s.disconnected && p.Policy != "tail" && (st.lan != "" || p.Manual && s.computerLAN) {
				titleText(c, i18n.Text("route.lan"), bodySize)
				if st.lan != "" {
					routeAddress(c, i18n.Text("address.peer", st.lan))
				}
				if p.Manual && s.computerLAN {
					s.computerLANView(c, p)
				}
				ui.Divider(c)
			}
			ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
				label := i18n.Text("device.android")
				if p.Manual {
					label = i18n.Text("device.computer")
				}
				titleText(c, label, bodySize)
				ui.Spacer(c)
				if p.Manual && p.Expires == 0 && secondary.iconButton(c, terminalIcon, i18n.Text("ssh.title"), false).Clicked() {
					s.ssh = &sshDialog{}
				}
			})
			ui.Text(c, p.Name).FillWidth()
			ui.Text(c, i18n.Text("device.fingerprint")).FontSize(captionSize).TextColor(t.TextMuted)
			fingerprint := p.Pin
			if len(p.Pin) == 64 {
				fingerprint = p.Pin[:32] + "\n" + p.Pin[32:]
			}
			routeAddress(c, fingerprint)
		})
	})
}

func routeAddress(c *ui.Context, value string) {
	ui.Text(c, value).FillWidth().Font("monospace").FontSize(captionSize).Tooltip(value)
}

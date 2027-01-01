package gui

import (
	"net/netip"
	"time"

	"flitkin/internal/api"
	"flitkin/internal/diag"
	"flitkin/internal/i18n"
	"github.com/egoist/mygo/ui"
)

type routeSamples struct {
	lan, tail *api.Diagnostic
}

func (s *panel) rememberTest(p device, tail bool, d *api.Diagnostic) {
	if s.disconnected || tail && (p.Expires != 0 || p.Policy == "") || !tail && p.Policy == "tail" {
		return
	}
	if s.localTests == nil {
		s.localTests = make(map[string]routeSamples)
	}
	tests := s.localTests[p.Pin]
	if tail {
		tests.tail = d
	} else {
		tests.lan = d
	}
	s.localTests[p.Pin] = tests
}

func diagnosticPath(path string) string {
	switch path {
	case "direct":
		return i18n.Text("diagnostics.direct")
	case "derp":
		return i18n.Text("diagnostics.derp")
	case "peer":
		return i18n.Text("diagnostics.peerRelay")
	default:
		return i18n.Text("diagnostics.unknown")
	}
}

type diagnosticView struct {
	running bool
	showAt  time.Time
	message string
	passed  bool
}

func (v *diagnosticView) test(c *ui.Context, s *panel, tail bool) {
	p := s.routePhone
	pin, policy, expires := p.Pin, p.Policy, p.Expires
	v.running, v.showAt = true, c.Now().Add(120*time.Millisecond)
	s.routeFailure = ""
	s.fileTask(func(update func(func())) {
		sample, err := s.d.Diagnose(s.ctx, pin, tail)
		update(func() {
			if s.diagnostics != v || s.routePhone != p {
				return
			}
			v.running, v.message, v.passed = false, "", false
			if s.disconnected || p.Policy != policy || p.Expires != expires {
				return
			}
			if err != nil {
				diag.Warn(diag.RouteCheck, err)
				v.message = err.Error()
				return
			}
			v.passed = true
			route := i18n.Wire("route.lan")
			if tail {
				route = i18n.Wire("brand.tailscale")
			}
			v.message = i18n.Wire("diagnostics.passed", i18n.Message(route))
			s.rememberTest(*p, tail, &sample)
		})
	})
}

func (v *diagnosticView) render(c *ui.Context, s *panel) {
	p := s.routePhone
	status := s.states[p.Pin]
	muted := c.Theme().TextMuted
	line := func(label, value string) {
		if value != "" {
			text := ui.Text(c, label+"  "+value).FontSize(bodySize).MaxWidth(dialogWidth - 2*spaceL).TextColor(muted).Tooltip(value)
			_, ipErr := netip.ParseAddr(value)
			_, endpointErr := netip.ParseAddrPort(value)
			if ipErr == nil || endpointErr == nil {
				text.Font("monospace")
			}
		}
	}
	endpoint := func(label, node, ip string) {
		if node != "" {
			line(label, node)
			line("", ip)
		} else {
			line(label, ip)
		}
	}
	sampleView := func(title string, d *api.Diagnostic) {
		if d == nil {
			return
		}
		if !d.At.IsZero() {
			title += " · " + d.At.Local().Format(i18n.Text("date.details"))
		}
		inset(c).Gap(spaceXS).Children(func() {
			ui.Text(c, title).Bold().FontSize(bodySize)
			endpoint(i18n.Text("diagnostics.peer"), d.PhoneNode, d.PhoneIP)
			endpoint(i18n.Text("diagnostics.local"), d.DesktopNode, d.DesktopIP)
			if d.Origin == i18n.Wire("route.lan") {
				if d.Micros > 0 {
					line(i18n.Text("diagnostics.lanTime"), i18n.Text("format.elapsed", float64(d.Micros)/1000))
				}
			} else {
				line(i18n.Text("diagnostics.source"), i18n.Display(d.Origin))
				path := diagnosticPath(d.Path)
				if d.Micros > 0 {
					path = i18n.Text("diagnostics.roundTrip", path, float64(d.Micros)/1000)
				}
				line(i18n.Text("brand.tailscale"), path)
				if d.TailWarning != "" {
					ui.Text(c, i18n.Display(d.TailWarning)).FillWidth().FontSize(bodySize).TextColor(c.Theme().Warning)
				}
			}
		})
	}
	w, h := c.Size()
	tail := p.Expires == 0 && p.Policy != ""
	canProbe := status.tail != "" || p.Manual && !p.Inviter
	dialogSurface(c.Theme(), ui.Column(c)).Size(min(w-24, 440), min(h-2*spaceS, 640)).Padding(spaceM).AlignItems(ui.Center).Gap(spaceS).Children(func() {
		sheetTitle(c, pulseIcon, i18n.Text("diagnostics.title", p.Name))
		ui.Row(c).Width(dialogWidth).Gap(spaceS).Children(func() {
			button := func(label string, disabled bool) bool {
				disabled = disabled || s.disconnected
				return secondary.button(c, label, disabled).Grow(1).Disabled(disabled || v.running || s.commands[commandKey{"reconnect", p.Pin}]).DimDisabled(false).Clicked()
			}
			if button(i18n.Text("diagnostics.testLAN"), p.Policy == "tail") {
				v.test(c, s, false)
			}
			if p.Expires == 0 && button(i18n.Text("diagnostics.testTail"), !tail || !canProbe) {
				v.test(c, s, true)
			}
		})
		message, fg := i18n.Display(v.message), c.Theme().Danger
		if v.passed {
			fg = c.Theme().Success
		}
		if s.disconnected {
			message, fg = i18n.Text("daemon.reconnecting"), c.Theme().Warning
		} else if v.running {
			if delay := v.showAt.Sub(c.Now()); delay > 0 {
				c.After(delay)
			} else {
				message, fg = i18n.Text("diagnostics.running"), c.Theme().Accent
			}
		}
		if s.routeFailure != "" && !s.disconnected {
			message, fg = i18n.Display(s.routeFailure), c.Theme().Danger
		}
		if message == "" {
			m := s.routeStatus(*p, status)
			message, fg = m.summary, muted
			if m.warning {
				message, fg = m.tail.detail, c.Theme().Warning
			}
		}
		ui.Text(c, message).Width(dialogWidth).Height(36).Shrink(0).FontSize(bodySize).MaxLines(2).TextAlign(ui.Center).TextColor(fg).Tooltip(message)
		ui.Scroll(c).FillWidth().Grow(1).MinHeight(0).AlignItems(ui.Center).Gap(spaceS).Children(func() {
			if tail && !s.disconnected && status.tail == "" {
				if issue := i18n.Display(status.tailIssue); issue != "" && message != issue {
					ui.Text(c, issue).Width(dialogWidth).FontSize(bodySize).TextColor(c.Theme().Warning)
				}
				if p.Manual {
					line("", i18n.Text("diagnostics.tailHelp"))
				} else {
					line("", i18n.Text("diagnostics.remoteHelp"))
				}
			}
			tests := s.localTests[p.Pin]
			if tail {
				sampleView(i18n.Text("diagnostics.here"), tests.tail)
				sampleView(i18n.Text("diagnostics.recent"), status.lastTest)
			}
			if p.Policy != "tail" {
				sampleView(i18n.Text("diagnostics.here"), tests.lan)
			}
			inset(c).Gap(spaceXS).Children(func() {
				line(i18n.Text("device.connection"), map[string]string{"": i18n.Text("route.lanOnly"), "auto": i18n.Text("route.preferLAN"), "tail": i18n.Text("route.tailOnly")}[p.Policy])
				line(i18n.Text("diagnostics.state"), status.label())
				line(i18n.Text("diagnostics.reconnect"), i18n.Display(status.issue))
				if !p.Manual && !status.online && p.Policy != "tail" {
					line(i18n.Text("diagnostics.discovery"), i18n.Display(s.nearbyHint))
				}
				line(i18n.Text("diagnostics.sending"), i18n.Display(status.sending))
				line(i18n.Text("diagnostics.receiving"), i18n.Display(status.receiving))
				if status.event == nil || status.event.Method != "listen" || status.event.Endpoint != status.endpoint {
					line(i18n.Text("diagnostics.endpoint"), status.endpoint)
				}
				line(i18n.Text("diagnostics.peerLAN"), status.lan)
				line(i18n.Text("diagnostics.peerTail"), status.tail)
			})
			if ev := status.event; ev != nil && p.Policy != "tail" {
				inset(c).Gap(spaceXS).Children(func() {
					title := i18n.Text("diagnostics.verified")
					if ev.Method == "listen" {
						title = i18n.Text("diagnostics.endpoint")
						if ev.Endpoint != status.endpoint {
							title = i18n.Text("diagnostics.lastListener")
						}
					}
					line(title, ev.Endpoint)
					line(i18n.Text("diagnostics.method"), map[string]string{"listen": i18n.Text("diagnostics.listener"), "inbound": i18n.Text("diagnostics.inboundVerified"), "cache": i18n.Text("diagnostics.cache"), "manual": i18n.Text("diagnostics.manual"), "udp": i18n.Text("diagnostics.broadcast"), "mdns": "Bonjour / mDNS", "tailscale": i18n.Text("diagnostics.tail"), "notice": i18n.Text("diagnostics.notice"), "nearby": i18n.Text("diagnostics.nearby")}[ev.Method])
					line(i18n.Text("diagnostics.previous"), ev.Previous)
					line(i18n.Text("diagnostics.changed"), ev.At.Local().Format(i18n.Text("date.details")))
					if ev.Previous != "" && ev.Method != "inbound" {
						line(i18n.Text("diagnostics.recovery"), i18n.Text("diagnostics.seconds", float64(ev.ElapsedMS)/1000))
					}
				})
			}
		})
		ui.Row(c).Width(dialogWidth).AlignItems(ui.Center).Justify(ui.Center).Gap(spaceS).Children(func() {
			if s.tailAutoCap && !s.disconnected && tail && p.Manual && status.tail == "" && status.sending == "" && status.receiving == "" && !s.sendingTo(p.Pin) {
				s.tailRepair(c, p)
			}
			if ghost.compact(c, i18n.Text("diagnostics.back"), false).Clicked() {
				s.diagnostics = nil
			}
		})
	})
}

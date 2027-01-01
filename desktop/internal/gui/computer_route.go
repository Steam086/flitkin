package gui

import (
	"net"
	"time"

	"github.com/egoist/mygo/ui"

	"flitkin/internal/diag"
	"flitkin/internal/i18n"
)

type computerAddress struct {
	ip, notice          string
	endpoint, lanNotice string
	failedLAN, failed   bool
	checkingLAN         bool
	checking            bool
	retryAt             time.Time
	tailQR
}

func (s *panel) computerLANView(c *ui.Context, p *device) {
	v := &s.computerAddress
	state := s.states[p.Pin]
	if p.Inviter {
		if state.endpoint == "" {
			ui.Text(c, i18n.Text("lan.waitListener"))
		} else {
			routeAddress(c, i18n.Text("address.local", state.endpoint))
			if secondary.button(c, i18n.Text("address.copyLan"), false).FillWidth().Clicked() {
				v.failedLAN = false
				v.lanNotice = i18n.Wire("address.copiedLan")
				if s.writeText == nil || s.writeText(state.endpoint) != nil {
					v.failedLAN = true
					v.lanNotice = i18n.Wire("address.copyFailed")
				}
			}
		}
	} else if state.lan == "" {
		if ui.TextInput(c.Key(p.Pin+"-lan"), &v.endpoint).Label(i18n.Text("address.updateLan")).Placeholder(i18n.Text("address.inviterLAN")).FillWidth().Height(38).ReadOnly(v.checkingLAN).Changed() {
			v.failedLAN = false
			v.lanNotice = ""
		}
		if secondary.button(c, i18n.Text("address.verifyLan"), v.endpoint == "" || v.checkingLAN).FillWidth().Clicked() {
			pin, endpoint := p.Pin, v.endpoint
			v.failedLAN = false
			v.checkingLAN, v.lanNotice = true, i18n.Wire("address.verifying")
			s.fileTask(func(update func(func())) {
				err := s.d.SetComputerLAN(s.ctx, pin, endpoint)
				update(func() {
					if s.routePhone != p || v.endpoint != endpoint {
						return
					}
					v.checkingLAN, v.lanNotice = false, i18n.Wire("address.verified")
					if err != nil {
						diag.Warn(diag.RouteCheck, err)
						v.failedLAN = true
						v.lanNotice = err.Error()
					}
				})
			})
		}
	}
	if v.lanNotice != "" {
		addressNotice(c, i18n.Display(v.lanNotice), v.failedLAN)
	}
}

func (s *panel) computerRoute(c *ui.Context, p *device) {
	v := &s.computerAddress
	hint := func(text string) { ui.Text(c, text).FillWidth().TextColor(c.Theme().TextMuted) }
	if p.Policy == "" {
		if s.tailAutoCap {
			hint(i18n.Text("guiTail.autoHint"))
		} else {
			hint(i18n.Text("address.auto"))
		}
		return
	}
	if remote := s.states[p.Pin].tail; remote != "" && s.states[p.Pin].online {
		routeAddress(c, i18n.Text("address.peer", remote))
		if v.failed {
			addressNotice(c, i18n.Display(v.notice), true)
		}
		return
	}
	if p.Inviter {
		ip := ""
		for _, addr := range s.tailIPs {
			ip = addr
			if net.ParseIP(addr).To4() != nil {
				break
			}
		}
		if ip == "" {
			hint(i18n.Text("address.waitTail"))
			return
		}
		hint(i18n.Text("address.waitPeer"))
		routeAddress(c, i18n.Text("address.local", ip))
		if secondary.button(c, i18n.Text("address.copyTail"), false).FillWidth().Clicked() {
			v.failed = false
			v.notice = i18n.Wire("address.copiedTail")
			if s.writeText == nil || s.writeText(ip) != nil {
				v.failed = true
				v.notice = i18n.Wire("address.copyFailed")
			}
		}
	} else {
		label, placeholder := i18n.Text("address.inviterTail"), i18n.Text("address.inviterIP")
		if s.tailAutoCap {
			label, placeholder = i18n.Text("tailpair.manualLabel"), i18n.Text("tailpair.manualPlaceholder")
			hint(i18n.Text("guiTail.manualHint"))
		} else {
			hint(i18n.Text("address.enterTail"))
		}
		if ui.TextInput(c.Key(p.Pin+"-tail"), &v.ip).Label(label).Placeholder(placeholder).FillWidth().Height(38).ReadOnly(v.checking).Changed() {
			v.failed = false
			v.notice = ""
		}
		busy := v.checking || s.deviceWrites[deviceWriteKey{p.Pin, deviceFieldRoute}] != nil
		if secondary.button(c, i18n.Text("address.verify"), v.ip == "").Disabled(v.ip == "" || busy).DimDisabled(false).FillWidth().Clicked() {
			v.failed = false
			v.checking = true
			v.notice = i18n.Wire("address.verifying")
			pin, ip := p.Pin, v.ip
			s.fileTask(func(update func(func())) {
				err := s.d.SetComputerTailIP(s.ctx, pin, ip)
				update(func() {
					if s.routePhone != p || v.ip != ip {
						return
					}
					v.checking = false
					v.notice = i18n.Wire("address.connecting")
					if err != nil {
						diag.Warn(diag.RouteCheck, err)
						v.failed = true
						v.notice = err.Error()
					}
				})
			})
		}
	}
	if v.notice != "" {
		addressNotice(c, i18n.Display(v.notice), v.failed)
	}
}

func addressNotice(c *ui.Context, notice string, failed bool) {
	fg := c.Theme().TextMuted
	if failed {
		fg = c.Theme().Danger
	}
	ui.Text(c, notice).FillWidth().TextColor(fg)
}

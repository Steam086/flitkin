package gui

import (
	"time"

	"flitkin/internal/api"
	"flitkin/internal/files"
	"flitkin/internal/i18n"
	"github.com/egoist/mygo/ui"
)

func trustLabel(p device) string {
	if p.Expires == 0 {
		return i18n.Text("trust.always")
	}
	return i18n.Text("trust.expires", time.UnixMilli(p.Expires).Local().Format(i18n.Text("date.short")))
}

func (s *panel) trustControl(c *ui.Context, p device) {
	t := c.Theme()
	status, summary, shape, fg := i18n.Text("trust.trusted"), i18n.Text("trust.permanent"), trustedIcon, t.Success
	makeTrusted := p.Expires != 0
	label := "trust.makeTemporary"
	if makeTrusted {
		status, summary, shape, fg = i18n.Text("trust.guest"), time.UnixMilli(p.Expires).Local().Format(i18n.Text("date.expiry")), temporaryIcon, t.Warning
		label = "trust.makeTrusted"
	}
	ui.Row(c).FillWidth().AlignItems(ui.Center).MinHeight(56).PaddingY(7).Gap(spaceS).Children(func() {
		icon(c, shape, iconSize, fg)
		ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
			ui.Text(c, status).FontWeight(550)
			ui.Text(c, summary).FontSize(captionSize).TextColor(t.TextMuted)
		})
		if secondary.iconButton(c, switchIcon, i18n.Text(label), s.deviceBusy(p.Pin) || s.sendingTo(p.Pin)).PaddingX(9).Radius(7).Clicked() {
			s.routePhone = nil
			s.diagnostics = nil
			s.prompt = &confirmation{func() confirmationLabels {
				detail := i18n.Text("trust.automatic")
				if !makeTrusted {
					detail = i18n.Text("trust.revoke", i18n.Text("trust.temporaryHint"))
				}
				return confirmationLabels{i18n.Text("trust.confirm", i18n.Text(label)), i18n.Text("format.deviceID", p.Name, p.Pin), detail, i18n.Text("action.confirm")}
			}, primary, func() {
				s.editDevice(p.Pin, func() error { return s.d.SetTrusted(p.Pin, makeTrusted) }, func(err error) {
					if err != nil {
						s.deviceProblem(p, err.Error())
					}
				})
			}}
		}
	})
}

func (s *panel) offerView(c *ui.Context) {
	req := s.offer
	remaining := secondsLeft(c, req.Until)
	key := commandKey{"offer", req.ID}
	answering := s.commands[key]
	answer := func(ok bool) {
		s.command(key, func() error { return s.d.Decide(req.ID, ok) }, func(err error) {
			current := s.offer != nil && s.offer.ID == req.ID
			if err != nil && api.Code(err) != "OFFER_EXPIRED" {
				reason := i18n.Wire("offer.unconfirmed")
				if current {
					s.offerProblem = reason
				} else {
					s.listNote = problem(reason).forPeer(req.Name)
				}
				return
			}
			s.answeredOffer = req.ID
			if err != nil {
				s.listNote = problem(i18n.Wire("inbox.requestExpired")).forPeer(req.Name)
			}
			if current {
				s.offer, s.offerProblem = nil, ""
			}
		})
	}
	body := dialogBody(c.Key(req.ID))
	cancel := body.OverlayShortcut(0, ui.KeyEscape)
	body.Children(func() {
		ui.Text(c, i18n.Text("offer.title")).FontSize(dialogSize).Bold()
		ui.Text(c, req.Name).MaxWidth(dialogWidth).MaxLines(2).TruncateMiddle().Tooltip(req.Name)
		metadata(c, i18n.Text("offer.device", req.Pin))
		var size int64
		for _, f := range req.Files {
			size += f.Size
		}
		expired := remaining == 0 && !answering
		if expired {
			ui.Text(c, i18n.Text("inbox.requestExpired")).TextColor(c.Theme().Danger)
		} else {
			ui.Text(c, i18n.Text("offer.summary", len(req.Files), files.FileSize(size), remaining))
		}
		const page = 5
		start := min(len(req.Files), s.offerPage*page)
		end := min(start+page, len(req.Files))
		inset(c).Children(func() {
			for _, f := range req.Files[start:end] {
				ui.Row(c).FillWidth().Gap(spaceS).AlignItems(ui.Center).Children(func() {
					fileGlyph(c, f.Name)
					ui.Text(c, f.Name).Grow(1).MinWidth(0).SingleLine().TruncateMiddle().Tooltip(f.Name)
					ui.Text(c, files.FileSize(f.Size)).Shrink(0).TextColor(c.Theme().TextMuted)
				})
			}
		})
		if len(req.Files) > page {
			ui.Row(c).Gap(spaceS).AlignItems(ui.Center).Children(func() {
				if ghost.compact(c, i18n.Text("action.previous"), start == 0).Clicked() {
					s.offerPage--
				}
				ui.Textf(c, i18n.Text("format.position"), s.offerPage+1, (len(req.Files)+page-1)/page)
				if ghost.compact(c, i18n.Text("action.next"), end == len(req.Files)).Clicked() {
					s.offerPage++
				}
			})
		}
		if s.offerProblem != "" {
			ui.Text(c, i18n.Display(s.offerProblem)).MaxWidth(dialogWidth).TextColor(c.Theme().Danger)
		}
		if expired {
			if secondary.button(c, i18n.Text("action.closeEsc"), false).Clicked() || cancel {
				s.answeredOffer, s.offer, s.offerProblem = req.ID, nil, ""
			}
			return
		}
		ui.Row(c).Gap(spaceL).Children(func() {
			if secondary.button(c, i18n.Text("action.decline"), false).Disabled(answering).DimDisabled(false).Clicked() || cancel && !answering {
				answer(false)
			} else if primary.button(c, i18n.Text("action.receive"), false).Disabled(answering).DimDisabled(false).Clicked() {
				answer(true)
			}
		})
	})
}

package gui

import (
	"context"

	"github.com/egoist/mygo/ui"

	"flitkin/internal/i18n"
)

type permissionSettings struct {
	query       func(context.Context, string) string
	status      string
	generation  uint64
	authorizing bool
	opening     bool
	openFailed  bool
}

func (s *panel) refreshPermissions() {
	s.refreshNotifications("--status")
	s.refreshPermission(&s.bluetooth, "--status")
}

func (s *panel) refreshNotifications(mode string) {
	s.refreshPermission(&s.notifications, mode)
}

func (s *panel) notificationStatus() string {
	if s.notifications.status != "available" {
		return s.notifications.status
	}
	if s.prefs.LinuxNotifications {
		return "allowed"
	}
	return "pending"
}

func (s *panel) refreshPermission(n *permissionSettings, mode string) {
	if n.query == nil {
		return
	}
	if n == &s.notifications && (mode == "--disable" || mode == "--authorize" && n.status == "available") {
		s.prefs.LinuxNotifications = mode == "--authorize"
		s.noticeResult = ""
		s.saveUIPrefs()
		return
	}
	if mode == "--authorize" {
		if n.authorizing {
			return
		}
		n.authorizing = true
	}
	n.generation++
	gen, query := n.generation, n.query
	s.fileTask(func(update func(func())) {
		result := query(s.ctx, mode)
		update(func() {
			if mode == "--authorize" {
				n.authorizing = false
			}
			if gen != n.generation {
				if mode == "--authorize" {
					s.refreshPermission(n, "--status")
				}
				return
			}
			if n == &s.bluetooth && n.status == "pending" && result == "allowed" {
				s.retryAfterBluetoothGrant()
			}
			switch result {
			case "allowed", "denied", "pending", "restricted", "off", "unsupported", "available", "unavailable":
				n.status = result
				n.openFailed = false
			default:
				if n.status == "" || mode == "--authorize" {
					n.status = "unknown"
				}
			}
			if n == &s.notifications && s.noticeIntro && s.notificationStatus() != "pending" {
				s.noticeIntro = false
			}
		})
	})
}

func (s *panel) offerNotifications() {
	n := &s.notifications
	if n.query == nil || s.prefs.NoticeGuideDone {
		return
	}
	s.prefs.NoticeGuideDone = true
	s.saveUIPrefs()
	s.noticeIntro = s.notificationStatus() == "pending" || n.status == ""
	if n.status == "" {
		s.refreshNotifications("--status")
	}
}

func (s *panel) noticeIntroView(c *ui.Context) {
	dialogBody(c).Gap(spaceL).Children(func() {
		medallion(c, inboxIcon, 52, c.Theme().Accent)
		ui.Text(c, i18n.Text("notice.intro")).FontSize(dialogSize).Bold()
		ui.Text(c, i18n.Text("notice.introHint")).FillWidth().TextAlign(ui.Center).TextColor(c.Theme().TextMuted)
		ui.Row(c).Gap(spaceM).Children(func() {
			if secondary.button(c, i18n.Text("welcome.later"), false).Clicked() {
				s.noticeIntro = false
			}
			if primary.button(c, i18n.Text("welcome.allow"), false).Clicked() {
				s.noticeIntro = false
				s.refreshNotifications("--authorize")
			}
		})
	})
}

func (s *panel) inboxRowHeight(c *ui.Context) float32 {
	if w, _ := c.Size(); s.appearance.open && w >= settingsWidth+2*spaceM {
		return 2 * compactHeight
	}
	return 0
}

func (s *panel) notificationRow(c *ui.Context) {
	s.permissionRow(c, &s.notifications, "notice.permission", "welcome.allow")
}

func (s *panel) permissionRow(c *ui.Context, n *permissionSettings, title, allow string) {
	status := "notice.permission.checking"
	mode, button := "--open", "notice.permission.open"
	state := n.status
	if n == &s.notifications {
		state = s.notificationStatus()
	}
	switch state {
	case "allowed":
		status = "notice.permission.allowed"
	case "denied":
		status = "notice.permission.denied"
	case "pending":
		status, mode, button = "notice.permission.pending", "--authorize", allow
	case "restricted":
		status = "notice.restricted"
	case "off":
		status, mode = "bluetooth.off", "--power"
	case "unsupported":
		status = "bluetooth.notSupported"
	case "unknown":
		status, mode, button = "notice.permission.unknown", "--status", "action.retry"
	case "unavailable":
		status, mode, button = "notice.noService", "--status", "action.retry"
	}
	if (n.status == "available" || n.status == "unavailable") && s.prefs.LinuxNotifications {
		mode, button = "--disable", "notice.disable"
	}
	if n.openFailed {
		status = "notice.permission.failed"
	}
	inline := s.inboxRowHeight(c) > 0
	row := ui.Row(c.Key(title)).FillWidth().Padding(10, spaceM).AlignItems(ui.Center).Gap(spaceM)
	if inline {
		row.PaddingY(spaceS).MinHeight(compactHeight + 2*spaceS)
	}
	row.Children(func() {
		labels := ui.Column(c).Grow(1).MinWidth(0).Gap(2)
		if inline {
			labels.Row().AlignItems(ui.Center).Gap(spaceS)
		}
		labels.Children(func() {
			ui.Text(c, i18n.Text(title)).Shrink(0).SingleLine().FontSize(bodySize).FontWeight(500)
			ui.Text(c, i18n.Text(status)).MinWidth(0).SingleLine().Tooltip(i18n.Text(status)).FontSize(captionSize).TextColor(c.Theme().TextMuted)
		})
		if n.status == "restricted" || n.status == "unsupported" {
			return
		}
		if secondary.compact(c, i18n.Text(button), false).Disabled(n.authorizing || n.opening || n.status == "").DimDisabled(false).Clicked() {
			n.openFailed = false
			if mode == "--authorize" || mode == "--disable" || mode == "--status" {
				s.refreshPermission(n, mode)
				return
			}
			n.opening = true
			query := n.query
			s.fileTask(func(update func(func())) {
				ok := query(s.ctx, mode) == "opened"
				update(func() { n.opening = false; n.openFailed = !ok })
			})
		}
	})
}

func (s *panel) noticeOptions(c *ui.Context) {
	p := &s.prefs
	settingsCard(c).Children(func() {
		arrivals := !p.MuteArrivals
		settingsToggleRow(c, "arrival-alert", i18n.Text("notice.arrivals"), i18n.Text("notice.arrivalsHint"), &arrivals, func(v bool) {
			p.MuteArrivals = !v
			s.saveUIPrefs()
			c.Invalidate()
		}).MinHeight(s.inboxRowHeight(c))
		subtleDivider(c)
		offers := !p.MuteOffers
		settingsToggleRow(c, "offer-alert", i18n.Text("notice.offers"), i18n.Text("notice.offersHint"), &offers, func(v bool) {
			p.MuteOffers = !v
			s.saveUIPrefs()
			c.Invalidate()
		}).MinHeight(s.inboxRowHeight(c))
		subtleDivider(c)
		ui.Row(c).FillWidth().Padding(10, spaceM).Gap(spaceM).AlignItems(ui.Center).Children(func() {
			label := "notice.test"
			if s.noticeResult != "" {
				label = s.noticeResult
			}
			ui.Text(c, i18n.Text(label)).Grow(1).MinWidth(0).SingleLine().FontSize(bodySize)
			blocked := s.notificationStatus() != "allowed"
			if secondary.compact(c, i18n.Text("notice.send"), blocked).
				Disabled(s.testingNotice || blocked).DimDisabled(false).Clicked() {
				s.testingNotice = true
				query := s.notifications.query
				s.fileTask(func(update func(func())) {
					sent := query(s.ctx, "--test") == "sent"
					update(func() {
						s.testingNotice = false
						s.noticeResult = "notice.sent"
						if !sent {
							s.noticeResult = "notice.failed"
							s.refreshNotifications("--status")
						}
					})
				})
			}
		})
	})
}

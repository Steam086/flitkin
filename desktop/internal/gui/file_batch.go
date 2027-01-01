package gui

import (
	"time"

	"github.com/egoist/mygo/ui"

	"flitkin/internal/i18n"
)

type fileBatch struct {
	pin     string
	view    fileDraft
	showAt  time.Time
	visible bool
}

func (s *panel) refreshFileBatch(c *ui.Context) {
	b := s.fileBatch
	if b == nil {
		return
	}
	if s.sendSource != sourceFiles {
		if s.sending != nil || s.page != pageDevices || s.targetPin(s.selected) != b.pin || s.hasPending(s.selected) {
			s.fileBatch = nil
		}
		return
	}
	b.visible = fileProgressVisible(c, &b.showAt)
}

func fileProgressVisible(c *ui.Context, showAt *time.Time) bool {
	if showAt.IsZero() {
		*showAt = c.Now().Add(120 * time.Millisecond)
	}
	if delay := showAt.Sub(c.Now()); delay > 0 {
		c.After(delay)
		return false
	}
	return true
}

func (s *panel) fileSendStarting() bool {
	return s.fileBatch != nil && s.sending != nil && !s.fileBatch.visible
}

func (s *panel) fileBatchStatus(c *ui.Context, count int) {
	t := c.Theme()
	if s.sending != nil {
		label := i18n.Text("route.sending")
		if s.waiting {
			label = i18n.Text("device.wait")
		}
		statusPill(c, t.Success, label, s.upload.peerLabel(s.recipientLabel()), true)
		return
	}
	label := i18n.Text("service.sent", count)
	if w, _ := c.Size(); w < splitAt {
		label = i18n.Text("status.delivered")
	}
	ui.Row(c).Shrink(0).AlignItems(ui.Center).Gap(spaceXS).Radius(badgeRadius).Padding(3, 8).
		Background(tint(t, t.Success)).Children(func() {
		icon(c, checkIcon, toolIconSize, t.Success)
		ui.Text(c, label).SingleLine().FontSize(captionSize).FontWeight(500).TextColor(t.Success)
	})
}

func fileBatchMark(c *ui.Context, delivered, current bool) {
	t := c.Theme()
	ui.Box(c).Size(compactHeight, compactHeight).Shrink(0).Center().Children(func() {
		switch {
		case delivered:
			ui.Icon(c, checkIcon).Size(iconSize, iconSize).TextColor(t.Success).Label(i18n.Text("status.delivered"))
		case current:
			ui.Icon(c, sendIcon).Size(toolIconSize, toolIconSize).TextColor(t.Success).Label(i18n.Text("route.sending"))
		}
	})
}

func (s *panel) fileActions(c *ui.Context, target, count int, showStatus bool) {
	label := i18n.Text("queue.send", count)
	width := max(128, labelWidth(c, label, bodySize, 500)+2*spaceM+toolIconSize+toolIconGap+spaceXS)
	if showStatus && s.sending != nil {
		s.fileBatchProgress(c.Key("progress"))
		if secondary.button(c.Key("stop"), s.upload.stopLabel(), false).Width(width).Clicked() {
			s.sending()
		}
		return
	}
	s.filePickers(c, target)
	ui.Spacer(c)
	if showStatus {
		if primary.button(c.Key("done"), i18n.Text("action.done"), false).Width(width).Clicked() {
			s.fileBatch = nil
		}
		return
	}
	if target < 0 || target >= len(s.list) {
		return
	}
	p := s.list[target]
	offline := !s.states[p.Pin].online
	send := primary.iconButton(c.Key("send:"+p.Pin), sendIcon, label, s.preparing || offline).
		Width(width).Disabled(s.preparing || offline || s.sending != nil)
	if offline {
		send.Tooltip(i18n.Text("queue.offlineHint"))
	}
	if send.Clicked() {
		s.sendPending(p)
	}
}

func (s *panel) fileBatchProgress(c *ui.Context) {
	t := c.Theme()
	label, detail := s.upload.label(), ""
	if s.waiting {
		label, detail = i18n.Text("queue.waitOnline"), s.upload.peerLabel(s.recipientLabel())
	} else if s.active != nil && s.upload.count > 0 {
		detail = s.upload.detail(s.active)
	}
	fullDetail := detail
	if w, _ := c.Size(); w < splitAt && !s.waiting && s.active != nil {
		detail = i18n.Text("format.position", s.upload.index+1, s.upload.count)
		if s.active.Route != "" {
			detail += " · " + i18n.Display(s.active.Route)
		}
	}
	ui.Column(c).Grow(1).MinWidth(0).Gap(6).MarginRight(spaceXS).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(spaceS).Children(func() {
			ui.Text(c, label).Shrink(0).SingleLine().FontSize(captionSize).FontWeight(500).TextColor(t.Success).
				ContentTransition(numericRoll(false))
			ui.Text(c, detail).Grow(1).MinWidth(0).TextAlign(ui.End).SingleLine().TruncateMiddle().Tooltip(fullDetail).
				FontSize(captionSize).TextColor(t.TextMuted)
		})
		if s.upload.meter.sampled.IsZero() {
			indeterminateBar(c)
		} else {
			progressBar(c, s.upload.fraction()).FillWidth()
		}
	})
}

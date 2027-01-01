package gui

import (
	"path/filepath"

	"github.com/egoist/mygo/ui"

	fileops "flitkin/internal/files"
	"flitkin/internal/i18n"
)

func (s *panel) multiView(c *ui.Context) {
	m := s.multi
	t := c.Theme()
	active := m.active
	if active != nil && !fileProgressVisible(c, &m.showAt) {
		active = nil
	} else if m.started {
		m.visible = true
	}
	dialogBody(c).Children(func() {
		sheetTitle(c, devicesIcon, i18n.Text("multi.title"))
		ui.Row(c).Width(dialogWidth).AlignItems(ui.Center).Children(func() {
			titleText(c, i18n.Text("share.count", len(m.files)), detailSize)
			ui.Spacer(c)
			metadata(c, i18n.Text("queue.total", fileops.FileSize(m.owner.pendingBytes())))
		})
		ui.List(c.Key("files"), &m.preview, len(m.files)).Width(dialogWidth).Height(float32(min(2, len(m.files)) * compactHeight)).
			KeepScrollbars(true).PaddingRight(spaceS).Rows(func(row ui.ListRow) {
			c, f := row.Context, m.files[row.Index]
			ui.Row(c).FillWidth().Height(compactHeight).Gap(spaceS).AlignItems(ui.Center).Children(func() {
				name := filepath.Base(f.Path)
				fileGlyph(c, name)
				ui.Text(c, name).Grow(1).MinWidth(0).SingleLine().TruncateMiddle().Tooltip(f.Origin())
				metadata(c, fileops.FileSize(f.Info.Size())).Shrink(0)
			})
		})
		subtleDivider(c).Width(dialogWidth)
		hint := i18n.Text("multi.choose")
		if active != nil {
			hint = i18n.Text("multi.running")
		} else if m.visible {
			hint = i18n.Text("multi.results")
		}
		ui.Text(c, hint).Width(dialogWidth).Height(buttonHeight).FontSize(bodySize).TextColor(t.TextMuted)
		_, h := c.Size()
		const rowHeight = 2 * compactHeight
		rows := min(len(m.recipients), max(2, int(h/2)/rowHeight))
		ui.List(c.Key("recipients"), &m.list, len(m.recipients)).Width(dialogWidth).Height(float32(rows * rowHeight)).
			KeepScrollbars(true).PaddingRight(spaceS).ItemKey(func(i int) any { return m.recipients[i].peer.Pin }).Rows(func(row ui.ListRow) {
			ui.Row(row.Context).FillWidth().Height(rowHeight).Gap(spaceS).AlignItems(ui.Center).Children(func() {
				s.multiRow(row.Context, m, row.Index, active)
			})
		})
		ui.Row(c).Width(dialogWidth).AlignItems(ui.Center).Children(func() {
			switch {
			case !m.visible:
				count, unavailable := 0, false
				for _, r := range m.recipients {
					if r.checked {
						count++
						unavailable = unavailable || s.recipientIssue(r.peer) != ""
					}
				}
				if secondary.button(c, i18n.Text("action.cancel"), false).Disabled(m.started).Clicked() {
					s.closeMulti()
				}
				ui.Spacer(c)
				blocked := count == 0 || unavailable
				if primary.button(c.Key("send"), i18n.Text("multi.send", count), blocked).Disabled(blocked || m.started).Clicked() {
					s.startMulti(m)
				}
			case active != nil:
				stopping := active.ctx.Err() != nil && active.issue == "" && len(m.pending) == 0
				if secondary.button(c.Key("stop"), i18n.Text("multi.stop"), false).Disabled(stopping).Clicked() {
					m.stopPending()
					s.skipMulti(m)
				}
			default:
				ui.Spacer(c)
				if primary.button(c.Key("done"), i18n.Text("action.done"), false).MinWidth(pickerMinWidth).Disabled(m.active != nil).Clicked() {
					s.closeMulti()
				}
			}
		})
	})
}

func (s *panel) multiRow(c *ui.Context, m *multiSend, i int, active *multiAttempt) {
	r := &m.recipients[i]
	t := c.Theme()
	p := r.peer
	issue := s.recipientIssue(p)
	current := active != nil && active.to == r
	label := i18n.Text("format.deviceID", p.Name, p.Pin)
	row := ui.CheckboxBase(c, &r.checked).Label(i18n.Text("action.selectName", label)).Grow(1).MinWidth(0).
		Height(2*compactHeight - spaceXS).AlignItems(ui.Center).Radius(buttonRadius).PaddingX(spaceS).Gap(spaceS).
		Disabled(m.started || issue != "" && !r.checked).DimDisabled(false)
	if r.checked {
		row.Background(accents(t).selected)
	} else if !m.started && row.Hovered() {
		row.Background(t.SurfaceHover)
	}
	row.Children(func() {
		box := ui.Box(c).Size(iconSize, iconSize).Shrink(0).Center().Radius(spaceXS)
		if r.checked {
			box.Background(t.Accent).Children(func() { icon(c, checkIcon, toolIconSize, t.AccentText) })
		} else {
			box.Border(1, t.TextMuted)
		}
		ui.Column(c).Grow(1).MinWidth(0).Gap(spaceXS).Children(func() {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(spaceXS).Children(func() {
				ui.Text(c, p.Name).Grow(1).MinWidth(0).FontWeight(semiBold).SingleLine().TruncateMiddle().Tooltip(label)
				metadata(c, i18n.Text("format.peerFingerprint", p.Pin)).Shrink(0).Tooltip(p.Pin)
			})
			status, fg := i18n.Text("status.online"), t.TextMuted
			switch {
			case current:
				status, fg = active.progress.label(), t.Success
				if active.waiting {
					status = i18n.Text("device.wait")
				}
				if active.issue != "" {
					status, fg = i18n.Display(active.issue), t.Danger
				}
			case m.visible && r.uncertain > 0:
				status, fg = i18n.Text("multi.uncertain", r.result.label()), t.Danger
			case m.visible && r.result.label != nil:
				status = r.result.label()
				if r.result.failed {
					fg = t.Danger
				} else if r.confirmed == len(m.files) {
					fg = t.Success
				}
			case issue != "":
				status = i18n.Display(issue)
			case m.visible && r.checked:
				status = i18n.Text("status.pendingAction")
			}
			if m.visible && r.checked {
				status = i18n.Text("queue.partial", r.confirmed, len(m.files), status)
			}
			ui.Text(c, status).FillWidth().SingleLine().FontSize(captionSize).TextColor(fg).Tooltip(status)
		})
	})
	if current {
		stopping := active.ctx.Err() != nil && active.issue == ""
		if secondary.compact(c.Key("skip"), i18n.Text("multi.skip"), false).Disabled(stopping).Clicked() {
			s.skipMulti(m)
		}
	} else if m.visible && r.result.label != nil && r.confirmed < len(m.files) {
		retry := secondary.compact(c.Key("retry"), i18n.Text("multi.retry", len(m.files)-r.confirmed), issue != "").
			Disabled(issue != "" || m.active != nil)
		if issue != "" {
			retry.Tooltip(i18n.Display(issue))
		}
		if retry.Clicked() {
			s.retryMulti(m, i)
		}
	}
}

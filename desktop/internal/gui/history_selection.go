package gui

import (
	"slices"
	"time"

	"github.com/egoist/mygo/ui"

	"flitkin/internal/i18n"
)

func (h *historyPanel) cancelSelection() {
	h.stopForward()
	h.selection, h.anchor = nil, ""
}

func (h *historyPanel) reconcileSelection() {
	if h.selection == nil {
		return
	}
	keep := make(map[string]bool)
	for _, r := range h.rows {
		if h.matches(r) && h.selection[r.ID] {
			keep[r.ID] = true
		}
	}
	h.selection = keep
	if !keep[h.anchor] {
		h.anchor = ""
	}
	if !slices.ContainsFunc(h.rows, h.matches) {
		h.cancelSelection()
	}
}

func (h *historyPanel) toggleRecord(id string, extend bool) {
	h.stopForward()
	if h.selection == nil {
		h.selection = make(map[string]bool)
	}
	if extend && h.anchor != "" {
		start := slices.IndexFunc(h.rows, func(r transfer) bool { return r.ID == h.anchor })
		end := slices.IndexFunc(h.rows, func(r transfer) bool { return r.ID == id })
		if start >= 0 && end >= 0 {
			for _, r := range h.rows[min(start, end) : max(start, end)+1] {
				if h.matches(r) {
					h.selection[r.ID] = true
				}
			}
			return
		}
	}
	if h.selection[id] {
		delete(h.selection, id)
		h.anchor = ""
	} else {
		h.selection[id], h.anchor = true, id
	}
}

func (h *historyPanel) selectAll() {
	h.stopForward()
	h.selection, h.anchor = make(map[string]bool), ""
	for _, r := range h.rows {
		if h.matches(r) {
			h.selection[r.ID] = true
		}
	}
}

func (h *historyPanel) selectedHistory() []transfer {
	batch := make([]transfer, 0, len(h.selection))
	for _, r := range h.rows {
		if h.selection[r.ID] && h.matches(r) {
			batch = append(batch, r)
		}
	}
	return batch
}

func (s *panel) historyToolbar(c *ui.Context, wide bool, total int) {
	selectLabel, doneLabel := i18n.Text("history.select"), i18n.Text("action.done")
	// Both secondary buttons have a 1 px border on each side.
	toggleWidth := max(labelWidth(c, selectLabel, bodySize, 500), labelWidth(c, doneLabel, bodySize, 500)) + toolLabelPadding + 2
	bar := ui.Row(c).Gap(spaceS).AlignItems(ui.Center)
	if wide {
		bar.Grow(1).MinWidth(0)
	} else {
		bar.FillWidth().Shrink(0)
	}
	if wide && s.selection != nil {
		bar.PaddingLeft(spaceS)
	} else if !wide && s.selection != nil {
		bar.Gap(spaceXS)
	}
	bar.Children(func() {
		if s.selection == nil {
			summary := i18n.Text("history.total", directionLabels()[s.filter], total)
			if wide && s.batchFilter == "" {
				ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
					title := titleText(c, s.deviceLabel(), headingSize+1).SingleLine().TruncateMiddle()
					if s.deviceFilter.key != "" {
						title.Tooltip(s.deviceLabel())
					}
					ui.Text(c, summary).FontSize(captionSize).TextColor(c.Theme().TextMuted)
				})
			} else if !wide {
				ui.Text(c, summary).FontWeight(semiBold).SingleLine()
			}
			label := i18n.Text("history.search")
			search := ui.SearchField(c.Key("history-search"), &s.historyQuery).Label(label).Placeholder(label).
				Height(toolHeight).Grow(1).MinWidth(0)
			if wide && s.batchFilter == "" {
				search.MaxWidth(peerListWidth)
			}
			if s.page == pageHistory && c.Shortcut(ui.Cmd, ui.KeyF) {
				search.Focus()
			}
			if secondary.tool(c, checklistIcon, selectLabel, total == 0).Width(toggleWidth).Shrink(0).Clicked() {
				s.stopForward()
				s.selection = make(map[string]bool)
			}
			return
		}

		s.selectAllBox(c, total)
		count := len(s.selection)
		selected := i18n.Text("history.selected", count)
		ui.Text(c, selected).FontWeight(semiBold).SingleLine().MinWidth(0).Grow(1).Tooltip(selected)
		blocked := count == 0 || s.sending != nil || s.preparing
		secondary.tool(c, nil, i18n.Text("history.sendTo"), blocked).Shrink(0).
			Disabled(blocked || s.forwardCancel != nil).DimDisabled(false).PopoverMenuButton(func(m *ui.Menu) {
			s.historyRecipients(m, s.selectedHistory())
		})
		remove := dangerText.tool(c, nil, i18n.Text("history.delete"), count == 0)
		if count > 0 && (remove.Clicked() || c.Shortcut(0, ui.KeyDelete) || c.Shortcut(ui.Cmd, ui.KeyBackspace)) {
			batch := s.selectedHistory()
			if len(batch) > 0 {
				s.confirmDelete(batch)
			}
		}
		if secondary.tool(c, checkIcon, doneLabel, false).Width(toggleWidth).Shrink(0).Clicked() {
			s.cancelSelection()
		}
	})
}

func (h *historyPanel) selectAllBox(c *ui.Context, total int) {
	state := ui.CheckOff
	label := i18n.Text("history.selectAll", total)
	switch n := len(h.selection); {
	case n == total:
		state, label = ui.CheckOn, i18n.Text("history.clear")
	case n > 0:
		state = ui.CheckMixed
	}
	if ui.CheckboxState(c, &state, "").Label(label).Tooltip(label).Changed() {
		if state == ui.CheckOn {
			h.selectAll()
		} else {
			h.stopForward()
			clear(h.selection)
			h.anchor = ""
		}
	}
}

func (s *panel) confirmDelete(batch []transfer) {
	s.stopForward()
	s.prompt = &confirmation{func() confirmationLabels {
		title, subject := i18n.Text("history.deleteOne"), batch[0].Name
		if len(batch) > 1 {
			title = i18n.Text("history.deleteMany", len(batch))
			subject = i18n.Text("history.deletePreview", batch[0].Name, len(batch))
		}
		return confirmationLabels{title, subject, i18n.Text("history.deleteHint"), i18n.Text("history.delete")}
	}, destructive, func() {
		s.deleting = true
		s.fileTask(func(update func(func())) {
			removed := s.deleteRecords(batch)
			if s.ctx == nil || s.ctx.Err() == nil {
				update(func() { s.finishDelete(removed, len(batch)) })
			}
		})
	}}
}

func (s *panel) finishDelete(removed map[string]bool, total int) {
	s.deleting = false
	if s.copyStatus != nil && removed[s.copyStatus.id] {
		s.copyStatus = nil
	}
	s.revision++
	rows := slices.DeleteFunc(s.rows, func(row transfer) bool { return removed[row.ID] })
	s.setHistoryRows(trimHistoryRows(rows))
	s.writeWarning = slices.ContainsFunc(s.rows, func(row transfer) bool { return row.Unsaved })
	s.refreshAt = time.Time{}
	s.notice = feedback{}
	if n := total - len(removed); n > 0 {
		s.notice = problem(i18n.Wire("history.deleteFailed", n))
		s.reconcileSelection()
	} else {
		s.cancelSelection()
	}
}

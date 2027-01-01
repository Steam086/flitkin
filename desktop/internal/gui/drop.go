package gui

import (
	"fmt"
	"path/filepath"
	"slices"

	"github.com/egoist/mygo/ui"

	"flitkin/internal/api"
	"flitkin/internal/diag"
	fileops "flitkin/internal/files"
	"flitkin/internal/i18n"
)

type fileDraft struct {
	files            []fileops.PendingFile
	list             pendingList
	result           feedback
	missingRecipient bool
}

func (s *panel) targetPin(target int) string {
	if target < 0 || target >= len(s.list) {
		return ""
	}
	return s.list[target].Pin
}

func (s *panel) draft(pin string) *fileDraft {
	if s.drafts == nil {
		s.drafts = make(map[string]*fileDraft)
	}
	if s.drafts[pin] == nil {
		s.drafts[pin] = &fileDraft{}
	}
	return s.drafts[pin]
}

func (s *panel) staged(pin string) []fileops.PendingFile {
	if q := s.drafts[pin]; q != nil {
		return q.files
	}
	return nil
}

func (s *panel) hasPending(target int) bool {
	return len(s.staged(s.targetPin(target))) != 0
}

func (s *panel) queuedPath(path string) bool {
	for _, q := range s.drafts {
		if slices.ContainsFunc(q.files, func(f fileops.PendingFile) bool { return f.Path == path }) {
			return true
		}
	}
	return false
}

func (s *panel) pruneDrafts() {
	for pin, q := range s.drafts {
		if s.multi != nil && s.multi.owner == q {
			continue
		}
		if pin != "" && !s.sendingTo(pin) && s.deviceIndex(pin) < 0 {
			delete(s.drafts, pin)
			s.releaseZips(q.files)
		}
	}
	for pin := range s.composers {
		if pin != "" && !s.sendingTo(pin) && s.deviceIndex(pin) < 0 {
			delete(s.composers, pin)
		}
	}
}

type pendingList struct {
	scroll *ui.ListState
	count  int
	bytes  int64
}

func (q *fileDraft) pendingBytes() int64 {
	v := &q.list
	if v.count != len(q.files) {
		v.bytes = 0
		for _, f := range q.files {
			v.bytes += f.Info.Size()
		}
		v.count = len(q.files)
	}
	return v.bytes
}

func (s *panel) stageDrop(paths []string, target int, direct bool) {
	if len(paths) > 0 {
		if target < 0 && len(s.list) > 0 {
			order := s.deviceGroups()
			if order.expanded || !s.states[s.list[s.selected].Pin].offline {
				target = s.selected
			}
		}
		s.prepareSelection(paths, selectionRequest{target: target, direct: direct})
	}
}

func (s *panel) selectionFeedback(req selectionRequest, result feedback) {
	pin := req.recipient
	if pin != "" && s.targetPin(s.selected) != pin {
		if i := s.deviceIndex(pin); i >= 0 {
			result = result.forPeer(i18n.Text("format.deviceID", s.list[i].Name, pin))
		}
		s.listNote = result
		return
	}
	q := s.draft(pin)
	if len(q.files) == 0 || !q.files[0].Unconfirmed || !q.result.failed {
		q.result = result
	}
}

func (s *panel) stageFiles(files []fileops.PendingFile, req selectionRequest) {
	pin := req.recipient
	target := s.deviceIndex(pin)
	if target < 0 {
		pin = ""
	}
	q := s.draft(pin)
	before := len(q.files)
	seen := map[string]bool{}
	for _, f := range q.files {
		seen[f.Origin()] = true
	}
	var added, duplicates []fileops.PendingFile
	for _, f := range files {
		if seen[f.Origin()] {
			if f.Packed != nil {
				duplicates = append(duplicates, f)
			}
			continue
		}
		if len(added) >= api.MaxBatchFiles-before {
			s.releaseZips(files)
			s.selectionFeedback(req, feedback{failed: true, label: func() string { return i18n.Text("queue.limit", api.MaxBatchFiles) }})
			return
		}
		added = append(added, f)
		seen[f.Origin()] = true
	}
	s.releaseZips(duplicates)
	if before == 0 {
		q.list = pendingList{}
	}
	q.files = append(q.files, added...)
	switch {
	case q.result.failed && before > 0 && (len(added) == 0 || q.files[0].Unconfirmed):
		// A duplicate doesn't resolve a failure, nor does adding to an uncertain batch.
	case len(added) == 0:
		q.result = info("queue.duplicate")
	case req.skipped > 0:
		q.result = info("archive.skipped", req.skipped)
	default:
		q.result = feedback{}
	}
	if req.target < 0 {
		return
	}
	if pin == "" {
		q.missingRecipient = true
		s.picked = false
		return
	}
	p := s.list[target]
	s.selected, s.picked = target, true
	if !s.states[p.Pin].online {
		s.offlineOpen, s.allCollapsed = true, false
	} else if req.direct && before == 0 {
		s.sendPending(p)
	}
}

func (s *panel) sendPending(p device) {
	q := s.draft(p.Pin)
	if len(q.files) == 0 || s.sending != nil || s.preparing || !s.states[p.Pin].online {
		return
	}
	if first := q.files[0]; first.Unconfirmed {
		n := 1
		for n < len(q.files) && q.files[n].Unconfirmed {
			n++
		}
		s.confirmResend(p, first.Path, n, func() { s.startPending(p, q) })
		return
	}
	s.startPending(p, q)
}

func (s *panel) confirmResend(p device, path string, n int, send func()) {
	s.prompt = &confirmation{func() confirmationLabels {
		subject := filepath.Base(path)
		if n > 1 {
			subject = i18n.Text("share.count", n)
		}
		return confirmationLabels{i18n.Text("queue.resend"), subject, i18n.Text("queue.check", p.Name, p.Pin), i18n.Text("queue.continue")}
	}, primary, send}
}

func (s *panel) startPending(p device, q *fileDraft) {
	if s.drafts[p.Pin] != q || s.preparing || s.sending != nil {
		return
	}
	batch := slices.Clone(q.files)
	s.fileBatch = &fileBatch{pin: p.Pin, view: fileDraft{files: batch, list: q.list}}
	s.sendTarget, s.sendSource = p, sourceFiles
	q.result, s.picked = feedback{}, true
	cancelled := false
	s.sending = func() { cancelled = true }
	s.fileTask(func(update func(func())) {
		paths, err := fileops.PendingPaths(batch)
		update(func() {
			switch {
			case cancelled || s.ctx.Err() != nil || s.drafts[p.Pin] != q || len(q.files) != len(batch):
				s.finishSend(info("queue.stopped"))
			case err != nil:
				diag.Warn(diag.Submit, err)
				s.finishSend(problem(err.Error()))
			case s.deviceIndex(p.Pin) < 0:
				s.picked = false
				s.finishSend(problem(i18n.Wire("queue.missingRecipient")))
			default:
				s.sendBatch(p, paths, q)
			}
		})
	})
}

func (s *panel) markBatchUnconfirmed() {
	if s.sendSource != sourceFiles || s.fileBatch == nil {
		return
	}
	files := s.staged(s.fileBatch.pin)
	for i := range files {
		files[i].Unconfirmed = true
	}
}

func (s *panel) pendingResult(q *fileDraft, r transfer) {
	if len(q.files) == 0 {
		return
	}
	switch r.Status {
	case confirmed:
		f := q.files[0]
		if f.Packed != nil {
			s.releaseZips([]fileops.PendingFile{f})
		}
		if q.list.count == len(q.files) {
			q.list.count--
			q.list.bytes -= f.Info.Size()
		}
		if len(q.files) == 1 {
			q.list = pendingList{}
		}
		q.files[0] = fileops.PendingFile{}
		q.files = q.files[1:]
	case uncertain:
		q.files[0].Unconfirmed = true
	}
}

type draftSource int

const (
	sourceNone draftSource = iota
	sourceFiles
	sourceText
)

func (s *panel) heldDraftRow(c *ui.Context, pin string) {
	n := len(s.staged(""))
	if n == 0 {
		return
	}
	occupied := len(s.staged(pin)) != 0
	label := i18n.Text("queue.fileDraft", n)
	if s.drafts[""].missingRecipient {
		label = i18n.Text("queue.unassigned", n)
	}
	if occupied {
		label = i18n.Text("queue.occupied", label)
	}
	ui.Row(c.Key("unassigned")).FillWidth().AlignItems(ui.Center).Gap(spaceS).Children(func() {
		ui.Text(c, label).Grow(1).MinWidth(0).SingleLine().Tooltip(label).FontSize(bodySize).TextColor(c.Theme().TextMuted)
		if secondary.compact(c, i18n.Text("queue.restore"), occupied || s.preparing).Clicked() {
			s.moveDraft("", pin)
		}
	})
}

func (s *panel) moveDraft(from, to string) {
	target := s.deviceIndex(to)
	files := s.staged(from)
	if target < 0 || s.sending != nil || s.preparing || len(files) == 0 || files[0].Unconfirmed || len(s.staged(to)) != 0 {
		return
	}
	s.drafts[to] = s.drafts[from]
	delete(s.drafts, from)
	s.drafts[to].missingRecipient = false
	s.selected, s.picked = target, true
	if !s.states[to].online {
		s.offlineOpen, s.allCollapsed = true, false
	}
}

func (s *panel) queueDropHint(target int) string {
	if target < 0 {
		return i18n.Text("queue.release")
	}
	peer := s.list[target]
	name := peer.Name
	if slices.ContainsFunc(s.list, func(p device) bool { return p.Name == peer.Name && p.Pin != peer.Pin }) {
		name = i18n.Text("format.deviceID", peer.Name, peer.Pin)
	}
	return i18n.Text("queue.releaseTo", name)
}

func (s *panel) pendingView(c *ui.Context, wide, over bool, target int, batch *fileBatch) {
	pin := s.targetPin(target)
	q := s.draft(pin)
	showStatus := batch != nil && !s.fileSendStarting()
	delivered := 0
	if batch != nil {
		delivered = len(batch.view.files) - len(q.files)
		q = &batch.view
	}
	c = c.Key("draft:" + pin)
	t := c.Theme()
	sf := surfaces(t)
	locked := s.preparing || s.sending != nil
	dim := locked && !s.fileSendStarting()
	remove := -1
	_, h := c.Size()
	rows := max(1, 1+(int(h)-560)/48)
	totalBytes := q.pendingBytes()
	headerRow := func(titleKey string) {
		ui.Row(c).FillWidth().Height(compactHeight).AlignItems(ui.Center).Gap(spaceS).Children(func() {
			if over {
				hint := s.queueDropHint(target)
				ui.Text(c, hint).FillWidth().SingleLine().TruncateMiddle().FontSize(detailSize).TextColor(t.Success).Tooltip(hint)
				return
			}
			if showStatus {
				titleKey = "queue.filesTitle"
			}
			titleText(c, i18n.Text(titleKey), deviceSize).SingleLine().Shrink(0)
			countBadge(c, fmt.Sprint(len(q.files)))
			if totalBytes > 0 {
				total := i18n.Text("queue.total", fileops.FileSize(totalBytes))
				ui.Text(c, total).FontSize(captionSize).TextColor(t.TextMuted).MinWidth(0).SingleLine().Tooltip(total).
					ContentTransition(numericRoll(false))
			}
			ui.Spacer(c)
			if showStatus {
				s.fileBatchStatus(c, len(q.files))
				return
			}
			unconfirmed := q.files[0].Unconfirmed
			if len(s.list) > 1 {
				open := ghost.compact(c.Key("multi"), i18n.Text("multi.open"), dim || unconfirmed).Disabled(locked || unconfirmed)
				if unconfirmed {
					open.Tooltip(i18n.Text("multi.resolve"))
				} else if open.Tooltip(i18n.Text("multi.title")).Clicked() {
					s.openMulti(q)
				}
			}
			if len(s.list) > 1 && pin != "" {
				ghost.compact(c, i18n.Text("queue.move"), dim || unconfirmed).Disabled(locked || unconfirmed).PopoverMenuButton(func(m *ui.Menu) {
					for _, p := range s.list {
						if p.Pin == pin {
							continue
						}
						label := i18n.Text("format.deviceID", p.Name, p.Pin)
						if m.Item(label).Disabled(len(s.staged(p.Pin)) > 0).Chosen() {
							s.moveDraft(pin, p.Pin)
						}
					}
				})
			}
			if dangerGhost.compact(c, i18n.Text("action.clear"), dim).Disabled(locked).Clicked() {
				s.releaseZips(q.files)
				*q = fileDraft{}
			}
		})
	}
	renderCard := func() {
		queue := ui.Column(c.Key("pending")).FillWidth().Radius(panelRadius)
		if wide {
			queue.Grow(1).Gap(spaceXS).Background(t.Surface).Border(1, t.Border).Padding(spaceS, spaceM)
		} else {
			queue.Background(t.Surface).Border(1, sf.borderSubtle).Padding(6, spaceM)
		}
		if over {
			dropHighlight(t, queue)
		}
		queue.Children(func() {
			if !wide {
				headerRow("queue.pending")
			}
			rowH := pendingRowHeight
			if s.prefs.compact() {
				rowH = 32
			}
			if q.list.scroll == nil {
				q.list.scroll = &ui.ListState{}
			}
			pending := q.files
			files := ui.List(c.Key("pending-files"), q.list.scroll, len(pending)).FillWidth().KeepScrollbars(true).PaddingRight(spaceS)
			if wide {
				files.Grow(1)
			} else {
				files.Height(float32(min(rows, len(q.files)) * rowH))
			}
			files.ItemKey(func(i int) any { return pending[i].Path }).Rows(func(item ui.ListRow) {
				c, i := item.Context, item.Index
				f := pending[i]
				row := ui.Row(c.Key(f.Path)).FillWidth().Height(float32(rowH)).Gap(spaceS).
					PaddingX(spaceXS).Radius(buttonRadius).AlignItems(ui.Center).Transition(activeTransition(listRowTransition))
				current := showStatus && i == delivered && s.active != nil && s.upload.index == i
				if current {
					row.Background(tint(t, t.Success))
				} else if row.Hovered() {
					row.Background(t.SurfaceHover)
				}
				row.Children(func() {
					name := filepath.Base(f.Path)
					fileBadge(c, name)
					tip := f.Path
					if z := f.Packed; z != nil {
						tip = i18n.Text("queue.zipInfo", z.Count, fileops.FileSize(z.Original))
						if z.Original > f.Info.Size() {
							tip = i18n.Text("queue.savings", tip, 100*(1-float64(f.Info.Size())/float64(z.Original)))
						}
						if z.Source != "" {
							tip += "\n" + z.Source
						}
					}
					ui.Text(c, name).FontSize(detailSize).FontWeight(500).Grow(1).MinWidth(0).SingleLine().TruncateMiddle().Tooltip(tip)
					if f.Packed != nil && wide {
						badge(c, i18n.Text("format.zip"), folderPaletteByID("amber").icon(t.Dark))
					}
					if f.Unconfirmed && i >= delivered {
						badge(c, i18n.Text("status.unconfirmed"), t.Danger)
					} else {
						metadata(c, fileops.FileSize(f.Info.Size())).Shrink(0)
					}
					if showStatus {
						fileBatchMark(c, i < delivered, current)
						return
					}
					rm := ui.ButtonBase(c.Key("rm")).Size(compactHeight, compactHeight).Radius(badgeRadius).Center().
						Label(i18n.Text("action.remove")).Tooltip(i18n.Text("action.remove")).Disabled(locked).DimDisabled(false)
					rmFg, rmBg := t.TextMuted, ui.Transparent
					if dim {
						rmFg = t.TextMuted.Mix(t.Surface, .4)
					} else if rm.Hovered() || rm.FocusVisible() {
						rmFg, rmBg = t.Danger, tint(t, t.Danger)
					}
					rm.Background(rm.AnimateColor("rmbg", rmBg, motionQuick)).Children(func() {
						icon(c, closeRouteIcon, 14, rm.AnimateColor("rmfg", rmFg, motionQuick))
					})
					if rm.Clicked() {
						remove = i
					}
				})
			})
			if len(q.files) > 0 {
				if wide {
					subtleDivider(c)
				}
				hint, fg := "", t.TextMuted
				if !showStatus {
					hint = q.result.visible(c)
					if q.result.failed {
						fg = t.Danger
					}
					if hint == "" && pin != "" && !s.states[pin].online {
						hint = i18n.Text("queue.offlineHint")
					} else if q.missingRecipient {
						hint = i18n.Text("queue.missingRecipient")
					}
				}
				// The narrow queue is content-sized; keep its controls still as hints expire.
				if hint != "" || !wide {
					ui.Text(c, hint).FillWidth().Height(transferHintHeight).SingleLine().Tooltip(hint).FontSize(captionSize).TextColor(fg)
				}
				ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(spaceS).PaddingTop(spaceXS).Children(func() {
					s.fileActions(c, target, len(q.files), showStatus)
				})
			}
		})
	}
	if wide {
		ui.Column(c.Key("pending-section")).FillWidth().Grow(1).Gap(spaceS).Children(func() {
			headerRow("queue.filesTitle")
			renderCard()
		})
	} else {
		renderCard()
	}
	if remove >= 0 {
		if f := q.files[remove]; f.Packed != nil {
			s.releaseZips([]fileops.PendingFile{f})
		}
		q.files = slices.Delete(q.files, remove, remove+1)
		q.list.count = -1
		if len(q.files) == 0 {
			*q = fileDraft{}
		} else if !q.files[0].Unconfirmed {
			q.result = feedback{}
		}
	}
}

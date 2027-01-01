package gui

import (
	"context"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"golang.org/x/text/unicode/norm"

	"flitkin/internal/api"
	"flitkin/internal/diag"
	fileops "flitkin/internal/files"
	"flitkin/internal/i18n"
)

const pageSize = 50

type fileShell interface {
	OpenPath(string) error
	ShowItemInFolder(string)
}

type historyPanel struct {
	views                 historyViews
	historyThumbCap       bool
	covers                historyCovers
	changedFiles          map[string]bool
	forwardCancel         context.CancelFunc
	historyScroll         *ui.ListState
	copyStatus            *fileCopy
	shell                 fileShell
	filter, limit         int
	deviceFilter          historyDevice
	batchFilter           string
	historyQuery          string
	nameFilter            string
	active                *transfer
	rows                  []transfer
	writeWarning, loading bool
	historyVisible        bool
	warningSeen           bool
	notice                feedback
	readWarning           string
	refreshAt             time.Time
	revision              int
	selection             map[string]bool
	anchor                string
	deleting              bool
}

func (s *panel) addRecord(r transfer) { s.addRecords([]transfer{r}) }

func (s *panel) addRecords(batch []transfer) {
	if len(batch) == 0 {
		return
	}
	seen := make(map[string]bool, len(batch))
	for i := range batch {
		s.revision++
		if batch[i].Unsaved {
			if !s.writeWarning {
				s.warningSeen = s.page == pageHistory
			}
			s.writeWarning = true
			batch[i].ID = fmt.Sprintf("temporary-%d", s.revision)
		}
		seen[batch[i].ID] = false
	}
	for i := range s.rows {
		if _, ok := seen[s.rows[i].ID]; ok {
			seen[s.rows[i].ID] = true
		}
	}
	fresh := batch[:0]
	for _, r := range batch {
		if !seen[r.ID] {
			fresh = append(fresh, r)
			seen[r.ID] = true
		}
	}
	if len(fresh) != 0 {
		slices.Reverse(fresh)
		s.setHistoryRows(slices.Concat(fresh, s.rows))
	}
}

func (s *panel) setHistoryRows(rows []transfer) {
	s.rows = rows
	s.views = historyViews{}
	// ItemKey holds the old rows until the list renders again, possibly never.
	if s.historyScroll != nil {
		s.historyScroll.Key = nil
	}
	s.refreshDeviceLabel()
}

func trimHistoryRows(rows []transfer) []transfer {
	if cap(rows) > pageSize && len(rows) < cap(rows)/2 {
		return slices.Clone(rows)
	}
	return rows
}

func (h *historyPanel) matches(r transfer) bool {
	return h.matchesGroup(&r) && h.matchesDirection(r.Direction)
}

func (h *historyPanel) matchesGroup(r *transfer) bool {
	return (h.batchFilter == "" || h.batchFilter == r.BatchID) && (h.deviceFilter.key == "" || h.deviceFilter.key == r.deviceKey()) &&
		(h.nameFilter == "" || strings.Contains(strings.ToLower(norm.NFC.String(r.Name)), h.nameFilter))
}

func (h *historyPanel) matchesDirection(dir direction) bool {
	return h.filter == 0 || h.filter == 1 && dir == sent || h.filter == 2 && dir == received
}

// The snapshot poll checks the deadline without waking the renderer.
func (s *panel) refreshHistory() {
	if !s.historyVisible || s.win == nil || s.loading || time.Now().Before(s.refreshAt) {
		return
	}
	s.loading = true
	h := s.historyPanel
	h.views = historyViews{}
	// Only unsaved rows need their contents carried over; otherwise just use the length.
	if h.writeWarning {
		h.rows = slices.Clone(s.rows)
	}
	s.runTask(mygo.RunOnMain, func(update func(func())) {
		h.refresh(s.ctx, s.d)
		if s.ctx.Err() != nil {
			return
		}
		update(func() {
			if s.finishHistoryRefresh(&h, time.Now()) && s.historyVisible {
				s.win.Invalidate()
			}
		})
	})
}

func (s *panel) finishHistoryRefresh(h *historyPanel, now time.Time) bool {
	s.loading = false
	if s.revision != h.revision || s.nameFilter != h.nameFilter || s.batchFilter != h.batchFilter || s.filter != h.filter || s.deviceFilter.key != h.deviceFilter.key || s.limit != h.limit {
		s.refreshAt = time.Time{}
		return true
	}
	const interval = 4 * time.Second
	previous := s.refreshAt
	s.refreshAt = now.Add(interval)
	if s.readWarning == h.readWarning && slices.Equal(s.rows, h.rows) && maps.Equal(s.changedFiles, h.changedFiles) {
		// An initial load reveals the empty state. Date headings change at midnight.
		last := previous.Add(-interval)
		return previous.IsZero() || last.YearDay() != now.YearDay() || last.Year() != now.Year()
	}
	s.readWarning, s.changedFiles = h.readWarning, h.changedFiles
	s.setHistoryRows(h.rows)
	s.reconcileSelection()
	return true
}

func (h *historyPanel) loadHistoryRows(ctx context.Context, d api.Service) {
	var rows []transfer
	var blocks [][]transfer
	var err error
	source, stream := d.(api.HistorySource)
	if stream {
		// Leave room for new arrivals. Beyond the estimate, collect blocks
		// rather than copying the entire history on each slice growth.
		next := len(h.rows) + min(pageSize, 1+len(h.rows)/8)
		err = source.WalkHistory(ctx, func(r api.Transfer) error {
			if len(rows) == cap(rows) {
				if len(rows) != 0 {
					blocks = append(blocks, rows)
				}
				rows = make([]transfer, 0, next)
				next = min(2*next, 1024)
			}
			rows = append(rows, transfer(r))
			return nil
		})
	} else {
		var data []api.Transfer
		data, err = d.History()
		rows = make([]transfer, len(data))
		for i, r := range data {
			rows[i] = transfer(r)
		}
	}
	if ctx.Err() != nil {
		return
	}
	h.readWarning = ""
	if err != nil {
		diag.Warn(diag.History, err)
		h.readWarning = i18n.Wire("history.partial")
	}
	if h.writeWarning {
		for _, r := range h.rows {
			if r.Unsaved {
				rows = append(rows, r)
			}
		}
	}
	if len(blocks) != 0 {
		rows = slices.Concat(append(blocks, rows)...)
	}
	if stream || h.writeWarning {
		slices.SortFunc(rows, func(a, b transfer) int { return api.CompareHistory(api.Transfer(a), api.Transfer(b)) })
	}
	h.rows = trimHistoryRows(rows)
}

func (h *historyPanel) refresh(ctx context.Context, d api.Service) {
	h.loadHistoryRows(ctx, d)
	if ctx.Err() != nil {
		return
	}
	h.changedFiles = nil
	n := 0
	for i, r := range h.rows {
		if !h.matches(r) {
			continue
		}
		if api.Transfer(r).HasHistorySource() {
			info, version := fileops.HistoryFile(r.Path, r.Size, r.At, r.FileVersion)
			h.rows[i].Missing = info == nil
			if version != "" {
				h.rows[i].FileVersion = version
			} else if info != nil {
				if h.changedFiles == nil {
					h.changedFiles = make(map[string]bool)
				}
				h.changedFiles[r.ID] = true
			}
		} else {
			h.rows[i].Missing = !fileops.Regular(r.Path)
		}
		n++
		if n >= h.limit {
			break
		}
	}
}

func (r transfer) historyStatus(t *ui.Theme) (string, ui.Color) {
	if r.Direction == received {
		return i18n.Text("history.received"), t.Success
	}
	switch r.Status {
	case confirmed:
		return i18n.Text("status.delivered"), t.Success
	case stopped:
		return i18n.Text("status.stopped"), t.TextMuted
	case failed:
		return i18n.Text("status.sendFailed"), t.Danger
	default:
		return i18n.Text("status.deliveryUnknown"), t.Warning
	}
}

func (r transfer) hasLocalFile() bool { return !r.Missing && !r.Temporary }

func (s *panel) historyView(c *ui.Context, wide bool) {
	t := c.Theme()
	if s.limit == 0 {
		s.limit = pageSize
	}
	if s.deleting {
		ui.Column(c).Fill().Center().Children(func() { ui.Text(c, i18n.Text("history.deleting")).TextColor(t.TextMuted) })
		return
	}
	if s.selection != nil && c.Shortcut(0, ui.KeyEscape) {
		s.cancelSelection()
	}
	showDevice := len(s.rows) > 0 || s.deviceFilter.key != ""
	if !wide {
		ui.Column(c).Fill().Background(t.Surface).PaddingTop(pageTop).PaddingX(gutter).Gap(spaceM).Children(func() {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
				s.directionFilter(c, false)
				ui.Spacer(c)
				if showDevice {
					s.deviceButton(c)
				}
			})
			s.historyList(c, false)
		})
		return
	}
	splitPanes(c, peerListWidth, func() { s.historyDevices(c) }, func() { s.historyList(c, true) })
}

func (s *panel) historyList(c *ui.Context, wide bool) {
	t := c.Theme()
	s.historyVisible = !c.WindowHidden()
	if query := strings.ToLower(norm.NFC.String(strings.TrimSpace(s.historyQuery))); s.nameFilter != query {
		s.nameFilter = query
		s.historyScroll, s.limit = nil, pageSize
		s.cancelSelection()
	}
	s.refreshHistory()
	rows, total := s.visibleRows()
	if total > 0 && s.page == pageHistory && !c.FocusTakesText() && c.Shortcut(ui.Cmd, ui.KeyA) {
		s.selectAll()
	}
	body := func() {
		if wide && s.batchFilter == "" {
			s.directionFilter(c, true)
		}
		if !wide {
			if s.batchFilter != "" {
				ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
					titleText(c, i18n.Text("history.batch"), headingSize)
					ui.Spacer(c)
					if secondary.button(c, i18n.Text("history.viewAll"), false).Clicked() {
						s.resetHistoryList()
						s.historyQuery, s.filter = "", 0
					}
				})
			}
			if total > 0 || s.historyQuery != "" {
				s.historyToolbar(c, false, total)
			}
		}
		if s.writeWarning {
			inlineBanner(c, "hist-write-warn", warningIcon, i18n.Text("history.unsaved"), t.Danger)
		}
		for idx, msg := range []string{i18n.Display(s.readWarning), s.notice.visible(c)} {
			if msg != "" {
				inlineBanner(c, fmt.Sprintf("hist-msg-%d", idx), warningIcon, msg, t.Danger)
			}
		}
		direction := sent
		if s.upload.download {
			direction = received
		}
		waiting := s.waiting && s.matches(transfer{Direction: direction, Pin: s.sendTarget.Pin})
		busy := s.active != nil && s.matches(*s.active)
		if waiting {
			s.waitingRow(c)
		} else if busy {
			r := s.active
			sf := surfaces(t)
			ui.Column(c).FillWidth().Shrink(0).Radius(cardRadius).Background(sf.subtle).Border(1, sf.borderSubtle).
				Padding(spaceS, spaceM).Gap(spaceS).Children(func() {
				ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(spaceS).Children(func() {
					fileBadge(c, r.Name)
					ui.Column(c).MinWidth(0).Grow(1).Gap(spaceXS).Children(func() {
						ui.Text(c, r.Name).FontSize(detailSize).FontWeight(500).SingleLine().TruncateMiddle().Tooltip(r.Name)
						ui.Row(c).FillWidth().Gap(spaceS).Children(func() {
							ui.Text(c, s.upload.label()).Shrink(0).FontSize(captionSize).TextColor(t.Accent).
								ContentTransition(numericRoll(false))
							ui.Text(c, s.upload.peerLabel(s.peerName(r))).MinWidth(0).SingleLine().TruncateMiddle().FontSize(captionSize).TextColor(t.TextMuted)
						})
					})
					if secondary.button(c, s.upload.stopLabel(), false).Clicked() {
						s.sending()
					}
				})
				progressBar(c, s.upload.fraction()).FillWidth()
			})
		}
		if total == 0 {
			if !waiting && !busy && (!s.loading || !s.refreshAt.IsZero()) {
				ui.Column(c).FillWidth().Grow(1).Center().Gap(spaceS).Children(func() {
					if s.nameFilter != "" {
						medallion(c, searchIcon, 52, t.TextMuted)
						titleText(c, i18n.Text("history.noMatches"), headingSize)
						return
					}
					medallion(c, historyIcon, 52, t.TextMuted)
					titleText(c, []string{i18n.Text("history.empty"), i18n.Text("history.noSent"), i18n.Text("history.noReceived")}[s.filter], headingSize)
					if s.deviceFilter.key != "" {
						if secondary.button(c, i18n.Text("history.viewDevices"), false).Clicked() {
							s.chooseDevice(historyDevice{})
						}
					} else if s.filter == 2 {
						ui.Text(c, i18n.Text("history.receiveHint")).TextColor(t.TextMuted).FontSize(bodySize)
					} else {
						ui.Text(c, i18n.Text("history.sendHint")).TextColor(t.TextMuted).FontSize(bodySize)
						if secondary.button(c, i18n.Text("folder.devices"), false).Clicked() {
							s.page = pageDevices
						}
					}
				})
			}
			return
		}
		now := time.Now()
		spacing := float32(spaceM)
		if s.prefs.compact() {
			spacing = 7
		}
		if _, height := c.Size(); !wide && height < 610 {
			spacing = 2
		}
		if s.historyScroll == nil {
			s.historyScroll = &ui.ListState{KeepOffset: true}
		}
		n := len(rows)
		if total > n {
			n++
		}
		yesterday := now.AddDate(0, 0, -1)
		today := func(at time.Time) bool {
			at = at.Local()
			return at.Year() == now.Year() && at.YearDay() == now.YearDay()
		}
		dayLabel := func(at time.Time) string {
			at = at.Local()
			if today(at) {
				return i18n.Text("date.today")
			}
			if !wide || at.IsZero() {
				return i18n.Text("date.earlier")
			}
			if at.Year() == yesterday.Year() && at.YearDay() == yesterday.YearDay() {
				return i18n.Text("date.yesterday")
			}
			if at.Year() != now.Year() {
				return at.Format(i18n.Text("date.full"))
			}
			return at.Format(i18n.Text("date.monthDay"))
		}
		list := ui.List(c.Key(s.filter).Key(s.deviceFilter.key), s.historyScroll, n).FillWidth().Grow(1)
		list.ItemKey(func(i int) any {
			if i == len(rows) {
				return i
			}
			return rows[i].ID
		}).Rows(func(row ui.ListRow) {
			c, i := row.Context, row.Index
			if i == len(rows) {
				if secondary.button(c, i18n.Text("action.more"), false).Clicked() {
					s.limit += pageSize
					s.refreshAt = time.Time{}
				}
				return
			}
			title := dayLabel(rows[i].At)
			if i == 0 || title != dayLabel(rows[i-1].At) {
				ui.Row(c).FillWidth().PaddingY(spacing).AlignItems(ui.Center).Gap(spaceM).Children(func() {
					ui.Text(c, title).TextColor(t.TextMuted).FontSize(captionSize).FontWeight(semiBold).SingleLine()
					ui.Box(c).Height(1).Grow(1).Background(surfaces(t).borderSubtle)
				})
			} else if wide {
				subtleDivider(c).MarginLeft(52)
			} else {
				subtleDivider(c)
			}
			s.historyRow(c, rows[i], today(rows[i].At), spacing, wide)
		})
	}
	if !wide {
		body()
		return
	}
	paneHeader(c, t.Surface, func() {
		if s.batchFilter != "" && s.selection == nil {
			titleText(c, i18n.Text("history.batch"), headingSize)
			if secondary.tool(c, nil, i18n.Text("history.viewAll"), false).Clicked() {
				s.resetHistoryList()
				s.historyQuery, s.filter = "", 0
			}
		}
		if total > 0 || s.historyQuery != "" {
			s.historyToolbar(c, true, total)
		} else if s.batchFilter == "" {
			titleText(c, s.deviceLabel(), headingSize).SingleLine().MinWidth(0).TruncateMiddle()
		}
	})
	ui.Column(c).FillWidth().Grow(1).PaddingX(gutter).PaddingTop(spaceM).Gap(spaceS).Children(body)
}

func (s *panel) historyRow(c *ui.Context, r *transfer, today bool, spacing float32, wide bool) {
	t := c.Theme()
	sf := surfaces(t)
	iconShape := sendIcon
	badgeTint := accents(t).standby
	if r.Direction == received {
		iconShape = receiveIcon
		badgeTint = t.Success
	}
	layout := i18n.Text("date.time")
	if !wide && !today {
		layout = i18n.Text("date.long")
	}
	status, fg := r.historyStatus(t)
	pad, gap := float32(spaceS), float32(spaceS)
	if !wide {
		pad, gap = 0, spaceXS
	}
	row := ui.Row(c).FillWidth().Padding(spacing, pad).Gap(gap).Radius(buttonRadius).AlignItems(ui.Center)
	text := s.rowText(row, r, layout)
	if row.Clicked() && (s.selection != nil || row.ClickModifiers()&(ui.Cmd|ui.Shift) != 0) {
		s.toggleRecord(r.ID, row.ClickModifiers()&ui.Shift != 0)
	} else if s.selection == nil && r.Direction == received && r.hasLocalFile() && row.DoubleClicked() {
		s.localFile(r, true)
	}
	checked := s.selection[r.ID]
	hovered := row.Hovered() || row.FocusWithin()
	muted := t.TextMuted
	targetBg := ui.Transparent
	if checked {
		targetBg = accents(t).selected
	} else if hovered {
		targetBg = t.SurfaceHover
	}
	row.Background(row.AnimateColor("hrow-bg", targetBg, motionQuick))
	row.Children(func() {
		if s.selection != nil {
			if box := ui.Checkbox(c, &checked, "").Label(i18n.Text("action.selectName", r.Name)); box.Changed() {
				s.toggleRecord(r.ID, box.ClickModifiers()&ui.Shift != 0)
			}
		} else {
			edge := float32(36)
			if !wide {
				edge = compactHeight
			}
			ui.Box(c).Size(edge, edge).Shrink(0).Center().Radius(cardRadius).Clip().AlignSelf(ui.Start).Children(func() {
				if image := s.covers.images[r.historyKey()]; image != nil && s.historyMedia(*r) {
					ui.Image(c, image).Fill().Fit(ui.Cover).AccessHidden(true)
				} else {
					fileGlyph(c, r.Name)
				}
			})
		}
		ui.Column(c).MinWidth(0).Grow(1).Gap(spaceXS).Children(func() {
			ui.Row(c).FillWidth().Gap(gap).AlignItems(ui.Center).Children(func() {
				ui.Text(c, r.Name).SingleLine().TruncateMiddle().MinWidth(0).Grow(1).FontSize(detailSize).FontWeight(500).Tooltip(text.tip)
				if wide {
					metadata(c, text.size).Width(78).Shrink(0).TextAlign(ui.End).TextColor(muted)
				}
				if wide {
					ui.Row(c).Width(78).Shrink(0).Justify(ui.End).Children(func() {
						ui.Box(c).Radius(badgeRadius).Background(tint(t, fg)).Padding(2, 7).Children(func() {
							ui.Text(c, status).SingleLine().FontSize(captionSize).FontWeight(500).TextColor(fg)
						})
					})
				} else {
					ui.Text(c, status).Width(64).Shrink(0).SingleLine().TextAlign(ui.End).FontSize(captionSize).TextColor(fg)
				}
			})
			ui.Row(c).FillWidth().Gap(spaceS).AlignItems(ui.Center).Children(func() {
				icon(c, iconShape, 14, badgeTint)
				ui.Text(c, text.peer).MinWidth(0).SingleLine().TruncateMiddle().FontSize(captionSize).TextColor(muted).Tooltip(text.peer)
				if wide {
					if !s.prefs.HideHistoryMeta {
						if r.Route != "" {
							ui.Box(c).Shrink(0).Radius(badgeRadius).Background(sf.subtle).Padding(1, 6).Children(func() {
								ui.Text(c, text.route).SingleLine().FontSize(11).TextColor(muted).Tooltip(text.via)
							})
						}
						if text.speed != "" {
							metadata(c, text.speed).Shrink(0).Tooltip(text.speedTip)
						}
					}
					ui.Spacer(c)
					metadata(c, text.at).Shrink(0).Tooltip(text.details)
				} else {
					ui.Text(c, text.size+"   "+text.at).SingleLine().Shrink(0).FontSize(captionSize).TextColor(muted)
				}
			})
			if !wide && !s.prefs.HideHistoryMeta {
				if r.Route != "" || text.speed != "" {
					ui.Row(c).FillWidth().Gap(spaceM).Children(func() {
						if r.Route != "" {
							ui.Text(c, text.via).MinWidth(0).SingleLine().Tooltip(text.route).FontSize(captionSize).TextColor(t.TextMuted)
						}
						if text.speed != "" {
							ui.Text(c, text.speedTip).Shrink(0).FontSize(captionSize).TextColor(t.TextMuted)
						}
					})
				}
			}
			if task := s.copyFeedback(c, *r); task != nil && task.failure != "" {
				ui.Text(c, i18n.Display(task.failure)).FontSize(captionSize).TextColor(t.Danger)
			}
			if r.Reason != "" {
				reasonColor := muted
				if r.Direction == sent && r.Status != confirmed {
					reasonColor = fg
				}
				ui.Text(c, i18n.Display(r.Reason)).MaxLines(3).FontSize(captionSize).TextColor(reasonColor).Tooltip(i18n.Display(r.Reason))
			}
			if r.Temporary {
				label := i18n.Text("history.tempZIP")
				if ext := filepath.Ext(r.Path); ext == ".txt" || ext == ".png" {
					label = i18n.Text("history.tempFile")
				} else if r.Missing || r.Status == confirmed {
					label = i18n.Text("history.removedZIP")
				} else if s.queuedPath(r.Path) {
					label = i18n.Text("history.queuedZIP")
				}
				ui.Text(c, label).FontSize(captionSize).TextColor(muted)
			} else if r.Missing {
				ui.Text(c, i18n.Text("history.moved")).FontSize(captionSize).TextColor(muted)
			}
		})
		if s.selection == nil {
			targetOpacity := float32(1)
			if wide && !hovered {
				targetOpacity = 0.58
			}
			actions := ui.Row(c).Shrink(0).Gap(2).AlignSelf(ui.Start).MarginTop(2)
			actions.Opacity(actions.AnimateTo("hact-op", targetOpacity, motionFade)).Children(func() {
				s.copyButton(c, r)
				if r.hasLocalFile() {
					show := historyAction(c, revealLabel(), r.Name).Tooltip(revealLabel())
					show.Children(func() {
						ui.Icon(c, revealIcon).Size(iconSize, iconSize).TextColor(t.TextMuted)
					})
					if show.Clicked() {
						s.localFile(r, false)
					}
				} else {
					ui.Box(c).Width(compactHeight)
				}
				s.transferMenu(c, r)
			})
		}
	})
}

var revealIcon = ui.MustParseSVG([]byte(`<svg viewBox="0 0 20 20" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round">
	<circle cx="8" cy="8" r="5.75"/><path d="M12.25 12.25 L17.5 17.5"/>
</svg>`))

func historyAction(c *ui.Context, label, name string) ui.Element {
	b := ui.ButtonBase(c.Key(label)).Size(compactHeight, compactHeight).Radius(buttonRadius)
	type actionText struct {
		name, title string
		locale      i18n.Locale
	}
	text := ui.Local(b, "action-text", func() actionText { return actionText{} })
	if locale := i18n.Language(); text.name != name || text.locale != locale {
		*text = actionText{name, locale.Text("action.named", label, name), locale}
	}
	b.Label(text.title)
	if b.Hovered() || b.FocusVisible() {
		b.Background(c.Theme().SurfaceHover)
	}
	return b
}

func revealLabel() string {
	if runtime.GOOS == "darwin" {
		return i18n.Text("history.finder")
	}
	return i18n.Text("history.reveal")
}

func (s *panel) withLocalFile(r *transfer, use func(string)) {
	id, path := r.ID, r.Path
	s.command(commandKey{"local", id}, func() error {
		if !fileops.Regular(path) {
			return os.ErrNotExist
		}
		return nil
	}, func(err error) {
		i := slices.IndexFunc(s.rows, func(v transfer) bool { return v.ID == id && v.Path == path })
		if i < 0 {
			return
		}
		if err != nil {
			s.rows[i].Missing = true
			return
		}
		use(path)
	})
}

func (s *panel) localFile(r *transfer, open bool) {
	if !r.hasLocalFile() {
		return
	}
	s.notice = feedback{}
	s.withLocalFile(r, func(path string) {
		if failure := s.openOrReveal(path, open); failure != "" {
			s.notice = problem(failure)
		}
	})
}

func (s *panel) openOrReveal(path string, open bool) string {
	shell := s.shell
	if shell == nil {
		shell = mygo.Shell
	}
	if !open {
		shell.ShowItemInFolder(path)
	} else if err := shell.OpenPath(path); err != nil {
		diag.Warn(diag.FileOpen, err)
		return i18n.Wire("history.openFailed")
	}
	return ""
}

func (s *panel) transferMenu(c *ui.Context, r *transfer) {
	more := historyAction(c, i18n.Text("action.moreActions"), r.Name).Tooltip(i18n.Text("action.moreActions"))
	more.Children(func() {
		ui.Text(c, "⋯").FontSize(iconSize).TextColor(c.Theme().TextMuted)
	})
	more.PopoverMenuButton(func(m *ui.Menu) {
		if m.Item(i18n.Text("action.openFile")).Disabled(!r.hasLocalFile()).Chosen() {
			s.localFile(r, true)
		}
		if kind := r.copyKind(); kind != "" && m.Item(i18n.Text("copy.kind", i18n.Text(kind))).Chosen() {
			s.copyFile(*r)
		}
		if m.Item(revealLabel()).Disabled(!r.hasLocalFile()).Chosen() {
			s.localFile(r, false)
		}
		if api.Transfer(*r).HasHistorySource() && slices.ContainsFunc(s.list, func(p device) bool { return r.Direction != sent || p.Pin != r.Pin }) {
			m.Submenu(i18n.Text("history.sendTo"), func(m *ui.Menu) {
				s.historyRecipients(m, []transfer{*r})
			}).Disabled(s.sending != nil || s.preparing || s.forwardCancel != nil)
		}
		if m.Item(i18n.Text("history.delete")).Chosen() {
			s.confirmDelete([]transfer{*r})
		}
		if r.Direction == received || r.Temporary {
			return
		}
		target := slices.IndexFunc(s.list, func(p device) bool { return p.Pin == r.Pin })
		action := i18n.Text("history.resend")
		retry := r.Status == failed || r.Status == stopped
		if retry {
			action = i18n.Text("action.retry")
		}
		if r.Status == uncertain {
			action = i18n.Text("history.retryAnyway")
		}
		_, invalid := fileops.Metadata(filepath.Base(r.Path), r.Size)
		canSend := !r.Missing && s.sending == nil && target >= 0 && invalid == nil
		if retry && !canSend {
			return
		}
		if m.Item(action).Disabled(!canSend).Chosen() && canSend {
			pin := r.Pin
			s.withLocalFile(r, func(path string) {
				i := s.deviceIndex(pin)
				if i < 0 || s.preparing || s.sending != nil {
					return
				}
				s.selected = i
				s.notice = feedback{}
				s.sendFiles(s.list[i], []string{path})
			})
		}
	}, ui.PopoverMenuButtonOptions{At: ui.AnchorBottomEnd, Self: ui.AnchorTopEnd})
}

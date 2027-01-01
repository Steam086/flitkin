package gui

import (
	"context"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"flitkin/internal/api"
	"flitkin/internal/files"
	"flitkin/internal/i18n"
)

type receiptCursor struct {
	latest time.Time
	ids    []string
}

func (r *receiptCursor) record(at time.Time, id string) bool {
	if at.IsZero() || at.Before(r.latest) {
		return false
	}
	if at.After(r.latest) {
		r.latest, r.ids = at, r.ids[:0]
	} else if slices.Contains(r.ids, id) {
		return false
	}
	r.ids = append(r.ids, id)
	return true
}

type inboxPanel struct {
	thumbnails bool
	arrivals   receiptCursor
	active     *api.InboxNotice
	meter      speedMeter
	queue      []api.InboxNotice
	card       *inboxCard
	unread     bool
	hidden     string
}

type inboxCard struct {
	api.InboxNotice
	cancel      context.CancelFunc
	previews    []*ui.Bitmap
	left        time.Duration
	tick        time.Time
	opening     bool
	actionError string
}

func (p *inboxPanel) dismiss() {
	if p.card != nil && p.card.cancel != nil {
		p.card.cancel()
	}
	p.card = nil
}

func (p *inboxPanel) seed(rows []api.InboxNotice) {
	for _, n := range rows {
		p.arrivals.record(n.Finished, n.ID)
	}
}

func (p *inboxPanel) update(st api.Snapshot, history bool) bool {
	changed := !reflect.DeepEqual(p.active, st.Receiving)
	previous := p.meter
	if st.Receiving != nil {
		now := time.Now()
		if p.active == nil || p.active.ID != st.Receiving.ID {
			p.meter = speedMeter{sampled: now, lastBytes: st.Receiving.Done}
		} else {
			p.meter.sample(now, st.Receiving.Done)
		}
	}
	p.active = st.Receiving
	for _, n := range st.Arrivals {
		if !p.arrivals.record(n.Finished, n.ID) {
			continue
		}
		changed = true
		p.enqueue(n, history)
	}
	return changed || previous.ready != p.meter.ready || previous.speed != p.meter.speed
}

func (p *inboxPanel) enqueue(n api.InboxNotice, history bool) {
	if !history && n.Saved > 0 {
		p.unread = true
	}
	p.queue = append(p.queue, n)
	if len(p.queue) > 8 {
		p.queue = p.queue[1:]
	}
}

func (s *panel) inboxFile(card *inboxCard, open bool) {
	file := transfer(card.Samples[0])
	card.opening = true
	s.fileTask(func(update func(func())) {
		available := file.hasLocalFile() && files.Regular(file.Path)
		if s.ctx != nil && s.ctx.Err() != nil {
			return
		}
		update(func() {
			if s.inbox.card != card {
				return
			}
			card.opening = false
			if !available {
				card.actionError = i18n.Wire("history.moved")
				s.refreshAt = time.Time{}
			} else {
				card.actionError = s.openOrReveal(file.Path, open)
			}
			if card.actionError != "" {
				card.left = s.prefs.inboxDuration()
				return
			}
			s.inbox.dismiss()
			if len(s.inbox.queue) == 0 {
				s.inbox.unread = false
			}
		})
	})
}

func (s *panel) inboxSample(c *ui.Context, card *inboxCard, i int, copying *fileCopy) {
	t := c.Theme()
	file := card.Samples[i]
	// Pointer copies must not leave keyboard focus holding the card open.
	sample := ui.Row(c.Key(i)).KeepFocus().Gap(2).AlignItems(ui.Center)
	if card.Saved == 1 {
		sample.FillWidth().Gap(spaceS)
	}
	sample.Children(func() {
		ui.Box(c).Size(44, 44).Radius(10).Clip().Center().Background(t.Surface).Border(1, surfaces(t).borderSubtle).Tooltip(file.Name).Children(func() {
			if i < len(card.previews) && card.previews[i] != nil {
				ui.Image(c, card.previews[i]).Size(44, 44).Fit(ui.Cover).Label(file.Name)
			} else if ext := strings.TrimPrefix(filepath.Ext(file.Name), "."); len(ext) > 0 && len(ext) <= 4 {
				ui.Text(c, strings.ToUpper(ext)).FontSize(captionSize).Bold()
			} else {
				fileGlyph(c, file.Name)
			}
		})
		r := transfer(file)
		if card.Saved == 1 {
			ui.Column(c).MinWidth(0).Grow(1).Height(44).Justify(ui.Center).Children(func() {
				ui.Text(c, file.Name).SingleLine().TruncateMiddle().Tooltip(file.Name).FontSize(detailSize)
				if card.actionError != "" {
					ui.Text(c, i18n.Display(card.actionError)).MaxLines(2).LineHeight(1.1).FontSize(captionSize).TextColor(t.Danger).Tooltip(i18n.Display(card.actionError))
				}
			})
		}
		if r.copyKind() != files.CopyImage {
			return
		}
		if card.Saved > 1 {
			s.copyButton(c, &r)
			return
		}
		label, shape := i18n.Text("copy.image"), copyIcon
		busy := copying != nil && copying.until.IsZero()
		if busy {
			label = i18n.Text("copy.copying")
		} else if copying != nil && copying.failure == "" {
			label, shape = i18n.Text("copy.copied"), checkIcon
		}
		if secondary.tool(c, shape, label, busy).Shrink(0).Clicked() {
			card.actionError = ""
			s.copyFile(r)
		}
	})
}

func (s *panel) loadInboxThumbnails(card *inboxCard) {
	service, ok := s.d.(api.InboxThumbnailService)
	if !ok || !s.inbox.thumbnails || !slices.ContainsFunc(card.Samples, func(file api.Transfer) bool {
		return api.Photo(file.Name) || api.VideoType(file.Name) != ""
	}) {
		return
	}
	ctx, cancel := context.WithTimeout(s.ctx, 4*time.Second)
	card.cancel = cancel
	s.fileTask(func(update func(func())) {
		defer cancel()
		if ctx.Err() != nil {
			return
		}
		data, err := service.InboxThumbnails(ctx, card.ID)
		if err != nil || len(data) != len(card.Samples) || ctx.Err() != nil {
			return
		}
		images := make([]*ui.Bitmap, len(data))
		for i, b := range data {
			if len(b) > 0 {
				images[i], _ = ui.DecodeBitmapScaled(b, 128)
			}
		}
		update(func() {
			if s.inbox.card == card {
				card.previews = images
			}
		})
	})
}

func (s *panel) inboxView(c *ui.Context) {
	if s.appearance.open || s.prefs.HideInboxOverlay || s.dragOrder != nil {
		return
	}
	p := &s.inbox
	if p.card == nil && len(p.queue) > 0 {
		card := &inboxCard{InboxNotice: p.queue[0], left: s.prefs.inboxDuration()}
		p.queue = p.queue[1:]
		p.card = card
		s.loadInboxThumbnails(card)
	}
	n := p.active
	card := p.card
	now := c.Now()
	if card != nil {
		n = &card.InboxNotice
	} else if n == nil || n.ID == p.hidden {
		return
	}
	t := c.Theme()
	a := accents(t)
	bg, fg, mark := a.selected, a.onSelected, downloadIcon
	if card != nil {
		mark = checkIcon
	}
	if n.Problem != "" {
		bg, fg, mark = t.Surface.Mix(t.Danger, .12), t.Danger, warningIcon
	}
	sf := surfaces(t)
	key := c.Key("inbox-" + n.ID)
	box := ui.Column(key).Absolute().Width(374).ZIndex(8).
		Padding(spaceM, spaceL).Gap(spaceS).Radius(18).Background(bg).Border(1, fg.Alpha(.18)).
		Shadow(0, 12, 32, -6, sf.shadowDialog).Transition(activeTransition(ui.ElementTransition{
		Animation: &motionSmooth,
		Enter:     &ui.Motion{Y: 20, Scale: .975, Opacity: 0},
		Exit:      &ui.Motion{Y: 10, Opacity: 0},
		Colors:    true,
	}))
	if t.Dark {
		box.InsetShadow(0, 1, 0, 0, sf.rimHighlight)
	}
	w, _ := c.Size()
	switch {
	case s.page == pageDevices && len(s.list) > 0 && w >= splitAt:
		box.Left(spaceL).Bottom(2*toolHeight + 3*spaceL)
	case s.page == pageDevices && len(s.list) > 0:
		box.Right(spaceL).Top(navHeight+spaceXS).Gap(spaceXS).Padding(spaceS, spaceM)
	case s.page == pageDevices && (s.sending != nil || s.preparing || s.hasPending(-1)):
		box.Right(spaceL).Top(headerHeight)
	default:
		box.Right(spaceL).Bottom(spaceL)
	}
	paused := false
	var copying *fileCopy
	if card != nil {
		for _, file := range card.Samples {
			if task := s.copyFeedback(c, transfer(file)); task != nil {
				copying = task
				break
			}
		}
		if !card.tick.IsZero() {
			card.left -= now.Sub(card.tick)
		}
		holdCopy := copying != nil && (copying.until.IsZero() || copying.failure != "")
		if box.Hovered() || box.FocusWithin() || holdCopy || card.opening {
			paused = true
			card.tick = time.Time{}
		} else {
			card.tick = now
			if card.left <= 0 {
				p.dismiss()
				c.Invalidate()
				return
			}
			c.After(min(time.Second, card.left))
		}
	}
	box.Children(func() {
		title := i18n.Text("inbox.progress", min(n.Count, n.Saved+1), n.Count)
		if card != nil {
			title = i18n.Text("inbox.received", n.Saved)
			if n.Problem != "" {
				title = i18n.Text("inbox.interrupted", n.Saved, n.Count)
			}
		}
		ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
			fill, text := a.brand, a.onBrand
			if n.Problem != "" {
				fill, text = t.Surface, t.Danger
			}
			ui.Box(c.Key(card != nil)).Size(38, 38).Radius(19).Center().Background(fill).
				Transition(ui.ElementTransition{Enter: &ui.Motion{Scale: .78}, Animation: &motionSmooth}).Children(func() { icon(c, mark, 22, text) })
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				titleText(c, title, headingSize).TextColor(fg)
				info := i18n.Text("transfer.from", n.Peer)
				if card != nil && n.Saved > 0 {
					info += "  ·  " + files.FileSize(n.Bytes)
				}
				ui.Text(c, info).SingleLine().TruncateMiddle().TextColor(fg).Tooltip(info)
			})
			if ghost.tool(c, closeRouteIcon, "", false).Label(i18n.Text("inbox.dismiss")).Clicked() {
				if card != nil {
					p.dismiss()
				} else {
					p.hidden = n.ID
				}
				c.Invalidate()
			}
		})
		if card == nil {
			ui.Text(c, n.Name).SingleLine().TruncateMiddle().Tooltip(n.Name)
			progressBar(c, float64(n.Done)/float64(max(1, n.Total))).FillWidth()
			detail := i18n.Text("inbox.remaining", files.FileSize(max(0, n.Total-n.Done)))
			if p.meter.ready {
				detail += "  ·  " + files.FileSize(max(0, p.meter.speed)) + "/s"
			}
			if n.Done >= n.Total {
				detail = i18n.Text("inbox.verifying")
			}
			ui.Text(c, detail).TextColor(fg).ContentTransition(numericRoll(false))
			return
		}
		if n.Problem != "" {
			ui.Text(c, i18n.Display(n.Problem)).TextColor(fg)
		}
		if len(n.Samples) > 0 {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(spaceS).Children(func() {
				for i := range n.Samples {
					s.inboxSample(c, card, i, copying)
				}
				if n.Saved > len(n.Samples) {
					ui.Text(c, i18n.Text("format.extra", n.Saved-len(n.Samples))).Bold()
				}
			})
			if copying != nil && copying.failure != "" {
				ui.Text(c, i18n.Display(copying.failure)).TextColor(t.Danger)
			}
			ui.Row(c).FillWidth().Gap(spaceS).Children(func() {
				ui.Spacer(c)
				if n.Saved > 1 {
					if primary.button(c, i18n.Text("inbox.viewBatch"), s.folderLocked() || s.preparing || s.shareLive() || s.deleting).Clicked() {
						s.page = pageHistory
						s.pageChanged()
						s.resetHistoryList()
						s.deviceFilter = historyDevice{}
						s.historyQuery, s.filter, s.batchFilter = "", 2, n.ID
						p.dismiss()
						c.Invalidate()
					}
				} else {
					reveal := ghost.button(c, revealLabel(), false).Disabled(card.opening).DimDisabled(false).Clicked()
					open := primary.button(c, i18n.Text("action.openFile"), false).Disabled(card.opening).DimDisabled(false).Clicked()
					if !card.opening && (reveal || open) {
						s.inboxFile(card, open)
						c.Invalidate()
					}
				}
			})
		}
		if card != nil {
			total := s.prefs.inboxDuration()
			remaining := card.left
			ui.Box(c).FillWidth().Height(2).Radius(1).Draw(func(p *ui.Painter, r ui.Rect) {
				p.Fill(r, fg.Alpha(.12), 1)
				left := remaining
				if !paused && !motionDisabled(p) {
					left -= p.Now().Sub(now)
					if left > 0 {
						p.AnimationFrameRate(30)
					}
				}
				w := r.W * float32(min(left, total)) / float32(total)
				if w > 0 {
					barColor := fg.Alpha(.45)
					if paused {
						barColor = fg.Alpha(.25)
					}
					p.Fill(ui.Rect{X: r.X, Y: r.Y, W: w, H: r.H}, barColor, 1)
				}
			})
		}
	})
}

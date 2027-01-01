package gui

import (
	"context"
	"slices"
	"time"

	"github.com/egoist/mygo/ui"

	"flitkin/internal/api"
)

type historyCovers struct {
	visible   []historyFileKey
	images    map[historyFileKey]*ui.Bitmap
	cancel    context.CancelFunc
	notBefore time.Time
}

func (a *historyCovers) stop() {
	if a.cancel != nil {
		a.cancel()
		a.cancel = nil
	}
}

func (s *panel) historyMedia(r transfer) bool {
	return s.historyThumbCap && !s.prefs.HideArtwork && s.usableHistoryFile(r) &&
		r.Size > 0 && (api.Photo(r.Path) || api.VideoType(r.Path) != "")
}

func (s *panel) updateHistoryCovers(c *ui.Context) {
	a := &s.covers
	service, ok := s.d.(api.HistoryThumbnailService)
	if !ok || !s.historyThumbCap || s.prefs.HideArtwork || !s.historyVisible || s.historyScroll == nil {
		a.stop()
		*a = historyCovers{}
		return
	}
	if s.page != pageHistory || s.selection != nil {
		a.stop()
		return
	}
	first, last := s.historyScroll.Visible()
	rows := s.views.visible
	var visible []historyFileKey
	for i := first; i <= last && i < len(rows) && len(visible) < pageSize; i++ {
		if s.historyMedia(*rows[i]) {
			visible = append(visible, rows[i].historyKey())
		}
	}
	if !slices.Equal(visible, a.visible) {
		a.stop()
		keep := make(map[historyFileKey]*ui.Bitmap, len(visible))
		for _, key := range visible {
			if img, ok := a.images[key]; ok {
				keep[key] = img
			}
		}
		// Reserve space for every visible result, then keep nearby successes for scroll-back.
		margin := (pageSize - len(visible)) / 2
		for i := max(0, first-margin); i <= last+margin && i < len(rows); i++ {
			if i >= first && i <= last {
				continue
			}
			key := rows[i].historyKey()
			if img := a.images[key]; img != nil && s.historyMedia(*rows[i]) {
				keep[key] = img
			}
		}
		a.visible, a.images = visible, keep
		a.notBefore = c.Now().Add(110 * time.Millisecond)
	}
	if a.cancel != nil {
		return
	}
	delay := a.notBefore.Sub(c.Now())
	var items []historyFileKey
	var ids []string
	for _, key := range visible {
		if _, cached := a.images[key]; !cached {
			if delay > 0 {
				c.After(delay)
				return
			}
			items = append(items, key)
			ids = append(ids, key.id)
			if len(items) == api.HistoryThumbnailLimit {
				break
			}
		}
	}
	if len(items) == 0 {
		return
	}
	ctx, cancel := context.WithCancel(s.ctx)
	a.cancel = cancel
	s.fileTask(func(update func(func())) {
		if ctx.Err() != nil {
			return
		}
		data, err := service.HistoryThumbnails(ctx, ids)
		if ctx.Err() != nil {
			return
		}
		images := make([]*ui.Bitmap, len(items))
		if err == nil && len(data) == len(items) {
			for i, b := range data {
				if ctx.Err() != nil {
					return
				}
				if len(b) != 0 {
					images[i], _ = ui.DecodeBitmapScaled(b, 128)
				}
			}
		}
		update(func() {
			defer cancel()
			if ctx.Err() != nil {
				return
			}
			a.cancel = nil
			for i, key := range items {
				a.images[key] = images[i]
			}
		})
	})
}

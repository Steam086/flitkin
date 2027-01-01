package gui

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"slices"
	"time"

	"flitkin/internal/api"
	"github.com/egoist/mygo/ui"
)

type mediaFrame struct {
	bitmap        *ui.Bitmap
	width, height int
	duration      int64
	busy, stale   bool
}

func (m mediaFrame) length() string {
	if m.duration <= 0 {
		return ""
	}
	seconds := max(1, m.duration/1000)
	if seconds >= 3600 {
		return fmt.Sprintf("%d:%02d:%02d", seconds/3600, seconds/60%60, seconds%60)
	}
	return fmt.Sprintf("%d:%02d", seconds/60, seconds%60)
}

type folderArtwork struct {
	parent, route string
	frames        map[api.FolderItem]mediaFrame
	visible       []api.FolderItem
	retried       map[api.FolderItem]bool
	notBefore     time.Time
	cancel        context.CancelFunc
}

func (a *folderArtwork) retain(page api.FolderPage, parent string) {
	keep := make(map[api.FolderItem]mediaFrame)
	if a.parent == parent && a.route == page.Route {
		for _, item := range page.Items {
			if f := a.frames[item]; f.bitmap != nil {
				keep[item] = f
			}
		}
	}
	*a = folderArtwork{parent: parent, route: page.Route, frames: keep}
}

func (v *remoteBrowser) cancelArtwork() {
	a := &v.art
	if a.cancel != nil {
		a.cancel()
		a.cancel = nil
	}
	a.visible = nil
}

func fetchFrames(ctx context.Context, service api.ArtworkService, origin mediaOrigin, size api.ArtworkSize, items []api.FolderItem) []mediaFrame {
	frames := make([]mediaFrame, len(items))
	if ctx.Err() != nil {
		return frames
	}
	results, err := service.Artwork(ctx, origin.browser.peer.Pin, api.ArtworkRequest{Parent: origin.parent, Tail: origin.tail, Size: size, Items: items})
	if err != nil || len(results) != len(items) {
		return frames
	}
	for i, a := range results {
		if ctx.Err() != nil {
			break
		}
		f := mediaFrame{width: a.Width, height: a.Height, duration: a.Duration, busy: a.Busy, stale: a.Stale}
		if len(a.JPEG) > 0 {
			edge := 2048
			if size == api.Thumbnail {
				edge = 224
			}
			f.bitmap, _ = ui.DecodeBitmapScaled(a.JPEG, edge)
		}
		frames[i] = f
	}
	return frames
}

func (s *panel) requestThumbnails(c *ui.Context, v *remoteBrowser, visible []api.FolderItem) {
	service, ok := s.d.(api.ArtworkService)
	a := &v.art
	if !ok || s.browser != v || s.prefs.HideArtwork || !s.artworkCap || v.access == api.DropOnly || s.states[v.peer.Pin].offline ||
		v.cancel != nil || v.library != nil || v.creating || len(v.paths) > 0 || s.viewer != nil || s.picker != nil || len(visible) == 0 {
		v.cancelArtwork()
		if s.prefs.HideArtwork {
			v.art = folderArtwork{}
		}
		return
	}
	origin := s.mediaOrigin(v)
	if a.frames == nil || a.parent != origin.parent || a.route != v.page.Route {
		v.cancelArtwork()
		a.retain(v.page, origin.parent)
	}
	if !slices.Equal(a.visible, visible) {
		v.cancelArtwork()
		a.visible = slices.Clone(visible)
		a.notBefore = c.Now().Add(110 * time.Millisecond)
	}
	if a.cancel != nil {
		return
	}
	var items []api.FolderItem
	for _, item := range visible {
		if _, ok := a.frames[item]; !ok && item.HasArtwork() {
			items = append(items, item)
			if len(items) == 12 {
				break
			}
		}
	}
	if len(items) == 0 {
		return
	}
	if delay := a.notBefore.Sub(c.Now()); delay > 0 {
		c.After(delay)
		return
	}
	ctx, cancel := context.WithCancel(s.ctx)
	a.cancel = cancel
	gen := v.readGen
	now := c.Now()
	s.fileTask(func(update func(func())) {
		frames := fetchFrames(ctx, service, origin, api.Thumbnail, items)
		update(func() {
			defer cancel()
			if ctx.Err() != nil || v.readGen != gen || s.browser != v {
				return
			}
			a.cancel = nil
			if s.prefs.HideArtwork {
				return
			}
			for i, item := range items {
				f := frames[i]
				if f.busy && !a.retried[item] {
					if a.retried == nil {
						a.retried = make(map[api.FolderItem]bool)
					}
					a.retried[item] = true
					a.notBefore = now.Add(time.Second)
					continue
				}
				a.frames[item] = f
			}
		})
	})
}

func (s *panel) originalPreview(ctx context.Context, origin mediaOrigin, item api.FolderItem) mediaFrame {
	if !api.Previewable(item.Name, item.Size) || !api.Photo(item.Name) || ctx.Err() != nil {
		return mediaFrame{}
	}
	page, err := s.d.Browse(ctx, origin.browser.peer.Pin, api.BrowseRequest{File: &item, Preview: true})
	if err != nil || ctx.Err() != nil || int64(len(page.Preview)) != item.Size || len(page.Preview) > api.PreviewLimit {
		return mediaFrame{}
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(page.Preview))
	if err != nil || format != "jpeg" && format != "png" && format != "webp" ||
		cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > 16384 || cfg.Height > 16384 || cfg.Width*cfg.Height > 40_000_000 {
		return mediaFrame{}
	}
	bmp, _ := ui.DecodeBitmapScaled(page.Preview, 2048)
	return mediaFrame{bitmap: bmp, width: cfg.Width, height: cfg.Height}
}

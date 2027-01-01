package gui

import (
	"context"
	"slices"
	"time"

	"flitkin/internal/api"
	"flitkin/internal/files"
	"flitkin/internal/i18n"
	"github.com/egoist/mygo/ui"
)

type mediaViewer struct {
	movie                             *inlineMovie
	origin                            mediaOrigin
	items                             []api.FolderItem
	index                             int
	frames                            map[int]mediaFrame
	current                           mediaFrame
	previous                          *ui.Bitmap
	pan                               *ui.ScrollState
	focus                             ui.Point
	panDistance                       float32
	cancel                            context.CancelFunc
	showAt, prefetchAt                time.Time
	loading, zoom, detail, prefetched bool
	message                           string
}

func (o mediaOrigin) canView(item api.FolderItem) bool {
	return item.Video() || api.Photo(item.Name) && (api.Previewable(item.Name, item.Size) || o.rich && item.HasArtwork())
}

func (s *panel) previewMedia(origin mediaOrigin, item api.FolderItem) {
	v := origin.browser
	if v != s.browser || v.cancel != nil || v.access == api.DropOnly || s.picker != nil {
		return
	}
	if !origin.canView(item) {
		if api.Previewable(item.Name, item.Size) {
			s.fetchRemote(v, []api.FolderItem{item}, true)
		} else {
			v.status = i18n.Wire("preview.unavailable")
		}
		return
	}
	s.closeViewer()
	v.cancelArtwork()
	s.viewer = newMediaViewer(origin, item)
	s.showMedia(s.viewer.index)
}

func newMediaViewer(origin mediaOrigin, item api.FolderItem) *mediaViewer {
	v := origin.browser
	m := &mediaViewer{origin: origin, frames: make(map[int]mediaFrame)}
	for _, other := range origin.siblings {
		if origin.canView(other) {
			m.items = append(m.items, other)
		}
	}
	pos := slices.Index(m.items, item)
	if pos < 0 {
		m.items, pos = []api.FolderItem{item}, 0
	}
	m.index = pos
	m.current = v.art.frames[item]
	return m
}

func (s *panel) closeViewer() {
	if m := s.viewer; m != nil {
		s.closePicker()
		m.stopRead()
		s.endMovie(m, true)
		s.viewer = nil
	}
}

func (m *mediaViewer) stopRead() {
	if m.cancel != nil {
		m.cancel()
		m.cancel = nil
	}
}

func (s *panel) showMedia(index int) {
	m := s.viewer
	if m == nil || index < 0 || index >= len(m.items) || s.picker != nil {
		return
	}
	m.stopRead()
	m.previous = m.current.bitmap
	m.index = index
	m.zoom, m.detail, m.loading, m.prefetched = false, false, false, false
	m.message, m.showAt, m.prefetchAt = "", time.Time{}, time.Time{}
	for i := range m.frames {
		if i < index-1 || i > index+1 {
			delete(m.frames, i)
		}
	}
	if frame, ok := m.frames[index]; ok {
		m.current = frame
		m.previous = nil
		return
	}
	item := m.items[index]
	m.current = m.origin.browser.art.frames[item]
	if item.Video() && (!m.origin.rich || !item.HasArtwork()) {
		m.previous = nil
		return
	}
	s.loadMedia(m, api.Preview)
}

func (s *panel) loadMedia(m *mediaViewer, size api.ArtworkSize) {
	m.stopRead()
	ctx, cancel := context.WithCancel(s.ctx)
	m.cancel, m.loading, m.showAt, m.message = cancel, true, time.Time{}, ""
	item, origin := m.items[m.index], m.origin
	service, ok := s.d.(api.ArtworkService)
	s.fileTask(func(update func(func())) {
		var frame mediaFrame
		if ok && origin.rich && item.HasArtwork() {
			frame = fetchFrames(ctx, service, origin, size, []api.FolderItem{item})[0]
		} else if !item.Video() {
			frame = s.originalPreview(ctx, origin, item)
		}
		update(func() {
			defer cancel()
			if ctx.Err() != nil || s.viewer != m || s.browser != origin.browser {
				return
			}
			m.cancel, m.loading, m.previous = nil, false, nil
			switch {
			case frame.stale:
				delete(m.frames, m.index)
				delete(origin.browser.art.frames, item)
				m.current = mediaFrame{}
				m.message = "media.changed"
			case frame.bitmap != nil:
				m.current = frame
				if size == api.Preview {
					m.frames[m.index] = frame
				} else {
					m.detail = true
				}
			case size == api.Detail:
				m.message = "media.full"
			case !item.Video():
				m.message = "media.noImage"
			case frame.duration > 0:
				m.current.duration = frame.duration
			}
		})
	})
}

func (s *panel) prefetchMedia(c *ui.Context, m *mediaViewer) {
	service, ok := s.d.(api.ArtworkService)
	if !ok || !m.origin.rich || m.origin.limited || m.cancel != nil || m.prefetched || s.prefs.HideArtwork || s.picker != nil ||
		m.message != "" || len(m.items) < 2 {
		return
	}
	if m.prefetchAt.IsZero() {
		m.prefetchAt = c.Now().Add(400 * time.Millisecond)
	}
	if delay := m.prefetchAt.Sub(c.Now()); delay > 0 {
		c.After(delay)
		return
	}
	m.prefetched = true
	var items []api.FolderItem
	var indices []int
	for _, i := range []int{m.index + 1, m.index - 1} {
		if i >= 0 && i < len(m.items) && m.items[i].HasArtwork() && m.frames[i].bitmap == nil {
			items = append(items, m.items[i])
			indices = append(indices, i)
		}
	}
	if len(items) == 0 {
		return
	}
	ctx, cancel := context.WithCancel(s.ctx)
	m.cancel = cancel
	origin := m.origin
	s.fileTask(func(update func(func())) {
		frames := fetchFrames(ctx, service, origin, api.Preview, items)
		update(func() {
			defer cancel()
			if ctx.Err() != nil || s.viewer != m || s.browser != origin.browser {
				return
			}
			m.cancel = nil
			for j, f := range frames {
				if f.bitmap != nil {
					m.frames[indices[j]] = f
				}
			}
		})
	})
}

func (s *panel) zoomMedia(m *mediaViewer) {
	item := m.items[m.index]
	if m.current.bitmap == nil || item.Video() || m.loading {
		return
	}
	m.zoom = !m.zoom
	m.pan, m.focus, m.panDistance = nil, ui.Point{}, 0
	if m.zoom && m.origin.rich && item.HasArtwork() && !m.detail && (m.current.width > 1280 || m.current.height > 1280) {
		s.loadMedia(m, api.Detail)
	}
}

func (s *panel) mediaDialog(c *ui.Context) {
	m := s.viewer
	if m.movie != nil {
		s.movieDialog(c, m)
		return
	}
	s.prefetchMedia(c, m)
	w, h := c.Size()
	titlebar := c.TitleBar()
	top := max(titlebar.Height, titlebar.Bottom) + spaceS
	open := true
	ui.DialogBase(c.Key("folder-media"), &open, func(back, dialog ui.Element) {
		t := c.Theme()
		back.Background(darkTheme.Background.Alpha(.84)).PaddingTop(top - spaceS)
		dialogSurface(t, dialog).Label(i18n.Text("media.gallery")).Column().Size(min(1560, w-2*spaceM), h-top-spaceS).Clip().
			Transition(activeTransition(dialogTransition))
		if s.picker == nil {
			switch {
			case dialog.OverlayShortcut(0, ui.KeyLeft):
				s.showMedia(m.index - 1)
			case dialog.OverlayShortcut(0, ui.KeyRight):
				s.showMedia(m.index + 1)
			case dialog.OverlayShortcut(0, ui.KeySpace):
				item := m.items[m.index]
				if item.Video() {
					s.playHere(m.origin, item)
				} else {
					s.zoomMedia(m)
				}
			}
		}
		item, frame := m.items[m.index], m.current
		ui.Row(c).FillWidth().Height(62).Shrink(0).PaddingX(spaceL).AlignItems(ui.Center).Gap(spaceM).Children(func() {
			if len(m.items) > 1 {
				countBadge(c, i18n.Text("media.count", m.index+1, len(m.items)))
			}
			ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
				titleText(c, item.Name, detailSize).SingleLine().TruncateMiddle().Tooltip(item.Name)
				label := files.FileSize(item.Size)
				if frame.width > 0 {
					label += " · " + i18n.Text("media.info", frame.width, frame.height)
				}
				if length := frame.length(); length != "" {
					label += " · " + length
				}
				metadata(c, label).TruncateMiddle().Tooltip(label)
			})
			if ghost.tool(c, closeRouteIcon, "", false).Label(i18n.Text("action.closeEsc")).Tooltip(i18n.Text("action.closeEsc")).Clicked() {
				open = false
			}
		})
		s.mediaStage(c, m, item)
		if len(m.items) > 1 {
			s.filmstrip(c, m, w)
			subtleDivider(c)
		}
		ui.Row(c).FillWidth().Height(56).Shrink(0).PaddingX(spaceM).Gap(spaceS).AlignItems(ui.Center).Children(func() {
			if item.Video() {
				if primary.tool(c, playIcon, i18n.Text("player.here"), false).Tooltip(i18n.Text("player.builtin")).Clicked() {
					s.playHere(m.origin, item)
				}
				label := i18n.Text("player.other")
				if w < 540 {
					label = i18n.Text("media.choose")
				}
				if secondary.compact(c, label, false).Clicked() {
					s.choosePlayer(m.origin, item, true)
				}
			} else {
				label := i18n.Text("media.zoom")
				if m.zoom {
					label = i18n.Text("media.fit")
				}
				if secondary.tool(c, zoomIcon, label, !m.loading && frame.bitmap == nil).Disabled(m.loading || frame.bitmap == nil).DimDisabled(false).Clicked() {
					s.zoomMedia(m)
				}
				if api.Previewable(item.Name, item.Size) {
					label := i18n.Text("media.original")
					text := label
					if w < 540 {
						text = ""
					}
					if ghost.tool(c, sendIcon, text, false).Label(label).Tooltip(i18n.Text("preview.default")).Clicked() {
						s.closeViewer()
						s.fetchRemote(m.origin.browser, []api.FolderItem{item}, true)
					}
				}
			}
			ui.Spacer(c)
			if secondary.tool(c, downloadIcon, i18n.Text("action.download"), false).Clicked() {
				s.downloadMedia(m.origin, item)
			}
		})
	})
	if !open {
		s.closeViewer()
		c.Invalidate()
	}
}

func (s *panel) mediaStage(c *ui.Context, m *mediaViewer, item api.FolderItem) {
	stage := ui.Box(c).Focusable().AutoFocus().FillWidth().Grow(1).MinHeight(0).Clip().Center().Background(ui.Hex("#111318"))
	stage.Children(func() {
		bmp := m.current.bitmap
		waiting := m.loading && holdFolderFrame(c, &m.showAt)
		if bmp == nil && waiting {
			bmp = m.previous
		}
		if bmp != nil {
			if m.zoom {
				s.zoomedImage(c.Key(item.ID), m, stage.LayoutBounds(), bmp)
			} else if item.Video() {
				ui.Image(c, bmp).Fill().Fit(ui.Contain).Label(item.Name)
			} else {
				b := ui.ButtonBase(c).Fill().Cursor(ui.CursorZoomIn).Label(i18n.Text("media.show", item.Name))
				b.Children(func() { ui.Image(c, bmp).Fill().Fit(ui.Contain) })
				if b.Clicked() {
					s.zoomMedia(m)
					if x, y, over := b.PointerPosition(); over && m.zoom {
						r := b.LayoutBounds()
						m.focus = ui.Point{X: x - r.W/2, Y: y - r.H/2}
					}
				}
			}
		}
		if item.Video() {
			ui.Box(c).Absolute().Fill().Center().Children(func() {
				fg := ui.Hex("#FFFFFF")
				play := ui.ButtonBase(c).Size(64, 64).Radius(32).Background(ui.Hex("#10131B").Alpha(.76)).
					Border(1, ui.Hex("#FFFFFF").Alpha(.4)).Label(i18n.Text("action.playName", item.Name)).Tooltip(i18n.Text("player.builtin"))
				if play.Hovered() || play.FocusVisible() {
					play.Background(c.Theme().Accent)
					fg = c.Theme().AccentText
				}
				play.Children(func() { icon(c, playIcon, 25, fg) })
				if play.Clicked() {
					s.playHere(m.origin, item)
				}
			})
		}
		message := m.message
		if m.loading && !waiting {
			message = "media.loading"
		} else if !m.loading && message == "" && bmp == nil && item.Video() {
			message = "media.noCover"
		}
		if message != "" {
			ui.Column(c).Absolute().Bottom(spaceL).Left(spaceM).Right(spaceM).Center().Gap(spaceS).Children(func() {
				ui.Box(c).Background(ui.Hex("#10131B").Alpha(.84)).Radius(8).Padding(6, 10).Children(func() {
					ui.Text(c, i18n.Text(message)).TextColor(ui.Hex("#F1F2F4")).FontSize(bodySize).MaxLines(2)
				})
				if message == "media.noImage" && secondary.compact(c, i18n.Text("action.retry"), false).Clicked() {
					s.loadMedia(m, api.Preview)
				}
			})
		}
	})
}

func (s *panel) zoomedImage(c *ui.Context, m *mediaViewer, area ui.Rect, bmp *ui.Bitmap) {
	iw, ih := bmp.Size()
	scale := 2 * min(area.W/float32(iw), area.H/float32(ih))
	w, h := float32(iw)*scale, float32(ih)*scale
	if m.pan == nil {
		m.pan = &ui.ScrollState{X: (w-area.W)/2 + 2*m.focus.X, Y: (h-area.H)/2 + 2*m.focus.Y}
	}
	ui.ScrollBoth(c).Fill().TrackScroll(m.pan).Children(func() {
		ui.Box(c).Size(max(area.W, w), max(area.H, h)).Center().Children(func() {
			b := ui.ButtonBase(c).Size(w, h).Cursor(ui.CursorGrab).Label(i18n.Text("media.fit"))
			b.Children(func() { ui.Image(c, bmp).Fill().Fit(ui.Contain) })
			if dx, dy, held := b.Dragged(); held {
				b.Cursor(ui.CursorGrabbing)
				m.panDistance += max(dx, -dx) + max(dy, -dy)
				m.pan.X -= dx
				m.pan.Y -= dy
			} else {
				if b.Clicked() && m.panDistance < 4 {
					s.zoomMedia(m)
				}
				m.panDistance = 0
			}
		})
	})
}

func (s *panel) filmstrip(c *ui.Context, m *mediaViewer, w float32) {
	t := c.Theme()
	n := min(len(m.items), 5)
	if w < 510 {
		n = min(n, 3)
	}
	start := min(len(m.items)-n, max(0, m.index-n/2))
	ui.Row(c).FillWidth().Height(64).Shrink(0).Center().Gap(spaceS).Children(func() {
		arrow := func(key string, delta int) {
			label := i18n.Text(key)
			i := m.index + delta
			disabled := i < 0 || i >= len(m.items)
			b := ui.ButtonBase(c.Key(key)).Size(32, 38).Radius(8).Label(label).Tooltip(label).Disabled(disabled)
			if b.Hovered() {
				b.Background(t.SurfaceHover)
			}
			b.Children(func() {
				glyph := ui.Icon(c, forwardIcon).Size(20, 20).TextColor(t.Text)
				if delta < 0 {
					glyph.Rotate(180)
				}
			})
			if b.Clicked() {
				s.showMedia(i)
			}
		}
		arrow("media.previous", -1)
		for i := start; i < start+n; i++ {
			item := m.items[i]
			selected := i == m.index
			b := ui.ButtonBase(c.Key(item.ID)).Size(54, 42).Radius(8).Padding(3).Label(i18n.Text("media.show", item.Name)).Selected(selected).Tooltip(item.Name)
			if selected {
				b.Border(2, t.Accent)
			} else if b.Hovered() {
				b.Background(t.SurfaceHover)
			}
			b.Children(func() {
				bmp := m.origin.browser.art.frames[item].bitmap
				if bmp == nil {
					bmp = m.frames[i].bitmap
				}
				if bmp != nil {
					ui.Image(c, bmp).Fill().Radius(5).Fit(ui.Cover)
				} else {
					fileGlyph(c, item.Name)
				}
			})
			if b.Clicked() && !selected {
				s.showMedia(i)
			}
		}
		arrow("media.next", 1)
	})
}

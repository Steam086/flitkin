package gui

import (
	"slices"
	"time"

	"flitkin/internal/api"
	"flitkin/internal/files"
	"flitkin/internal/i18n"
	drag "github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
)

func (s *panel) mediaViewSwitch(c *ui.Context, busy bool) {
	t := c.Theme()
	ui.Row(c).Padding(3).Radius(buttonRadius).Gap(2).Background(surfaces(t).subtle).Disabled(busy).DimDisabled(false).Children(func() {
		for _, grid := range []bool{false, true} {
			shape, label := mediaListIcon, i18n.Text("media.list")
			if grid {
				shape, label = mediaGridIcon, i18n.Text("media.grid")
			}
			selected := grid == s.prefs.MediaGrid
			b := ui.ButtonBase(c).Size(31, 24).Radius(6).Label(label).Tooltip(label).Selected(selected)
			fg := t.TextMuted
			if selected {
				fg = t.Text
				b.Background(t.Surface).Shadow(0, 1, 2, 0, surfaces(t).shadowCard)
			} else if b.Hovered() {
				b.Background(t.SurfaceHover)
			}
			b.Children(func() { icon(c, shape, 16, fg) })
			if b.Clicked() && !selected {
				s.prefs.MediaGrid = grid
				s.saveUIPrefs()
				c.Invalidate()
			}
		}
	})
}

func folderPaneWidth(c *ui.Context) float32 {
	w, _ := c.Size()
	if w >= splitAt {
		w -= peerListWidth + 1
	}
	if w >= sidebarAt {
		w -= sidebarWidth + 1
	}
	return w - 2*spaceM
}

func (s *panel) folderEntries(c *ui.Context, v *remoteBrowser, loc folderLocation) {
	items, grid := v.page.Items, s.prefs.MediaGrid
	columns := 1
	if grid {
		columns = max(1, int((folderPaneWidth(c)+spaceS)/168))
	}
	if v.rows == nil || v.rowLocation != loc || v.columns != columns {
		rows := &ui.ListState{}
		if loc.first > 0 {
			rows.ScrollTo(loc.first/columns, ui.Start)
		}
		if v.rows != nil && v.rowLocation == loc {
			first, _ := v.rows.Visible()
			rows.ScrollTo(first*v.columns/columns, ui.Start)
		}
		v.rows, v.rowLocation, v.columns = rows, loc, columns
	}
	if v.reveal && v.highlight != "" {
		if i := slices.IndexFunc(items, func(item api.FolderItem) bool { return item.Name == v.highlight }); i >= 0 {
			v.rows.ScrollTo(i/columns, ui.Center)
			v.reveal = false
		}
	}
	origin, gen := s.mediaOrigin(v), v.readGen
	n := (len(items) + columns - 1) / columns
	wide := !grid && folderPaneWidth(c) >= s.listColumnsWidth(c.Theme())
	if wide && n > 0 {
		s.folderListHeader(c)
	}
	list := ui.List(c.Key(loc.id).Key(loc.offset).Key(columns), v.rows, n).Grow(1).MinHeight(0).FillWidth()
	if grid {
		list.Background(surfaces(c.Theme()).pane).Radius(14).PaddingX(spaceS)
	}
	list.ItemKey(func(i int) any { return items[i*columns].ID }).Rows(func(row ui.ListRow) {
		if gen != v.readGen {
			return
		}
		c, i := row.Context, row.Index*columns
		if !grid {
			s.folderListItem(c, origin, items[i], wide)
			if i+1 < len(items) {
				ui.Divider(c).Background(surfaces(c.Theme()).borderSubtle.Mix(c.Theme().Surface, .4))
			}
			return
		}
		gridRow := ui.Row(c).FillWidth().Gap(spaceS).PaddingTop(spaceS)
		if i+columns >= len(items) {
			gridRow.PaddingBottom(spaceS)
		}
		gridRow.Children(func() {
			for col := 0; col < columns; col++ {
				if i+col >= len(items) {
					ui.Box(c).Grow(1).Basis(0)
					continue
				}
				s.folderCard(c, origin, items[i+col])
			}
		})
	})
	if gen == v.readGen {
		var visible []api.FolderItem
		if first, last := v.rows.Visible(); last >= first && first*columns < len(items) {
			visible = items[first*columns : min(len(items), (last+1)*columns)]
		}
		s.requestThumbnails(c, v, visible)
	}
}

func (v *remoteBrowser) markEntry(c *ui.Context, e ui.Element, item api.FolderItem) {
	t := c.Theme()
	if item.Name == v.highlight || v.chosen[item.ID] {
		e.Background(accents(t).selected)
	} else if e.Hovered() {
		e.Background(t.SurfaceHover)
	}
}

func (v *remoteBrowser) pickEntry(c *ui.Context, item api.FolderItem) {
	selected := v.chosen[item.ID]
	if ui.Checkbox(c.Key("pick"+item.ID), &selected, "").Label(i18n.Text("action.selectName", item.Name)).Changed() {
		if selected {
			v.chosen[item.ID] = true
		} else {
			delete(v.chosen, item.ID)
		}
	}
}

func fileDetails(item api.FolderItem, label string) string {
	if item.Modified > 0 {
		label += " · " + time.UnixMilli(item.Modified).Local().Format(i18n.Text("date.modified"))
	}
	return label
}

func (s *panel) fileLabel(c *ui.Context, origin mediaOrigin, item api.FolderItem, grid bool, detail, tip string) {
	v := origin.browser
	cell := ui.Column(c).Grow(1).MinWidth(0).Gap(2)
	path := v.downloaded[item.ID]
	if path != "" && v.cancel == nil {
		if data, err := drag.FileData(path); err == nil {
			cell.DragData(data).Tooltip(i18n.Text("browser.copyHint"))
		}
	}
	cell.Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(spaceS).Children(func() {
			name := ui.Text(c, item.Name).SingleLine().MinWidth(0).TruncateMiddle().Tooltip(item.Name)
			if grid {
				name.FontWeight(550)
			} else {
				name.FontSize(detailSize).FontWeight(500)
			}
			if path != "" {
				if grid {
					icon(c, checkIcon, 14, c.Theme().Success)
				} else {
					badge(c, i18n.Text("browser.draggable"), c.Theme().Success)
				}
			}
		})
		if detail != "" {
			ui.Text(c, detail).FontSize(captionSize).TextColor(c.Theme().TextMuted).SingleLine().TruncateMiddle().Tooltip(tip)
		}
	})
	if item.Video() && len(v.chosen) == 0 && !s.playerBusy() && cell.Cursor(ui.CursorPointer).Clicked() {
		s.choosePlayer(origin, item, false)
	}
}

const (
	gridCoverHeight = 104
	gridIconSize    = 72
)

func (s *panel) folderCard(c *ui.Context, origin mediaOrigin, item api.FolderItem) {
	v, t := origin.browser, c.Theme()
	card := ui.Column(c.Key(item.ID)).Grow(1).Basis(0).MinWidth(0).Radius(cardRadius).
		Border(1, surfaces(t).borderSubtle).Background(t.Surface).Padding(spaceS, spaceS, spaceXS, spaceS).Gap(6).Disabled(v.cancel != nil).DimDisabled(false)
	v.markEntry(c, card, item)
	card.Children(func() {
		if item.Size < 0 {
			palette := s.peerPalette(v.peer.Pin)
			b := ui.ButtonBase(c).Label(item.Name).Column().Justify(ui.Start).FillWidth().Height(178).
				Gap(6).Radius(buttonRadius).Disabled(len(v.chosen) > 0)
			b.Children(func() {
				ui.Box(c).FillWidth().Height(gridCoverHeight).Center().Children(func() {
					icon(c, folderGridIcon, gridIconSize, palette.icon(t.Dark))
				})
				titleText(c, item.Name, bodySize).FillWidth().SingleLine().TruncateMiddle().TextAlign(ui.Center).Tooltip(item.Name)
			})
			if b.Clicked() {
				s.enterDirectory(v, item)
			}
			return
		}
		s.mediaTile(c, origin, item, mediaFileIcon(item), true)
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(spaceXS).PaddingX(2).Children(func() {
			v.pickEntry(c, item)
			size := files.FileSize(item.Size)
			s.fileLabel(c, origin, item, true, size, fileDetails(item, size))
		})
		ui.Row(c).FillWidth().Height(toolHeight).AlignItems(ui.Center).Gap(2).Children(func() {
			s.entryActions(c, origin, item, true)
		})
	})
}

func (s *panel) entryActions(c *ui.Context, origin mediaOrigin, item api.FolderItem, grid bool) {
	v := origin.browser
	if len(v.chosen) > 0 {
		return
	}
	if s.remoteTree && ghost.tool(c.Key("favorite"+item.ID), favoriteIcon, "", false).Label(i18n.Text("action.favoriteName", item.Name)).Tooltip(i18n.Text("browser.favorite")).Clicked() {
		s.addFavorite(v, v.currentPath()+"/"+item.Name, v.stack[1].id)
	}
	if grid {
		ui.Spacer(c)
	}
	if item.Video() {
		if ghost.tool(c.Key("play"+item.ID), playIcon, "", false).Label(i18n.Text("action.playName", item.Name)).
			Tooltip(i18n.Text("media.videoHint")).Disabled(s.playerBusy()).DimDisabled(false).Clicked() {
			s.choosePlayer(origin, item, false)
		}
	} else if origin.canView(item) || api.Previewable(item.Name, item.Size) {
		tip := i18n.Text("action.previewName", item.Name)
		if !api.Photo(item.Name) {
			tip = i18n.Text("preview.default")
		}
		if ghost.tool(c.Key("preview"+item.ID), eyeIcon, "", false).Label(i18n.Text("action.previewName", item.Name)).Tooltip(tip).Clicked() {
			s.previewMedia(origin, item)
		}
	} else if !grid {
		ui.Box(c).Width(listActionSize)
	}
	if ghost.tool(c.Key("download"+item.ID), downloadIcon, "", false).Label(i18n.Text("action.downloadName", item.Name)).Tooltip(i18n.Text("browser.download")).Clicked() {
		s.fetchRemote(v, []api.FolderItem{item}, false)
	}
}

func (s *panel) mediaTile(c *ui.Context, origin mediaOrigin, item api.FolderItem, shape *ui.SVG, grid bool) {
	v, t := origin.browser, c.Theme()
	frame := v.art.frames[item]
	video := item.Video()
	palette := fileIconPalette(shape)
	tap := origin.canView(item) || grid && api.Previewable(item.Name, item.Size)
	var tile ui.Element
	if tap {
		label := i18n.Text("media.show", item.Name)
		if video {
			label = i18n.Text("media.playCover", item.Name)
		}
		locked := len(v.chosen) > 0 || video && s.playerBusy()
		tile = ui.ButtonBase(c.Key("cover" + item.ID)).Label(label).Tooltip(label).Disabled(locked).DimDisabled(false)
	} else {
		tile = ui.Box(c)
	}
	showCover := frame.bitmap != nil && !s.prefs.HideArtwork
	if showCover {
		tile.Background(palette.container(t.Dark))
	}
	tile.Radius(badgeRadius).Clip().Center().Shrink(0)
	size := float32(listIconSize)
	if grid {
		tile.FillWidth().Height(gridCoverHeight)
		switch shape {
		case imageFileIcon:
			shape, size = photoGridIcon, gridIconSize
		case videoFileIcon:
			shape, size = videoGridIcon, gridIconSize
		default:
			size = 36
		}
	} else {
		tile.Size(listCoverSize, listCoverSize)
	}
	tile.Children(func() {
		if showCover {
			ui.Image(c, frame.bitmap).Fill().Fit(ui.Cover).AccessHidden(true)
			if grid && video {
				ui.Box(c).Absolute().Left(6).Bottom(6).Size(23, 23).Radius(12).Center().Background(ui.Hex("#10131B").Alpha(.76)).Children(func() {
					icon(c, playIcon, 12, ui.Hex("#FFFFFF"))
				})
			}
		} else {
			icon(c, shape, size, palette.icon(t.Dark))
		}
		if grid && video {
			if length := frame.length(); length != "" {
				ui.Box(c).Absolute().Right(6).Bottom(6).Padding(2, 5).Radius(5).Background(ui.Hex("#10131B").Alpha(.76)).Children(func() {
					ui.Text(c, length).FontSize(captionSize).FontWeight(500).TextColor(ui.Hex("#FFFFFF"))
				})
			}
		}
	})
	if tap && tile.Clicked() {
		if video {
			s.choosePlayer(origin, item, false)
		} else {
			s.previewMedia(origin, item)
		}
	}
}

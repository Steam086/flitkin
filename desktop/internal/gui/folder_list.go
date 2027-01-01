package gui

import (
	"path/filepath"
	"strings"

	"flitkin/internal/api"
	"flitkin/internal/files"
	"flitkin/internal/i18n"
	"github.com/egoist/mygo/ui"
)

const (
	listMinNameWidth = 120
	listTypeWidth    = 136
	listSizeWidth    = 72
	listCoverSize    = 32
	listIconSize     = 22
	listActionSize   = toolIconSize + 2*spaceS
)

func mediaFileIcon(item api.FolderItem) *ui.SVG {
	if item.Video() {
		return videoFileIcon
	}
	return fileTypeIcon(item.Name)
}

func listFileType(item api.FolderItem) (*ui.SVG, string) {
	ext := strings.ToUpper(strings.TrimPrefix(filepath.Ext(item.Name), "."))
	if ext == "JPG" {
		ext = "JPEG"
	}
	shape := mediaFileIcon(item)
	switch shape {
	case textFileIcon:
		if ext == "MD" || ext == "MARKDOWN" {
			return shape, i18n.Text("browser.markdown")
		}
		return shape, i18n.Text("browser.text")
	case imageFileIcon:
		return shape, i18n.Text("browser.image", ext)
	case videoFileIcon:
		return shape, i18n.Text("browser.video", ext)
	case audioFileIcon:
		return shape, i18n.Text("browser.audio", ext)
	case zipFileIcon:
		return shape, i18n.Text("browser.archive", ext)
	case appFileIcon:
		return shape, i18n.Text("browser.app", ext)
	case codeFileIcon:
		return shape, i18n.Text("browser.code", ext)
	case pdfFileIcon, docFileIcon, sheetFileIcon, slidesFileIcon:
		return shape, i18n.Text("browser.document", ext)
	}
	return shape, i18n.Text("browser.file")
}

func listCheckWidth(t *ui.Theme) float32 {
	// Match the face of MyGo's unlabeled checkbox.
	return t.Space(4)
}

func (s *panel) listActionsWidth() float32 {
	if s.remoteTree {
		return 3*listActionSize + spaceS
	}
	return 2*listActionSize + spaceS
}

func (s *panel) listColumnsWidth(t *ui.Theme) float32 {
	const padding = 2 * spaceS
	const gaps = 5 * spaceS
	return padding + listCheckWidth(t) + listCoverSize + listMinNameWidth + listTypeWidth + listSizeWidth + s.listActionsWidth() + gaps
}

func (s *panel) folderListHeader(c *ui.Context) {
	t := c.Theme()
	ui.Row(c).FillWidth().Height(compactHeight).PaddingX(spaceS).Gap(spaceS).AlignItems(ui.Center).
		BorderWidth(0, 0, 1, 0).BorderColor(t.Border).MarginBottom(-spaceS).Children(func() {
		header := func(key string) ui.Element {
			return ui.Text(c, i18n.Text(key)).FontSize(captionSize).TextColor(t.TextMuted).SingleLine()
		}
		header("browser.name").Grow(1).PaddingLeft(listCheckWidth(t) + spaceS + (listCoverSize-listIconSize)/2)
		header("browser.type").Width(listTypeWidth).Shrink(0)
		header("browser.size").Width(listSizeWidth).Shrink(0).TextAlign(ui.End)
		ui.Box(c).Width(s.listActionsWidth()).Shrink(0)
	})
}

func (s *panel) folderListItem(c *ui.Context, origin mediaOrigin, item api.FolderItem, wide bool) {
	v, t := origin.browser, c.Theme()
	dir := item.Size < 0
	height := float32(listCoverSize + spaceM)
	if s.prefs.compact() {
		height = listCoverSize + spaceS
	}
	key := c.Key(item.ID)
	var row ui.Element
	if dir {
		row = ui.ButtonBase(key).Label(item.Name)
	} else {
		row = ui.Row(key)
	}
	locked := dir && len(v.chosen) > 0
	row.FillWidth().Height(height).Radius(buttonRadius).Gap(spaceS).PaddingX(spaceS).AlignItems(ui.Center).
		Disabled(v.cancel != nil || locked).DimDisabled(locked)
	v.markEntry(c, row, item)
	row.Children(func() {
		var kind, size, tip string
		if dir {
			kind, size = i18n.Text("folder.label"), "—"
			ui.Box(c).Width(listCheckWidth(t)).Shrink(0)
			folderGlyph(c, s.peerPalette(v.peer.Pin))
			ui.Text(c, item.Name).FontSize(detailSize).FontWeight(500).Grow(1).MinWidth(0).SingleLine().TruncateMiddle().Tooltip(item.Name)
		} else {
			v.pickEntry(c, item)
			shape, label := listFileType(item)
			s.mediaTile(c, origin, item, shape, false)
			kind, size = label, files.FileSize(item.Size)
			if length := v.art.frames[item].length(); length != "" {
				kind += " · " + length
			}
			detail := kind + " · " + size
			tip = fileDetails(item, detail)
			if wide {
				detail = ""
			}
			s.fileLabel(c, origin, item, false, detail, tip)
		}
		if wide {
			ui.Text(c, kind).Width(listTypeWidth).Shrink(0).FontSize(captionSize).TextColor(t.TextMuted).SingleLine().Tooltip(tip)
			metadata(c, size).Width(listSizeWidth).Shrink(0).TextAlign(ui.End).Tooltip(tip)
		}
		ui.Row(c).Width(s.listActionsWidth()).Shrink(0).AlignItems(ui.Center).Justify(ui.End).Children(func() {
			if dir {
				ui.Box(c).Width(listActionSize).Center().Children(func() { icon(c, forwardIcon, toolIconSize, t.TextMuted) })
			} else {
				s.entryActions(c, origin, item, false)
			}
		})
	})
	if dir && row.Clicked() {
		s.enterDirectory(v, item)
	}
}

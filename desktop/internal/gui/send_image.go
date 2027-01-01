package gui

import (
	"bytes"
	"image/png"
	"time"

	clip "github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"

	"flitkin/internal/files"
	"flitkin/internal/i18n"
)

type imageDraft struct {
	name          string
	data          []byte
	preview       *ui.Bitmap
	width, height int
	zoomed        bool
}

func (s *panel) pasteImage(services ui.Services, p device) bool {
	if s.preparing || s.sending != nil && s.sendSource != sourceFiles {
		return true
	}
	data, err := services.ReadClipboardData(clip.PNG).Read(clip.PNG)
	if err != nil || len(data) == 0 {
		return false
	}
	img := &imageDraft{name: time.Now().Format(i18n.Text("screenshot.name")), data: data}
	d := s.composer(p.Pin)
	d.screenshot = img
	d.setResult(feedback{})
	s.picked = true
	s.fileTask(func(update func(func())) {
		cfg, err := png.DecodeConfig(bytes.NewReader(data))
		var preview *ui.Bitmap
		tooLarge := int64(cfg.Width)*int64(cfg.Height) > 40_000_000
		if err == nil && !tooLarge {
			preview, _ = ui.DecodeBitmapScaled(data, 2048)
		}
		update(func() {
			live := s.composerState(p.Pin)
			if live == nil || live.screenshot != img {
				return
			}
			if preview == nil {
				live.screenshot = nil
				hint := i18n.Wire("screenshot.previewFailed")
				if tooLarge {
					hint = i18n.Wire("screenshot.large")
				}
				live.setResult(problem(hint))
				return
			}
			img.preview, img.width, img.height = preview, cfg.Width, cfg.Height
		})
	})
	return true
}

type imageHeroKey struct{ name string }

func (s *panel) screenshotPreview(c *ui.Context, p device, draft *composerDraft, wide bool) {
	img := draft.screenshot
	t := c.Theme()
	sf := surfaces(t)
	thumbW, thumbH := float32(56), float32(38)
	if wide {
		thumbW, thumbH = 68, 44
	}
	ui.Row(c.Key("img:"+p.Pin+":"+img.name)).FillWidth().Shrink(0).AlignItems(ui.Center).Gap(spaceM).
		Radius(buttonRadius).Background(sf.subtle).Border(1, sf.borderSubtle).Padding(spaceXS+2, spaceS).Children(func() {
		if img.preview == nil {
			ui.Box(c).Size(thumbW, thumbH).Shrink(0).Center().Radius(badgeRadius).Background(t.Surface).Border(1, sf.borderSubtle).Children(func() {
				icon(c, imageFileIcon, iconSize, t.TextMuted)
			})
			ui.Text(c, i18n.Text("screenshot.generating")).Grow(1).MinWidth(0).FontSize(bodySize).TextColor(t.TextMuted)
		} else {
			thumb := ui.ButtonBase(c).Size(thumbW, thumbH).Shrink(0).Radius(badgeRadius).Clip().
				Background(t.Surface).Border(1, sf.borderSubtle).
				Label(i18n.Text("screenshot.zoom")).Cursor(ui.CursorZoomIn).Tooltip(i18n.Text("screenshot.zoomHint")).
				Transition(heroMediaTransition(imageHeroKey{img.name}))
			thumb.Children(func() {
				ui.Image(c, img.preview).Size(thumbW, thumbH).Fit(ui.Contain).Label(i18n.Text("screenshot.preview"))
			})
			if thumb.Clicked() {
				img.zoomed = true
			}
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Text(c, img.name).SingleLine().TruncateMiddle().Tooltip(img.name).FontSize(bodySize).FontWeight(500).TextColor(t.Text)
				ui.Textf(c, i18n.Text("format.imageSize"), img.width, img.height, files.FileSize(int64(len(img.data)))).
					SingleLine().FontSize(captionSize).TextColor(t.TextMuted)
			})
		}
		rm := ui.ButtonBase(c.Key("remove-screenshot")).Size(compactHeight, compactHeight).Shrink(0).Radius(badgeRadius).Center().
			Label(i18n.Text("screenshot.remove")).Tooltip(i18n.Text("screenshot.remove")).Disabled(s.preparing).DimDisabled(false)
		rmFg, rmBg := t.TextMuted, ui.Transparent
		if s.preparing {
			rmFg = t.TextMuted.Mix(t.Surface, .4)
		} else if rm.Hovered() || rm.FocusVisible() {
			rmFg, rmBg = t.Danger, tint(t, t.Danger)
		}
		rm.Background(rm.AnimateColor("srmbg", rmBg, motionQuick)).Children(func() {
			icon(c, closeRouteIcon, 14, rm.AnimateColor("srmfg", rmFg, motionQuick))
		})
		if rm.Clicked() {
			draft.screenshot = nil
			draft.setResult(feedback{})
		}
	})
}

func (draft *imageDraft) zoomDialog(c *ui.Context) {
	ui.DialogBase(c, &draft.zoomed, func(back, panel ui.Element) {
		back.Background(darkTheme.Background.Alpha(.94)).Transition(backdropTransition)
		panel.Label(i18n.Text("screenshot.preview")).Column().AlignItems(ui.Center).Gap(spaceM)
		w, h := c.Size()
		w -= 2 * spaceM
		h -= 3*spaceM + buttonHeight
		preview := ui.ButtonBase(c).Size(w, h).Cursor(ui.CursorZoomOut).Label(i18n.Text("screenshot.shrink")).
			Transition(heroMediaTransition(imageHeroKey{draft.name}))
		preview.Children(func() {
			ui.Image(c, draft.preview).Size(w, h).Fit(ui.Contain).Label(i18n.Text("screenshot.enlarged"))
		})
		if secondary.button(c, i18n.Text("action.collapse"), false).Clicked() || preview.Clicked() {
			draft.zoomed = false
			c.Invalidate()
		}
	})
}

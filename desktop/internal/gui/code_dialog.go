package gui

import (
	"math"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/skip2/go-qrcode"

	"flitkin/internal/i18n"
)

const (
	shareQRVersion = 6
	pairQRVersion  = 10
)

func desktopQR(text string, version int) (*qrcode.QRCode, error) {
	qr, err := qrcode.NewWithForcedVersion(text, version, qrcode.Medium)
	if err != nil {
		return qrcode.New(text, qrcode.Medium)
	}
	return qr, nil
}

func secondsLeft(c *ui.Context, until time.Time) int {
	remaining := until.Sub(c.Now())
	seconds := max(0, int(math.Ceil(remaining.Seconds())))
	if seconds > 0 {
		c.After(remaining - time.Duration(seconds-1)*time.Second)
	}
	return seconds
}

type qrDisplay struct {
	bitmap         *ui.Bitmap
	label, caption string
	zoomed         *bool
}

func (q qrDisplay) size(limit int) float32 {
	modules, _ := q.bitmap.Size()
	return float32(modules * max(1, limit/modules))
}

func (q qrDisplay) frame(c *ui.Context, side int) {
	t := c.Theme()
	sf := surfaces(t)
	width := float32(side)
	if q.bitmap == nil {
		ui.Box(c).Size(width, width).Shrink(0).Center().Radius(cardRadius+2).
			Background(sf.subtle).Border(1, sf.borderSubtle).Children(func() {
			icon(c, qrIcon, 44, t.TextMuted)
		})
		return
	}
	var frame ui.Element
	if q.zoomed == nil {
		frame = ui.Box(c).Shrink(0).Center()
	} else {
		frame = ui.ButtonBase(c).Label(i18n.Text("qr.enlarge")).Description(q.label).
			Cursor(ui.CursorZoomIn).Tooltip(i18n.Text("qr.zoomHint"))
	}
	frame.Size(width, width).Radius(cardRadius+2).Background(ui.RGB(255, 255, 255)).
		Border(1, sf.borderSubtle).Shadow(0, 4, 16, -4, sf.shadowCard).Children(func() {
		size := q.size(side)
		ui.Image(c, q.bitmap).Size(size, size).Shrink(0).Label(q.label)
	})
	if q.zoomed == nil {
		return
	}
	if frame.Clicked() {
		*q.zoomed = true
	}
	q.zoomDialog(c)
}

func (q qrDisplay) zoomDialog(c *ui.Context) {
	ui.DialogBase(c, q.zoomed, func(back, panel ui.Element) {
		back.Background(darkTheme.Background)
		panel.Label(q.label).Column().AlignItems(ui.Center).Gap(spaceM).Transition(dialogTransition)
		w, h := c.Size()
		size := q.size(int(min(w-2*spaceM, h-3*spaceM-buttonHeight)))
		code := ui.ButtonBase(c).Size(size, size).Radius(cardRadius + 2).Cursor(ui.CursorZoomOut).Label(i18n.Text("qr.shrink"))
		code.Children(func() {
			ui.Image(c, q.bitmap).Size(size, size).Label(i18n.Text("qr.enlarged", q.label))
		})
		ui.Row(c).Width(size).AlignItems(ui.Center).Children(func() {
			ui.Text(c, q.caption).FontFeatures("tnum").FontSize(detailSize).TextColor(darkTheme.Text).SingleLine().
				ContentTransition(numericRoll(true))
			ui.Spacer(c)
			close := ui.ButtonBase(c).Height(buttonHeight).PaddingX(spaceL).Radius(buttonRadius).Label(i18n.Text("action.collapse"))
			bg := darkTheme.SurfaceHover
			if close.Hovered() || close.FocusVisible() {
				bg = darkTheme.SurfacePressed
			}
			close.Background(close.AnimateColor("qclose", bg, motionQuick)).Children(func() {
				ui.Text(c, i18n.Text("action.collapse")).TextColor(darkTheme.Text).FontWeight(semiBold)
			})
			if code.Clicked() || close.Clicked() {
				*q.zoomed = false
				c.Invalidate()
			}
		})
	})
}

func (q qrDisplay) dialog(c *ui.Context, compactSize int, details func(inline func())) {
	w, _ := c.Size()
	sheet := dialogBody(c)
	if w < 760 {
		sheet.Gap(spaceS).Children(func() {
			details(func() { q.frame(c, compactSize) })
		})
		return
	}
	sheet.Width(736).Children(func() {
		ui.Row(c).FillWidth().Gap(gutter).Children(func() {
			ui.Box(c).Size(310, 310).Shrink(0).Radius(cardRadius).Center().
				Background(ui.RGB(255, 255, 255)).Border(1, c.Theme().Border).Children(func() { q.frame(c, 300) })
			ui.Column(c).Grow(1).MinWidth(0).AlignItems(ui.Center).Gap(spaceM).Children(func() {
				details(func() {})
			})
		})
	})
}

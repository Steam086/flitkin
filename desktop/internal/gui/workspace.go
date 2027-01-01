package gui

import (
	"github.com/egoist/mygo/ui"
)

const peerListWidth = 240

func splitPage(c *ui.Context, aside, main func()) {
	splitPanes(c, listWidth, aside, main)
}

func splitPanes(c *ui.Context, width float32, aside, main func()) {
	t := c.Theme()
	sf := surfaces(t)
	ui.Row(c).FillWidth().Grow(1).Children(func() {
		ui.Column(c).Width(width).Shrink(0).FillHeight().Background(sf.pane).Children(aside)
		subtleDivider(c)
		ui.Column(c).Grow(1).FillHeight().Background(t.Surface).Children(main)
	})
}

func paneHeader(c *ui.Context, bg ui.Color, children func()) {
	ui.Row(c).FillWidth().Shrink(0).Height(headerHeight).PaddingX(gutter).
		AlignItems(ui.Center).Gap(spaceS).Background(bg).DragWindow().Children(children)
	subtleDivider(c)
}

func actionBar(c *ui.Context) ui.Element {
	subtleDivider(c)
	return ui.Row(c).FillWidth().Shrink(0).Padding(spaceM, gutter).Gap(spaceM).
		AlignItems(ui.Center).Background(c.Theme().Surface)
}

func selectionBar(p *ui.Painter, r ui.Rect) {
	p.Fill(ui.Rect{X: r.X + 3, Y: r.Y + r.H/2 - 10, W: 3, H: 20}, surfaces(p.Theme()).navBar, 1.5)
}

func peerRow(c *ui.Context, label string, selected bool) ui.Element {
	t := c.Theme()
	row := ui.ButtonBase(c).Label(label).AccessSelected(selected).FillWidth().Shrink(0).Height(56).
		Radius(cardRadius).PaddingX(spaceM).Gap(10)
	bg := ui.Transparent
	if selected {
		bg = accents(t).selected
		row.Draw(selectionBar)
	} else if row.Hovered() || row.FocusVisible() {
		bg = t.SurfaceHover
	}
	return row.Background(row.AnimateColor("peer-bg", bg, activeAnim(motionQuick)))
}

func peerShape(p device) *ui.SVG {
	for _, option := range deviceIcons {
		if option.id != "" && option.id == p.Icon {
			return option.shape
		}
	}
	if p.Manual {
		return computerIcon
	}
	return phoneIcon
}

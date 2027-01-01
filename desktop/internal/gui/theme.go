package gui

import (
	"math"
	"time"

	"github.com/egoist/mygo/ui"
)

const (
	spaceXS = 4
	spaceS  = 8
	spaceM  = 12
	spaceL  = 16
	gutter  = 24
	pageTop = 20

	captionSize = 12
	bodySize    = 13
	detailSize  = 14
	deviceSize  = 15
	headingSize = 16
	dialogSize  = 21
	codeSize    = 52
	iconSize    = 18

	sidebarWidth     = 176
	listWidth        = 288
	splitAt          = 920
	sidebarAt        = 660
	windowWidth      = 1080
	windowHeight     = 680
	headerHeight     = 64
	toolHeight       = 32
	toolIconSize     = 16
	toolIconGap      = 6
	toolLabelPadding = 2*spaceS + toolIconSize + toolIconGap
	deviceIconSize   = 22
	brandSize        = 18
	uploadSize       = 32
	titleSize        = 20
	semiBold         = 600
	titleTracking    = -0.015
	panelRadius      = 12
	cardRadius       = 10
	badgeRadius      = 6
	buttonRadius     = 8
	buttonHeight     = 34
	compactHeight    = 28
	navHeight        = 48
	deviceHeight     = 68
	statusDot        = 6
	offlineOpacity   = .94
	sendMinWidth     = 96
	pickerMinWidth   = 104
	pendingRowHeight = 38
	dialogWidth      = 350
)

type folderPalette struct {
	id, label                         string
	day, dayContainer, night, nightBg ui.Color
}

func (p folderPalette) icon(dark bool) ui.Color {
	if dark {
		return p.night
	}
	return p.day
}

func (p folderPalette) container(dark bool) ui.Color {
	if dark {
		return p.nightBg
	}
	return p.dayContainer
}

var folderPalettes = []folderPalette{
	{id: "slate", label: "color.slate", day: ui.Hex("#156393"), dayContainer: ui.Hex("#E7F2FB"), night: ui.Hex("#8DCDF4"), nightBg: ui.Hex("#1E2C35")},
	{id: "amber", label: "color.amber", day: ui.Hex("#8C5500"), dayContainer: ui.Hex("#F8EEE4"), night: ui.Hex("#DEAE67"), nightBg: ui.Hex("#31291C")},
	{id: "teal", label: "color.teal", day: ui.Hex("#00725C"), dayContainer: ui.Hex("#E5F4EF"), night: ui.Hex("#67C2A9"), nightBg: ui.Hex("#1D2E29")},
	{id: "plum", label: "color.plum", day: ui.Hex("#704589"), dayContainer: ui.Hex("#F4EDF9"), night: ui.Hex("#C39CDC"), nightBg: ui.Hex("#2E2733")},
	{id: "clay", label: "color.clay", day: ui.Hex("#954438"), dayContainer: ui.Hex("#FBECE9"), night: ui.Hex("#E39287"), nightBg: ui.Hex("#362523")},
	{id: "indigo", label: "color.indigo", day: ui.Hex("#444F9D"), dayContainer: ui.Hex("#ECF0FC"), night: ui.Hex("#A2AFF7"), nightBg: ui.Hex("#272937")},
	{id: "rose", label: "color.rose", day: ui.Hex("#913C5D"), dayContainer: ui.Hex("#FBECF0"), night: ui.Hex("#ED9BBB"), nightBg: ui.Hex("#34252B")},
	{id: "graphite", label: "color.graphite", day: ui.Hex("#52565A"), dayContainer: ui.Hex("#EAEAE7"), night: ui.Hex("#B0B3B6"), nightBg: ui.Hex("#2A2C2F")},
}

func folderPaletteByID(id string) folderPalette {
	for _, p := range folderPalettes {
		if p.id == id {
			return p
		}
	}
	return folderPalettes[0]
}

type highlights struct {
	brand, onBrand, selected, onSelected ui.Color
	standby, connecting, offline, folder ui.Color
}

type surfacePalette struct {
	canvas, pane, elevated, subtle       ui.Color
	borderSubtle, borderStrong           ui.Color
	rimHighlight, backdrop               ui.Color
	shadowCard, shadowDialog             ui.Color
	navSelectedBg, navSelectedFg, navBar ui.Color
}

var (
	day = highlights{
		brand: ui.Hex("#D4F26A"), onBrand: ui.Hex("#1A2000"),
		selected: ui.Hex("#EAF3D5"), onSelected: ui.Hex("#2A3500"),
		standby: ui.Hex("#47728A"), connecting: ui.Hex("#B35E00"), offline: ui.Hex("#75787B"),
		folder: folderPalettes[0].day,
	}
	night = highlights{
		brand: ui.Hex("#C6EB5E"), onBrand: ui.Hex("#1A2000"),
		selected: ui.Hex("#2B351D"), onSelected: ui.Hex("#DCEBA8"),
		standby: ui.Hex("#91BBD0"), connecting: ui.Hex("#FFCA7A"), offline: ui.Hex("#8E9195"),
		folder: folderPalettes[0].night,
	}
	daySurfaces = surfacePalette{
		canvas:        ui.Hex("#F0F1F2"),
		pane:          ui.Hex("#F7F8F8"),
		elevated:      ui.Hex("#FFFFFF"),
		subtle:        ui.Hex("#EDEFF0"),
		borderSubtle:  ui.Hex("#E7E9EA"),
		borderStrong:  ui.Hex("#D9DCDE"),
		rimHighlight:  ui.RGBA(255, 255, 255, .72),
		backdrop:      ui.RGBA(15, 16, 17, .26),
		shadowCard:    ui.RGBA(15, 16, 17, .05),
		shadowDialog:  ui.RGBA(15, 16, 17, .18),
		navSelectedBg: ui.Hex("#FFFFFF"),
		navSelectedFg: ui.Hex("#1A1C1E"),
		navBar:        ui.Hex("#4A6B00"),
	}
	nightSurfaces = surfacePalette{
		canvas:        ui.Hex("#0E0F11"),
		pane:          ui.Hex("#131517"),
		elevated:      ui.Hex("#1F2125"),
		subtle:        ui.Hex("#111315"),
		borderSubtle:  ui.Hex("#292C30"),
		borderStrong:  ui.Hex("#383B40"),
		rimHighlight:  ui.RGBA(255, 255, 255, .07),
		backdrop:      ui.RGBA(0, 0, 0, .54),
		shadowCard:    ui.RGBA(0, 0, 0, .34),
		shadowDialog:  ui.RGBA(0, 0, 0, .52),
		navSelectedBg: ui.Hex("#222428"),
		navSelectedFg: ui.Hex("#E6E7E3"),
		navBar:        ui.Hex("#C6EB5E"),
	}
	lightTheme, darkTheme = newDesktopTheme(false), newDesktopTheme(true)
)

func accents(t *ui.Theme) highlights {
	if t.Dark {
		return night
	}
	return day
}

func surfaces(t *ui.Theme) surfacePalette {
	if t.Dark {
		return nightSurfaces
	}
	return daySurfaces
}

func newDesktopTheme(dark bool) *ui.Theme {
	t := ui.LightTheme()
	if dark {
		t = ui.DarkTheme()
		t.Background, t.Surface, t.Border = ui.Hex("#0F1011"), ui.Hex("#18191B"), ui.Hex("#2E3033")
		t.SurfaceHover, t.SurfacePressed = ui.Hex("#26272A"), ui.Hex("#34363A")
		t.Text, t.TextMuted = ui.Hex("#E6E7E3"), ui.Hex("#A9ACAF")
		t.Accent, t.AccentText = t.Text, t.Surface
		t.AccentHover, t.AccentPressed = ui.Hex("#F7F7F5"), ui.Hex("#C4C7C5")
		t.Success, t.Warning, t.Danger = night.brand, ui.Hex("#FFCA7A"), ui.Hex("#FFB4AB")
	} else {
		t.Background, t.Surface, t.Border = ui.Hex("#F4F5F6"), ui.Hex("#FFFFFF"), ui.Hex("#E2E5E7")
		t.SurfaceHover, t.SurfacePressed = ui.Hex("#E9ECEE"), ui.Hex("#DFE3E6")
		t.Text, t.TextMuted = ui.Hex("#1A1C1E"), ui.Hex("#5C5F62")
		t.Accent, t.AccentText = ui.Hex("#1F2328"), ui.Hex("#F7F7F5")
		t.AccentHover, t.AccentPressed = ui.Hex("#34383C"), ui.Hex("#0F1011")
		t.Success, t.Warning, t.Danger = ui.Hex("#4A6B00"), ui.Hex("#92400E"), ui.Hex("#B3261E")
	}
	t.Focus, t.FocusRingWidth, t.Selection = t.Success, 2, t.Success.Alpha(.24)
	t.FontSize, t.Radius = bodySize, buttonRadius
	return t
}

func subtleDivider(c *ui.Context) ui.Element {
	return ui.Divider(c).Background(surfaces(c.Theme()).borderSubtle)
}

func progressBar(c *ui.Context, fraction float64) ui.Element {
	t := c.Theme()
	sf := surfaces(t)
	a := accents(t)
	clamped := float32(max(0.0, min(1.0, fraction)))
	bar := ui.Box(c).Height(6).Radius(3)
	smooth := bar.AnimateTo("progress", clamped, motionQuick)
	bar.Draw(func(p *ui.Painter, r ui.Rect) {
		rad := r.H / 2
		p.Fill(r, sf.subtle, rad)
		if smooth <= 0 {
			return
		}
		w := max(r.H, r.W*smooth)
		if w > r.W {
			w = r.W
		}
		fillRect := ui.Rect{X: r.X, Y: r.Y, W: w, H: r.H}
		p.FillGradient(fillRect, ui.LinearGradient{
			From:  t.Success,
			To:    t.Success.Mix(a.brand, .32),
			Angle: 90,
			Oklab: true,
		}, rad)
		if clamped > 0 && clamped < 1 && !motionDisabled(p) {
			p.AnimationFrameRate(30)
			const period = 1600 * time.Millisecond
			phase := float32(p.Now().UnixNano()%int64(period)) / float32(period)
			sheenW := min(float32(72), max(float32(28), w*.35))
			x := r.X - sheenW + (w+sheenW)*phase
			p.Clip(fillRect, rad, func() {
				p.FillGradient(ui.Rect{X: x, Y: r.Y, W: sheenW, H: r.H}, ui.LinearGradient{
					Angle: 90,
					Stops: []ui.GradientStop{
						{Color: ui.RGBA(255, 255, 255, 0), At: 0},
						{Color: ui.RGBA(255, 255, 255, .26), At: .5},
						{Color: ui.RGBA(255, 255, 255, 0), At: 1},
					},
				}, 0)
			})
		}
	})
	return bar
}

func indeterminateBar(c *ui.Context) ui.Element {
	t := c.Theme()
	sf := surfaces(t)
	a := accents(t)
	return ui.Box(c).FillWidth().Height(4).Radius(2).Draw(func(p *ui.Painter, r ui.Rect) {
		rad := r.H / 2
		p.Fill(r, sf.subtle, rad)
		segW := max(float32(48), r.W*.28)
		pos := float32(.36)
		if !motionDisabled(p) {
			p.AnimationFrameRate(30)
			const period = 1500 * time.Millisecond
			phase := float32(p.Now().UnixNano()%int64(period)) / float32(period)
			pos = 0.5 - 0.5*float32(math.Cos(float64(phase)*2*math.Pi))
		}
		x := r.X + (r.W-segW)*pos
		p.Clip(r, rad, func() {
			p.FillGradient(ui.Rect{X: x, Y: r.Y, W: segW, H: r.H}, ui.LinearGradient{
				Angle: 90,
				Oklab: true,
				Stops: []ui.GradientStop{
					{Color: t.Success.Alpha(0), At: 0},
					{Color: t.Success.Mix(a.brand, .25), At: .5},
					{Color: t.Success.Alpha(0), At: 1},
				},
			}, rad)
		})
	})
}

func dropColor(t *ui.Theme) ui.Color { return accents(t).selected.Mix(t.Success, .08) }

func dropHighlight(t *ui.Theme, zone ui.Element) ui.Element {
	return zone.Background(dropColor(t)).Border(1, t.Success)
}

func labelWidth(c *ui.Context, label string, size float32, weight int) float32 {
	w, _ := c.MeasureText(0, ui.Span{Text: label, Size: size, Weight: weight})
	return float32(math.Ceil(float64(w)))
}

func titleText(c *ui.Context, label string, size float32) ui.Element {
	return ui.Text(c, label).FontSize(size).FontWeight(semiBold).LetterSpacing(size * titleTracking)
}

func metadata(c *ui.Context, label string) ui.Element {
	return ui.Text(c, label).Font("monospace").FontSize(captionSize).TextColor(c.Theme().TextMuted).SingleLine()
}

func countBadge(c *ui.Context, label string) {
	t := c.Theme()
	ui.Box(c).Shrink(0).Padding(2, 6).Radius(badgeRadius).Background(tint(t, t.TextMuted)).Children(func() {
		ui.Text(c, label).FontSize(captionSize).FontWeight(500).TextColor(t.TextMuted).SingleLine().
			ContentTransition(numericRoll(false))
	})
}

func tint(t *ui.Theme, fg ui.Color) ui.Color {
	if t.Dark {
		return t.Surface.Mix(fg, .17)
	}
	return t.Surface.Mix(fg, .10)
}

func dialogBackdropColor(t *ui.Theme) ui.Color {
	return surfaces(t).backdrop
}

func dialogSurface(t *ui.Theme, element ui.Element) ui.Element {
	sf := surfaces(t)
	el := element.Background(t.Surface).Radius(18).Border(1, sf.borderStrong).
		Shadow(0, 16, 40, -8, sf.shadowDialog)
	if t.Dark {
		el.InsetShadow(0, 1, 0, 0, sf.rimHighlight)
	}
	return el
}

func dialogBody(c *ui.Context) ui.Element {
	w, _ := c.Size()
	pad := float32(gutter)
	if w < sidebarAt {
		pad = spaceM
	}
	return dialogSurface(c.Theme(), ui.Scroll(c)).Width(min(w-24, 440)).MaxHeightPercent(100).Padding(pad).Gap(spaceM).
		AlignItems(ui.Center)
}

func badge(c *ui.Context, label string, fg ui.Color) {
	ui.Row(c).Shrink(0).Radius(badgeRadius).Background(tint(c.Theme(), fg)).Padding(4, 8).Children(func() {
		ui.Text(c, label).FontSize(captionSize).FontWeight(550).TextColor(fg).SingleLine()
	})
}

func statusDotMark(c *ui.Context, dotColor ui.Color, pulse bool) {
	dot := ui.Box(c).Size(statusDot+4, statusDot+4).Shrink(0).Center()
	dot.Draw(func(p *ui.Painter, r ui.Rect) {
		cx, cy := r.X+r.W/2, r.Y+r.H/2
		if pulse && !motionDisabled(p) {
			p.AnimationFrameRate(24)
			const period = 1800 * time.Millisecond
			phase := float32(p.Now().UnixNano()%int64(period)) / float32(period)
			halo := 0.5 - 0.5*float32(math.Cos(float64(phase)*2*math.Pi))
			hr := float32(statusDot)/2 + 2.2*halo
			p.Fill(ui.Rect{X: cx - hr, Y: cy - hr, W: hr * 2, H: hr * 2}, dotColor.Alpha(.30*(1-.45*halo)), hr)
		}
		d := float32(statusDot)
		p.Fill(ui.Rect{X: cx - d/2, Y: cy - d/2, W: d, H: d}, dotColor, d/2)
	})
}

func statusPill(c *ui.Context, dotColor ui.Color, label string, tooltip string, pulse bool) {
	t := c.Theme()
	ui.Row(c).Shrink(0).AlignItems(ui.Center).Gap(6).Radius(badgeRadius).
		Background(tint(t, dotColor)).Padding(3, 8).Tooltip(tooltip).Children(func() {
		statusDotMark(c, dotColor, pulse)
		ui.Text(c, label).Shrink(0).SingleLine().FontSize(captionSize).FontWeight(500).TextColor(dotColor)
	})
}

func inlineBanner(c *ui.Context, key string, shape *ui.SVG, text string, fg ui.Color) {
	if text == "" {
		return
	}
	t := c.Theme()
	row := ui.Row(c.Key("banner:"+key)).FillWidth().Shrink(0).AlignItems(ui.Center).Gap(spaceS).
		Radius(cardRadius).Padding(8, spaceM).Background(tint(t, fg)).Border(1, fg.Alpha(.18)).
		Transition(activeTransition(collapseTransition))
	row.Children(func() {
		if shape != nil {
			icon(c, shape, toolIconSize, fg)
		}
		ui.Text(c, text).Grow(1).MinWidth(0).MaxLines(3).FontSize(bodySize).TextColor(fg).Tooltip(text)
	})
}

func inset(c *ui.Context) ui.Element {
	t := c.Theme()
	sf := surfaces(t)
	return ui.Column(c).Width(dialogWidth).Radius(14).Background(sf.subtle).Border(1, sf.borderSubtle).
		Padding(10, spaceL).Gap(spaceS)
}

func sheetTitle(c *ui.Context, shape *ui.SVG, title string) {
	ui.Row(c).Width(dialogWidth).Center().Gap(10).Children(func() {
		icon(c, shape, 24, c.Theme().Accent)
		ui.Text(c, title).MaxLines(2).MinWidth(0).Tooltip(title).FontSize(dialogSize).Bold().TextAlign(ui.Center).Balance()
	})
}

type buttonStyle int

const (
	primary buttonStyle = iota
	secondary
	ghost
	dangerGhost
	warningGhost
	dangerText
	destructive
)

func (style buttonStyle) button(c *ui.Context, label string, disabled bool) ui.Element {
	return style.iconButton(c, nil, label, disabled)
}

func (style buttonStyle) tool(c *ui.Context, icon *ui.SVG, label string, disabled bool) ui.Element {
	return style.iconButton(c, icon, label, disabled).Height(toolHeight).PaddingX(spaceS)
}

func (style buttonStyle) iconButton(c *ui.Context, icon *ui.SVG, label string, disabled bool) ui.Element {
	t := c.Theme()
	sf := surfaces(t)
	b := ui.ButtonBase(c).Gap(toolIconGap).Label(label).Height(buttonHeight).PaddingX(spaceM).
		Radius(buttonRadius).Disabled(disabled).DimDisabled(false)
	fg, bg := t.Text, ui.Transparent
	borderColor := ui.Transparent
	hover := b.Hovered() || b.FocusVisible()
	pressed := !disabled && b.Pressed()
	switch {
	case disabled:
		fg = t.TextMuted.Mix(t.Surface, .22)
		if style == primary || style == secondary {
			bg = t.Border
		}
		if style == secondary {
			borderColor = t.Border
		}
	case style == destructive:
		fg, bg = t.AccentText, t.Danger
		if hover || pressed {
			bg = bg.Mix(t.Text, .12)
		}
	case style == primary:
		fg, bg = t.AccentText, t.Accent
		if pressed {
			bg = t.AccentPressed
		} else if hover {
			bg = t.AccentHover
		}
	case style == dangerText:
		fg = t.Danger
		if hover || pressed {
			bg = tint(t, fg)
		}
	case style == warningGhost:
		fg = t.Warning
		if hover || pressed {
			bg = tint(t, fg)
		}
	case style == dangerGhost:
		fg = t.TextMuted
		if hover || pressed {
			fg = t.Danger
			bg = tint(t, fg)
		}
	default:
		if style == secondary {
			bg = sf.elevated
			borderColor = sf.borderStrong
		} else {
			fg = t.TextMuted
		}
		if pressed {
			bg = t.SurfacePressed
		} else if hover {
			bg = t.SurfaceHover
			if style == ghost {
				fg = t.Text
			}
		}
	}
	animBg := b.AnimateColor("bg", bg, activeAnim(motionQuick))
	animFg := b.AnimateColor("fg", fg, activeAnim(motionQuick))
	b.Background(animBg)
	if borderColor != ui.Transparent {
		b.Border(1, b.AnimateColor("bd", borderColor, activeAnim(motionQuick)))
	}
	if style == primary && !disabled {
		b.Shadow(0, 1, 2, 0, sf.shadowCard)
	}
	scale := float32(1)
	if pressed && !appReduceMotion {
		scale = 0.98
	}
	b.AnimatePose(ui.Pose{Scale: scale}, activeAnim(motionTactile))
	b.Children(func() {
		if icon != nil {
			ui.Icon(c, icon).Size(toolIconSize, toolIconSize).TextColor(animFg).ContentTransition(activeContent(iconSwapTransition))
		}
		if label != "" {
			ui.Text(c, label).SingleLine().FontSize(bodySize).FontWeight(500).TextColor(animFg)
		}
	})
	return b
}

func (style buttonStyle) compact(c *ui.Context, label string, disabled bool) ui.Element {
	return style.button(c, label, disabled).Height(compactHeight).PaddingX(spaceS)
}

func dropSurface(c *ui.Context, over bool) ui.Element {
	t := c.Theme()
	sf := surfaces(t)
	targetBg := t.Surface
	targetBorder := sf.borderStrong
	if over {
		targetBg = dropColor(t)
		targetBorder = t.Success
	}
	zone := ui.Column(c).FillWidth().Radius(panelRadius)
	bg := zone.AnimateColor("drop-bg", targetBg, motionQuick)
	border := zone.AnimateColor("drop-bd", targetBorder, motionQuick)
	zone.Background(bg).Draw(func(p *ui.Painter, r ui.Rect) {
		dot := t.Text.Alpha(.055)
		if over {
			dot = t.Success.Alpha(.14)
		}
		for y := r.Y + spaceS; y < r.Y+r.H-spaceXS; y += spaceL {
			for x := r.X + spaceS; x < r.X+r.W-spaceXS; x += spaceL {
				p.Fill(ui.Rect{X: x, Y: y, W: 1, H: 1}, dot, .5)
			}
		}
		if over {
			var path ui.Path
			rad := float32(panelRadius)
			inset := float32(1)
			x0, y0, x1, y1 := r.X+inset, r.Y+inset, r.X+r.W-inset, r.Y+r.H-inset
			path.MoveTo(x0+rad, y0).LineTo(x1-rad, y0).QuadTo(x1, y0, x1, y0+rad).
				LineTo(x1, y1-rad).QuadTo(x1, y1, x1-rad, y1).
				LineTo(x0+rad, y1).QuadTo(x0, y1, x0, y1-rad).
				LineTo(x0, y0+rad).QuadTo(x0, y0, x0+rad, y0).Close()
			phase := float32(0)
			if !motionDisabled(p) {
				p.AnimationFrameRate(30)
				phase = float32((p.Now().UnixNano() / 35_000_000) % 16)
			}
			path.Dash(phase, 7, 5)
			p.StrokePath(&path, 1.5, border)
		}
	})
	if over {
		zone.Border(1, ui.Transparent)
	} else {
		zone.Border(1, border).BorderStyle(ui.BorderDashed)
	}
	return zone
}

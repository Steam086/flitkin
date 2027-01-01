package gui

import (
	"github.com/egoist/mygo/ui"

	"flitkin/internal/i18n"
)

const (
	pageDevices = iota
	pageFolders
	pageHistory
	pageShare
)

func (s *panel) pageChanged() {
	s.historyOrigin = nil
	s.dismissFinishedShare()
	s.copyStatus = nil
	if s.page == pageHistory {
		s.inbox.unread = false
		s.warningSeen = s.writeWarning
	} else {
		s.batchFilter = ""
	}
	s.dragOrder = nil
	s.cancelSelection()
	s.stopNearby()
	s.bleRetry = nearbySchedule{}
	s.selectFolderPeer(device{})
	s.grants = nil
	if s.page == pageDevices {
		s.checkPhones()
	}
	s.autoNearby()
}

type navPillMatch struct{}

func navigationPill(c *ui.Context, wide bool, match any) {
	t := c.Theme()
	sf := surfaces(t)
	pill := ui.Box(c.Key("nav-pill")).Absolute().Fill().PassThrough().ZIndex(-1).Radius(buttonRadius).
		Background(sf.navSelectedBg).Border(1, sf.borderSubtle).Shadow(0, 1, 2, 0, sf.shadowCard).
		Transition(sharedPillTransition(match))
	if wide {
		pill.Draw(func(p *ui.Painter, r ui.Rect) {
			barH := float32(16)
			p.Fill(ui.Rect{X: r.X + 2, Y: r.Y + (r.H-barH)/2, W: 3, H: barH}, sf.navBar, 1.5)
		})
	}
}

func navLabels(c *ui.Context, labels []string, available float32) ([]string, bool) {
	width := func(tabs []string) float32 {
		needed := float32((len(tabs) - 1) * spaceXS)
		for _, text := range tabs {
			needed += 2*spaceS + labelWidth(c, text, c.Theme().FontSize, semiBold)
		}
		return needed
	}
	tabs := width(labels)
	tools := float32(4*spaceS) + labelWidth(c, i18n.Text("settings.title"), bodySize, 500) +
		labelWidth(c, i18n.Text("nav.about"), bodySize, 500)
	if tabs+tools <= available {
		return labels, false
	}
	available -= 2 * toolHeight
	if tabs <= available {
		return labels, true
	}
	short := []string{labels[0], labels[1], i18n.Text("nav.history"), i18n.Text("nav.share")}
	if width(short) <= available {
		return short, true
	}
	return nil, true
}

func (s *panel) navigation(c *ui.Context, wide bool) {
	if s.sending == nil && !s.preparing && !s.shareLive() && !s.folderLocked() && s.viewer == nil && s.picker == nil && !s.appearance.open && c.Shortcut(ui.Cmd, ui.KeyK) && !c.ShortcutRepeated() {
		if s.page != pageFolders {
			s.page = pageFolders
			s.pageChanged()
		}
		if s.center == nil || s.browser != nil || !s.center.allLocations() {
			s.showLocations()
		}
		s.center.focus = true
	}
	t := c.Theme()
	sf := surfaces(t)
	bar := c.TitleBar()
	nav := ui.Column(c).Shrink(0)
	labels := []string{i18n.Text("nav.devices"), i18n.Text("nav.folders"), i18n.Text("history.title"), i18n.Text("share.title")}
	visible, compactTools := labels, false
	if wide {
		nav.Width(sidebarWidth).FillHeight().PaddingX(spaceM).PaddingBottom(spaceL).Gap(spaceS)
		if !c.Vibrancy() || s.prefs.SolidSidebar {
			nav.Background(sf.canvas)
		} else {
			nav.Background(sf.canvas.Alpha(.32))
		}
	} else {
		h := float32(navHeight)
		leftPad := float32(spaceS)
		rightPad := float32(spaceS)
		if bar.Height > 0 {
			h = max(h, bar.Height)
			if bar.Left > 0 {
				leftPad = bar.Left + spaceS
			}
			if bar.Right > 0 {
				rightPad = bar.Right + spaceS
			}
			nav.DragWindow()
		}
		width, _ := c.Size()
		visible, compactTools = navLabels(c, labels, width-leftPad-rightPad)
		nav.Row().FillWidth().Height(h).Padding(0, rightPad, 0, leftPad).Background(t.Surface).AlignItems(ui.Center)
	}
	nav.Children(func() {
		if wide {
			if bar.Bottom > 0 {
				ui.Box(c).FillWidth().Height(bar.Bottom).DragWindow()
			}
			brandH := float32(headerHeight)
			if bar.Bottom > 0 {
				brandH = 44
			}
			ui.Row(c).FillWidth().Height(brandH).AlignItems(ui.Center).Gap(10).PaddingX(spaceS).DragWindow().Children(func() {
				brandMark(c, 28)
				ui.Row(c).AlignItems(ui.Center).Children(func() {
					titleText(c, i18n.Text("brand.start"), brandSize).FontWeight(700)
					ui.Text(c, i18n.Text("brand.end")).FontSize(brandSize).FontWeight(400).LetterSpacing(brandSize * titleTracking).TextColor(t.TextMuted)
				})
			})
		}
		icons := []*ui.SVG{devicesIcon, folderIcon, historyIcon, qrIcon}
		tabs := ui.TabsBase(c, &s.page, len(labels))
		if wide {
			tabs.List.Column().FillWidth().FocusGroup(ui.Vertical).Orientation(ui.Vertical)
		}
		tabs.List.Bind(&s.pageTabs).Disabled(s.preparing || s.shareLive() || s.folderLocked()).Gap(spaceXS).Children(func() {
			for i, label := range labels {
				tab := tabs.Tab(i).Label(label).Height(buttonHeight).AlignItems(ui.Center).PaddingX(spaceM).Gap(10).Radius(buttonRadius)
				if wide {
					tab.FillWidth().Padding(0, spaceM, 0, spaceS).Gap(spaceS)
				} else {
					tab.PaddingX(spaceS)
					if visible == nil || visible[i] != label {
						tab.Tooltip(label)
					}
				}
				if i == pageFolders && s.sending != nil {
					tab.Disabled(true).DimDisabled(!s.fileSendStarting()).Tooltip(i18n.Text("nav.folderBusy"))
				}
				active := i == s.page
				targetFg := t.Text.Mix(t.TextMuted, .45)
				targetBg := ui.Transparent
				if active {
					targetFg = sf.navSelectedFg
				} else if tab.Hovered() {
					targetFg = t.Text
					targetBg = t.SurfaceHover
				}
				fg := tab.AnimateColor("nav-fg", targetFg, motionQuick)
				if !active {
					tab.Background(tab.AnimateColor("nav-bg", targetBg, motionQuick))
				}
				tab.Children(func() {
					if active {
						navigationPill(c, wide, navPillMatch{})
					}
					if wide || visible == nil {
						iconFg := fg
						if active {
							iconFg = sf.navBar
						} else if !tab.Hovered() {
							iconFg = t.TextMuted
						}
						shape := icons[i]
						if i == pageHistory && s.writeWarning {
							shape, iconFg = warningIcon, t.Danger
						}
						ui.Icon(c, shape).Size(iconSize, iconSize).TextColor(iconFg)
					}
					weight := 500
					if active {
						weight = semiBold
					}
					if visible != nil {
						ui.Text(c, visible[i]).SingleLine().FontWeight(weight).TextColor(fg)
					}
					if i == pageHistory && s.writeWarning {
						text := i18n.Text("history.unsaved")
						tab.Tooltip(text).Description(text)
						if !wide && visible != nil {
							ui.Box(c).Absolute().Top(3).Right(1).Size(11, 11).PassThrough().Children(func() { icon(c, warningIcon, 11, t.Danger) })
						}
					} else if i == pageHistory && s.inbox.unread {
						ui.Box(c).Absolute().Right(6).Top(6).Size(7, 7).Radius(3.5).Background(t.Success).Label(i18n.Text("nav.unread"))
					}
				})
			}
		})
		if tabs.List.Changed() {
			origin := s.historyOrigin
			s.pageChanged()
			if s.page == pageFolders {
				if origin != nil {
					s.resumeFileSearch(origin)
				} else {
					s.showLocations()
				}
			}
		}
		ui.Spacer(c)
		if wide {
			subtleDivider(c).MarginY(spaceXS)
		}
		tool := func(shape *ui.SVG, name, title string) ui.Element {
			if compactTools {
				return ghost.tool(c, shape, "", false).Label(title).Tooltip(title).Width(toolHeight)
			}
			if !wide {
				shape = nil
			}
			return ghost.tool(c, shape, name, false).Label(title)
		}
		button := tool(settingsIcon, i18n.Text("settings.title"), i18n.Text("settings.title"))
		if wide {
			button.FillWidth().Justify(ui.Start).PaddingX(spaceS + 1).Gap(spaceS + 1)
		}
		if button.Clicked() {
			s.settingsPage = settingsGeneral
			s.daemon.feedback = ""
			s.appearance.open = true
			s.noticeResult = ""
			s.refreshPermissions()
		}
		footer := ui.Row(c).AlignItems(ui.Center)
		if wide {
			footer.FillWidth()
		}
		footer.Children(func() {
			aboutBtn := tool(infoIcon, i18n.Text("nav.about"), i18n.Text("about.title"))
			if wide {
				aboutBtn.PaddingX(spaceS + 1).Gap(spaceS + 1)
			}
			if aboutBtn.Clicked() {
				s.about = true
			}
			if wide {
				ui.Spacer(c)
				metadata(c, i18n.Text("brand.release", desktopVersion)).MarginRight(spaceS)
			}
		})
	})
}

func brandMark(c *ui.Context, size float32) {
	ui.Box(c).Size(size, size).Radius(size*.3).Background(day.brand).
		InsetShadow(0, 1, 0, 0, ui.RGBA(255, 255, 255, .45)).
		Center().Children(func() { icon(c, brandIcon, size*.75, day.onBrand) })
}

func (s *panel) aboutView(c *ui.Context) {
	dialogBody(c).Gap(spaceL).Children(func() {
		brandMark(c, 64)
		ui.Text(c, i18n.Text("app.name")).FontSize(dialogSize).Bold()
		badge(c, i18n.Text("about.version", desktopVersion), c.Theme().Accent)
		ui.Text(c, i18n.Text("about.summary")).MaxWidth(dialogWidth).Balance().TextAlign(ui.Center).TextColor(c.Theme().TextMuted)
		if len(s.localPin) == 64 {
			inset(c).AlignItems(ui.Center).Gap(spaceXS).Children(func() {
				metadata(c, i18n.Text("about.fingerprint"))
				for _, line := range []string{s.localPin[:32], s.localPin[32:]} {
					ui.Text(c, line).Font("monospace").FontSize(captionSize)
				}
			})
		}
		if primary.button(c, i18n.Text("action.ok"), false).MinWidth(pickerMinWidth).Clicked() || c.Shortcut(0, ui.KeyEnter) {
			s.about = false
		}
	})
}

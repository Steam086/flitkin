package gui

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"flitkin/internal/api"
	"flitkin/internal/diag"
	fileops "flitkin/internal/files"
	"flitkin/internal/i18n"
)

type appearanceSettings struct {
	mode          mygo.ThemeSource
	path          string
	open, unsaved bool
}

func loadAppearance(dir string) appearanceSettings {
	a := appearanceSettings{mode: mygo.ThemeSystem}
	if dir == "" {
		return a
	}
	a.path = filepath.Join(dir, "appearance")
	if data, err := fileops.ReadMetadata(a.path, smallSettingBytes); err == nil {
		switch mode := mygo.ThemeSource(strings.TrimSpace(string(data))); mode {
		case mygo.ThemeLight, mygo.ThemeDark:
			a.mode = mode
		}
	} else if !os.IsNotExist(err) {
		diag.Warn(diag.Preferences, err)
	}
	return a
}

func (a *appearanceSettings) save() error {
	return saveSetting(a.path, []byte(a.mode), smallSettingBytes)
}

func (a *appearanceSettings) theme(systemDark bool) *ui.Theme {
	if a.mode == mygo.ThemeDark || (a.mode != mygo.ThemeLight && systemDark) {
		return darkTheme
	}
	return lightTheme
}

type (
	settingsPillMatch struct{}
	densityPillMatch  struct{}
	motionPillMatch   struct{}
	inboxDurMatch     struct{}
)

const (
	settingsGeneral = iota
	settingsInterface
	settingsInbox
	settingsLists
	settingsService
	settingsLogs
)

const settingsWidth = 720

func (s *panel) appearanceDialog(c *ui.Context) {
	a, p, t := &s.appearance, &s.prefs, c.Theme()
	w, h := c.Size()
	bar := c.TitleBar()
	top := max(bar.Height, bar.Bottom) + spaceS
	available := w - 2*spaceM
	wide := available >= 640
	var sheetW, sheetH, pad float32 = min(available, settingsWidth), 560, 20
	if !wide {
		sheetW, pad = min(available, 568), spaceM
		sheetH += buttonHeight + 2*spaceXS + 1
	}
	sheetH = min(sheetH, h-top-spaceS)
	ui.DialogBase(c, &a.open, func(back, dialog ui.Element) {
		back.Background(dialogBackdropColor(t)).PaddingTop(max(0, 2*top+sheetH-h))
		dialogSurface(t, dialog).Label(i18n.Text("settings.title")).Column().Size(sheetW, sheetH).
			Transition(activeTransition(dialogTransition))

		ui.Row(c).FillWidth().Shrink(0).Padding(spaceM, pad).AlignItems(ui.Center).Gap(spaceM).Children(func() {
			medallion(c, settingsIcon, 36, t.Accent)
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				titleText(c, i18n.Text("settings.title"), headingSize+2).SingleLine()
				ui.Text(c, i18n.Text("settings.subtitle")).FontSize(captionSize).TextColor(t.TextMuted).MaxLines(2)
			})
			if ghost.compact(c, i18n.Text("welcome.guide"), s.discoveryDimmed() || s.shareActive()).
				Disabled(s.discoveryLocked() || s.shareActive()).DimDisabled(false).Clicked() {
				a.open = false
				s.welcome = &welcomeGuide{}
				c.Invalidate()
			}
			closeBtn := ui.ButtonBase(c).Label(i18n.Text("settings.close")).Tooltip(i18n.Text("action.closeEsc")).Size(28, 28).Radius(7)
			if closeBtn.Hovered() || closeBtn.FocusVisible() {
				closeBtn.Background(t.SurfaceHover)
			}
			closeBtn.Children(func() { icon(c, closeRouteIcon, 16, t.TextMuted) })
			if closeBtn.Clicked() {
				a.open = false
				c.Invalidate()
			}
		})
		subtleDivider(c)

		body := ui.Column(c).Grow(1).MinHeight(0).FillWidth()
		if wide {
			body.Row()
		}
		body.Children(func() {
			s.settingsNavigation(c, wide)
			content := ui.Scroll(c.Key(s.settingsPage)).Grow(1).Basis(0).MinWidth(0).MinHeight(0).Padding(spaceL, pad).Gap(spaceL)
			if wide {
				content.FillHeight()
			} else {
				content.FillWidth()
			}
			if s.settingsPage == settingsInbox || s.settingsPage == settingsLists && sheetH < 540 {
				content.PaddingY(spaceS).Gap(spaceS)
			}
			content.Children(func() {
				switch s.settingsPage {
				case settingsGeneral:
					s.generalSettings(c)
				case settingsInterface:
					s.interfaceSettings(c)
				case settingsInbox:
					s.inboxSettings(c)
				case settingsLists:
					s.listSettings(c)
				case settingsService:
					s.serviceSettings(c)
				case settingsLogs:
					s.diagnosticExport(c)
				}
			})
		})

		subtleDivider(c)
		ui.Row(c).FillWidth().Shrink(0).Padding(spaceM, pad).AlignItems(ui.Center).Gap(spaceS).Children(func() {
			atDefault := a.mode == mygo.ThemeSystem && p.isDefault() && s.language.choice == ""
			if ghost.compact(c, i18n.Text("settings.defaults"), atDefault).Clicked() {
				a.mode = mygo.ThemeSystem
				if s.win != nil {
					mygo.Theme.SetSource(a.mode)
				}
				s.saveAppearance()
				p.reset()
				s.offlineOpen = false
				s.saveUIPrefs()
				if s.language.choice != "" {
					s.selectLanguage("")
				}
				c.Invalidate()
			}
			s.settingsError(c, s.settingsPage == settingsInbox)
			ui.Spacer(c)
			if primary.button(c, i18n.Text("action.done"), false).MinWidth(88).Clicked() || dialog.OverlayShortcut(0, ui.KeyEnter) {
				a.open = false
				c.Invalidate()
			}
		})
	})
}

func (s *panel) settingsError(c *ui.Context, inbox bool) {
	a, p := &s.appearance, &s.prefs
	message := ""
	switch {
	case inbox && s.inboxFolder.failed:
		message = "welcome.folderFailed"
	case (a.unsaved && a.path != "") || (p.unsaved && p.path != ""):
		message = "settings.reverted"
	case a.unsaved || p.unsaved || s.language.unsaved:
		message = "settings.saveFailed"
	}
	if message != "" {
		text := i18n.Text(message)
		ui.Text(c, text).MinWidth(0).Shrink(1).FontSize(captionSize).TextColor(c.Theme().Danger).MaxLines(2).Tooltip(text)
	}
}

func (s *panel) settingsNavigation(c *ui.Context, wide bool) {
	const settingsSidebarWidth = 188
	t := c.Theme()
	sf := surfaces(t)
	pages := [...]struct {
		label, short string
		icon         *ui.SVG
	}{
		settingsGeneral:   {"settings.general", "settings.generalShort", computerIcon},
		settingsInterface: {"settings.interface", "settings.interfaceShort", settingsIcon},
		settingsInbox:     {"settings.inbox", "settings.inboxShort", inboxIcon},
		settingsLists:     {"settings.lists", "settings.listsShort", checklistIcon},
		settingsService:   {"settings.service", "settings.serviceShort", refreshIcon},
		settingsLogs:      {"diagnostics.logsTitle", "settings.logsShort", pulseIcon},
	}
	tabs := ui.TabsBase(c, &s.settingsPage, len(pages))
	tabs.List.Gap(spaceXS).Background(sf.canvas)
	if wide {
		tabs.List.Column().Width(settingsSidebarWidth).FillHeight().Padding(spaceL, spaceS).FocusGroup(ui.Vertical).Orientation(ui.Vertical)
	} else {
		tabs.List.FillWidth().Padding(spaceXS, spaceS)
	}
	tabs.List.Children(func() {
		for i, page := range pages {
			label := i18n.Text(page.label)
			tab := tabs.Tab(i).Label(label).Height(buttonHeight).Radius(buttonRadius).AlignItems(ui.Center)
			if wide {
				tab.FillWidth().PaddingX(spaceS).Gap(spaceS)
				const textWidth = settingsSidebarWidth - 4*spaceS - iconSize - spaceS
				if labelWidth(c, label, bodySize, semiBold) > textWidth {
					tab.Tooltip(label)
					label = i18n.Text(page.short)
				}
			} else {
				tab.Grow(1).Basis(0).MinWidth(0).Center().Tooltip(label)
				label = i18n.Text(page.short)
			}
			fg, iconColor := t.TextMuted, t.TextMuted
			weight := 500
			if i == s.settingsPage {
				fg, iconColor, weight = sf.navSelectedFg, sf.navBar, semiBold
			} else if tab.Hovered() || tab.FocusVisible() {
				fg, iconColor = t.Text, t.Text
				tab.Background(t.SurfaceHover)
			}
			tab.Children(func() {
				if i == s.settingsPage {
					navigationPill(c, wide, settingsPillMatch{})
				}
				if wide {
					icon(c, page.icon, iconSize, iconColor)
				}
				text := ui.Text(c, label).SingleLine().FontWeight(weight).TextColor(fg)
				if !wide {
					text.FontSize(captionSize)
				}
			})
		}
	})
	if wide {
		ui.Box(c).Width(1).FillHeight().Background(sf.borderSubtle)
	} else {
		subtleDivider(c)
	}
}

func (s *panel) generalSettings(c *ui.Context) {
	a, t := &s.appearance, c.Theme()
	sf := surfaces(t)
	formSection(c, i18n.Text("appearance.title"), func() {
		ui.RadioGroup(c, func() {
			for _, option := range []struct {
				mode  mygo.ThemeSource
				label string
			}{
				{mygo.ThemeSystem, i18n.Text("appearance.system")}, {mygo.ThemeLight, i18n.Text("appearance.light")}, {mygo.ThemeDark, i18n.Text("appearance.dark")},
			} {
				card := ui.RadioBase(c, &a.mode, option.mode).Label(option.label).Column().Grow(1).Basis(0).MinWidth(0).
					Padding(spaceS).Gap(spaceS).Radius(12).AlignItems(ui.Center)
				if card.Changed() {
					if s.win != nil {
						mygo.Theme.SetSource(a.mode)
					}
					s.saveAppearance()
					c.Invalidate()
				}
				selected := a.mode == option.mode
				targetFg, targetBg, targetBd := t.TextMuted, ui.Transparent, sf.borderSubtle
				if selected {
					targetFg, targetBg, targetBd = accents(t).onSelected, accents(t).selected, t.Success
				} else if card.Hovered() {
					targetFg, targetBg, targetBd = t.Text, t.SurfaceHover, sf.borderStrong
				}
				fg := card.AnimateColor("ap-fg", targetFg, activeAnim(motionQuick))
				card.Background(card.AnimateColor("ap-bg", targetBg, activeAnim(motionQuick))).
					Border(1, card.AnimateColor("ap-bd", targetBd, activeAnim(motionQuick)))
				card.Children(func() {
					appearancePreview(c, option.mode)
					if selected {
						ui.Box(c).Absolute().Top(4).Right(4).Size(16, 16).Radius(8).Center().Background(t.Success).Border(1, accents(t).selected).Children(func() {
							icon(c, checkIcon, 12, t.Surface)
						})
					}
					ui.Text(c, option.label).TextColor(fg).FontWeight(500).SingleLine()
				})
			}
		}).Row().FillWidth().Gap(spaceS).Label(i18n.Text("appearance.mode"))
	})

	s.languagePicker(c)
}

func (s *panel) interfaceSettings(c *ui.Context) {
	p := &s.prefs
	formSection(c, i18n.Text("settings.interface"), func() {
		settingsCard(c).Children(func() {
			density := p.densityValue()
			settingsSegmentRow(c, i18n.Text("settings.density"), i18n.Text("settings.compactHint"), "density", densityPillMatch{}, &density, []segmentChoice[string]{
				{densityComfortable, i18n.Text("settings.comfortable")},
				{densityCompact, i18n.Text("settings.compact")},
			}, func(next string) {
				if next == densityCompact {
					p.Density = densityCompact
				} else {
					p.Density = ""
				}
				s.saveUIPrefs()
				c.Invalidate()
			})
			subtleDivider(c)
			motionVal := 0
			if p.ReducedMotion {
				motionVal = 1
			}
			settingsSegmentRow(c, i18n.Text("settings.motion"), i18n.Text("settings.motionHint"), "motion", motionPillMatch{}, &motionVal, []segmentChoice[int]{
				{0, i18n.Text("settings.full")},
				{1, i18n.Text("settings.reduced")},
			}, func(next int) {
				p.ReducedMotion = next == 1
				s.saveUIPrefs()
				c.Invalidate()
			})
			subtleDivider(c)
			glassOn := !p.SolidSidebar
			glassHint := i18n.Text("settings.glassHint")
			if !c.Vibrancy() && !p.SolidSidebar {
				glassHint = i18n.Text("settings.glassAvailable")
			}
			settingsToggleRow(c, "sidebar-glass", i18n.Text("settings.glass"), glassHint, &glassOn, func(v bool) {
				p.SolidSidebar = !v
				s.saveUIPrefs()
				c.Invalidate()
			})
		})
	})
}

func (s *panel) inboxSettings(c *ui.Context) {
	if s.inboxFolder.path != "" {
		s.inboxFolderRow(c, true)
	}
	if s.notifications.query != nil {
		settingsCard(c).Children(func() {
			s.notificationRow(c)
			if s.bluetooth.query != nil {
				subtleDivider(c)
				s.permissionRow(c, &s.bluetooth, "bluetooth.title", "bluetooth.allow")
				ui.Text(c, i18n.Text("bluetooth.hint")).FillWidth().Padding(0, spaceM, spaceM, spaceM).FontSize(captionSize).TextColor(c.Theme().TextMuted)
			}
		})
	}
	settingsCard(c).Children(func() { s.inboxOptions(c) })
	if s.notifications.query != nil {
		s.noticeOptions(c)
	}
}

func (s *panel) inboxOptions(c *ui.Context) {
	p := &s.prefs
	showOverlay := !p.HideInboxOverlay
	settingsToggleRow(c, "inbox-overlay", i18n.Text("settings.overlay"), i18n.Text("settings.overlayHint"), &showOverlay, func(v bool) {
		p.HideInboxOverlay = !v
		s.saveUIPrefs()
		c.Invalidate()
	}).MinHeight(s.inboxRowHeight(c))
	if !p.HideInboxOverlay || s.welcome != nil {
		subtleDivider(c)
		secs := p.inboxSecondsValue()
		settingsSegmentRow(c, i18n.Text("settings.duration"), i18n.Text("settings.durationHint"), "inbox-dur", inboxDurMatch{}, &secs, []segmentChoice[int]{
			{5, i18n.Text("settings.seconds", 5)},
			{8, i18n.Text("settings.seconds", 8)},
			{12, i18n.Text("settings.seconds", 12)},
		}, func(next int) {
			if next == 8 {
				p.InboxSeconds = 0
			} else {
				p.InboxSeconds = next
			}
			s.saveUIPrefs()
			c.Invalidate()
		}).MinHeight(s.inboxRowHeight(c))
	}
}

func (s *panel) listSettings(c *ui.Context) {
	p := &s.prefs
	formSection(c, i18n.Text("settings.lists"), func() {
		settingsCard(c).Children(func() {
			showMeta := !p.HideHistoryMeta
			settingsToggleRow(c, "history-meta", i18n.Text("settings.meta"), i18n.Text("settings.metaHint"), &showMeta, func(v bool) {
				p.HideHistoryMeta = !v
				s.saveUIPrefs()
				c.Invalidate()
			})
			subtleDivider(c)
			expandOff := p.ExpandOffline
			settingsToggleRow(c, "expand-offline", i18n.Text("settings.expand"), i18n.Text("settings.expandHint"), &expandOff, func(v bool) {
				p.ExpandOffline = v
				s.offlineOpen = v
				s.saveUIPrefs()
				c.Invalidate()
			})
			subtleDivider(c)
			autoFocus := !p.NoAutoFocus
			settingsToggleRow(c, "auto-focus", i18n.Text("settings.focus"), i18n.Text("settings.focusHint"), &autoFocus, func(v bool) {
				p.NoAutoFocus = !v
				s.saveUIPrefs()
				c.Invalidate()
			})
		})
	})
	formSection(c, i18n.Text("media.settings"), func() {
		settingsCard(c).Children(func() {
			thumbnails := !p.HideArtwork
			settingsToggleRow(c, "media-covers", i18n.Text("media.thumbnails"), i18n.Text("media.thumbHint"), &thumbnails, func(v bool) {
				p.HideArtwork = !v
				s.saveUIPrefs()
				c.Invalidate()
			})
			subtleDivider(c)
			ui.Row(c).FillWidth().Gap(spaceS).AlignItems(ui.Center).Padding(spaceS, spaceM).Children(func() {
				ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
					titleText(c, i18n.Text("player.default"), bodySize)
					ui.Text(c, playerName(p.Player)).TextColor(c.Theme().TextMuted).SingleLine().TruncateMiddle().Tooltip(playerName(p.Player))
				})
				if secondary.compact(c, i18n.Text("action.select"), false).Label(i18n.Text("player.choose")).Clicked() {
					s.choosePlayer(mediaOrigin{}, api.FolderItem{}, true)
				}
			})
		})
	})
}

func settingsCard(c *ui.Context) ui.Element {
	t := c.Theme()
	sf := surfaces(t)
	return ui.Column(c).FillWidth().Radius(12).Background(t.Surface).Border(1, sf.borderSubtle).Clip()
}

func settingsToggleRow(c *ui.Context, key, title, detail string, value *bool, onChange func(bool)) ui.Element {
	t := c.Theme()
	sw := ui.SwitchBase(c.Key("pref-"+key), value).Label(title).FillWidth().
		Padding(10, spaceM).AlignItems(ui.Center).Gap(spaceM)
	if sw.Hovered() {
		sw.Background(t.SurfaceHover)
	}
	sw.Children(func() {
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			ui.Text(c, title).SingleLine().FontSize(bodySize).FontWeight(500)
			ui.Text(c, detail).FontSize(captionSize).TextColor(t.TextMuted)
		})
		switchTrack(c, *value)
	})
	if sw.Changed() {
		onChange(*value)
	}
	return sw
}

type segmentChoice[T comparable] struct {
	value T
	label string
}

func settingsSegmentRow[T comparable](c *ui.Context, title, detail, key string, match any, current *T, choices []segmentChoice[T], onChange func(T)) ui.Element {
	t := c.Theme()
	sf := surfaces(t)
	return ui.Row(c.Key("pref-"+key)).FillWidth().Padding(10, spaceM).AlignItems(ui.Center).Gap(spaceM).Children(func() {
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			ui.Text(c, title).SingleLine().FontSize(bodySize).FontWeight(500)
			ui.Text(c, detail).FontSize(captionSize).TextColor(t.TextMuted)
		})
		optionWidth := float32(52)
		for _, opt := range choices {
			optionWidth = max(optionWidth, labelWidth(c, opt.label, captionSize, 500)+2*spaceS)
		}
		segW := (optionWidth+2)*float32(len(choices)) + 4
		ui.RadioGroup(c, func() {
			for _, opt := range choices {
				active := *current == opt.value
				seg := ui.RadioBase(c.Key(fmt.Sprintf("%s-%v", key, opt.value)), current, opt.value).
					Label(opt.label).Grow(1).Basis(0).Height(26).Center().Radius(6)
				fg := t.TextMuted
				if active {
					fg = t.Text
				} else if seg.Hovered() || seg.FocusVisible() {
					fg = t.Text
					seg.Background(t.SurfaceHover)
				}
				seg.Children(func() {
					if active {
						pill := ui.Box(c.Key(key+"-pill")).Absolute().Fill().PassThrough().ZIndex(-1).Radius(6).
							Background(sf.elevated).Border(1, sf.borderSubtle).
							Transition(sharedPillTransition(match))
						if t.Dark {
							pill.InsetShadow(0, 1, 0, 0, sf.rimHighlight)
						} else {
							pill.Shadow(0, 1, 2, 0, sf.shadowCard)
						}
					}
					ui.Text(c, opt.label).SingleLine().FontSize(captionSize).FontWeight(500).
						TextColor(seg.AnimateColor("sfg", fg, activeAnim(motionQuick)))
				})
				if seg.Changed() {
					onChange(*current)
				}
			}
		}).Row().Label(title).Width(segW).Shrink(0).Padding(2).Gap(2).Radius(8).Background(sf.subtle).Border(1, sf.borderSubtle)
	})
}

func appearancePreview(c *ui.Context, mode mygo.ThemeSource) {
	ui.Box(c).FillWidth().Height(58).AccessHidden(true).Draw(func(p *ui.Painter, r ui.Rect) {
		draw := func(t *ui.Theme) {
			rect := func(x, y, w, h float32, color ui.Color, radius float32) {
				p.Fill(ui.Rect{X: r.X + x, Y: r.Y + y, W: w, H: h}, color, radius)
			}
			p.Fill(r, t.Border, 6)
			side := r.W * .33
			rect(1, 1, r.W-2, 56, t.Background, 5)
			rect(6, 7, 8, 8, accents(t).brand, 3)
			rect(6, 20, side-10, 5, t.Accent, 2)
			rect(6, 31, side-14, 3, t.TextMuted, 1.5)
			rect(6, 39, side-11, 3, t.TextMuted, 1.5)
			rect(side, 5, r.W-side-5, 48, t.Surface, 4)
			rect(side+6, 11, side, 4, t.Text, 2)
			rect(side+6, 21, r.W-side-17, 14, accents(t).selected, 3)
			rect(side+10, 26, 4, 4, t.Success, 2)
			rect(r.W-28, 41, 17, 7, t.Accent, 2)
		}
		if mode == mygo.ThemeDark {
			draw(darkTheme)
			return
		}
		draw(lightTheme)
		if mode == mygo.ThemeSystem {
			half := r
			half.X += r.W / 2
			half.W /= 2
			p.Clip(half, 0, func() { draw(darkTheme) })
		}
	})
}

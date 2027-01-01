package gui

import (
	"runtime"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"flitkin/internal/api"
	"flitkin/internal/i18n"
)

const (
	welcomeGeneral = iota
	welcomeInbox
	welcomePair
	welcomeSteps
)

type welcomeGuide struct {
	step         int
	firstRun     bool
	previewUntil time.Time
}

func (s *panel) startWelcome(initial api.Snapshot) {
	if !s.prefs.WelcomeDone && len(initial.Devices) == 0 && initial.Running == "" {
		s.welcome = &welcomeGuide{firstRun: true, step: welcomePair}
	}
}

func (s *panel) closeWelcome(done bool) {
	s.welcome = nil
	if done && !s.prefs.WelcomeDone {
		s.prefs.WelcomeDone = true
		s.saveUIPrefs()
	}
}

func (s *panel) welcomeDialog(c *ui.Context) {
	g, t := s.welcome, c.Theme()
	w, h := c.Size()
	bar := c.TitleBar()
	top := max(bar.Height, bar.Bottom) + spaceS
	width, height := min(w-2*spaceM, 568), min(h-top-spaceS, 536)
	pad, gap := float32(gutter), float32(spaceM)
	if width < 500 || height < 530 {
		pad, gap = spaceL, spaceS
	}
	open, done := true, false
	ui.DialogBase(c.Key("welcome"), &open, func(back, dialog ui.Element) {
		back.Background(dialogBackdropColor(t)).PaddingTop(max(0, 2*top+height-h))
		dialogSurface(t, dialog).Label(i18n.Text("welcome.guide")).Column().Size(width, height).
			Transition(activeTransition(dialogTransition))
		ui.Row(c).FillWidth().Height(36 + gap).Shrink(0).PaddingX(pad).AlignItems(ui.Center).Gap(6).Children(func() {
			if g.firstRun {
				brandMark(c, 26)
				titleText(c, i18n.Text("welcome.title"), deviceSize)
			} else {
				for step := range welcomeSteps {
					length, color := float32(20), surfaces(t).subtle
					if step == g.step {
						length, color = 34, t.Success
					} else if step < g.step {
						color = t.Success.Mix(accents(t).brand, .52)
					}
					ui.Box(c).Size(length, 6).Radius(3).Background(color).AccessHidden(true)
				}
				ui.Text(c, i18n.Text("welcome.progress", g.step+1, welcomeSteps)).MarginLeft(spaceXS).
					FontSize(captionSize).FontFeatures("tnum").TextColor(t.TextMuted)
			}
			ui.Spacer(c)
			if ghost.compact(c, i18n.Text("welcome.skip"), false).Clicked() {
				open, done = false, true
			}
		})

		ui.Scroll(c.Key(g.step)).FillWidth().Grow(1).MinHeight(0).Padding(2, pad, gap, pad).Gap(gap).Children(func() {
			switch g.step {
			case welcomeGeneral:
				s.welcomeGeneral(c, gap)
			case welcomeInbox:
				s.welcomeInbox(c)
			case welcomePair:
				s.welcomePair(c, width-2*pad)
			}
		})
		subtleDivider(c)
		ui.Row(c).FillWidth().Height(buttonHeight + 2*spaceM).Shrink(0).PaddingX(pad).Gap(spaceS).AlignItems(ui.Center).Children(func() {
			left, right := "welcome.back", "welcome.continue"
			if g.firstRun || g.step == welcomeGeneral {
				left = "welcome.later"
			}
			if g.step == welcomePair {
				right = "welcome.finish"
			}
			if ghost.button(c, i18n.Text(left), false).Shrink(0).Clicked() {
				if g.firstRun || g.step == welcomeGeneral {
					open = false
				} else {
					s.dismissPair(c)
					g.step--
				}
				c.Invalidate()
			}
			s.settingsError(c, g.step == welcomeInbox)
			ui.Spacer(c)
			if g.firstRun {
				if s.supportsOneShot() && secondary.button(c, i18n.Text("welcome.once"), false).Clicked() {
					s.page, s.shareMode = pageShare, 0
					s.pageChanged()
					open, done = false, true
				}
				return
			}
			if primary.button(c, i18n.Text(right), false).MinWidth(80).Shrink(0).Clicked() {
				if g.step == welcomePair {
					open, done = false, true
				} else {
					g.step++
				}
				c.Invalidate()
			}
		})
	})
	if !open {
		s.dismissPair(c)
		s.closeWelcome(done)
		c.Invalidate()
	}
}

func (s *panel) welcomeGeneral(c *ui.Context, gap float32) {
	t := c.Theme()
	ui.Column(c).FillWidth().AlignItems(ui.Center).Gap(spaceXS).Children(func() {
		brandMark(c, 36+gap)
		titleText(c, i18n.Text("welcome.title"), dialogSize)
		ui.Text(c, i18n.Text("welcome.summary")).TextColor(t.TextMuted).TextAlign(ui.Center).Balance()
	})
	name := s.localName
	if name == "" {
		name = i18n.Text("app.name")
	}
	platform := runtime.GOOS
	switch platform {
	case "darwin":
		platform = "macOS"
	case "windows":
		platform = "Windows"
	case "linux":
		platform = "Linux"
	}
	ui.Column(c).FillWidth().Gap(spaceS).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
			ui.Text(c, i18n.Text("welcome.name")).FontSize(captionSize).FontWeight(semiBold).TextColor(t.TextMuted)
			ui.Spacer(c)
			ui.Text(c, i18n.Text("welcome.systemName")).FontSize(captionSize).TextColor(t.TextMuted)
		})
		ui.Row(c).FillWidth().Height(38).Radius(cardRadius).Background(surfaces(t).pane).
			Border(1, surfaces(t).borderStrong).PaddingX(spaceM).Gap(spaceS).AlignItems(ui.Center).Children(func() {
			icon(c, computerIcon, toolIconSize, t.TextMuted)
			ui.Text(c, name).Grow(1).MinWidth(0).SingleLine().TruncateMiddle().Tooltip(name).FontSize(detailSize).FontWeight(500)
			badge(c, platform, t.Success)
		})
	})
	s.generalSettings(c)
}

func welcomeHeading(c *ui.Context, title, detail string) {
	ui.Column(c).FillWidth().Gap(5).Children(func() {
		titleText(c, title, headingSize+2)
		ui.Text(c, detail).TextColor(c.Theme().TextMuted)
	})
}

func (s *panel) welcomeInbox(c *ui.Context) {
	welcomeHeading(c, i18n.Text("welcome.inbox"), i18n.Text("welcome.inboxHint"))
	settingsCard(c).Children(func() {
		s.inboxFolderRow(c, false)
		subtleDivider(c)
		if s.notifications.query != nil {
			s.notificationRow(c)
			subtleDivider(c)
		}
		s.inboxOptions(c)
	})
	t, g := c.Theme(), s.welcome
	preview := c.Now().Before(g.previewUntil)
	bg := surfaces(t).pane
	if preview {
		bg = accents(t).selected
		c.After(g.previewUntil.Sub(c.Now()))
	}
	ui.Row(c).FillWidth().Height(54).AlignItems(ui.Center).Gap(spaceS).PaddingX(spaceM).Radius(12).Background(bg).Children(func() {
		if preview {
			medallion(c, checkIcon, 36, t.Success)
			ui.Column(c).MinWidth(0).Grow(1).Gap(2).Children(func() {
				titleText(c, i18n.Text("inbox.received", 1), detailSize).TextColor(accents(t).onSelected)
				ui.Text(c, i18n.Text("welcome.example")).FontSize(captionSize).TextColor(t.TextMuted).SingleLine()
			})
			if ghost.tool(c, closeRouteIcon, "", false).Label(i18n.Text("inbox.dismiss")).Clicked() {
				g.previewUntil = time.Time{}
			}
			return
		}
		ui.Text(c, i18n.Text("welcome.previewHint")).MinWidth(0).Grow(1).FontSize(captionSize).TextColor(t.TextMuted)
		if ghost.compact(c, i18n.Text("welcome.preview"), false).Shrink(0).Clicked() {
			g.previewUntil = c.Now().Add(s.prefs.inboxDuration())
		}
	})
}

type inboxFolder struct {
	path                     string
	choosing, saving, failed bool
}

func (s *panel) inboxFolderRow(c *ui.Context, compact bool) {
	f := &s.inboxFolder
	title := i18n.Text("welcome.folder")
	row := ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(spaceS).Label(title)
	if !compact {
		row.Padding(spaceM)
	}
	row.Children(func() {
		if compact {
			icon(c, folderIcon, toolIconSize, c.Theme().TextMuted)
		}
		ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
			if !compact {
				ui.Text(c, title).FontWeight(500).SingleLine()
			}
			metadata(c, f.path).FillWidth().TruncateMiddle().Tooltip(title + "\n" + f.path)
		})
		if secondary.compact(c, i18n.Text("welcome.change"), false).Shrink(0).
			Disabled(f.choosing || f.saving).DimDisabled(false).Clicked() {
			s.chooseInboxFolder(title)
		}
	})
}

func (s *panel) chooseInboxFolder(title string) {
	f := &s.inboxFolder
	f.choosing, f.failed = true, false
	opts := mygo.OpenDialogOptions{Parent: s.win, Directory: true, CreateDirectories: true,
		DefaultPath: f.path, Title: title, ButtonLabel: i18n.Text("action.select")}
	s.fileTask(func(update func(func())) {
		paths, err := s.openDialog(opts)
		update(func() {
			f.choosing, f.failed = false, err != nil
			if err != nil || len(paths) == 0 || paths[0] == f.path {
				return
			}
			before, next := f.path, paths[0]
			f.path, f.saving = next, true
			s.deviceGen.Add(1)
			s.command(commandKey{"inbox-folder", ""}, func() error { return s.d.SetInbox(next) }, func(err error) {
				s.deviceGen.Add(1)
				f.saving, f.failed = false, err != nil
				if err != nil {
					f.path = before
				}
			})
		})
	})
}

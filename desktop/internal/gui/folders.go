package gui

import (
	"fmt"
	"path/filepath"
	"time"

	"flitkin/internal/api"
	"flitkin/internal/diag"
	"flitkin/internal/i18n"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

type folderDialog struct {
	phone    device
	grant    api.FolderGrant
	draft    api.FolderGrant
	minutes  int
	activity bool
	rows     []api.FolderAccess
	busy     bool
	failure  string
}

func (s *panel) changeGrant(change func() error) {
	v := s.folders
	v.busy = true
	s.fileTask(func(update func(func())) {
		err := change()
		update(func() {
			v.busy = false
			if err != nil {
				diag.Warn(diag.Permission, err)
				v.failure = err.Error()
				return
			}
			if s.folders == v {
				s.folders = nil
			}
			if s.grants == nil {
				return
			}
			s.loadGrants([]device{v.phone})
		})
	})
}

func (s *panel) pickFolder(p device) {
	v := &folderDialog{phone: p, busy: true, minutes: 60}
	s.folders = v
	s.fileTask(func(update func(func())) {
		paths, err := s.openDialog(mygo.OpenDialogOptions{Parent: s.win, Directory: true, Title: i18n.Text("grant.select"), ButtonLabel: i18n.Text("action.nextStep")})
		update(func() {
			v.busy = false
			if err != nil {
				diag.Warn(diag.FilePicker, err)
				v.failure = i18n.Wire("grant.selectFailed")
				return
			}
			if len(paths) == 1 {
				v.draft = api.FolderGrant{Path: paths[0], Name: filepath.Base(paths[0])}
			} else {
				s.folders = nil
			}
		})
	})
}

func (s *panel) foldersView(c *ui.Context) {
	v := s.folders
	pin := v.phone.Pin
	if i := s.deviceIndex(pin); i >= 0 {
		v.phone = s.list[i]
	}
	dialogBody(c).Children(func() {
		if v.grant.ID == "" && v.draft.Path != "" && !v.activity {
			s.folderDraftView(c, v, pin)
			return
		}
		if v.grant.ID != "" && !v.activity {
			s.folderGrantView(c, v, pin)
			return
		}
		sheetTitle(c, folderIcon, i18n.Text("grant.title", v.phone.Name))
		metadata(c, i18n.Text("grant.fingerprint", pin))
		if v.failure != "" {
			ui.Text(c, i18n.Display(v.failure)).MaxWidth(dialogWidth).TextColor(c.Theme().Danger)
		}
		if v.busy {
			ui.Text(c, i18n.Text("status.working"))
			return
		}
		if v.activity {
			ui.Row(c).Gap(spaceS).Children(func() {
				if secondary.button(c, i18n.Text("grant.back"), false).Clicked() {
					s.folders = nil
				}
				if secondary.button(c, i18n.Text("action.refresh"), false).Clicked() {
					s.loadActivity(v, false)
				}
				if destructive.button(c, i18n.Text("activity.clear"), len(v.rows) == 0).Clicked() {
					s.loadActivity(v, true)
				}
			})
			ui.Text(c, i18n.Text("activity.hint")).MaxWidth(dialogWidth)
			if len(v.rows) == 0 {
				metadata(c, i18n.Text("activity.empty"))
			}
			for _, r := range v.rows {
				inset(c).Children(func() {
					ui.Text(c, i18n.Display(r.Action)+" · "+r.Name).SingleLine().TruncateMiddle().MaxWidth(dialogWidth - 2*spaceL).Tooltip(r.Name)
					metadata(c, r.At.Local().Format(i18n.Text("date.timestamp"))+" · "+i18n.Display(r.Route))
				})
			}
			return
		}
		ui.Row(c).Gap(spaceM).Children(func() {
			if secondary.button(c, i18n.Text("grant.back"), false).Clicked() {
				s.folders = nil
			}
		})
	})
}

type accessOption struct {
	level, detail string
	shape         *ui.SVG
}

var (
	accessOptions = []accessOption{
		{"", "grant.readHint", eyeIcon},
		{api.AddFiles, "grant.addHint", folderPlusIcon},
		{api.DropOnly, "grant.dropHint", inboxIcon},
	}
	grantDurations = []struct {
		minutes int
		label   string
	}{{0, "grant.forever"}, {10, "grant.tenMinutes"}, {60, "grant.hour"}, {1440, "grant.day"}}
)

func (s *panel) folderDraftView(c *ui.Context, v *folderDialog, pin string) {
	t := c.Theme()
	gap := float32(spaceL)
	if _, h := c.Size(); h < 640 {
		gap = spaceXS
	}
	ui.Column(c).FillWidth().Gap(gap).Disabled(v.busy).DimDisabled(false).Children(func() {
		s.folderSheetHeader(c, i18n.Text("folder.title"), v.phone)
		if v.failure != "" {
			notice(c, warningIcon, i18n.Display(v.failure), t.Danger)
		}
		formSection(c, i18n.Text("folder.label"), func() {
			ui.Column(c).FillWidth().Radius(12).Background(t.Surface).Border(1, t.Border).Clip().Children(func() {
				ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(10).Padding(10, spaceM).Background(t.Background).Children(func() {
					icon(c, folderIcon, iconSize, t.TextMuted)
					ui.Text(c, v.draft.Path).Grow(1).MinWidth(0).SingleLine().TruncateMiddle().Tooltip(v.draft.Path).
						Font("monospace").FontSize(captionSize).TextColor(t.TextMuted)
				})
				ui.Box(c).FillWidth().Height(1).Background(t.Border)
				ui.Row(c).FillWidth().AlignItems(ui.Center).PaddingLeft(spaceM).Children(func() {
					ui.Text(c, i18n.Text("grant.name")).SingleLine().Shrink(0).FontSize(bodySize).TextColor(t.TextMuted).AccessHidden(true)
					ui.TextInput(c.Key("folder-name"), &v.draft.Name).Label(i18n.Text("grant.name")).Placeholder(i18n.Text("grant.nameHint")).
						Grow(1).MinWidth(0).Height(42).Radius(0).Border(0, ui.Transparent).Background(ui.Transparent).PaddingX(spaceM)
				})
			})
		})
		folderAccessChoices(c, v)
		formSection(c, i18n.Text("grant.duration"), func() {
			ui.RadioGroup(c, func() {
				for _, d := range grantDurations {
					durationChoice(c, &v.minutes, d.minutes, i18n.Text(d.label))
				}
			}).Row().Label(i18n.Text("grant.duration")).FillWidth().Padding(3).Gap(3).Radius(10).Background(t.Background).Border(1, t.Border)
		})
		folderNetwork(c, v)
		sheetFooter(c).Children(func() {
			ui.Text(c, i18n.Text("grant.continue")).Grow(1).MinWidth(0).FontSize(captionSize).TextColor(t.TextMuted)
			if secondary.button(c, i18n.Text("action.cancel"), false).Clicked() {
				s.folders = nil
				return
			}
			valid := v.draft.Name != "" && v.validRoute()
			if primary.iconButton(c, checkIcon, i18n.Text("grant.confirm"), !valid).Clicked() && valid && !v.busy {
				grant := v.draft
				if v.minutes > 0 {
					grant.Until = time.Now().Add(time.Duration(v.minutes) * time.Minute).UnixMilli()
				}
				s.changeGrant(func() error { return s.d.GrantFolder(pin, grant) })
			}
		})
	})
}

func folderAccessChoices(c *ui.Context, v *folderDialog) {
	t := c.Theme()
	formSection(c, i18n.Text("grant.access"), func() {
		ui.RadioGroup(c, func() {
			for _, o := range accessOptions {
				accessChoice(c, &v.draft.Access, o)
			}
		}).Label(i18n.Text("grant.access")).FillWidth().Gap(spaceS)
		if v.draft.Access == api.AddFiles {
			ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
				icon(c, warningIcon, 14, t.Warning)
				ui.Text(c, i18n.Text("grant.warning")).Grow(1).MinWidth(0).FontSize(captionSize).TextColor(t.Warning)
			})
		}
	})
}

func formSection(c *ui.Context, label string, body func()) {
	ui.Column(c).FillWidth().Gap(spaceS).Children(func() {
		ui.Text(c, label).FontSize(bodySize).FontWeight(semiBold).AccessHidden(true)
		body()
	})
}

type durationPillMatch struct{}

func accessChoice(c *ui.Context, selected *string, o accessOption) {
	t, a := c.Theme(), accents(c.Theme())
	sf := surfaces(t)
	label := accessLabel(o.level)
	padding := float32(10)
	if _, h := c.Size(); h < 640 {
		padding = spaceXS
	}
	r := ui.RadioBase(c.Key("access-"+o.level), selected, o.level).Label(label).Description(i18n.Text(o.detail)).
		FillWidth().AlignItems(ui.Center).Gap(spaceM).Padding(padding, spaceM).Radius(panelRadius)
	on := *selected == o.level
	bg, line, fg := t.Surface, sf.borderSubtle, t.TextMuted
	switch {
	case on:
		bg, line, fg = a.selected, t.Success.Alpha(.55), t.Success
	case r.Pressed():
		bg, line = t.SurfacePressed, sf.borderStrong
	case r.Hovered() || r.FocusVisible():
		bg, line = t.SurfaceHover, sf.borderStrong
	}
	animBg := r.AnimateColor("ac-bg", bg, motionQuick)
	animLine := r.AnimateColor("ac-bd", line, motionQuick)
	animFg := r.AnimateColor("ac-fg", fg, motionQuick)
	r.Background(animBg).Border(1, animLine).Children(func() {
		ui.Box(c).Size(34, 34).Shrink(0).Center().Radius(cardRadius).Background(t.Background.Mix(animBg, .25)).Children(func() {
			icon(c, o.shape, iconSize, animFg)
		})
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			ui.Text(c, label).SingleLine().FontSize(detailSize).FontWeight(semiBold).TextColor(t.Text)
			ui.Text(c, i18n.Text(o.detail)).FontSize(captionSize).TextColor(t.TextMuted)
		})
		dot := ui.Box(c).Size(18, 18).Shrink(0).Center().Radius(9)
		if on {
			dot.Background(t.Success).Children(func() { icon(c, checkIcon, 12, t.Surface) })
		} else {
			dot.Border(1.5, t.Border.Mix(t.TextMuted, .35))
		}
	})
}

func durationChoice(c *ui.Context, selected *int, minutes int, label string) {
	t := c.Theme()
	sf := surfaces(t)
	seg := ui.RadioBase(c.Key(fmt.Sprint("ttl-", minutes)), selected, minutes).Label(label).
		Grow(1).Basis(0).MinWidth(0).Height(30).Center().Radius(7)
	active := *selected == minutes
	fg := t.TextMuted
	if active {
		fg = t.Text
	} else if seg.Hovered() || seg.FocusVisible() {
		fg = t.Text
		seg.Background(t.SurfaceHover)
	}
	seg.Children(func() {
		if active {
			pill := ui.Box(c.Key("ttl-pill")).Absolute().Fill().PassThrough().ZIndex(-1).Radius(7).
				Background(sf.elevated).Border(1, sf.borderSubtle).
				Transition(sharedPillTransition(durationPillMatch{}))
			if t.Dark {
				pill.InsetShadow(0, 1, 0, 0, sf.rimHighlight)
			} else {
				pill.Shadow(0, 1, 3, 0, sf.shadowCard)
			}
		}
		ui.Text(c, label).SingleLine().FontSize(bodySize).FontWeight(500).TextColor(seg.AnimateColor("dfg", fg, motionQuick))
	})
}

func folderNetwork(c *ui.Context, v *folderDialog) {
	on := &v.draft.Tail
	detail := i18n.Text("grant.lanOnly")
	disabled := false
	switch v.phone.Policy {
	case "":
		detail = i18n.Text("grant.enable")
		disabled = !*on
	case "tail":
		detail = i18n.Text("grant.requiresTail")
		disabled = *on
	}
	t := c.Theme()
	label := i18n.Text("grant.allowTail")
	sw := ui.SwitchBase(c.Key("folder-tail"), on).Label(label).Disabled(disabled).FillWidth().AlignItems(ui.Center).Gap(10)
	sw.Children(func() {
		icon(c, networkIcon, iconSize, t.TextMuted)
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			ui.Text(c, label).SingleLine().FontSize(bodySize).FontWeight(500)
			ui.Text(c, detail).FontSize(captionSize).TextColor(t.TextMuted)
		})
		switchTrack(c, *on)
	})
}

func switchTrack(c *ui.Context, on bool) {
	t := c.Theme()
	track := ui.Box(c).Size(34, 20).Shrink(0).Radius(10)
	pos := float32(0)
	if on {
		pos = 1
	}
	pos = track.Animate("knob", pos, 140*time.Millisecond)
	track.Background(t.Border.Mix(t.Text, .43).Mix(t.Success, pos)).Draw(func(p *ui.Painter, r ui.Rect) {
		p.Fill(ui.Rect{X: r.X + 2 + 14*pos, Y: r.Y + 2, W: 16, H: 16}, t.Surface, 8)
	})
}

func (s *panel) folderSheetHeader(c *ui.Context, title string, phone device) {
	t := c.Theme()
	ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(spaceM).Children(func() {
		medallion(c, folderIcon, 44, s.peerFolderColor(t, phone.Pin))
		ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
			titleText(c, title, titleSize).SingleLine()
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
				ui.Text(c, i18n.Text("grant.for", phone.Name)).SingleLine().MinWidth(0).TruncateMiddle().Tooltip(phone.Name).
					FontSize(bodySize).TextColor(t.TextMuted)
				metadata(c, i18n.Text("format.peerFingerprint", phone.Pin)).Shrink(0)
			})
		})
	})
}

func notice(c *ui.Context, shape *ui.SVG, text string, fg ui.Color) {
	ui.Row(c).FillWidth().Gap(spaceS).Padding(10, spaceM).Radius(10).Background(tint(c.Theme(), fg)).Children(func() {
		icon(c, shape, toolIconSize, fg)
		ui.Text(c, text).Grow(1).MinWidth(0).FontSize(bodySize).TextColor(fg)
	})
}

func sheetFooter(c *ui.Context) ui.Element {
	t := c.Theme()
	return ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(spaceS).Sticky().Bottom(0).
		Background(t.Surface).PaddingY(spaceM).Draw(func(p *ui.Painter, r ui.Rect) {
		p.Fill(ui.Rect{X: r.X, Y: r.Y, W: r.W, H: 1}, t.Border, 0)
	})
}

func grantFooter(c *ui.Context, v *folderDialog, validRoute bool, actions func()) {
	t := c.Theme()
	shape, text, fg := infoIcon, i18n.Text("grant.pauseHint"), t.TextMuted
	switch {
	case v.failure != "":
		shape, text, fg = warningIcon, i18n.Display(v.failure), t.Danger
	case !validRoute:
		shape, text, fg = warningIcon, i18n.Text("grant.network"), t.Warning
	case v.grant.Access == api.DropOnly && v.draft.Access != api.DropOnly:
		shape, text, fg = warningIcon, i18n.Text("grant.visibility"), t.Warning
	case v.grant.Frozen:
		text, fg = i18n.Text("grant.frozen"), t.Warning
	case v.draft != v.grant || v.minutes >= 0:
		text = i18n.Text("grant.saveHint")
	}
	const lines, lineHeight = 3, 16
	sheetFooter(c).Column().Children(func() {
		ui.Row(c).FillWidth().Height(lines*lineHeight + 2*spaceS).AlignItems(ui.Center).Gap(spaceS).
			PaddingX(spaceM).Radius(10).Background(tint(t, fg)).Children(func() {
			icon(c, shape, toolIconSize, fg)
			ui.Text(c, text).Grow(1).MinWidth(0).FontSize(bodySize).FixedLineHeight(lineHeight).MaxLines(lines).Tooltip(text).TextColor(fg)
		})
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(spaceS).Children(actions)
	})
}

func (v *folderDialog) validRoute() bool {
	if v.draft.Tail {
		return v.phone.Policy != ""
	}
	return v.phone.Policy != "tail"
}

func (s *panel) folderGrantView(c *ui.Context, v *folderDialog, pin string) {
	t := c.Theme()
	g, draft := v.grant, v.draft
	if g.Until != 0 && g.Until <= c.Now().UnixMilli() {
		s.folderSheetHeader(c, i18n.Text("grant.manage"), v.phone)
		ui.Text(c, g.Name).SingleLine().TruncateMiddle()
		notice(c, warningIcon, i18n.Text("grant.ended"), t.Warning)
		if secondary.button(c, i18n.Text("grant.back"), false).Clicked() {
			s.folders = nil
		}
		return
	}
	minutes := v.minutes
	changed := draft != g || minutes >= 0
	validRoute := v.validRoute()
	ui.Column(c).FillWidth().Gap(spaceL).Children(func() {
		s.folderSheetHeader(c, i18n.Text("grant.manage"), v.phone)
		formSection(c, i18n.Text("folder.label"), func() {
			ui.Column(c).FillWidth().Radius(12).Background(t.Surface).Border(1, t.Border).Clip().Children(func() {
				ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(10).Padding(spaceM).Children(func() {
					ui.Column(c).Grow(1).MinWidth(0).Gap(spaceXS).Children(func() {
						ui.Text(c, g.Name).SingleLine().TruncateMiddle().Tooltip(g.Name).FontSize(detailSize).FontWeight(semiBold)
						until := i18n.Text("grant.permanent")
						if g.Until != 0 {
							end := time.UnixMilli(g.Until)
							until = i18n.Text("grant.remaining", end.Local().Format(i18n.Text("date.expiry")), remaining(c, end))
						}
						metadata(c, until).TruncateMiddle()
					})
					label := i18n.Text("grant.pause")
					if g.Frozen {
						label = i18n.Text("grant.resume")
					}
					toggleDisabled := changed || g.Frozen && !validRoute
					toggleBtn := secondary.button(c, label, toggleDisabled)
					if toggleBtn.Disabled(v.busy || toggleDisabled).Clicked() && !v.busy && !toggleDisabled {
						next := g
						next.Frozen = !g.Frozen
						s.changeGrant(func() error { return s.d.UpdateFolder(pin, g, next) })
					}
				})
				ui.Box(c).FillWidth().Height(1).Background(t.Border)
				ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(10).Padding(10, spaceM).Background(t.Background).Children(func() {
					icon(c, folderIcon, iconSize, t.TextMuted)
					ui.Text(c, g.Path).Grow(1).MinWidth(0).MaxLines(2).TruncateMiddle().Tooltip(g.Path).
						Font("monospace").FontSize(captionSize).TextColor(t.TextMuted)
				})
			})
		})
		ui.Column(c).FillWidth().Gap(spaceL).Disabled(v.busy).DimDisabled(false).Children(func() {
			ui.Row(c).FillWidth().Gap(spaceM).AlignItems(ui.Center).Children(func() {
				label := i18n.Text("grant.keepExpiry")
				for _, d := range grantDurations {
					if d.minutes == v.minutes {
						label = i18n.Text(d.label)
					}
				}
				secondary.tool(c, chevronIcon, i18n.Text("grant.duration"), false).PopoverMenuButton(func(m *ui.Menu) {
					if m.Item(i18n.Text("grant.keepExpiry")).Radio(v.minutes < 0).Chosen() {
						v.minutes = -1
					}
					for _, d := range grantDurations {
						if m.Item(i18n.Text(d.label)).Radio(v.minutes == d.minutes).Chosen() {
							v.minutes = d.minutes
						}
					}
				})
				metadata(c, label).TruncateMiddle()
			})
			folderAccessChoices(c, v)
			folderNetwork(c, v)
		})
		if v.draft != draft || v.minutes != minutes {
			v.failure = ""
		}
		grantFooter(c, v, validRoute, func() {
			revokeBtn := dangerText.iconButton(c, trashIcon, i18n.Text("grant.revoke"), false)
			if revokeBtn.Disabled(v.busy).Clicked() && !v.busy {
				s.changeGrant(func() error { return s.d.RevokeFolder(pin, g.ID) })
				return
			}
			ui.Spacer(c)
			cancelBtn := secondary.button(c, i18n.Text("action.cancel"), false)
			if cancelBtn.Disabled(v.busy).Clicked() && !v.busy {
				s.folders = nil
				return
			}
			saveDisabled := !changed || !validRoute
			saveBtn := primary.button(c, i18n.Text("action.saveChanges"), saveDisabled)
			if saveBtn.Disabled(v.busy || saveDisabled).Clicked() && !v.busy && !saveDisabled {
				next := v.draft
				if v.minutes == 0 {
					next.Until = 0
				} else if v.minutes > 0 {
					next.Until = time.Now().Add(time.Duration(v.minutes) * time.Minute).UnixMilli()
				}
				s.changeGrant(func() error { return s.d.UpdateFolder(pin, g, next) })
			}
		})
	})
}

func remaining(c *ui.Context, end time.Time) string {
	d := end.Sub(c.Now())
	switch {
	case d <= 0:
		return i18n.Text("duration.lessMinute")
	case d < 2*time.Minute:
		c.After(d)
		return i18n.Text("duration.minutes", 1)
	case d >= 48*time.Hour:
		c.After(d%(24*time.Hour) + time.Millisecond)
		return i18n.Text("duration.days", int(d.Hours()/24))
	}
	c.After(d%time.Minute + time.Millisecond)
	if d < time.Hour {
		return i18n.Text("duration.minutes", int(d.Minutes()))
	}
	return i18n.Text("duration.hours", int(d.Hours()), int(d.Minutes())%60)
}

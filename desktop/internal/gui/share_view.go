package gui

import (
	"fmt"
	"net"
	"time"

	"github.com/egoist/mygo/ui"

	"flitkin/internal/api"
	"flitkin/internal/diag"
	fileops "flitkin/internal/files"
	"flitkin/internal/i18n"
)

type sharePanel struct {
	share          *webShare
	oneShotSend    *oneShotSendUI
	oneShotRecv    *oneShotRecvUI
	shareMode      int
	shareSources   []fileops.PendingFile
	qr             *ui.Bitmap
	ask, campus    bool
	shareError     string
	addresses      []*net.IPNet
	address        int
	shareMeter     speedMeter
	shareReplacing bool
	shareGen       uint64
}

func (s *panel) shareActive() bool {
	return s.share != nil || s.oneShotSend != nil
}

func (s *panel) shareLive() bool {
	if s.shareReplacing {
		return true
	}
	if s.share != nil && s.share.state.Result == "" {
		return true
	}
	if s.oneShotSend != nil && s.oneShotSend.state.Result == "" {
		return true
	}
	return false
}

func (s *panel) closeLateSession(closeFn func()) {
	if s.win == nil && s.taskRunner == nil {
		closeFn()
		return
	}
	s.fileTask(func(func(func())) { closeFn() })
}

func (s *panel) dismissFinishedShare() {
	if s.shareReplacing {
		return
	}
	if o := s.oneShotSend; o != nil && o.state.Result != "" {
		files := s.shareSources
		s.shareGen++
		s.oneShotSend, s.qr, s.shareSources = nil, nil, nil
		s.fileTask(func(update func(func())) {
			o.stop()
			fileops.ReleaseZips(files)
			update(func() { s.refreshAt = time.Time{} })
		})
	}
	if sh := s.share; sh != nil && sh.state.Result != "" {
		files := s.shareSources
		s.shareGen++
		s.share, s.qr, s.shareSources = nil, nil, nil
		s.fileTask(func(update func(func())) {
			sh.stop()
			fileops.ReleaseZips(files)
			update(func() {})
		})
	}
}

func (s *panel) releaseShareFiles() {
	s.releaseZips(s.shareSources)
	s.shareSources = nil
}

func (s *panel) setShareAddresses(nets []*net.IPNet) {
	s.addresses, s.address = nil, 0
	ipv6Only := s.campus && !s.encryptedShare()
	for _, n := range nets {
		if !ipv6Only || n.IP.To4() == nil {
			s.addresses = append(s.addresses, n)
		}
	}
}

func (s *panel) supportsOneShot() bool {
	_, ok := s.d.(api.OneShotService)
	return ok
}

func (s *panel) encryptedShare() bool {
	return s.supportsOneShot() && s.shareMode == 0
}

func (s *panel) beginShare(files []shareFile) {
	if s.encryptedShare() {
		s.beginOneShotSend(files)
		return
	}
	if s.preparing || s.shareReplacing {
		return
	}
	old := s.share
	s.shareGen++
	gen := s.shareGen
	s.shareError = ""
	if old != nil {
		s.shareReplacing = true
	} else {
		s.qr = nil
		s.preparing = true
	}
	var ip string
	if s.address >= 0 && s.address < len(s.addresses) {
		ip = s.addresses[s.address].IP.String()
	}
	campus, confirm := s.campus, s.ask
	s.fileTask(func(update func(func())) {
		if old != nil {
			old.stop()
		}
		failed := func(key string) {
			update(func() {
				if s.shareGen != gen {
					return
				}
				s.preparing = false
				s.shareReplacing = false
				s.share, s.qr = nil, nil
				s.shareError = i18n.Wire(key)
				s.releaseShareFiles()
			})
		}
		if ip == "" {
			if campus {
				failed("share.noIPv6")
			} else {
				failed("nearby.offline")
			}
			return
		}
		sh, err := openShare(s.ctx, s.d, ip, files, campus, confirm)
		if err != nil {
			failed("share.listener")
			return
		}
		qr, err := desktopQR(sh.link(), shareQRVersion)
		if err != nil {
			diag.Warn(diag.WebShare, err)
			sh.stop()
			failed("share.qrFailed")
			return
		}
		image := qr.Image(-1)
		if s.ctx != nil && s.ctx.Err() != nil {
			sh.stop()
			return
		}
		update(func() {
			if s.shareGen != gen {
				s.closeLateSession(sh.stop)
				return
			}
			s.preparing = false
			s.shareReplacing = false
			s.qr = ui.NewBitmap(image).Pixelated()
			s.share = sh
			s.shareMeter = speedMeter{sampled: time.Now()}
		})
	})
}

func (s *panel) shareSnapshot(c *ui.Context, sh *webShare) api.ShareState {
	if s.shareReplacing {
		return sh.state
	}
	if s.win == nil && s.taskRunner == nil {
		sh.state = sh.snapshot()
		return sh.state
	}
	if sh.state.Result != "" || sh.checking || sh.answering {
		return sh.state
	}
	if delay := time.Until(sh.nextCheck); delay > 0 {
		c.After(delay)
		return sh.state
	}
	sh.checking = true
	decision := sh.decision
	gen := s.shareGen
	s.fileTask(func(update func(func())) {
		state := sh.snapshot()
		update(func() {
			sh.checking = false
			if sh == s.share && gen == s.shareGen && !s.shareReplacing && decision == sh.decision {
				sh.state, sh.nextCheck = state, nextSharePoll(state)
			}
		})
	})
	return sh.state
}

func (s *panel) answerShare(sh *webShare, st api.ShareState, allow bool) {
	if sh.answering || s.share != sh {
		return
	}
	sh.answering = true
	sh.decision++
	s.fileTask(func(update func(func())) {
		sh.approve(st, allow)
		state := sh.snapshot()
		update(func() {
			if sh == s.share {
				sh.answering = false
				sh.state, sh.nextCheck = state, nextSharePoll(state)
			}
		})
	})
}
func (s *panel) shareView(c *ui.Context, wide bool) {
	t := c.Theme()
	w, h := c.Size()
	sidebar := w >= sidebarAt
	padX, padY, gap := float32(gutter), float32(pageTop), float32(spaceM)
	if !wide {
		padX, padY, gap = spaceL, spaceM, 10
	}
	availW := w - 2*padX
	if sidebar {
		availW -= sidebarWidth + 1
	}
	wideCards := availW >= 540
	subtitle := i18n.Text("share.subtitleLegacy")
	if s.supportsOneShot() {
		subtitle = i18n.Text("share.subtitle")
	}

	zone := ui.Column(c.Key("share")).Fill().Background(t.Surface)
	locked := s.preparing || s.sending != nil
	over := false
	if !locked {
		over = zone.FileDragOver()
		if paths := zone.DroppedFiles(); len(paths) > 0 {
			s.prepareSelection(paths, selectionRequest{share: true, target: -1})
		}
	}
	zone.Children(func() {
		if sidebar {
			paneHeader(c, t.Surface, func() {
				ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
					titleText(c, i18n.Text("share.title"), headingSize+1).SingleLine()
					ui.Text(c, subtitle).FontSize(captionSize).TextColor(t.TextMuted).SingleLine().TruncateMiddle()
				})
				if s.supportsOneShot() {
					if secondary.iconButton(c, receiveIcon, i18n.Text("oneshot.receive"), locked).PaddingX(spaceM).Shrink(0).Clicked() {
						s.openOneShotReceiveDialog()
					}
				}
			})
		}

		ui.Column(c).FillWidth().Grow(1).MinHeight(0).Padding(padY, padX).AlignItems(ui.Center).Children(func() {
			col := ui.Column(c).FillWidth().MaxWidth(960).Grow(1).MinHeight(0).Gap(gap)
			col.Children(func() {
				if !sidebar {
					ui.Row(c).FillWidth().Shrink(0).AlignItems(ui.Center).Gap(spaceS).Children(func() {
						ui.Text(c, subtitle).Grow(1).MinWidth(0).SingleLine().TruncateMiddle().FontSize(captionSize).TextColor(t.TextMuted)
						if s.supportsOneShot() {
							if secondary.tool(c, receiveIcon, i18n.Text("oneshot.receive"), locked).Shrink(0).Clicked() {
								s.openOneShotReceiveDialog()
							}
						}
					})
				}

				if s.supportsOneShot() {
					s.shareModeSelector(c, wideCards)
				}

				if s.encryptedShare() {
					shareEncryptedNotice(c, !wideCards)
				} else {
					shareWarning(c)
				}

				s.shareOptionsCard(c, wideCards)

				title := i18n.Text("share.drop")
				switch {
				case over && s.encryptedShare():
					title = i18n.Text("oneshot.release")
				case over:
					title = i18n.Text("share.release")
				case s.preparing:
					title = i18n.Text("progress.preparing")
				case s.sending != nil:
					title = i18n.Text("share.wait")
				}
				tallDrop := wide && h >= 640
				dropMinH := float32(96)
				if tallDrop {
					dropMinH = 160
				}
				dropSurface(c, over).Grow(1).MinHeight(dropMinH).Center().Gap(spaceS).Padding(spaceM, spaceL).Children(func() {
					shareDropPrompt(c, title, over, tallDrop)
				})

				if s.shareError != "" {
					inlineBanner(c, "share-err", warningIcon, i18n.Display(s.shareError), t.Danger)
				}
			})
		})

		actionBar(c).Children(func() {
			hint := i18n.Text("share.oneClaim")
			if wide {
				switch {
				case s.encryptedShare():
					hint = i18n.Text("share.singleUse")
				case s.campus:
					hint = i18n.Text("share.singleUseCampus")
				default:
					hint = i18n.Text("share.singleUseLan")
				}
			}
			ui.Text(c, hint).Grow(1).MinWidth(0).SingleLine().TruncateMiddle().FontSize(captionSize).TextColor(t.TextMuted)
			var folderBtn, fileBtn ui.Element
			if wide {
				folderBtn = secondary.iconButton(c, folderIcon, i18n.Text("picker.folder"), locked).PaddingX(spaceL)
				fileBtn = primary.iconButton(c, fileIcon, i18n.Text("picker.files"), locked).PaddingX(spaceL).MinWidth(sendMinWidth)
			} else {
				folderBtn = secondary.button(c, i18n.Text("picker.folder"), locked).PaddingX(spaceM)
				fileBtn = primary.button(c, i18n.Text("picker.files"), locked).PaddingX(spaceM)
			}
			if folderBtn.Clicked() {
				s.prepareSelection(nil, selectionRequest{share: true, target: -1, folder: true})
			}
			if fileBtn.Clicked() {
				s.prepareSelection(nil, selectionRequest{share: true, target: -1})
			}
		})
	})
}

type shareModePillMatch struct{}

func (s *panel) shareModeSelector(c *ui.Context, wideCards bool) {
	t := c.Theme()
	sf := surfaces(t)
	a := accents(t)
	modes := [...]struct {
		value   int
		label   string
		title   string
		badge   string
		summary string
		icon    *ui.SVG
		caution bool
	}{
		{
			value:   0,
			label:   i18n.Text("oneshot.encrypted"),
			title:   i18n.Text("oneshot.send"),
			badge:   i18n.Text("oneshot.encryptedBadge"),
			summary: i18n.Text("oneshot.encryptedSummary"),
			icon:    trustedIcon,
		},
		{
			value:   1,
			label:   i18n.Text("oneshot.web"),
			title:   i18n.Text("oneshot.webTitle"),
			badge:   i18n.Text("oneshot.webBadge"),
			summary: i18n.Text("oneshot.webSummary"),
			icon:    globeIcon,
			caution: true,
		},
	}

	if wideCards {
		ui.RadioGroup(c, func() {
			for _, m := range modes {
				selected := s.shareMode == m.value
				card := ui.RadioBase(c.Key(fmt.Sprintf("share-mode-%d", m.value)), &s.shareMode, m.value).
					Label(m.label).Description(m.summary).
					Disabled(s.preparing).DimDisabled(false).
					Row().Grow(1).Basis(0).MinWidth(0).
					AlignItems(ui.Center).Gap(spaceM).Padding(12, spaceM).Radius(12)

				bg, line, iconFg, iconBg := t.Surface, sf.borderSubtle, t.TextMuted, sf.subtle
				badgeFg, badgeBg, badgeBd := t.TextMuted, sf.subtle, sf.borderSubtle
				if m.caution {
					badgeFg, badgeBg, badgeBd = t.Warning, tint(t, t.Warning), t.Warning.Alpha(.22)
				}
				switch {
				case selected && m.caution:
					bg, line = tint(t, t.Warning), t.Warning.Alpha(.65)
					iconFg, iconBg = t.Warning, t.Warning.Alpha(.16)
					badgeBg = t.Warning.Alpha(.16)
				case selected:
					bg, line = a.selected, t.Success
					iconFg, iconBg = a.onSelected, t.Background.Mix(a.selected, .4)
					badgeFg, badgeBg, badgeBd = a.onSelected, t.Success.Alpha(.16), t.Success.Alpha(.26)
				case card.Pressed():
					bg, line = t.SurfacePressed, sf.borderStrong
				case card.Hovered() || card.FocusVisible():
					bg, line = t.SurfaceHover, sf.borderStrong
				}

				animBg := card.AnimateColor("sm-bg", bg, activeAnim(motionQuick))
				animLine := card.AnimateColor("sm-bd", line, activeAnim(motionQuick))
				animIconFg := card.AnimateColor("sm-ifg", iconFg, activeAnim(motionQuick))
				card.Background(animBg).Border(1, animLine).Children(func() {
					ui.Box(c).Size(36, 36).Shrink(0).Center().Radius(10).Background(iconBg).Children(func() {
						icon(c, m.icon, iconSize, animIconFg)
					})
					ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
						ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(spaceS).Children(func() {
							ui.Text(c, m.title).SingleLine().FontSize(detailSize).FontWeight(semiBold).TextColor(t.Text)
							ui.Box(c).Shrink(0).Radius(badgeRadius).Padding(1, 6).Background(badgeBg).Border(1, badgeBd).Children(func() {
								ui.Text(c, m.badge).SingleLine().FontSize(captionSize - 1).FontWeight(500).TextColor(badgeFg)
							})
						})
						ui.Text(c, m.summary).FontSize(captionSize).TextColor(t.TextMuted).MaxLines(2)
					})
					dot := ui.Box(c).Size(18, 18).Shrink(0).Center().Radius(9)
					if selected {
						fill := t.Success
						if m.caution {
							fill = t.Warning
						}
						dot.Background(fill).Children(func() { icon(c, checkIcon, 12, t.Surface) })
					} else {
						dot.Border(1.5, t.Border.Mix(t.TextMuted, .35))
					}
				})
			}
		}).Row().FillWidth().Shrink(0).Gap(spaceM).Label(i18n.Text("share.title"))
		return
	}

	ui.RadioGroup(c, func() {
		for _, m := range modes {
			active := s.shareMode == m.value
			seg := ui.RadioBase(c.Key(fmt.Sprintf("share-mode-%d", m.value)), &s.shareMode, m.value).
				Label(m.label).Disabled(s.preparing).DimDisabled(false).
				Row().Grow(1).Basis(0).MinWidth(0).Height(toolHeight).
				Radius(buttonRadius).PaddingX(spaceS).Gap(6).Center()
			targetFg := t.TextMuted
			iconFg := t.TextMuted
			if active {
				targetFg = t.Text
				if m.caution {
					iconFg = t.Warning
				} else {
					iconFg = t.Success
				}
			} else if seg.Hovered() || seg.FocusVisible() {
				targetFg = t.Text
				iconFg = t.Text
				seg.Background(t.SurfaceHover)
			}
			fg := seg.AnimateColor("sm-fg", targetFg, activeAnim(motionQuick))
			weight := 500
			if active {
				weight = semiBold
			}
			seg.Children(func() {
				if active {
					pill := ui.Box(c.Key("share-mode-pill")).Absolute().Fill().PassThrough().ZIndex(-1).Radius(buttonRadius).
						Background(sf.elevated).Border(1, sf.borderSubtle).
						Transition(sharedPillTransition(shareModePillMatch{}))
					if t.Dark {
						pill.InsetShadow(0, 1, 0, 0, sf.rimHighlight)
					} else {
						pill.Shadow(0, 1, 2, 0, sf.shadowCard)
					}
				}
				icon(c, m.icon, 15, seg.AnimateColor("sm-ic", iconFg, activeAnim(motionQuick)))
				ui.Text(c, m.title).MinWidth(0).SingleLine().TruncateMiddle().FontSize(captionSize).
					FontWeight(weight).TextColor(fg)
			})
		}
	}).Row().FillWidth().Shrink(0).Gap(spaceXS).Padding(3).Radius(buttonRadius + 2).
		Background(sf.subtle).Border(1, sf.borderSubtle).Label(i18n.Text("share.title"))
}

func (s *panel) shareOptionsCard(c *ui.Context, wideCards bool) {
	sf := surfaces(c.Theme())
	askToggle := func(fill bool) {
		lockedByCampus := s.campus && !s.encryptedShare()
		detail := i18n.Text("share.askHint")
		val := &s.ask
		forced := true
		if lockedByCampus {
			detail = i18n.Text("share.campusRequirement")
			val = &forced
		}
		sw := shareOptionRow(c, "share-ask", i18n.Text("share.ask"), detail, val, s.preparing || lockedByCampus, lockedByCampus, !wideCards)
		if fill {
			sw.Grow(1).Basis(0).MinWidth(0)
		} else {
			sw.FillWidth()
		}
	}
	campusToggle := func(fill bool) {
		sw := shareOptionRow(c, "share-campus", i18n.Text("share.campus"), i18n.Text("share.campusDesc"), &s.campus, s.preparing, false, !wideCards)
		if fill {
			sw.Grow(1).Basis(0).MinWidth(0)
		} else {
			sw.FillWidth()
		}
	}

	card := ui.Column(c).FillWidth().Shrink(0).Radius(12).Background(shareCardSurface(c.Theme())).Border(1, sf.borderSubtle).Clip()
	if s.encryptedShare() {
		card.Children(func() { askToggle(false) })
		return
	}
	if wideCards {
		card.Row().AlignItems(ui.Stretch).Children(func() {
			askToggle(true)
			ui.Box(c).Width(1).AlignSelf(ui.Stretch).Background(sf.borderSubtle)
			campusToggle(true)
		})
		return
	}
	card.Children(func() {
		askToggle(false)
		subtleDivider(c)
		campusToggle(false)
	})
}

// Keep fallback fonts from moving the drop zone when switching modes.
const (
	shareTitleLine  = 18
	shareDetailLine = 16
)

func shareOptionRow(c *ui.Context, key, title, detail string, value *bool, disabled, dimDisabled, compact bool) ui.Element {
	t := c.Theme()
	padY := float32(10)
	if compact {
		padY = 8
	}
	sw := ui.SwitchBase(c.Key(key), value).Label(title).Description(detail).
		Disabled(disabled).DimDisabled(dimDisabled).
		Padding(padY, spaceM).AlignItems(ui.Center).Gap(spaceM)
	if !disabled && sw.Hovered() {
		sw.Background(t.SurfaceHover)
	}
	sw.Children(func() {
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			ui.Text(c, title).SingleLine().FontSize(bodySize).FixedLineHeight(shareTitleLine).FontWeight(500).TextColor(t.Text)
			ui.Text(c, detail).FontSize(captionSize).FixedLineHeight(shareDetailLine).TextColor(t.TextMuted).MaxLines(2)
		})
		switchTrack(c, *value)
	})
	return sw
}

func shareDropPrompt(c *ui.Context, title string, over, tall bool) {
	t := c.Theme()
	lift, scale := float32(0), float32(1)
	if over {
		lift, scale = -4, 1.03
	}
	if tall {
		ui.Image(c, folderArtFor(t.Dark)).Size(82, 88).AccessHidden(true).
			AnimatePose(ui.Pose{Y: lift, Scale: scale}, motionSmooth)
	} else {
		iconFg := t.TextMuted
		if over {
			iconFg = t.Success
		}
		ui.Icon(c, uploadIcon).Size(28, 28).Shrink(0).TextColor(iconFg).AccessHidden(true).
			AnimatePose(ui.Pose{Y: lift, Scale: scale}, motionSmooth)
	}
	titleText(c, title, deviceSize)
	subSize := float32(bodySize)
	if !tall {
		subSize = captionSize
	}
	ui.Text(c, i18n.Text("archive.auto")).FontSize(subSize).TextColor(t.TextMuted)
}

func shareCardSurface(t *ui.Theme) ui.Color {
	sf := surfaces(t)
	if t.Dark {
		return sf.subtle
	}
	return sf.pane
}

func shareEncryptedNotice(c *ui.Context, compact bool) {
	t := c.Theme()
	sf := surfaces(t)
	padY := float32(10)
	if compact {
		padY = 8
	}
	ui.Row(c).FillWidth().Shrink(0).Gap(spaceS).Radius(cardRadius).Padding(padY, spaceM).
		Background(shareCardSurface(t)).Border(1, sf.borderSubtle).Children(func() {
		ui.Icon(c, trustedIcon).Size(toolIconSize, toolIconSize).AlignSelf(ui.Start).MarginTop(2).Shrink(0).TextColor(t.Success)
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			ui.Text(c, i18n.Text("oneshot.encryptedLead")).FontSize(bodySize).FixedLineHeight(shareTitleLine).FontWeight(semiBold).TextColor(t.Success)
			ui.Text(c, i18n.Text("oneshot.encryptedDesc")).TextColor(t.TextMuted).FontSize(captionSize).FixedLineHeight(shareDetailLine)
		})
	})
}

func shareWarning(c *ui.Context) {
	t := c.Theme()
	ui.Row(c).FillWidth().Shrink(0).Gap(spaceS).Radius(cardRadius).Padding(10, spaceM).
		Background(tint(t, t.Warning)).Border(1, t.Warning.Alpha(.24)).Children(func() {
		ui.Icon(c, warningIcon).Size(toolIconSize, toolIconSize).AlignSelf(ui.Start).MarginTop(2).Shrink(0).TextColor(t.Warning)
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			ui.Text(c, i18n.Text("share.plain")).FontSize(bodySize).FixedLineHeight(shareTitleLine).FontWeight(semiBold).TextColor(t.Warning)
			ui.Text(c, i18n.Text("share.warning")).TextColor(t.Text.Mix(t.TextMuted, .45)).FontSize(captionSize).FixedLineHeight(shareDetailLine)
		})
	})
}

func (s *panel) sharingView(c *ui.Context, wide bool) {
	sh := s.share
	st := s.shareSnapshot(c, sh)
	if st.Result != "" && st.Complete == len(sh.files) {
		s.releaseShareFiles()
	}
	s.shareMeter.sample(time.Now(), st.Traffic)
	name := i18n.Text("share.count", len(sh.files))
	if len(sh.files) == 1 {
		name = sh.files[0].Name
	}
	main := func() {
		ui.Column(c).FillWidth().Grow(1).Center().Children(func() {
			ui.Scroll(c).FillWidth().MaxHeightPercent(100).Padding(spaceM, gutter).AlignItems(ui.Center).Gap(spaceS).Children(func() {
				if !wide {
					titleText(c, i18n.Text("share.title"), headingSize)
					ui.Text(c, name+"   "+fileops.FileSize(st.Total)).MaxWidth(dialogWidth).SingleLine().TruncateMiddle().Tooltip(name)
				}
				s.shareStatus(c, sh, st)
			})
		})
		actionBar(c).Children(func() { s.shareActions(c, sh, st) })
	}
	if !wide {
		ui.Column(c).Fill().Background(c.Theme().Surface).FontFeatures("tnum").Children(main)
		return
	}
	splitPage(c, func() {
		t := c.Theme()
		sf := surfaces(t)
		paneHeader(c, sf.pane, func() {
			titleText(c, i18n.Text("share.count", len(sh.files)), headingSize)
			ui.Spacer(c)
			metadata(c, fileops.FileSize(st.Total))
		})
		ui.Column(c).FillWidth().Grow(1).Padding(pageTop, gutter).Gap(spaceL).Children(func() {
			ui.Scroll(c).Grow(1).FillWidth().Gap(spaceS).Children(func() {
				for _, f := range sh.files {
					ui.Row(c).FillWidth().Gap(spaceS).AlignItems(ui.Center).Children(func() {
						fileBadge(c, f.Name)
						ui.Text(c, f.Name).MinWidth(0).SingleLine().TruncateMiddle().Tooltip(f.Name)
					})
				}
			})
			subtleDivider(c)
			shareWarning(c)
		})
	}, main)
}

func (s *panel) shareStatus(c *ui.Context, sh *webShare, st api.ShareState) {
	t := c.Theme()
	muted := func(str string) {
		ui.Text(c, str).FontSize(bodySize).TextColor(t.TextMuted).MaxWidth(dialogWidth).TextAlign(ui.Center)
	}
	switch {
	case st.Result != "":
		titleText(c, i18n.Display(st.Result), headingSize).MaxWidth(dialogWidth).TextAlign(ui.Center)
	case st.Pending != "":
		sh.zoomed = false
		ui.Icon(c, devicesIcon).Size(uploadSize, uploadSize).TextColor(c.Theme().TextMuted).MarginBottom(spaceXS)
		titleText(c, i18n.Text("share.request"), headingSize)
		ui.Text(c, st.Pending).Font("monospace").FontSize(detailSize).MaxWidth(dialogWidth).TextAlign(ui.Center)
		muted(i18n.Text("share.checkAddress"))
	case st.Peer != "":
		titleText(c, i18n.Text("share.active"), headingSize)
		metadata(c, st.Peer).TextColor(t.TextMuted).MaxWidth(dialogWidth).Tooltip(st.Peer)
		fraction := float64(st.Sent) / float64(max(1, st.Total))
		progressBar(c, fraction).Width(dialogWidth)
		ui.Row(c).Width(dialogWidth).AlignItems(ui.Center).Children(func() {
			ui.Textf(c, i18n.Text("format.shareProgress"), fraction*100, fileops.FileSize(st.Sent), fileops.FileSize(st.Total)).
				ContentTransition(numericRoll(false))
			ui.Spacer(c)
			metadata(c, fileops.FileSize(s.shareMeter.speed)+"/s").TextColor(t.TextMuted).
				ContentTransition(numericRoll(false))
		})
		muted(i18n.Text("share.sent", st.Complete, len(sh.files)))
		muted(i18n.Text("share.idle"))
	default:
		if sh.campus {
			muted(i18n.Text("share.campusConfirm"))
		} else if sh.confirm {
			muted(i18n.Text("share.scanConfirm"))
		} else {
			muted(i18n.Text("share.scan"))
		}
		seconds := secondsLeft(c, st.Until)
		countdown := i18n.Text("share.expires", seconds)
		code := qrDisplay{bitmap: s.qr, label: i18n.Text("share.qr"), zoomed: &sh.zoomed, caption: countdown}
		if s.shareReplacing {
			code.zoomed = nil
		}
		if seconds == 0 {
			code.bitmap = nil
		}
		code.frame(c, 260)
		if seconds == 0 {
			muted(i18n.Text("share.expired"))
			return
		}
		s.shareLink(c, sh, countdown)
		hint := i18n.Display(st.Contact)
		if hint == "" {
			hint = i18n.Text("share.waiting")
		}
		muted(hint)
	}
}

func (s *panel) shareLink(c *ui.Context, sh *webShare, countdown string) {
	t := c.Theme()
	sf := surfaces(t)
	const linkLineHeight = 18
	ui.Box(c).Width(dialogWidth).Radius(cardRadius).Background(sf.subtle).Border(1, sf.borderSubtle).
		PaddingY(spaceXS).Center().Children(func() {
		ui.Text(c, sh.link()).Width(dialogWidth).Font("monospace").FontSize(captionSize).
			FixedLineHeight(linkLineHeight).MinHeight(3 * linkLineHeight).TextAlign(ui.Center)
	})
	ui.Row(c).Width(dialogWidth).AlignItems(ui.Center).Gap(spaceS).Children(func() {
		ui.Text(c, countdown).Grow(1).MinWidth(0).TextColor(t.Warning).ContentTransition(numericRoll(true))
		label, shape := i18n.Text("share.copyLink"), copyIcon
		if c.Now().Before(sh.copyUntil) {
			c.After(sh.copyUntil.Sub(c.Now()))
			if sh.copyFailed {
				label, shape = i18n.Text("share.retryCopy"), warningIcon
			} else {
				label, shape = i18n.Text("copy.copied"), checkIcon
			}
		}
		copyBtn := primary.iconButton(c, shape, label, false).Shrink(0).MinWidth(pickerMinWidth)
		if copyBtn.Disabled(s.shareReplacing).Clicked() && !s.shareReplacing {
			sh.copyFailed = s.writeText == nil || s.writeText(sh.link()) != nil
			sh.copyUntil = c.Now().Add(2 * time.Second)
			c.Invalidate()
		}
	})
}

func (s *panel) shareExitButton(c *ui.Context, finished bool) ui.Element {
	if finished {
		return secondary.button(c, i18n.Text("action.back"), s.preparing)
	}
	return dangerText.iconButton(c, stopIcon, i18n.Text("action.stop"), s.preparing).Tooltip(i18n.Text("share.stop"))
}

func (s *panel) shareRefreshRequested(c *ui.Context, hint string) bool {
	switched := false
	if len(s.addresses) > 1 {
		sw := ghost.iconButton(c, switchIcon, i18n.Text("pair.switchAddress"), false)
		if sw.Disabled(s.shareReplacing).Clicked() && !s.shareReplacing {
			s.address = (s.address + 1) % len(s.addresses)
			switched = true
		}
	}
	ref := secondary.iconButton(c, refreshIcon, i18n.Text("action.refresh"), false).Tooltip(hint).Disabled(s.shareReplacing)
	return switched || ref.Clicked() && !s.shareReplacing
}

func (s *panel) shareActions(c *ui.Context, sh *webShare, st api.ShareState) {
	if s.shareExitButton(c, st.Result != "").Clicked() {
		files := s.shareSources
		s.shareGen++
		s.share, s.qr, s.shareSources, s.shareReplacing = nil, nil, nil, false
		if st.Result == "" {
			s.preparing = true
		}
		s.fileTask(func(update func(func())) {
			sh.stop()
			fileops.ReleaseZips(files)
			update(func() {
				if st.Result == "" {
					s.preparing = false
				}
			})
		})
		return
	}
	ui.Spacer(c)
	switch {
	case st.Result != "":
		if st.Complete < len(sh.files) {
			regen := primary.button(c, i18n.Text("share.regenerate"), s.preparing)
			if regen.Disabled(s.preparing || s.shareReplacing).Clicked() && !s.preparing && !s.shareReplacing {
				s.shareGen++
				gen := s.shareGen
				s.shareReplacing = true
				s.fileTask(func(update func(func())) {
					nets := fileops.Interfaces()
					update(func() {
						if sh == s.share && gen == s.shareGen {
							s.shareReplacing = false
							s.setShareAddresses(nets)
							s.beginShare(sh.files)
						}
					})
				})
			}
		}
	case st.Pending != "":
		if secondary.button(c, i18n.Text("action.decline"), sh.answering).Clicked() {
			s.answerShare(sh, st, false)
		}
		if primary.button(c, i18n.Text("share.allow"), sh.answering).Clicked() {
			s.answerShare(sh, st, true)
		}
	case st.Peer == "":
		if s.shareRefreshRequested(c, i18n.Text("share.invalidate")) {
			s.beginShare(sh.files)
		}
	}
}

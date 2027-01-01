package gui

import (
	"fmt"
	"slices"
	"time"

	"github.com/egoist/mygo/ui"

	"flitkin/internal/api"
	fileops "flitkin/internal/files"
	"flitkin/internal/i18n"
)

func (s *panel) devicesView(c *ui.Context, wide, over bool) {
	t := c.Theme()
	sf := surfaces(t)
	addDevice := func(compact bool) {
		title := i18n.Text("device.add")
		label := title
		if compact {
			label = ""
		}
		locked := s.discoveryLocked()
		add := secondary.tool(c, plusIcon, label, s.discoveryDimmed()).Disabled(locked).Label(title)
		if compact {
			add.Width(toolHeight).Tooltip(title)
		}
		if add.Clicked() {
			if v := s.pairing; v != nil && v.background {
				v.background = false
				c.Invalidate()
				return
			}
			s.inviteDevice(c, fileops.PairingInterfaces(), 0, false)
		}
	}
	headerContent := func() {
		count := i18n.Text("device.onlineCount", len(s.list), len(s.list))
		if s.disconnected {
			count = i18n.Text("service.shortOffline")
		}
		title := ui.Column(c).Gap(2)
		if !wide {
			title.Row().Gap(spaceS).AlignItems(ui.Center)
		}
		title.Children(func() {
			titleText(c, i18n.Text("device.paired"), headingSize)
			if s.disconnected {
				ui.Text(c, count).FontSize(captionSize).TextColor(t.Warning).SingleLine().Tooltip(i18n.Text("daemon.reconnecting"))
			} else if len(s.list) > 0 {
				online := 0
				for _, p := range s.list {
					if s.states[p.Pin].online {
						online++
					}
				}
				ui.Textf(c, i18n.Text("device.onlineCount"), online, len(s.list)).FontSize(captionSize).TextColor(t.TextMuted).SingleLine().
					ContentTransition(numericRoll(false))
			}
		})
		if len(s.list) > 0 {
			ui.Spacer(c)
			width, _ := c.Size()
			if wide {
				width = listWidth
			} else if width >= sidebarAt {
				width -= sidebarWidth + 1
			}
			space := width - 2*gutter - 3*spaceS - toolHeight - labelWidth(c, i18n.Text("device.paired"), headingSize, semiBold)
			if !wide {
				space -= spaceS + labelWidth(c, count, captionSize, 400)
			}
			addWidth := labelWidth(c, i18n.Text("device.add"), bodySize, 500) + toolLabelPadding
			compact := space < addWidth+labelWidth(c, i18n.Text("nearby.title"), bodySize, 500)+toolLabelPadding
			if compact {
				addWidth = toolHeight
			}
			ui.Row(c).Gap(spaceXS).Shrink(0).Children(func() {
				title := i18n.Text("connections.title")
				if secondary.tool(c, networkIcon, "", s.preparing).Width(toolHeight).Label(title).Tooltip(title).Clicked() {
					s.connections = true
				}
				s.nearbyButton(c, secondary, max(toolHeight, space-addWidth))
				addDevice(compact)
			})
		}
	}
	header := func() {
		if wide {
			paneHeader(c, sf.pane, headerContent)
		} else {
			ui.Row(c).FillWidth().Shrink(0).PaddingX(gutter).PaddingY(spaceM).AlignItems(ui.Center).Gap(spaceS).Children(headerContent)
		}
		if v := s.pairing; v != nil && v.background {
			left := secondsLeft(c, v.invite.Until)
			ui.Row(c.Key("pair-invite")).FillWidth().Shrink(0).Padding(spaceXS, spaceM).Gap(spaceS).
				AlignItems(ui.Center).Background(accents(t).selected).Children(func() {
				ui.Textf(c, i18n.Text("pair.active"), left/60, left%60).Grow(1).SingleLine().
					FontSize(detailSize).FontFeatures("tnum").TextColor(accents(t).onSelected)
				if secondary.compact(c, i18n.Text("pair.cancelInvite"), false).Clicked() {
					s.closePair()
				}
			})
		}
	}

	target := -1
	background := false
	list := func() {
		if len(s.list) == 0 {
			empty := ui.Column(c).FillWidth().Grow(1).Center().Gap(spaceM)
			if wide {
				empty.Radius(cardRadius).Background(t.Surface).Border(1, sf.borderSubtle).Padding(spaceM)
			}
			empty.Children(func() {
				medallion(c, devicesIcon, 52, t.Accent)
				titleText(c, i18n.Text("device.empty"), headingSize)
				hint := i18n.Text("device.hint")
				if !wide && !s.hasPending(-1) {
					hint = i18n.Text("device.firstSend")
				}
				ui.Text(c, hint).Balance().TextAlign(ui.Center).TextColor(t.TextMuted)
				s.nearbyButton(c, primary, 0)
				addDevice(false)
			})
		} else {
			if s.deviceList(c, wide) {
				target = s.selected
			}
		}
		s.deviceListFooter(c, wide, len(s.list) > 0 && !s.hasPending(target) && s.sending == nil && s.fileBatch == nil)
	}
	detail := func() {
		if wide {
			paneHeader(c, t.Surface, func() {
				if target >= 0 {
					s.deviceActions(c, true)
				} else {
					title := i18n.Text("device.select")
					if len(s.list) == 0 {
						title = i18n.Text("device.addHint")
					}
					titleText(c, title, headingSize).TextColor(t.TextMuted)
				}
			})
		}
		content := ui.Column(c).FillWidth().Gap(spaceM)
		if wide {
			if s.prefs.compact() || s.transferHeight(c) < 560 {
				content.Grow(1).Padding(spaceM, spaceL).Gap(spaceS)
			} else {
				content.Grow(1).Padding(pageTop, gutter)
			}
		} else {
			content.Padding(6, gutter).Gap(6)
		}
		content.Children(func() {
			if target >= 0 && !wide {
				s.deviceActions(c, false)
			}
			background = s.backgroundSend(target)
			batch := s.fileBatch
			if batch != nil && s.targetPin(target) != batch.pin {
				batch = nil
			}
			s.transferArea(c, wide, over && s.dragOrder == nil, target, background, batch)
			if target >= 0 && (s.sending == nil || batch != nil) {
				s.composerView(c, s.list[target], wide, !s.hasPending(target) && batch == nil)
			}
		})
	}
	if wide {
		splitPage(c, func() {
			header()
			ui.Column(c).FillWidth().Grow(1).Padding(spaceM).Children(list)
		}, detail)
	} else {
		header()
		ui.Column(c).FillWidth().Grow(1).MinHeight(64).PaddingX(gutter).Children(list)
		ui.Scroll(c.Key("device-detail")).FillWidth().Shrink(1).MinHeight(0).Children(detail)
	}
	if background {
		s.backgroundSendBar(c)
	}
}

func (s *panel) backgroundSendBar(c *ui.Context) {
	actionBar(c).Gap(spaceM).Children(func() {
		status := s.upload.label()
		if s.waiting {
			status = i18n.Text("device.wait")
		}
		ui.Column(c).Grow(1).MinWidth(0).Gap(spaceXS).Children(func() {
			titleText(c, i18n.Text("job.background", status), detailSize).SingleLine()
			label := i18n.Text("job.recipient", s.recipientLabel())
			if s.upload.download {
				label = i18n.Text("transfer.downloadingFrom", s.recipientLabel())
			}
			ui.Text(c, label).SingleLine().TruncateMiddle().Tooltip(label).FontSize(captionSize).TextColor(c.Theme().TextMuted)
		})
		i := slices.IndexFunc(s.list, func(p device) bool { return p.Pin == s.sendTarget.Pin })
		if i < 0 {
			if secondary.button(c, s.upload.stopLabel(), false).Clicked() {
				s.sending()
			}
		} else if secondary.button(c, i18n.Text("job.view"), false).Clicked() {
			s.selected, s.picked = i, true
			if s.states[s.sendTarget.Pin].offline {
				s.offlineOpen, s.allCollapsed = true, false
			}
			c.Invalidate()
		}
	})
}

func (s *panel) reconnectLocked(pin string) bool {
	return s.commands[commandKey{"reconnect", pin}] || s.deviceBusy(pin) || s.deviceWrites[deviceWriteKey{pin, deviceFieldRoute}] != nil ||
		s.preparing || s.states[pin].receiving != "" || s.sendingTo(pin) && !s.waiting
}

func (s *panel) requestReconnect(pin string, done func(string)) {
	s.command(commandKey{"reconnect", pin}, func() error { return s.d.Reconnect(pin) }, func(err error) {
		if err == nil && s.listNote.retryPin == pin {
			s.listNote = feedback{}
		}
		if done == nil {
			return
		}
		switch {
		case err == nil:
			done("")
		case api.Code(err) == "TRANSFER_BUSY", err.Error() == i18n.Wire("device.unknown"):
			done(err.Error())
		default:
			done(i18n.Wire("daemon.unreachable"))
		}
	})
}

func (s *panel) reconnectButton(c *ui.Context, p device, status presence) ui.Element {
	active := status.recovering
	if at, ok := s.reconnectShowAt[p.Pin]; ok {
		if delay := at.Sub(c.Now()); delay > 0 {
			c.After(delay)
		} else {
			active = true
		}
	}
	id := i18n.Text("format.deviceID", p.Name, p.Pin)
	if active {
		label := i18n.Text("device.recovering")
		return ui.ButtonBase(c).Size(toolHeight, toolHeight).Label(label).Description(id).Tooltip(label).
			Busy(true).Disabled(true).DimDisabled(false).Children(func() {
			arrow := ui.Icon(c, retryIcon).Size(toolIconSize, toolIconSize).TextColor(c.Theme().Success)
			if !appReduceMotion && !c.Preferences().ReduceMotion {
				arrow.Rotate(-360 * arrow.Loop("spin", time.Second, ui.Linear))
			}
		})
	}
	label := i18n.Text("device.reconnect")
	blocked := status.receiving != "" || s.sendingTo(p.Pin) && !s.waiting && !s.fileSendStarting()
	button := ghost.tool(c, retryIcon, "", blocked).Width(toolHeight).Label(label).Description(id).Tooltip(label).
		Disabled(s.reconnectLocked(p.Pin)).DimDisabled(false)
	if button.Clicked() {
		if s.reconnectShowAt == nil {
			s.reconnectShowAt = make(map[string]time.Time)
		}
		s.reconnectShowAt[p.Pin] = c.Now().Add(120 * time.Millisecond)
		s.reconnect(p)
	}
	return button
}

func (s *panel) reconnect(p device) {
	// Keep the current recipient visible when the first device comes online.
	current := s.list[s.selected]
	if current.Pin == p.Pin || !s.states[current.Pin].online {
		s.picked = true
	}
	if s.states[current.Pin].offline {
		s.offlineOpen = true
	}
	s.requestReconnect(p.Pin, func(reason string) {
		delete(s.reconnectShowAt, p.Pin)
		i := s.deviceIndex(p.Pin)
		live := s.states[p.Pin]
		if i < 0 || live.online && !live.sleeping {
			return
		}
		if reason != "" {
			s.deviceProblem(s.list[i], reason)
			s.listNote.retryPin = p.Pin
			return
		}
		if !live.sleeping {
			live.retried, live.recovering, live.text = time.Now(), true, i18n.Wire("device.recovering")
			s.states[p.Pin] = live
		}
		if s.list[i].Manual || s.list[i].Policy == "tail" {
			return
		}
		if !s.daemonBLE && hasBeacon && s.win != nil && s.nearby == nil && s.win.IsFocused() && s.page == pageDevices {
			s.beginNearby("")
		}
	})
}

func (s *panel) openConnection(p device) {
	s.routeFailure = ""
	s.routePhone = &p
	s.routeExpanded, s.clipExpanded = false, false
	s.computerAddress = computerAddress{}
}

func (s *panel) deviceMenu(p device, contextMenu bool) func(*ui.Menu) {
	return func(m *ui.Menu) {
		scan := func() {
			if !p.Manual && p.Policy != "tail" && m.Item(i18n.Text("device.scan")).Disabled(s.reconnectLocked(p.Pin)).Chosen() {
				s.beginNearby(p.Pin)
			}
		}
		if contextMenu {
			if m.Item(i18n.Text("device.connection")).Disabled(s.preparing).Chosen() {
				s.openConnection(p)
			}
			status := s.states[p.Pin]
			if status.sleepingLAN(p) && (!status.online || status.standby) &&
				m.Item(i18n.Text("device.checkConnection")).Disabled(s.reconnectLocked(p.Pin)).Chosen() {
				s.reconnect(p)
			}
			scan()
			m.Separator()
		}
		if m.Item(i18n.Text("device.rename")).Disabled(s.preparing).Chosen() {
			s.rename = &renameDialog{phone: p, draft: p.Name, icon: p.Icon, color: s.peerPalette(p.Pin).id}
			s.rename.input.SelectAll()
		}
		if !contextMenu {
			scan()
		}
		m.Separator()
		if m.Item(i18n.Text("device.unpair")).Danger().Disabled(s.preparing || s.sendingTo(p.Pin) || s.deviceBusy(p.Pin)).Chosen() {
			s.confirmForget(p)
		}
	}
}

func (s *panel) deviceActions(c *ui.Context, wide bool) {
	t := c.Theme()
	p := s.list[s.selected]
	status := s.states[p.Pin]
	actions := ui.Row(c.Key("actions:" + p.Pin)).FillWidth().AlignItems(ui.Center).Gap(spaceXS)
	if !s.preparing {
		actions.PopoverMenu(s.deviceMenu(p, true))
	}
	actions.Children(func() {
		if wide {
			dotColor, fallback := status.indicator(t)
			w, _ := c.Size()
			statusText := deviceHeaderStatus(status, fallback)
			activePulse := (!status.online && status.recovering) || status.sending != "" || status.receiving != ""
			if status.online && !status.offline {
				deviceMedallion(c, peerShape(p), 38, s.peerPalette(p.Pin))
			} else {
				medallion(c, peerShape(p), 38, dotColor)
			}
			ui.Column(c).Grow(1).MinWidth(0).MarginLeft(spaceS).Gap(2).Children(func() {
				titleText(c, p.Name, headingSize+1).FillWidth().MinWidth(0).SingleLine().TruncateMiddle().Tooltip(p.Name)
				ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
					statusDotMark(c, dotColor, activePulse)
					ui.Text(c, statusText).MinWidth(0).SingleLine().FontSize(captionSize).FontWeight(500).TextColor(dotColor).Tooltip(status.label())
					metadata(c, "·").Shrink(0)
					metadata(c, fmt.Sprintf("%.12s", p.Pin)).MinWidth(0).TruncateMiddle().Tooltip(p.Pin)
					if status.online && !status.standby && !status.at.IsZero() && w >= 1200 {
						metadata(c, "·").Shrink(0)
						metadata(c, status.at.Local().Format(i18n.Text("date.clock"))).Shrink(0)
					}
					if p.Expires != 0 {
						metadata(c, "·").Shrink(0)
						metadata(c, i18n.Text("trust.temporary")).Shrink(0).Tooltip(trustLabel(p))
					}
				})
			})
		} else {
			titleText(c, p.Name, detailSize).Grow(1).MinWidth(0).SingleLine().TruncateMiddle().Tooltip(p.Name)
		}
		if p.Expires == 0 {
			disabled := s.preparing || s.sending != nil
			label := i18n.Text("folder.title")
			w, _ := c.Size()
			minWidth := float32(500)
			if wide {
				minWidth = windowWidth
			}
			if w < minWidth {
				label = ""
			}
			pal := s.folderColors.palette(p.Pin)
			palFg, palBg := pal.icon(t.Dark), pal.container(t.Dark)
			button := ui.ButtonBase(c.Key("folders")).Gap(6).Height(toolHeight).PaddingX(spaceS).
				Radius(buttonRadius).Disabled(disabled).DimDisabled(false).
				Label(i18n.Text("device.openShared")).Tooltip(i18n.Text("folder.title"))
			fg, bg, bd := palFg, palBg, palFg.Alpha(.20)
			if disabled && !s.fileSendStarting() {
				fg = t.TextMuted.Mix(t.Surface, .22)
				bg = ui.Transparent
				bd = ui.Transparent
			} else if button.Pressed() {
				bg = palBg.Mix(palFg, .16)
			} else if button.Hovered() || button.FocusVisible() {
				bg = palBg.Mix(palFg, .09)
				bd = palFg.Alpha(.38)
			}
			animBg := button.AnimateColor("fbg", bg, motionQuick)
			animFg := button.AnimateColor("ffg", fg, motionQuick)
			animBd := button.AnimateColor("fbd", bd, motionQuick)
			scale := float32(1)
			if !disabled && button.Pressed() {
				scale = 0.98
			}
			button.Background(animBg).Border(1, animBd).AnimatePose(ui.Pose{Scale: scale}, motionTactile).Children(func() {
				ui.Icon(c, folderIcon).Size(toolIconSize, toolIconSize).TextColor(animFg)
				if label != "" {
					ui.Text(c, label).SingleLine().FontSize(bodySize).FontWeight(500).TextColor(animFg)
				}
			})
			if button.Clicked() {
				s.page = pageFolders
				s.pageChanged()
				c.Invalidate()
			}
		}
		route := i18n.Text("device.connection")
		routeLabel := route
		if w, _ := c.Size(); w < 500 || wide && w < 1000 {
			routeLabel = ""
		}
		shape, tip, style := routeIcon, route, ghost
		if hint := s.recoveryHint(c, p); hint != "" {
			shape, tip, style = warningIcon, route+" · "+hint, warningGhost
		}
		if style.tool(c.Key("route"), shape, routeLabel, s.preparing).Label(route).Tooltip(tip).Clicked() {
			s.openConnection(p)
		}
		more := ghost.tool(c.Key("more"), nil, "⋯", s.preparing).Label(i18n.Text("device.more")).Tooltip(i18n.Text("device.more"))
		more.PopoverMenuButton(s.deviceMenu(p, false), ui.PopoverMenuButtonOptions{At: ui.AnchorBottomEnd, Self: ui.AnchorTopEnd})
	})
}

// Account for rows outside the file queue and composer when choosing their density.
func (s *panel) transferHeight(c *ui.Context) float32 {
	_, h := c.Size()
	if s.playback != nil {
		h -= playbackBarHeight + 1
	}
	if s.hasPending(-1) {
		h -= compactHeight + spaceM
	}
	return h
}

func (s *panel) transferArea(c *ui.Context, wide, over bool, target int, background bool, batch *fileBatch) {
	t := c.Theme()
	busy := s.sending != nil
	if background {
		if target >= 0 {
			empty := ui.Column(c).FillWidth().Center().Gap(spaceS)
			if wide {
				empty.Grow(1)
			}
			empty.Children(func() {
				if wide {
					medallion(c, sendIcon, 48, t.TextMuted)
					titleText(c, i18n.Text("queue.empty"), headingSize)
				}
				ui.Text(c, i18n.Text("queue.wait")).FontSize(bodySize).TextColor(t.TextMuted)
			})
		}
		return
	}
	if (!busy || batch != nil) && target >= 0 {
		s.heldDraftRow(c, s.list[target].Pin)
	}
	if batch != nil {
		s.pendingView(c, wide, over, target, batch)
		return
	}
	if s.waiting {
		s.waitingRow(c)
	} else if s.active != nil && s.upload.count > 0 {
		label := s.upload.detail(s.active)
		ui.Text(c, label).MaxLines(3).TextAlign(ui.Center).Tooltip(label)
	}
	if s.hasPending(target) && (!busy || s.sendSource == sourceFiles) {
		s.pendingView(c, wide, over, target, nil)
	} else if !busy {
		hint, detail, fg := i18n.Text("queue.drop"), i18n.Text("archive.auto"), t.TextMuted
		failed := false
		if over {
			hint = s.queueDropHint(target)
		} else if q := s.drafts[s.targetPin(target)]; q != nil && q.result.label != nil {
			if text := q.result.visible(c); text != "" {
				detail = text
				if q.result.failed {
					failed, fg = true, t.Danger
				}
			}
		}
		if wide {
			ui.Column(c).FillWidth().Grow(1).Gap(spaceS).Children(func() {
				ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(spaceS).Children(func() {
					titleText(c, i18n.Text("queue.filesTitle"), deviceSize).Shrink(0)
					ui.Spacer(c)
					ui.Text(c, detail).MinWidth(0).FontSize(captionSize).TextColor(fg).SingleLine().Tooltip(detail)
				})
				zone := dropSurface(c, over).Grow(1).Center().Gap(spaceS)
				artHeight := float32(60)
				if s.transferHeight(c) < 620 || s.prefs.compact() {
					artHeight = 32
					zone.Padding(spaceS, spaceM)
				} else {
					zone.Padding(spaceM, spaceL)
				}
				zone.Children(func() {
					lift := float32(0)
					if over {
						lift = -3
					}
					ui.Image(c, folderArtFor(t.Dark)).Size(56, artHeight).MinHeight(22).Fit(ui.Contain).AccessHidden(true).
						AnimatePose(ui.Pose{Y: lift}, motionSmooth)
					titleText(c, hint, deviceSize).Height(22).Shrink(0).SingleLine().TruncateMiddle().Tooltip(hint)
					ui.Row(c.Key(target)).Gap(spaceM).MarginTop(spaceXS).Children(func() { s.filePickers(c, target) })
				})
				if len(s.list) == 0 {
					inlineBanner(c, "first-send", infoIcon, i18n.Text("device.firstSend"), t.TextMuted)
				}
			})
		} else {
			zone := dropSurface(c, over).Center().Gap(spaceS).Padding(spaceS, spaceM)
			zone.Children(func() {
				if !over {
					if failed {
						hint = detail
					} else {
						hint = i18n.Text("queue.zip", hint, detail)
					}
				}
				ui.Text(c, hint).Height(18).FontSize(captionSize).TextColor(fg).SingleLine().TruncateMiddle().Tooltip(hint)
				ui.Row(c.Key(target)).Gap(spaceM).Children(func() { s.filePickers(c, target) })
			})
		}
	} else if wide {
		ui.Spacer(c)
	}
	if busy && !s.waiting {
		sf := surfaces(t)
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(spaceM).Radius(cardRadius).
			Background(sf.subtle).Border(1, sf.borderSubtle).Padding(spaceS, spaceM).Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Gap(6).Children(func() {
				ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
					ui.Text(c, s.upload.label()).Shrink(0).SingleLine().FontSize(captionSize).FontWeight(500).TextColor(t.Text).
						ContentTransition(numericRoll(false))
					ui.Spacer(c)
					ui.Text(c, s.upload.peerLabel(s.recipientLabel())).SingleLine().TruncateMiddle().FontSize(captionSize).TextColor(t.TextMuted)
				})
				if s.upload.meter.sampled.IsZero() {
					indeterminateBar(c)
				} else {
					progressBar(c, s.upload.fraction()).FillWidth()
				}
			})
			if secondary.button(c, s.upload.stopLabel(), false).Clicked() {
				s.sending()
			}
		})
	}
}

func (s *panel) waitingRow(c *ui.Context) {
	t := c.Theme()
	sf := surfaces(t)
	ui.Column(c).FillWidth().Shrink(0).Gap(spaceS).
		Background(sf.subtle).Border(1, sf.borderSubtle).Radius(cardRadius).Padding(spaceM).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(spaceM).Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Gap(spaceXS).Children(func() {
				titleText(c, i18n.Text("queue.waitOnline"), detailSize)
				label := s.upload.peerLabel(s.recipientLabel())
				ui.Text(c, label).SingleLine().TruncateMiddle().Tooltip(label).FontSize(captionSize).TextColor(t.TextMuted)
			})
			if secondary.button(c, s.upload.stopLabel(), false).Clicked() {
				s.sending()
			}
		})
		indeterminateBar(c)
	})
}

func (s *panel) filePickers(c *ui.Context, target int) {
	locked := s.preparing || s.sending != nil
	var file, folder ui.Element
	if !s.hasPending(target) && s.fileBatch == nil {
		file = secondary.iconButton(c, fileIcon, i18n.Text("picker.files"), locked).MinWidth(120)
		folder = secondary.iconButton(c, folderIcon, i18n.Text("picker.folder"), locked).MinWidth(120)
	} else {
		fileLabel, folderLabel := i18n.Text("queue.addFiles"), i18n.Text("queue.addFolder")
		if !s.hasPending(target) {
			fileLabel, folderLabel = i18n.Text("picker.files"), i18n.Text("picker.folder")
		}
		dim := locked && !s.fileSendStarting()
		if w, _ := c.Size(); w >= windowWidth {
			file = secondary.iconButton(c, fileIcon, fileLabel, dim).Disabled(locked)
			folder = secondary.iconButton(c, folderPlusIcon, folderLabel, dim).Disabled(locked)
		} else {
			file = secondary.button(c, fileLabel, dim).Disabled(locked).PaddingX(spaceS).Shrink(1).MinWidth(0)
			folder = secondary.button(c, folderLabel, dim).Disabled(locked).PaddingX(spaceS).Shrink(1).MinWidth(0)
		}
	}
	if file.Clicked() {
		s.prepareSelection(nil, selectionRequest{target: target})
	}
	if folder.Clicked() {
		s.prepareSelection(nil, selectionRequest{target: target, folder: true})
	}
}

func (s *panel) deviceList(c *ui.Context, wide bool) bool {
	order := s.dragOrder
	if order == nil {
		order = s.deviceGroups()
	}
	front, offline, expanded := order.front, order.offline, order.expanded
	wasDragging := s.dragOrder != nil
	s.dragOrder = nil
	names := make(map[string]int, len(s.list))
	for _, phone := range s.list {
		names[phone.Name]++
	}
	var current ui.Element
	var currentVisible bool
	card := func(i int) {
		row, over := s.deviceRow(c.Key(s.list[i].Pin), i, order, wide, !wide || names[s.list[i].Name] > 1)
		if i == s.selected {
			current, currentVisible = row, true
		}
		if over {
			s.dragOrder = order
		}
	}
	ui.Scroll(c).FillWidth().Grow(1).Gap(spaceS).Children(func() {
		for _, i := range front {
			card(i)
		}
		if len(offline) == 0 {
			return
		}
		ui.Row(c).FillWidth().Height(compactHeight).AlignItems(ui.Center).MarginTop(spaceXS).Children(func() {
			rot := float32(-90)
			if expanded {
				rot = 0
			}
			ui.Icon(c, chevronIcon).Size(14, 14).Shrink(0).TextColor(c.Theme().TextMuted).MarginLeft(spaceXS).
				AnimatePose(ui.Pose{Rotate: rot}, motionQuick).AccessHidden(true)
			ui.Text(c, i18n.Text("device.offline")).FontSize(bodySize).TextColor(c.Theme().TextMuted).MarginLeft(spaceXS).MarginRight(6)
			countBadge(c, fmt.Sprint(len(offline)))
			ui.Spacer(c)
			label := i18n.Text("action.expand")
			if expanded {
				label = i18n.Text("action.collapse")
			}
			if ghost.compact(c, label, s.preparing).Clicked() {
				if len(front) == 0 {
					s.allCollapsed = expanded
				} else {
					s.offlineOpen = !expanded
				}
				if expanded && s.states[s.list[s.selected].Pin].offline {
					s.picked = false
				}
			}
		})
		if expanded {
			ui.Column(c.Key("offline-group")).FillWidth().Gap(spaceS).Transition(activeTransition(collapseTransition)).Children(func() {
				for _, i := range offline {
					card(i)
				}
			})
		}
	})
	if currentVisible && s.dragOrder == nil {
		current.Background(accents(c.Theme()).selected).Draw(selectionBar)
	}
	if wasDragging && s.dragOrder == nil {
		c.Invalidate()
	}
	return expanded || !s.states[s.list[s.selected].Pin].offline || s.dragOrder != nil
}

func (s *panel) deviceRow(c *ui.Context, i int, order *deviceOrder, wide, showPin bool) (ui.Element, bool) {
	t := c.Theme()
	sf := surfaces(t)
	phone := s.list[i]
	status := s.states[phone.Pin]
	selected := s.selected == i
	rowH := float32(deviceHeight)
	if !wide {
		rowH = 60
	}
	if s.prefs.compact() {
		rowH -= 10
	}
	card := ui.Row(c).FillWidth().Height(rowH).Shrink(0).Disabled(s.preparing).DimDisabled(false).
		PopoverMenu(s.deviceMenu(phone, true))
	over := !s.preparing && s.sending == nil && card.FileDragOver()
	showReconnect := !status.online && !status.standby && !status.sleeping &&
		(status.offline || !status.lost.IsZero() || status.recovering)
	var row ui.Element
	card.Children(func() {
		row = ui.ButtonBase(c).Fill().Border(1, ui.Transparent).PaddingX(spaceM - 1).
			Radius(cardRadius).Gap(spaceM).
			Description(i18n.Text("format.deviceStatus", phone.Name, phone.Pin, status.label()))
		if !over && showReconnect {
			row.PaddingRight(spaceS + toolHeight + spaceXS - 1)
			s.reconnectButton(c.Key("retry"), phone, status).Absolute().Right(spaceS).Top((rowH - toolHeight) / 2)
		}
	})
	haloBg := sf.pane
	if selected {
		row.Label(i18n.Text("device.current")).TabStop(false)
		if row.Clicked() {
			s.picked = true
			s.textInput.Focus()
		}
	} else {
		if row.Label(i18n.Text("action.select")).Clicked() {
			s.selected, s.picked = i, true
			s.listNote = feedback{}
		}
		targetBg := ui.Transparent
		if row.Hovered() {
			targetBg = t.SurfaceHover
		}
		bg := row.AnimateColor("row-bg", targetBg, motionQuick)
		row.Background(bg)
		haloBg = bg.Over(sf.pane)
	}
	name, hint := phone.Name, ""
	stackIdentity := wide && showPin && (phone.Expires != 0 || showReconnect)
	if !s.preparing && s.sending == nil {
		// Reconnecting under the pointer must never turn staging into a send.
		if over && !status.online {
			order.stagePin = phone.Pin
		}
		direct := status.online && len(s.staged(phone.Pin)) == 0 && order.stagePin != phone.Pin
		if over {
			dropHighlight(t, row)
			haloBg = dropColor(t)
			if direct {
				name, hint = i18n.Text("device.sendDrop", phone.Name), i18n.Text("device.folderDrop")
			} else {
				name, hint = i18n.Text("device.stage", phone.Name), i18n.Text("device.manualSend")
			}
			if phone.Expires != 0 || wide && showPin {
				name = phone.Name
			}
		}
		if paths := card.DroppedFiles(); len(paths) > 0 {
			s.stageDrop(paths, i, direct)
		}
	}
	row.Children(func() {
		opacity := float32(1)
		if status.offline && !over {
			opacity = offlineOpacity
		}
		dotColor, fallback := status.indicator(t)
		badgeBg := sf.subtle
		badgeFg := t.TextMuted.Alpha(opacity)
		badgeBorder := ui.Transparent
		if status.online && !status.offline {
			pal := s.peerPalette(phone.Pin)
			badgeBg = pal.container(t.Dark)
			badgeFg = pal.icon(t.Dark)
			badgeBorder = badgeFg.Alpha(.18)
		}
		badge := ui.Box(c).Size(36, 36).Shrink(0).Center().Radius(10).Background(badgeBg)
		if badgeBorder != ui.Transparent {
			badge.Border(1, badgeBorder)
		}
		badge.Draw(func(p *ui.Painter, r ui.Rect) {
			if selected && s.dragOrder == nil {
				haloBg = accents(t).selected
			}
			cx, cy := r.X+r.W-2, r.Y+r.H-2
			p.Fill(ui.Rect{X: cx - 5, Y: cy - 5, W: 10, H: 10}, haloBg, 5)
			p.Fill(ui.Rect{X: cx - 3.5, Y: cy - 3.5, W: 7, H: 7}, dotColor, 3.5)
		}).Children(func() {
			icon(c, peerShape(phone), 20, badgeFg)
		})
		gap := float32(5)
		if stackIdentity {
			gap = 2
		}
		ui.Column(c).Grow(1).MinWidth(0).Gap(gap).Children(func() {
			title := func() ui.Element {
				return ui.Text(c, name).MinWidth(0).SingleLine().TruncateMiddle().Tooltip(name).
					FontWeight(semiBold).FontSize(detailSize).TextColor(t.Text.Alpha(opacity))
			}
			if stackIdentity {
				title().FillWidth()
			}
			identity := ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(spaceS)
			if stackIdentity {
				identity.Gap(0)
			}
			identity.Children(func() {
				if !stackIdentity {
					title().Grow(1)
				}
				if phone.Expires != 0 {
					metadata(c, i18n.Text("trust.temporary")).Shrink(0).Opacity(opacity).Tooltip(trustLabel(phone))
					if stackIdentity {
						ui.Spacer(c)
					}
				}
				if showPin {
					metadata(c, fmt.Sprintf("%.12s", phone.Pin)).Shrink(0).Opacity(opacity)
				}
			})
			if over {
				ui.Text(c, hint).SingleLine().FontSize(captionSize).TextColor(t.Success)
			} else {
				note := ""
				switch {
				case s.sendingTo(phone.Pin) && s.sendSource == sourceFiles && !s.waiting && !s.fileSendStarting():
					note = i18n.Text("route.sending")
				case len(s.staged(phone.Pin)) > 0:
					note = i18n.Text("queue.staged", len(s.staged(phone.Pin)))
				case s.hasComposerDraft(phone.Pin):
					note = i18n.Text("queue.draft")
				}
				deviceStatus(c, status, fallback, opacity, note)
			}
		})
	})
	return row, over
}

func (status presence) indicator(t *ui.Theme) (ui.Color, string) {
	colors := accents(t)
	switch {
	case status.sleeping:
		return colors.standby, i18n.Text("status.sleeping")
	case status.offline:
		return colors.offline, i18n.Text("status.offline")
	case status.standby:
		return colors.standby, i18n.Text("status.connected")
	case status.online:
		return t.Success, i18n.Text("status.online")
	default:
		return colors.connecting, i18n.Text("status.pending")
	}
}

func deviceHeaderStatus(status presence, fallback string) string {
	switch {
	case status.sleeping:
		return i18n.Text("status.sleeping")
	case status.online && status.standby:
		return i18n.Text("status.connectedVia", i18n.Text("route.lan"))
	case status.online && status.text != "":
		return i18n.Display(status.text)
	case status.recovering:
		return i18n.Text("device.recovering")
	case status.text != "":
		return status.label()
	default:
		return fallback
	}
}

func deviceStatus(c *ui.Context, status presence, fallback string, opacity float32, note string) {
	t := c.Theme()
	state, label := fallback, status.label()
	switch {
	case status.sleeping || status.parked:
		state = i18n.Display(status.text)
	case !status.lost.IsZero() && !status.online && !status.recovering:
		state = i18n.Text("status.disconnected")
	case status.recovering || status.text == i18n.Wire("status.waitingComputer") || status.text == i18n.Wire("service.offline"):
		state = i18n.Display(status.text)
	case !status.online && !status.offline && status.text != "":
		state = i18n.Display(status.text)
	}
	ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
		ui.Text(c, state).Grow(1).MinWidth(0).SingleLine().FontSize(captionSize).TextColor(t.TextMuted.Alpha(opacity)).Tooltip(label)
		if note != "" {
			ui.Text(c, note).FontSize(captionSize).FontWeight(500).TextColor(t.Success).SingleLine().Shrink(0)
		}
	})
}

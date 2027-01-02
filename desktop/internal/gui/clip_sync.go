package gui

import (
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	fileops "flitkin/internal/files"
	"flitkin/internal/i18n"
)

func clipSyncSummary(bits uint8) string {
	share, receive := bits&3, bits>>2&3
	if share|receive == 0 {
		if bits&32 != 0 {
			return i18n.Text("sync.directOnly")
		}
		return i18n.Text("sync.disabled")
	}
	var parts []string
	add := func(key string, kinds uint8) {
		if kinds != 0 {
			name := [...]string{"", "kind.text", "sync.images", "sync.textImages"}[kinds]
			parts = append(parts, i18n.Text(key, i18n.Text(name)))
		}
	}
	add("sync.twoWay", share&receive)
	add("sync.sharing", share&^receive)
	add("sync.receiving", receive&^share)
	if receive&1 != 0 && bits&16 != 0 {
		parts = append(parts, i18n.Text("sync.autoSummary"))
	}
	if bits&32 != 0 {
		parts = append(parts, i18n.Text("sync.direct"))
	}
	return strings.Join(parts, " · ")
}

func (s *panel) clipPermissions(c *ui.Context, p *device) {
	subtleDivider(c)
	t := c.Theme()
	title, summary := i18n.Text("sync.title"), clipSyncSummary(p.ClipSync)
	toggle := ui.ButtonBase(c).Label(title).Description(summary).Expanded(s.clipExpanded).
		FillWidth().Height(42).AlignItems(ui.Center).Gap(spaceS).Radius(buttonRadius)
	if toggle.Hovered() {
		toggle.Background(t.SurfaceHover)
	}
	toggle.Children(func() {
		titleText(c, title, bodySize).Shrink(0)
		rot := float32(0)
		if s.clipExpanded {
			ui.Spacer(c)
			rot = 90
		} else {
			ui.Text(c, summary).Grow(1).MinWidth(0).TextAlign(ui.End).FontSize(captionSize).
				TextColor(t.TextMuted).MaxLines(2).Balance().Tooltip(summary)
		}
		ui.Icon(c, forwardIcon).Size(16, 16).Shrink(0).TextColor(t.TextMuted).
			AnimatePose(ui.Pose{Rotate: rot}, motionQuick).AccessHidden(true)
	})
	clicked := toggle.Clicked()
	if clicked {
		s.clipExpanded = !s.clipExpanded
	}
	if !s.clipExpanded {
		return
	}
	details := ui.Column(c.Key("clip-settings")).FillWidth().Gap(spaceXS).PaddingBottom(spaceS).Transition(activeTransition(collapseTransition))
	if clicked {
		details.ScrollIntoView()
	}
	details.Children(func() {
		s.syncControl(c, p, 5, "sync.direct", i18n.Text("sync.directHint", ui.ShortcutText(ui.Cmd|ui.Shift, ui.KeyJ)))
		pair := func(caption, text, image string, index int) {
			ui.Row(c).FillWidth().MinHeight(34).AlignItems(ui.Center).Gap(spaceS).Children(func() {
				ui.Text(c, i18n.Text(caption)).Grow(1).MinWidth(0).FontSize(bodySize)
				s.syncControl(c, p, index, text, i18n.Text("clipboard.text"))
				s.syncControl(c, p, index+1, image, i18n.Text("clipboard.images"))
			})
		}
		pair("sync.share", "sync.outText", "sync.outImage", 0)
		pair("sync.receive", "sync.inText", "sync.inImage", 2)
		// Keep the receive row stationary when switching between manual and automatic copying.
		if p.ClipSync&4 != 0 {
			s.syncControl(c, p, 4, "sync.auto", i18n.Text("sync.warning"))
		} else {
			hint := i18n.Text("sync.manual")
			if p.ClipSync&16 != 0 {
				hint = i18n.Text("sync.resume")
			}
			ui.Row(c).FillWidth().Height(36).AlignItems(ui.Center).Children(func() {
				ui.Text(c, hint).FillWidth().FontSize(captionSize).TextColor(t.TextMuted).Balance()
			})
		}
	})
}

func (s *panel) syncControl(c *ui.Context, p *device, index int, key, detail string) {
	pin := p.Pin
	bit := uint8(1 << index)
	before := p.ClipSync&bit != 0
	on, label := before, i18n.Text(key)
	var control ui.Element
	if index < 4 {
		control = ui.Checkbox(c.Key(key), &on, detail).Label(label).Tooltip(label).
			Shrink(0).MinHeight(34).Gap(spaceS).PaddingLeft(34 - 16)
		if index == 2 && !on && p.ClipSync&16 != 0 {
			control.Description(i18n.Text("sync.resume"))
		}
	} else {
		control = ui.SwitchBase(c.Key(key), &on).Label(label).Description(detail).
			FillWidth().Height(36).AlignItems(ui.Center).Gap(spaceS)
		if index == 4 {
			control.Tooltip(i18n.Text("sync.autoHint"))
		}
		control.Children(func() {
			ui.Text(c, label).Shrink(0).FontSize(bodySize)
			ui.Text(c, detail).Grow(1).MinWidth(0).FontSize(captionSize).TextColor(c.Theme().TextMuted).TextAlign(ui.End)
			switchTrack(c, on)
		})
	}
	if !control.Changed() {
		return
	}
	patch := func(value bool) func(*device) {
		return func(d *device) {
			d.ClipSync &^= bit
			if value {
				d.ClipSync |= bit
			}
		}
	}
	s.writeDeviceField(pin, deviceFieldSync+deviceField(index), patch(before), deviceFieldWrite{
		apply: patch(on), work: func() error { return s.d.SetClipSync(pin, index, on) },
		onError: func(error) { s.routeProblem(p, i18n.Wire("clipboard.saveFailed")) },
	})
}

func (s *panel) syncHeader(c *ui.Context, p device, count string) {
	busy := s.clipBusy[p.Pin]
	pending := p.ClipSync&12 != 0 && p.ClipNotice != ""
	details := pending && p.ClipNoticeSize > 0
	w, _ := c.Size()
	pullShape, copyShape, pushShape := downloadIcon, copyIcon, sendIcon
	if w < sidebarAt && p.ClipSync&12 != 0 && p.ClipSync&32 != 0 {
		pullShape, copyShape, pushShape = nil, nil, nil
	}
	heading := func() {
		title := i18n.Text("sync.title")
		switch {
		case details && count != "" && p.ClipSync&32 != 0 && w < composerIconsAt:
			ui.Icon(c, pasteIcon).Size(detailSize, detailSize).TextColor(c.Theme().TextMuted).Label(title).Tooltip(title)
		case details:
			titleText(c, title, bodySize).MinWidth(0).SingleLine().Tooltip(title)
		default:
			titleText(c, title, deviceSize).MinWidth(0).SingleLine().Tooltip(title)
		}
		if count != "" {
			counter := ui.Text(c, count).FontSize(captionSize).TextColor(c.Theme().TextMuted).SingleLine().MarginLeft(spaceXS).
				ContentTransition(numericRoll(false))
			if details {
				counter.MinWidth(0).Tooltip(count)
			} else {
				counter.Shrink(0)
			}
		}
		ui.Spacer(c)
		if pending {
			if left := secondsLeft(c, time.UnixMilli(p.ClipNoticeExpires)); left > 0 {
				clock := fmt.Sprintf("%d:%02d", left/60, left%60)
				expires := i18n.Text("sync.expires", clock)
				ui.Text(c, clock).FontSize(captionSize).FontFeatures("tnum").TextColor(c.Theme().TextMuted).
					Width(38).Shrink(0).SingleLine().TextAlign(ui.End).Label(expires).Tooltip(expires)
			}
		}
	}
	ui.Row(c).FillWidth().Height(30).AlignItems(ui.Center).Gap(spaceXS).Children(func() {
		if details {
			mode, kind := "sync.sharedCopy", "kind.text"
			if p.ClipNoticeDirect {
				mode = "sync.directCopy"
			}
			if p.ClipNoticeImage {
				kind = "kind.image"
			}
			summary := i18n.Text(mode, i18n.Text(kind), fileops.FileSize(int64(p.ClipNoticeSize)))
			ui.Column(c).Grow(1).MinWidth(0).Children(func() {
				ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(spaceXS).Children(heading)
				ui.Text(c, summary).FillWidth().SingleLine().FontSize(captionSize).TextColor(c.Theme().TextMuted).Tooltip(summary)
			})
			if ghost.tool(c.Key("dismiss:"+p.ClipNotice), closeRouteIcon, "", false).Size(compactHeight, compactHeight).PaddingX(0).Shrink(0).
				Disabled(busy).DimDisabled(false).Label(i18n.Text("sync.dismiss")).Tooltip(i18n.Text("sync.dismissHint")).Clicked() {
				s.clipAction(p, "dismiss")
			}
		} else {
			heading()
		}
		if p.ClipSync&12 != 0 {
			label, shape, hint := i18n.Text("sync.pull"), pullShape, i18n.Text("sync.pullHint")
			if pending {
				label, shape, hint = i18n.Text("sync.copy"), copyShape, i18n.Text("sync.copyHint")
			}
			// ClipReady describes the peer's receive grant, not its ability to share.
			if ghost.tool(c.Key("pull:"+p.ClipNotice), shape, label, false).Height(compactHeight).PaddingX(spaceXS).Shrink(0).
				Disabled(busy).DimDisabled(false).Tooltip(hint).Clicked() {
				s.clipAction(p, "pull")
			}
		}
		if p.ClipSync&32 == 0 {
			return
		}
		push := ghost.tool(c.Key("push"), pushShape, i18n.Text("sync.push"), !p.ClipReady).Height(compactHeight).PaddingX(spaceXS).Shrink(0)
		if p.ClipReady {
			push.Disabled(busy).DimDisabled(false).Tooltip(i18n.Text("sync.shortcut"))
		} else {
			push.Tooltip(i18n.Text("sync.off"))
		}
		if !busy && p.ClipReady && (push.Clicked() || s.page == pageDevices && s.routePhone == nil && !s.appearance.open && c.Shortcut(ui.Cmd|ui.Shift, ui.KeyJ) && !c.ShortcutRepeated()) {
			s.clipAction(p, "push")
		}
	})
}

func (s *panel) clipAction(p device, action string) {
	if s.clipBusy == nil {
		s.clipBusy = make(map[string]bool)
	}
	if s.clipBusy[p.Pin] {
		return
	}
	s.clipBusy[p.Pin] = true
	draft := s.composer(p.Pin)
	revision := draft.revision
	s.fileTask(func(update func(func())) {
		err := s.d.ClipAction(p.Pin, action, p.ClipNotice)
		update(func() {
			delete(s.clipBusy, p.Pin)
			if action == "dismiss" && err == nil {
				s.deviceGen.Add(1)
				s.applyDevicePatch(p.Pin, func(d *device) {
					if d.ClipNotice == p.ClipNotice {
						d.ClipNotice, d.ClipNoticeSize, d.ClipNoticeExpires = "", 0, 0
						d.ClipNoticeImage, d.ClipNoticeDirect = false, false
					}
				})
				return
			}
			if draft.revision != revision || draft.writing {
				return
			}
			switch {
			case err != nil:
				reason := err.Error()
				if i18n.Display(reason) == reason {
					reason = i18n.Wire("sync.missing")
				}
				draft.setResult(problem(reason))
			case action == "push":
				draft.setResult(info("sync.sent"))
			default:
				draft.setResult(info("sync.done"))
			}
		})
	})
}

package gui

import (
	"context"
	"net"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"flitkin/internal/api"
	"flitkin/internal/beacon"
	"flitkin/internal/diag"
	"flitkin/internal/files"
	"flitkin/internal/i18n"
)

var scanPairs = beacon.ScanPairs

type pairingView struct {
	phoneRequests        chan string
	beacons              beacon.PairBeacons
	cancel               context.CancelFunc
	nets                 []*net.IPNet
	index                int
	single               bool
	invite               api.Invite
	qr                   *ui.Bitmap
	joining, zoomed      bool
	discover             bool
	beaconHint           string
	draft                api.JoinRequest
	name, check, failure string
	trusted              bool
	answer               chan api.PairDecision
	previous             *pairingView
	holdUntil            time.Time
	copied               string
	copyUntil            time.Time
	copyFailed           bool
	detailsCopied        bool
	background           bool
}

func (s *panel) dismissPair(c *ui.Context) {
	s.closeTailPair()
	if v := s.pairing; v != nil && v.detailsCopied && c.Now().Before(v.invite.Until) {
		v.background = true
		c.Invalidate()
		return
	}
	s.closePair()
}

func (s *panel) closePair() {
	if v := s.pairing; v != nil && v.cancel != nil {
		v.cancel()
	}
	s.pairing = nil
}

func (s *panel) inviteDevice(c *ui.Context, nets []*net.IPNet, index int, single bool) {
	s.stopNearby()
	s.closeTailPair()
	old := s.pairing
	s.closePair()
	s.listNote = feedback{}
	v := &pairingView{nets: nets, index: index, single: single}
	s.pairing = v
	c.Invalidate()
	if len(nets) == 0 {
		v.failure = i18n.Wire("nearby.offline")
		return
	}
	if s.welcome != nil || old != nil && !old.discover {
		v.handoff(c, old)
	}
	s.runPair(v)
}

func (v *pairingView) handoff(c *ui.Context, old *pairingView) {
	if old == nil {
		v.holdUntil = c.Now().Add(120 * time.Millisecond)
	} else if old.qr != nil || old.invite.LocalID != "" {
		v.previous, v.holdUntil = old, c.Now().Add(120*time.Millisecond)
	} else {
		v.previous, v.holdUntil = old.previous, old.holdUntil
	}
}

func (v *pairingView) display(c *ui.Context) *pairingView {
	if old := v.previous; old != nil {
		now := c.Now()
		if now.Before(v.holdUntil) && now.Before(old.invite.Until) {
			c.After(v.holdUntil.Sub(now))
			return old
		}
		v.previous = nil
	}
	return v
}

func (s *panel) runPair(v *pairingView) {
	ctx, cancel := context.WithCancel(s.ctx)
	v.cancel = cancel
	if v.discover {
		v.phoneRequests = make(chan string, 16)
	}
	draft := v.draft
	s.fileTask(func(post func(func())) {
		defer cancel()
		update := func(fn func()) {
			post(func() {
				if s.pairing == v {
					v.previous = nil
					fn()
				}
			})
		}
		var stopBeacon context.CancelFunc
		stopBroadcast := func() {
			if stopBeacon != nil {
				stopBeacon()
			}
		}
		defer stopBroadcast()
		confirm := func(wait context.Context, name, check string) api.PairDecision {
			stopBroadcast()
			answer := make(chan api.PairDecision, 1)
			update(func() {
				v.background = false
				v.qr, v.invite = nil, api.Invite{}
				v.name, v.check, v.answer = name, check, answer
			})
			select {
			case ok := <-answer:
				return ok
			case <-wait.Done():
				return api.PairDecision{}
			}
		}
		var p device
		var err error
		if v.joining {
			p, err = s.d.Join(ctx, draft, confirm)
		} else {
			ip := v.nets[v.index].IP
			req := api.PairRequest{IP: ip.String(), PhoneRequests: v.phoneRequests, Discover: v.discover, Bluetooth: v.discover && hasBeacon, Dual: !v.single && ip.To4() != nil && len(v.nets) > 1}
			p, err = s.d.Pair(ctx, req, func(inv api.Invite) {
				if v.discover {
					if req.Bluetooth && inv.Beacon != nil && stopBeacon == nil {
						bctx, stop := context.WithDeadline(ctx, inv.Until)
						stopBeacon = stop
						packet := *inv.Beacon
						if scanPairs != nil && len(packet.Service) == 36 {
							s.watchers.Go(func() {
								defer diag.Catch()
								_ = scanPairs(bctx, packet.Service, func(service [16]byte, data []byte) {
									update(func() {
										if bctx.Err() == nil {
											v.beacons.Observe(service, data, time.Now(), v.nets, s.localPin, s.list)
										}
									})
								})
							})
						}
						s.watchers.Go(func() {
							defer diag.Catch()
							ready := func() {
								update(func() { v.beaconHint = i18n.Wire("pair.broadcast") })
							}
							if err := advertise(bctx, packet, ready); err != nil && bctx.Err() == nil {
								update(func() { v.beaconHint = i18n.Wire("pair.lanFallback", err) })
							}
						})
					}
					active := stopBeacon != nil
					inv.Beacon = nil
					update(func() {
						v.invite = inv
						if req.Bluetooth && v.beaconHint == "" {
							if active {
								v.beaconHint = i18n.Wire("pair.startBroadcast")
							} else {
								v.beaconHint = i18n.Wire("pair.lanOnly")
							}
						}
					})
					return
				}
				qr, err := desktopQR(inv.Text, pairQRVersion)
				if err != nil {
					update(func() { v.failure = i18n.Wire("qr.failed") })
					cancel()
					return
				}
				img := qr.Image(-1)
				update(func() { v.qr, v.invite = ui.NewBitmap(img).Pixelated(), inv })
			}, confirm)
		}
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			update(func() {
				if v.background {
					s.pairing = nil
					if time.Now().Before(v.invite.Until) {
						s.listNote = problem(err.Error())
					}
					return
				}
				v.cancel, v.qr, v.answer, v.check = nil, nil, nil, ""
				v.failure = err.Error()
				if !v.invite.Until.IsZero() && !time.Now().Before(v.invite.Until) {
					v.failure = i18n.Wire("pair.refresh")
					if v.discover {
						v.failure = i18n.Wire("nearby.ended")
					}
				}
				v.invite = api.Invite{}
			})
			return
		}
		state, readErr := api.ReadSnapshot(ctx, s.d)
		update(func() {
			s.pairing = nil
			s.deviceGen.Add(1)
			first := len(s.list) == 0 || s.welcome != nil && s.welcome.firstRun
			if s.welcome != nil {
				s.closeWelcome(true)
			}
			if first {
				s.offerNotifications()
			}
			folder := ""
			if first && readErr == nil {
				folder = state.Inbox
			}
			s.paired(p.Name, folder)
			if readErr == nil {
				s.applySnapshot(state)
				for i, peer := range s.list {
					if peer.Pin == p.Pin {
						s.selected, s.picked = i, true
					}
				}
			}
		})
	})
}

const (
	pairWideWidth    = 736
	pairCompactWidth = 440
	pairWideAt       = pairWideWidth + 2*spaceM
)

func (s *panel) pairView(c *ui.Context) {
	v := s.pairing
	t := c.Theme()
	muted := func(text string) {
		ui.Text(c, text).MaxWidth(dialogWidth).TextAlign(ui.Center).TextColor(t.TextMuted).FontSize(bodySize)
	}
	if v.joining || v.check != "" {
		dialogBody(c).Gap(spaceS).Children(func() {
			if v.check == "" {
				ui.Text(c, i18n.Text("device.add")).FontSize(dialogSize).Bold()
				s.joinForm(c, v)
				return
			}
			medallion(c, brandIcon, 52, t.Accent)
			ui.Text(c, i18n.Text("pair.compare")).FontSize(dialogSize).Bold()
			muted(v.name)
			sf := surfaces(t)
			ui.Box(c).Radius(14).Background(sf.subtle).Border(1, sf.borderStrong).Padding(spaceM, gutter).Children(func() {
				ui.Text(c, v.check).Font("monospace").LetterSpacing(4).FontSize(codeSize).Bold().TextColor(t.Accent)
			})
			if v.answer == nil {
				muted(i18n.Text("pair.waiting"))
			} else {
				muted(i18n.Text("pair.compareHint"))
				ui.Checkbox(c, &v.trusted, i18n.Text("trust.makeTrusted"))
				if v.trusted {
					muted(i18n.Text("pair.trusted"))
				} else {
					muted(i18n.Text("pair.temporary"))
				}
			}
			ui.Row(c).Gap(spaceM).Children(func() {
				if secondary.button(c, i18n.Text("action.cancel"), false).Clicked() {
					s.closePair()
				} else if v.answer != nil && primary.button(c, i18n.Text("pair.match"), false).Clicked() {
					v.answer <- api.PairDecision{Allow: true, Trusted: v.trusted}
					v.answer = nil
				}
			})
		})
		return
	}

	if v.discover {
		s.localPairView(c, v)
		return
	}

	display := v.display(c)
	qr, inv := display.qr, display.invite
	seconds := secondsLeft(c, inv.Until)
	if seconds == 0 {
		qr = nil
	}
	clock := i18n.Text("pair.expires", seconds/60, seconds%60)
	caption := i18n.Text("pair.title")
	if inv.Code != "" {
		caption = i18n.Text("pair.codeValue", pairCodeText(inv.Code))
	}
	code := qrDisplay{bitmap: qr, label: i18n.Text("pair.qr"), zoomed: &v.zoomed, caption: caption + " · " + clock}
	if display != v {
		code.zoomed = nil
	}
	if v.failure != "" {
		s.pairSheet(c, pairTabQR, func() {
			sheetTitle(c, warningIcon, i18n.Text("pair.failed"))
			reason := i18n.Display(v.failure)
			ui.Text(c, reason).MaxWidth(dialogWidth).Tooltip(reason).TextAlign(ui.Center).TextColor(t.Danger)
			ui.Row(c).FillWidth().Gap(spaceS).AlignItems(ui.Center).Children(func() {
				s.pairAddressBar(c, v, v, 0)
				ui.Spacer(c)
				s.refreshPairButton(c, v)
			})
			s.pairActions(c, v, false)
		})
		return
	}
	const qrSide = 292
	w, h := c.Size()
	compact := w < pairWideAt
	hasDetails := qr != nil && inv.Code != "" && inv.Port != 0
	clockWidth, _ := c.MeasureText(0, ui.Span{Text: clock, Size: detailSize, Features: "tnum"})
	refreshWidth := labelWidth(c, i18n.Text("action.refresh"), bodySize, 500) + toolLabelPadding
	expiryWidth := clockWidth + refreshWidth
	expiry := func() {
		ui.Spacer(c)
		timerColor := t.TextMuted
		if seconds > 0 && seconds <= 30 {
			timerColor = t.Warning
		}
		timer := ui.Text(c, clock).FontFeatures("tnum").FontSize(detailSize).SingleLine().Shrink(0).TextColor(timerColor).
			ContentTransition(numericRoll(true))
		if qr == nil {
			timer.Invisible()
		}
		s.refreshPairButton(c, v)
	}
	s.pairSheet(c, pairTabQR, func() {
		if compact {
			minSide := 220
			if s.supportsTailPair() {
				minSide = 196
			}
			side := min(qrSide, minSide+max(0, int(h)-560))
			ui.Column(c).AlignItems(ui.Center).Children(func() {
				code.frame(c, side)
				hint := ui.Row(c).AlignItems(ui.Center).Gap(spaceXS)
				if qr == nil {
					hint.Invisible()
				}
				hint.Children(func() {
					display.scanHint(c, i18n.Text("pair.scan"))
					pairZoomHint(c, code, 0)
				})
			})
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(spaceXS).Children(func() {
				rowWidth := min(w-2*spaceM, pairCompactWidth) - 2*(spaceM+1)
				s.pairAddressBar(c, v, display, rowWidth-pairFamilyWidth-4*spaceXS-expiryWidth)
				expiry()
			})
			s.pairDetails(c, v, display, qr != nil, true)
			s.pairActions(c, v, hasDetails)
			return
		}
		display.scanHint(c, i18n.Text("pair.scanHint"))
		ui.Row(c).FillWidth().Gap(gutter).AlignItems(ui.Stretch).Children(func() {
			ui.Column(c).Width(qrSide).Shrink(0).Gap(spaceS).Children(func() {
				code.frame(c, qrSide)
				ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(spaceS).Children(func() {
					pairZoomHint(c, code, qrSide-3*spaceS-expiryWidth)
					expiry()
				})
			})
			ui.Column(c).Grow(1).MinWidth(0).Gap(spaceL).Children(func() {
				s.pairDetails(c, v, display, qr != nil, false)
				ui.Row(c).FillWidth().MinHeight(toolHeight).AlignItems(ui.Center).Gap(spaceS).Children(func() {
					s.pairAddressBar(c, v, display, 0)
				})
				s.pairActions(c, v, hasDetails)
			})
		})
	})
}

func (s *panel) pairSheet(c *ui.Context, tab pairTab, content func()) {
	w, h := c.Size()
	compact := w < pairWideAt
	if !s.supportsTailPair() {
		sheet := dialogBody(c)
		showQR := tab == pairTabQR && s.pairing.failure == ""
		if showQR {
			if compact {
				sheet.Padding(spaceM).Gap(spaceS)
			} else {
				sheet.Width(pairWideWidth).Padding(pageTop).Gap(spaceL)
			}
		}
		sheet.Children(func() {
			if tab == pairTabNearby {
				ui.Text(c, i18n.Text("nearby.title")).FontSize(dialogSize).Bold()
			} else if showQR || tab == pairTabTailscale {
				s.pairHeader(c, tab)
			}
			content()
		})
		return
	}

	width, height := float32(pairWideWidth), float32(504)
	padX, padY, headerGap := float32(pageTop), float32(pageTop), float32(spaceS)
	if compact {
		width, height = min(w-2*spaceM, pairCompactWidth), 640
		padX, padY, headerGap = spaceM, spaceS, spaceXS
	}
	dialogSurface(c.Theme(), ui.Column(c)).Size(width, min(height, h-2*spaceS)).Padding(padY, padX).Gap(spaceS).Children(func() {
		ui.Column(c).FillWidth().Shrink(0).Gap(headerGap).Children(func() {
			s.pairHeader(c, tab)
		})
		body := ui.Column(c.Key(tab)).FillWidth().Grow(1).MinHeight(0).Center().Gap(spaceM)
		if tab != pairTabQR {
			body.Children(content)
			return
		}
		body.Children(func() {
			area := ui.Scroll(c).FillWidth().MaxHeightPercent(100).AlignItems(ui.Center).Gap(spaceM)
			if compact {
				area.Gap(spaceXS)
			}
			area.Children(content)
		})
	})
}

func (s *panel) pairResults(c *ui.Context, hasPeers bool, content func()) {
	if s.welcome != nil || !s.supportsTailPair() {
		content()
		return
	}
	if !hasPeers {
		ui.Column(c).FillWidth().MaxWidth(480).Grow(1).MinHeight(0).Center().Children(func() {
			ui.Scroll(c).FillWidth().MaxHeightPercent(100).AlignItems(ui.Center).TextAlign(ui.Center).Children(content)
		})
		return
	}
	ui.Scroll(c).FillWidth().Grow(1).MinHeight(0).AlignItems(ui.Center).Gap(spaceS).Children(content)
}

func (s *panel) pairHeader(c *ui.Context, tab pairTab) {
	ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
		ui.Row(c).Basis(0).Grow(1).Children(func() {
			if secondary.tool(c, backIcon, i18n.Text("action.back"), false).Clicked() {
				s.dismissPair(c)
			}
		})
		titleText(c, i18n.Text("device.add"), dialogSize)
		ui.Row(c).Basis(0).Grow(1).Justify(ui.End).Children(func() {
			if tab == pairTabQR && !s.supportsTailPair() {
				s.nearbyButton(c, secondary, 0)
			}
		})
	})
	s.pairModeBar(c, tab)
}

func (v *pairingView) scanHint(c *ui.Context, hint string) {
	color := c.Theme().TextMuted
	if v.detailsCopied && c.Now().Before(v.invite.Until) {
		hint, color = i18n.Text("pair.copyHint"), c.Theme().Success
	}
	ui.Text(c, hint).TextColor(color)
}

func pairTool(c *ui.Context, icon *ui.SVG, title string, available float32) ui.Element {
	if available != 0 && labelWidth(c, title, bodySize, 500)+toolLabelPadding > available {
		return ghost.tool(c, icon, "", false).Label(title).Tooltip(title)
	}
	return ghost.tool(c, icon, title, false)
}

func pairZoomHint(c *ui.Context, code qrDisplay, available float32) {
	zoom := pairTool(c, zoomIcon, i18n.Text("qr.click"), available).Cursor(ui.CursorZoomIn)
	if code.bitmap == nil {
		zoom.Invisible()
	} else if code.zoomed == nil {
		zoom.Disabled(true)
	} else if zoom.Clicked() {
		*code.zoomed = true
		c.Invalidate()
	}
}

func pairCodeText(code string) string {
	if len(code) == 6 {
		return code[:3] + " " + code[3:]
	}
	return code
}

func pairEndpointText(value string) string {
	if len(value) <= 24 {
		return value
	}
	cut := strings.LastIndexByte(value[:len(value)/2+1], ':') + 1
	if cut == 0 {
		return value
	}
	if value[cut] == ':' {
		cut++
	}
	return value[:cut] + "\n" + value[cut:]
}

func (s *panel) pairDetails(c *ui.Context, v, display *pairingView, live, compact bool) {
	t, inv := c.Theme(), display.invite
	sf := surfaces(t)
	card := ui.Column(c).FillWidth().Radius(cardRadius+2).Background(sf.subtle).Border(1, sf.borderSubtle).Justify(ui.Center)
	if compact {
		card.Height(132).Shrink(0).Padding(spaceS, spaceM)
	} else {
		card.Grow(1).Gap(spaceM).Padding(spaceL)
	}
	card.Children(func() {
		switch {
		case !live && v.qr != nil:
			ui.Text(c, i18n.Text("pair.scanExpired")).TextColor(t.TextMuted)
		case !live:
			ui.Text(c, i18n.Text("pair.creating")).TextColor(t.TextMuted)
		case inv.Code == "" || inv.Port == 0:
			ui.Text(c, i18n.Text("pair.oldDaemon")).TextColor(t.TextMuted)
		default:
			keyWidth := float32(48)
			for _, key := range []string{"pair.code", "pair.address", "pair.port"} {
				keyWidth = max(keyWidth, labelWidth(c, i18n.Text(key), detailSize, 400))
			}
			row := func(key, value, label string, height float32, large bool) {
				ui.Row(c).FillWidth().Height(height).AlignItems(ui.Center).Gap(spaceS).Children(func() {
					ui.Text(c, key).Width(keyWidth).FontSize(detailSize).SingleLine().Shrink(0).TextColor(t.TextMuted)
					if large {
						ui.Text(c, pairCodeText(value)).Grow(1).Font("monospace").FontSize(30).Bold()
					} else {
						ui.Text(c, pairEndpointText(value)).Label(value).Grow(1).MinWidth(0).Tooltip(value).
							FontSize(17).FontWeight(500).FontFeatures("tnum").MaxLines(2).LineHeight(1.15)
					}
					s.pairCopyButton(c, v, label, value, display != v)
				})
			}
			row(i18n.Text("pair.code"), inv.Code, i18n.Text("pair.copyCode"), 36, true)
			subtleDivider(c).MarginY(spaceXS)
			row(i18n.Text("pair.address"), display.nets[display.index].IP.String(), i18n.Text("pair.copyIP"), 40, false)
			row(i18n.Text("pair.port"), strconv.Itoa(inv.Port), i18n.Text("pair.copyPort"), toolHeight, false)
		}
	})
}

func (s *panel) pairCopyButton(c *ui.Context, v *pairingView, label, value string, disabled bool) {
	t := c.Theme()
	btn := ui.ButtonBase(c.Key(label)).Size(toolHeight, toolHeight).Radius(buttonRadius).Label(label).
		Disabled(disabled).DimDisabled(false)
	shape, fg, bg, tip := copyIcon, t.TextMuted, ui.Transparent, label
	if !disabled && (btn.Hovered() || btn.FocusVisible()) {
		bg = t.SurfacePressed
		fg = t.Text
	}
	if v.copyFeedback(c, label) {
		shape, fg, tip = checkIcon, t.Success, i18n.Text("copy.copied")
		bg = tint(t, fg)
		if v.copyFailed {
			shape, fg, tip = warningIcon, t.Danger, i18n.Text("copy.error")
			bg = tint(t, fg)
		}
		btn.Description(tip)
	}
	btn.Background(btn.AnimateColor("pcbg", bg, motionQuick)).Tooltip(tip).Children(func() {
		ui.Icon(c, shape).Size(iconSize, iconSize).Shrink(0).
			TextColor(btn.AnimateColor("pcfg", fg, motionQuick)).ContentTransition(iconSwapTransition).AccessHidden(true)
	})
	if btn.Clicked() && !disabled {
		s.copyPair(c, v, label, value)
	}
}

func (v *pairingView) refreshIndex(nets []*net.IPNet) int {
	if len(v.nets) == 0 {
		return 0
	}
	current := v.nets[v.index].IP
	fallback := -1
	for i, n := range nets {
		if current.Equal(n.IP) {
			return i
		}
		if fallback == -1 && (current.To4() == nil) == (n.IP.To4() == nil) {
			fallback = i
		}
	}
	return max(0, fallback)
}

const pairFamilyWidth = 92

func (s *panel) pairAddressBar(c *ui.Context, v, display *pairingView, switchWidth float32) {
	t := c.Theme()
	if len(display.nets) == 0 {
		ui.Text(c, i18n.Text("pair.noAddress")).TextColor(t.TextMuted)
		return
	}
	family := i18n.Text("format.ipv4")
	if display.invite.Dual {
		family = i18n.Text("format.dual")
	} else if display.nets[display.index].IP.To4() == nil {
		family = i18n.Text("format.ipv6")
	}
	ui.Row(c).Width(pairFamilyWidth).Center().Gap(spaceS).Radius(badgeRadius).Background(t.Background).PaddingY(spaceXS).Children(func() {
		ui.Text(c, family).FontWeight(500).TextColor(t.TextMuted)
		if !display.invite.Dual && len(display.nets) > 1 {
			ui.Textf(c, i18n.Text("format.index"), display.index+1, len(display.nets)).FontFeatures("tnum").TextColor(t.TextMuted)
		}
	})
	if len(v.nets) < 2 {
		return
	}
	next := (v.index + 1) % len(v.nets)
	single := next != 0
	if v.invite.Dual {
		next, single = v.index, true
	}
	hint := i18n.Text("pair.switch", v.nets[next].IP.String())
	if v.invite.Dual {
		hint = i18n.Text("pair.olderPhones", v.nets[next].IP.String())
	} else if v.nets[v.index].IP.To4() != nil && v.nets[next].IP.To4() == nil {
		hint = i18n.Text("pair.tryIPv6", v.nets[next].IP.String())
	}
	if pairTool(c, switchIcon, i18n.Text("pair.switchAddress"), switchWidth).Tooltip(hint).Clicked() {
		s.inviteDevice(c, v.nets, next, single)
	}
}

func (s *panel) refreshPairButton(c *ui.Context, v *pairingView) {
	if ghost.tool(c, retryIcon, i18n.Text("action.refresh"), false).Tooltip(i18n.Text("pair.refreshCodes")).Clicked() {
		s.refreshPair(c, v)
	}
}

func (s *panel) refreshPair(c *ui.Context, v *pairingView) {
	nets := files.PairingInterfaces()
	s.inviteDevice(c, nets, v.refreshIndex(nets), v.single)
}

func (v *pairingView) joinAttempt(draft api.JoinRequest) *pairingView {
	return &pairingView{joining: true, draft: draft, nets: v.nets, index: v.index, single: v.single}
}

func (s *panel) pairActions(c *ui.Context, v *pairingView, hasDetails bool) {
	const actionHeight = buttonHeight + spaceXS
	ui.Row(c).FillWidth().Gap(spaceS).Children(func() {
		if v.failure == "" {
			canCopy := hasDetails && v.previous == nil
			label, shape := i18n.Text("pair.copy"), copyIcon
			if canCopy && v.copyFeedback(c, label) {
				label, shape = i18n.Text("copy.copied"), checkIcon
				if v.copyFailed {
					label, shape = i18n.Text("copy.error"), warningIcon
				}
			}
			copyButton := primary.iconButton(c, shape, label, !hasDetails).Height(actionHeight).Basis(0).Grow(1)
			if copyButton.Disabled(!canCopy).Clicked() && canCopy {
				s.copyPair(c, v, i18n.Text("pair.copy"), net.JoinHostPort(v.nets[v.index].IP.String(), strconv.Itoa(v.invite.Port))+"#"+v.invite.Code)
				if !v.copyFailed {
					v.detailsCopied = true
				}
			}
		} else if s.welcome != nil || !s.supportsTailPair() {
			if secondary.iconButton(c, backIcon, i18n.Text("action.back"), false).Height(actionHeight).Basis(0).Grow(1).Clicked() {
				s.closePair()
			}
		}
		if secondary.button(c, i18n.Text("pair.enterCode"), false).Height(actionHeight).Basis(0).Grow(1).Clicked() {
			s.closePair()
			s.pairing = v.joinAttempt(api.JoinRequest{})
		}
	})
}

func (s *panel) joinForm(c *ui.Context, v *pairingView) {
	busy := v.cancel != nil
	local := v.draft.LocalID != ""
	if local {
		ui.Text(c, i18n.Text("pair.enterDevice", pairAlias(v.draft.LocalID))).TextColor(c.Theme().TextMuted)
	} else {
		ui.Text(c, i18n.Text("pair.details")).TextColor(c.Theme().TextMuted)
	}
	field := func(label, hint string, value *string) bool {
		caption := ui.Text(c, label).Width(dialogWidth).FontSize(captionSize).TextColor(c.Theme().TextMuted)
		input := ui.TextInput(c.Key(label), value).Label(label).Placeholder(hint).Width(dialogWidth).Height(40).Radius(buttonRadius).ReadOnly(busy)
		if caption.Clicked() {
			input.Focus()
		}
		if input.Changed() {
			v.failure = ""
		}
		return input.Submitted()
	}
	if !local {
		if ghost.compact(c, i18n.Text("pair.paste"), busy).Clicked() && !busy {
			if q, ok := api.ParseJoinText(mygo.Clipboard.ReadText()); ok {
				v.draft = q
				v.failure = ""
			} else {
				v.failure = i18n.Wire("pair.pasteHint")
			}
		}
		field(i18n.Text("pair.address"), i18n.Text("pair.addressHint"), &v.draft.IP)
		if !busy && strings.Contains(v.draft.IP, ":") {
			if q, ok := api.ParseJoinText(v.draft.IP); ok {
				v.draft = q
			}
		}
		field(i18n.Text("pair.port"), i18n.Text("pair.port"), &v.draft.Port)
	}
	enter := field(i18n.Text("pair.code"), i18n.Text("pair.sixDigits"), &v.draft.Code)
	q := api.JoinRequest{LocalID: v.draft.LocalID, IP: strings.TrimSpace(v.draft.IP), Port: strings.TrimSpace(v.draft.Port), Code: api.PairCodeInput(v.draft.Code)}
	_, err := q.Endpoint()
	if enter && !busy && err != nil {
		v.failure = err.Error()
	}
	if busy {
		ui.Text(c, i18n.Text("pair.connecting")).TextColor(c.Theme().TextMuted)
	} else if v.failure != "" {
		ui.Text(c, i18n.Display(v.failure)).MaxWidth(dialogWidth).TextColor(c.Theme().Danger)
	} else if err != nil && q.IP != "" && q.Port != "" && len(q.Code) >= 6 {
		ui.Text(c, i18n.Display(err.Error())).TextColor(c.Theme().Danger)
	}
	ui.Row(c).Gap(spaceM).Children(func() {
		back := secondary.iconButton(c, backIcon, i18n.Text("action.back"), false)
		if !local {
			back.Tooltip(i18n.Text("pair.backQR"))
		}
		if back.Clicked() {
			if local {
				s.closePair()
			} else {
				s.refreshPair(c, v)
			}
			return
		}
		connect := primary.button(c, i18n.Text("action.connect"), busy || err != nil).MinWidth(pickerMinWidth)
		if !busy && err == nil && (connect.Clicked() || enter) {
			s.pairing = v.joinAttempt(q)
			s.runPair(s.pairing)
		}
	})
	if local && !busy && ghost.compact(c, i18n.Text("nearby.retry"), false).Clicked() {
		s.startLocalPair(c)
	}
}

func (s *panel) copyPair(c *ui.Context, v *pairingView, label, value string) {
	if !c.Now().Before(v.invite.Until) {
		return
	}
	v.copied, v.copyUntil = label, c.Now().Add(2*time.Second)
	v.copyFailed = s.writeText == nil || s.writeText(value) != nil
	c.Invalidate()
}

func (v *pairingView) copyFeedback(c *ui.Context, label string) bool {
	if v.copied != label || !c.Now().Before(v.copyUntil) {
		return false
	}
	c.After(v.copyUntil.Sub(c.Now()))
	return true
}

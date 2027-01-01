package gui

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"flitkin/internal/api"
	"flitkin/internal/diag"
	"flitkin/internal/files"
	"flitkin/internal/i18n"
)

type pairTab int

const (
	pairTabNearby pairTab = iota
	pairTabTailscale
	pairTabQR
)

type tailDiscoverState struct {
	running    bool
	hasPending bool
	pending    bool
	confirmed  bool
	failed     bool
	errText    string
}

type tailPairView struct {
	cancel       context.CancelFunc
	discovery    api.TailscaleDiscovery
	discoveryRev uint64
	loaded       bool
	refreshing   bool
	manual       bool
	target       string
	connecting   bool
	joining      bool
	confirmReq   *api.TailPairRequest
	answer       chan bool
	failure      string
	routeErrors  map[string]string
	tailQR
	paired   *device
	folder   string
	result   api.TailPairCheck
	checking bool
	checkAt  time.Time
}

func (s *panel) supportsTailPair() bool {
	if _, ok := s.d.(api.TailPairService); !ok {
		return false
	}
	return s.tailPairCap || s.daemon.version == ""
}

func (s *panel) closeTailPair() {
	if v := s.tailPair; v != nil && v.cancel != nil {
		v.cancel()
	}
	s.tailPair = nil
}

func (s *panel) startTailPair(c *ui.Context) {
	s.stopNearby()
	s.closePair()
	s.closeTailPair()
	s.listNote = feedback{}
	v := &tailPairView{refreshing: true}
	s.tailPair = v
	c.Invalidate()
	s.runTailListen(v)
}

func (s *panel) runTailListen(v *tailPairView) {
	svc, ok := s.d.(api.TailPairService)
	if !ok {
		v.refreshing = false
		v.failure = i18n.Wire("daemon.upgradeCapability", api.TailPair)
		return
	}
	ctx, cancel := context.WithCancel(s.ctx)
	v.cancel = cancel
	s.fileTask(func(post func(func())) {
		defer cancel()
		update := func(fn func()) {
			post(func() {
				if s.tailPair == v && !v.joining {
					fn()
				}
			})
		}
		confirm := func(wait context.Context, req api.TailPairRequest) bool {
			answer := make(chan bool, 1)
			r := req
			update(func() {
				v.discoveryRev++
				v.tailQR = tailQR{}
				v.connecting = false
				v.failure = ""
				v.confirmReq = &r
				v.answer = answer
			})
			select {
			case ok := <-answer:
				return ok
			case <-wait.Done():
				return false
			}
		}
		p, err := svc.TailscaleListen(ctx, func(d api.TailscaleDiscovery) {
			update(func() {
				v.discoveryRev++
				if d.State == "running" && !d.CLIAvailable {
					d.Peers, d.KnownPeers = v.discovery.Peers, v.discovery.KnownPeers
				}
				v.discovery = d
				v.loaded = true
				v.refreshing = d.State == "running" && !d.CLIAvailable
			})
		}, confirm)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			update(func() {
				v.discoveryRev++
				v.discovery.DiscoverableUntil = time.Time{}
				v.tailQR = tailQR{}
				v.cancel = nil
				v.refreshing = false
				v.connecting = false
				v.confirmReq = nil
				v.answer = nil
				v.failure = err.Error()
				if err.Error() == i18n.Wire("tailpair.unavailable") {
					v.discovery.Connected = false
				}
				if !v.loaded {
					s.queryTailPair(v, svc)
				}
			})
			return
		}
		s.finishTailPairSuccess(ctx, v, p, update)
	})
}

func (s *panel) refreshTailPair(v *tailPairView) {
	svc, ok := s.d.(api.TailPairService)
	if !ok || v.refreshing || v.connecting {
		return
	}
	if v.cancel == nil && !v.joining {
		v.failure = ""
		v.refreshing = true
		s.runTailListen(v)
		return
	}
	v.failure = ""
	s.queryTailPair(v, svc)
}

func (s *panel) queryTailPair(v *tailPairView, svc api.TailPairService) {
	v.refreshing = true
	rev := v.discoveryRev
	s.fileTask(func(post func(func())) {
		d, err := svc.TailscaleDiscover(s.ctx)
		post(func() {
			if s.tailPair != v || v.discoveryRev != rev {
				return
			}
			v.refreshing = false
			if err != nil {
				v.discovery.DiscoverableUntil = time.Time{}
				v.tailQR = tailQR{}
				v.failure = err.Error()
				return
			}
			if v.cancel == nil {
				d.DiscoverableUntil = time.Time{}
			} else if !s.tailAutoCap && d.DiscoverableUntil.IsZero() {
				d.DiscoverableUntil = v.discovery.DiscoverableUntil
			}
			v.discovery = d
			v.loaded = true
		})
	})
}

func (s *panel) joinTailPeer(v *tailPairView, target string) {
	svc, ok := s.d.(api.TailPairService)
	if !ok {
		return
	}
	target = strings.TrimSpace(target)
	if target == "" {
		return
	}
	if v.cancel != nil {
		v.cancel()
		v.cancel = nil
	}
	ctx, cancel := context.WithCancel(s.ctx)
	v.cancel = cancel
	v.joining = true
	v.discoveryRev++
	v.refreshing = false
	v.discovery.DiscoverableUntil = time.Time{}
	v.connecting = true
	v.failure = ""
	v.confirmReq = nil
	v.answer = nil
	s.fileTask(func(post func(func())) {
		defer cancel()
		update := func(fn func()) {
			post(func() {
				if s.tailPair == v {
					fn()
				}
			})
		}
		confirm := func(wait context.Context, req api.TailPairRequest) bool {
			answer := make(chan bool, 1)
			r := req
			update(func() {
				v.connecting = false
				v.confirmReq = &r
				v.answer = answer
			})
			select {
			case ok := <-answer:
				return ok
			case <-wait.Done():
				return false
			}
		}
		p, err := svc.TailscaleJoin(ctx, target, confirm)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			update(func() {
				v.cancel = nil
				v.joining = false
				v.connecting = false
				v.confirmReq = nil
				v.answer = nil
				v.failure = err.Error()
			})
			return
		}
		s.finishTailPairSuccess(ctx, v, p, update)
	})
}

func (s *panel) finishTailPairSuccess(ctx context.Context, v *tailPairView, p device, update func(func())) {
	gen := s.deviceGen.Load()
	state, readErr := api.ReadSnapshot(ctx, s.d)
	update(func() {
		v.paired, v.confirmReq, v.answer = &p, nil, nil
		v.checking = true
		first := len(s.list) == 0 || s.welcome != nil && s.welcome.firstRun
		if s.welcome != nil {
			s.closeWelcome(true)
		}
		if first {
			s.offerNotifications()
		}
		if first && readErr == nil {
			v.folder = state.Inbox
		}
		if readErr == nil {
			s.applyPolledSnapshot(state, gen)
			for i, peer := range s.list {
				if peer.Pin == p.Pin {
					s.selected, s.picked = i, true
				}
			}
		}
		s.deviceGen.Add(1)
	})
	result := api.VerifyTailData(ctx, s.d, p)
	update(func() { s.finishTailCheck(v, result) })
}

func (s *panel) finishTailCheck(v *tailPairView, result api.TailPairCheck) {
	v.result, v.checking = result, false
	if i := s.deviceIndex(v.paired.Pin); i >= 0 && result.Probe != nil {
		s.rememberTest(s.list[i], true, result.Probe)
	}
}

func (s *panel) retryTailCheck(c *ui.Context, v *tailPairView, p device) {
	v.checking = true
	v.checkAt = c.Now().Add(120 * time.Millisecond)
	check := func(reason string) {
		if s.tailPair != v {
			return
		}
		i := s.deviceIndex(p.Pin)
		if reason != "" || i < 0 || s.list[i].Policy != p.Policy || s.list[i].Expires != 0 || s.disconnected {
			v.result.Issue, v.checking = reason, false
			return
		}
		ctx, cancel := context.WithCancel(s.ctx)
		v.cancel = cancel
		s.fileTask(func(post func(func())) {
			defer cancel()
			result := api.VerifyTailData(ctx, s.d, p)
			post(func() {
				if s.tailPair == v {
					s.finishTailCheck(v, result)
				}
			})
		})
	}
	if s.tailAutoCap {
		s.requestReconnect(p.Pin, check)
	} else {
		check("")
	}
}

func (s *panel) tailPairResult(c *ui.Context, v *tailPairView) {
	t, p := c.Theme(), *v.paired
	i := s.deviceIndex(p.Pin)
	if i >= 0 {
		p = s.list[i]
	}
	st := s.states[p.Pin]
	failed := v.result.Message == i18n.Wire("tail.dataFailed")
	enabled := i >= 0 && p.Expires == 0 && p.Policy != "" && !s.disconnected
	issue := v.result.Issue
	if probe := v.result.Probe; probe != nil {
		issue = probe.TailWarning
	}
	if v.checking && v.checkAt.IsZero() {
		v.checkAt = c.Now().Add(120 * time.Millisecond)
	}
	dialogBody(c).Gap(spaceM).Children(func() {
		medallion(c, trustedIcon, 52, t.Success)
		title := i18n.Text("guiTail.saved", p.Name)
		ui.Text(c, title).MaxWidth(dialogWidth).MaxLines(2).Tooltip(title).TextAlign(ui.Center).FontSize(dialogSize).Bold()
		inset(c).Height(146).Shrink(0).Center().Gap(spaceXS).Children(func() {
			label, fg := i18n.Text("guiTail.verified"), t.Success
			if v.checking && c.Now().Before(v.checkAt) {
				c.After(v.checkAt.Sub(c.Now()))
				if v.result.Message == "" {
					return
				}
			}
			switch {
			case v.checking && !c.Now().Before(v.checkAt):
				label, fg = i18n.Text("guiTail.checking"), t.TextMuted
			case failed:
				label, fg = i18n.Text("guiTail.unverified"), t.Warning
			case v.result.Message == i18n.Wire("tail.phoneDemand"):
				label, fg = i18n.Text("guiTail.onDemand"), t.Text
			}
			ui.Text(c, label).FontSize(detailSize).FontWeight(semiBold).TextColor(fg)
			if v.result.Message == "" {
				indeterminateBar(c)
				return
			}
			ui.Text(c, i18n.Display(v.result.Message)).FillWidth().TextAlign(ui.Center).FontSize(bodySize)
			hint, color := "", t.TextMuted
			switch {
			case s.disconnected:
				hint, color = i18n.Text("daemon.reconnecting"), t.Warning
			case i >= 0 && !enabled:
				hint = i18n.Text("route.tailOff")
			case issue != "" && issue != i18n.Wire("tail.setupPhone"):
				hint, color = i18n.Display(issue), t.Warning
			case failed:
				hint = i18n.Text("guiTail.repairHint")
			case !p.Manual && v.result.Message == i18n.Wire("tail.dataVerified"):
				hint = i18n.Text("guiTail.phoneHint")
			case v.result.Probe != nil && v.result.Probe.Micros > 0:
				d := v.result.Probe
				hint = i18n.Text("diagnostics.roundTrip", diagnosticPath(d.Path), float64(d.Micros)/1000)
			}
			if hint != "" {
				ui.Text(c, hint).FillWidth().TextAlign(ui.Center).FontSize(captionSize).TextColor(color).MaxLines(3).Tooltip(hint)
			}
		})
		if v.folder != "" {
			ui.Text(c, i18n.Text("welcome.folder")+" · "+v.folder).FillWidth().SingleLine().TruncateMiddle().Tooltip(v.folder).FontSize(captionSize).TextColor(t.TextMuted)
		}
		ui.Row(c).Width(dialogWidth).Gap(spaceS).Children(func() {
			if i >= 0 && secondary.button(c, i18n.Text("device.connection"), false).Clicked() {
				s.closeTailPair()
				s.openConnection(p)
				s.routeExpanded = failed || !p.Manual
			}
			if failed && enabled && issue != i18n.Wire("tail.identityMismatch") {
				busy := v.checking || s.reconnectLocked(p.Pin) || st.sending != "" || s.sendingTo(p.Pin)
				label := i18n.Text("guiTail.retry")
				if !s.tailAutoCap {
					label = i18n.Text("diagnostics.testTail")
				}
				if secondary.button(c, label, false).Disabled(busy).DimDisabled(false).Clicked() {
					s.retryTailCheck(c, v, p)
				}
			}
			ui.Spacer(c)
			if primary.button(c, i18n.Text("action.done"), false).MinWidth(80).Clicked() {
				s.closeTailPair()
			}
		})
	})
}

func (s *panel) setTailDiscoverable(next bool) {
	svc, ok := s.d.(api.TailPairService)
	if !ok {
		return
	}
	w := &s.tailDiscover
	if !w.running && !w.hasPending {
		w.confirmed = s.tailDiscoverable
	}
	s.tailDiscoverable = next
	s.deviceGen.Add(1)
	w.pending = next
	w.hasPending = true
	w.failed = false
	w.errText = ""
	if w.running {
		return
	}
	w.running = true
	s.runTailDiscoverWrite(svc)
}

func (s *panel) runTailDiscoverWrite(svc api.TailPairService) {
	w := &s.tailDiscover
	desired := w.pending
	w.hasPending = false
	s.fileTask(func(post func(func())) {
		err := svc.SetTailscaleDiscoverable(desired)
		post(func() {
			if err != nil {
				diag.Warn(diag.Preferences, err)
			} else {
				w.confirmed = desired
			}
			if w.hasPending {
				s.runTailDiscoverWrite(svc)
				return
			}
			w.running = false
			if err != nil {
				s.tailDiscoverable = w.confirmed
				w.failed = true
				w.errText = err.Error()
			}
			s.deviceGen.Add(1)
		})
	})
}

func (s *panel) pairModeBar(c *ui.Context, current pairTab) {
	if !s.supportsTailPair() {
		return
	}
	w, _ := c.Size()
	nearbyLabel := i18n.Text("nearby.title")
	if w < 480 {
		nearbyLabel = i18n.Text("nearby.short")
	}
	tab := current
	choiceStrip(c, i18n.Text("device.add"), &tab, []segmentChoice[pairTab]{
		{pairTabNearby, nearbyLabel},
		{pairTabTailscale, i18n.Text("brand.tailscale")},
		{pairTabQR, i18n.Text("welcome.qr")},
	}, func(next pairTab) {
		switch next {
		case pairTabNearby:
			s.closeTailPair()
			if s.welcome != nil {
				s.closePair()
			} else {
				s.startLocalPair(c)
			}
		case pairTabTailscale:
			s.startTailPair(c)
		case pairTabQR:
			s.closeTailPair()
			s.inviteDevice(c, files.PairingInterfaces(), 0, false)
		}
	})
}

func (s *panel) tailPairDialogView(c *ui.Context) {
	v := s.tailPair
	if v == nil {
		return
	}
	if v.paired != nil {
		s.tailPairResult(c, v)
		return
	}
	if v.confirmReq != nil {
		dialogBody(c).Gap(spaceS).Children(func() { s.tailPairContent(c, v) })
		return
	}
	s.pairSheet(c, pairTabTailscale, func() {
		s.tailPairContent(c, v)
	})
}

func (s *panel) tailPairContent(c *ui.Context, v *tailPairView) {
	if v.confirmReq != nil {
		s.tailPairConfirmBody(c, *v.confirmReq, v.joining, v.answer == nil, func() {
			s.closeTailPair()
		}, func() {
			if v.answer != nil {
				v.answer <- true
				v.answer = nil
			}
		})
		return
	}
	if v.qr != nil {
		if ip, payload := s.tailQRTarget(c, v); payload != "" && payload == v.qrPayload {
			s.tailQRView(c, v, ip)
			return
		}
		v.tailQR = tailQR{}
	}
	if v.manual {
		s.tailPairManualView(c, v)
		return
	}
	s.tailPairListView(c, v)
}

func tailOSIcon(osName string) *ui.SVG {
	switch strings.ToLower(osName) {
	case "macos":
		return macIcon
	case "linux":
		return linuxIcon
	case "windows":
		return workstationIcon
	default:
		return computerIcon
	}
}

func (s *panel) tailPairListView(c *ui.Context, v *tailPairView) {
	t := c.Theme()
	sf := surfaces(t)
	d := v.discovery
	searching := d.State == "running" && !d.CLIAvailable

	statusText, statusColor := i18n.Text("tailpair.checking"), t.TextMuted
	switch {
	case !v.loaded && v.refreshing:
		statusText, statusColor = i18n.Text("tailpair.checking"), t.TextMuted
	case d.Connected && (d.CLIAvailable || searching):
		statusText, statusColor = i18n.Text("tailpair.connected"), t.Success
	case d.Connected && !d.CLIAvailable:
		statusText, statusColor = i18n.Text("tailpair.cliMissing"), t.Warning
	case d.State == "needs_login":
		statusText, statusColor = i18n.Text("tailpair.needsLogin"), t.Warning
	default:
		statusText, statusColor = i18n.Text("tailpair.disconnected"), t.Warning
	}

	ui.Row(c).FillWidth().MinHeight(toolHeight).AlignItems(ui.Center).Gap(spaceS).Children(func() {
		statusDotMark(c, statusColor, d.Connected)
		ui.Text(c, statusText).Grow(1).MinWidth(0).SingleLine().TruncateMiddle().FontSize(detailSize).FontWeight(500).TextColor(statusColor)
		if secs := secondsLeft(c, d.DiscoverableUntil); secs > 0 && d.Connected && !s.disconnected {
			timer := ui.Text(c, i18n.Text("tailpair.visibleTimer", secs/60, secs%60)).FontFeatures("tnum").FontSize(captionSize).TextColor(t.TextMuted).SingleLine().Shrink(0)
			if s.tailAutoCap {
				timer.Tooltip(i18n.Text("guiTail.timing"))
			}
		} else if s.tailDiscoverable && d.Connected && v.failure == "" && !s.disconnected {
			ui.Text(c, i18n.Text("tailpair.alwaysBadge")).FontSize(captionSize).TextColor(t.Success).SingleLine().Shrink(0)
		}
		if ghost.tool(c, retryIcon, i18n.Text("action.refresh"), false).Disabled(v.refreshing || v.connecting).DimDisabled(false).Clicked() {
			s.refreshTailPair(v)
		}
	})

	if v.connecting {
		ui.Text(c, i18n.Text("pair.connecting")).FillWidth().FontSize(captionSize).TextColor(t.TextMuted)
	} else if v.failure != "" {
		ui.Text(c, i18n.Display(v.failure)).FillWidth().MaxLines(3).FontSize(captionSize).TextColor(t.Danger)
	}

	var known []device
	for _, p := range s.list {
		if p.Manual && p.Pin != "" && slices.ContainsFunc(d.KnownPeers, func(peer api.TailPeer) bool { return peer.PairedPin == p.Pin }) {
			known = append(known, p)
		}
	}
	hasPeers := len(d.Peers)+len(known) > 0
	s.pairResults(c, hasPeers, func() {
		switch {
		case !v.loaded:
			return
		case !d.Connected:
			ui.Text(c, i18n.Text("tailpair.connectHint")).FillWidth().FontSize(captionSize).TextColor(t.TextMuted)
		case hasPeers:
			for _, p := range known {
				s.tailKnownRow(c, v, p)
			}
			if len(d.Peers) > 0 {
				ui.Text(c, i18n.Text("tailpair.foundCount", len(d.Peers))).FillWidth().FontSize(captionSize).TextColor(t.TextMuted)
			}
			for _, p := range d.Peers {
				s.tailPeerRow(c, v, p)
			}
			if d.Truncated {
				ui.Text(c, i18n.Text("tailpair.truncated")).FillWidth().FontSize(captionSize).TextColor(t.TextMuted)
			}
		case searching:
			ui.Text(c, i18n.Text("guiTail.searching")).FillWidth().FontSize(captionSize).TextColor(t.TextMuted)
		case !d.CLIAvailable:
			ui.Text(c, i18n.Text("tailpair.cliMissingHint")).FillWidth().FontSize(captionSize).TextColor(t.TextMuted)
		default:
			ui.Text(c, i18n.Text("tailpair.empty")).FillWidth().FontSize(captionSize).TextColor(t.TextMuted)
			if s.tailAutoCap {
				ui.Text(c, i18n.Text("guiTail.timing")).FillWidth().FontSize(captionSize).TextColor(t.TextMuted)
			}
		}
	})

	subtleDivider(c)
	ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(spaceS).Children(func() {
		if _, payload := s.tailQRTarget(c, v); payload != "" {
			if v.tailQR.button(c, payload) && v.qr == nil {
				v.failure = i18n.Wire("qr.failed")
			}
			ui.Spacer(c)
		} else {
			ui.Text(c, i18n.Text("tailpair.notFoundPrompt")).Grow(1).MinWidth(0).FontSize(captionSize).TextColor(t.TextMuted)
		}
		if secondary.compact(c, i18n.Text("tailpair.manualButton"), false).Disabled(v.connecting).DimDisabled(false).Clicked() {
			v.manual = true
			v.failure = ""
			c.Invalidate()
		}
	})

	ui.Column(c).FillWidth().Radius(cardRadius).Background(sf.subtle).Border(1, sf.borderSubtle).Children(func() {
		s.tailDiscoverRow(c)
	})
}

func (s *panel) tailQRTarget(c *ui.Context, v *tailPairView) (string, string) {
	d := v.discovery
	if !s.tailAutoCap || s.disconnected || !d.Connected || v.cancel == nil || v.joining || !c.Now().Before(d.DiscoverableUntil) {
		return "", ""
	}
	return tailQRAddress(s.localPin, d.SelfIPs)
}

func (s *panel) tailQRView(c *ui.Context, v *tailPairView, ip string) {
	left := secondsLeft(c, v.discovery.DiscoverableUntil)
	timer := i18n.Text("tailpair.visibleTimer", left/60, left%60)
	code := qrDisplay{bitmap: v.qr, label: i18n.Text("guiTail.androidQR"), zoomed: &v.zoomed, caption: timer}
	ui.Column(c).FillWidth().AlignItems(ui.Center).Gap(spaceS).Children(func() {
		ui.Text(c, i18n.Text("guiTail.scan")).MaxWidth(dialogWidth).TextAlign(ui.Center).FontSize(bodySize)
		code.frame(c, 204)
		ui.Text(c, ip).Font("monospace").FontSize(captionSize)
		ui.Text(c, timer).FontFeatures("tnum").FontSize(captionSize).TextColor(c.Theme().TextMuted)
		if secondary.compact(c, i18n.Text("guiTail.backList"), false).Clicked() {
			v.tailQR = tailQR{}
		}
	})
}

func (s *panel) tailKnownRow(c *ui.Context, v *tailPairView, p device) {
	t, st := c.Theme(), s.states[p.Pin]
	ui.Row(c.Key("known:"+p.Pin)).FillWidth().Padding(10, spaceM).Gap(spaceS).AlignItems(ui.Center).
		Radius(12).Border(1, surfaces(t).borderSubtle).Children(func() {
		medallion(c, peerShape(p), 36, t.Success)
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			titleText(c, p.Name, detailSize).SingleLine().TruncateMiddle().Tooltip(p.Name)
			note, color := i18n.Text("guiTail.known"), t.TextMuted
			if reason := v.routeErrors[p.Pin]; reason != "" && p.Policy == "" {
				note, color = i18n.Display(reason), t.Danger
			}
			ui.Text(c, note).SingleLine().Tooltip(note).FontSize(captionSize).TextColor(color)
		})
		if p.Expires != 0 {
			badge(c, i18n.Text("trust.guest"), t.TextMuted)
			return
		}
		if p.Policy != "" || !s.tailAutoCap {
			mode := map[string]string{"": "route.lanOnly", "auto": "route.auto", "tail": "route.tailOnly"}[p.Policy]
			badge(c, i18n.Text(mode), t.TextMuted)
			label := i18n.Text("device.connection")
			if ghost.tool(c, routeIcon, "", false).Label(label).Tooltip(label).Disabled(v.connecting).DimDisabled(false).Clicked() {
				s.closeTailPair()
				s.openConnection(p)
			}
			return
		}
		transferring := s.sendingTo(p.Pin) || st.sending != "" || st.receiving != ""
		busy := s.deviceBusy(p.Pin) || v.connecting || s.disconnected
		if secondary.compact(c, i18n.Text("guiTail.enable"), transferring).Tooltip(i18n.Text("route.autoHint")).Disabled(transferring || busy).DimDisabled(false).Clicked() {
			delete(v.routeErrors, p.Pin)
			s.setRoutePolicy(&p, "auto")
		}
	})
}

func (s *panel) tailPeerRow(c *ui.Context, v *tailPairView, p api.TailPeer) {
	t := c.Theme()
	sf := surfaces(t)
	subtitle := i18n.Text("brand.tailscale")
	if p.OS != "" {
		subtitle = p.OS + " · " + subtitle
	}
	if p.Tagged {
		subtitle += " · " + i18n.Text("tailpair.tagged")
	} else if !p.SameUser && p.UserLogin != "" {
		subtitle += " · " + p.UserLogin
	}
	title := p.Name
	if p.FlitKinName != "" && !strings.EqualFold(p.FlitKinName, p.Name) {
		title = p.Name + " (" + p.FlitKinName + ")"
	}
	ui.Row(c.Key(p.IP)).FillWidth().Padding(10, spaceM).Gap(spaceS).AlignItems(ui.Center).
		Radius(12).Border(1, sf.borderSubtle).Children(func() {
		medallion(c, tailOSIcon(p.OS), 36, t.Accent)
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			titleText(c, title, detailSize).SingleLine().TruncateMiddle().Tooltip(title)
			ui.Text(c, subtitle).SingleLine().TruncateMiddle().Tooltip(p.IP).FontSize(captionSize).TextColor(t.TextMuted)
		})
		action := secondary.compact(c, i18n.Text("pair.action"), p.Busy).Disabled(p.Busy || v.connecting).DimDisabled(p.Busy)
		if action.Clicked() && !p.Busy && !v.connecting {
			s.joinTailPeer(v, p.IP)
		}
	})
}

func (s *panel) tailPairManualView(c *ui.Context, v *tailPairView) {
	t := c.Theme()
	ui.Text(c, i18n.Text("tailpair.manualHint")).FillWidth().FontSize(captionSize).TextColor(t.TextMuted)
	input := ui.TextInput(c.Key("tail-target"), &v.target).
		Label(i18n.Text("tailpair.manualLabel")).
		Placeholder(i18n.Text("tailpair.manualPlaceholder")).
		FillWidth().Height(40).Radius(buttonRadius).ReadOnly(v.connecting)
	if input.Changed() {
		v.failure = ""
	}
	enter := input.Submitted()
	if v.connecting {
		ui.Text(c, i18n.Text("pair.connecting")).FillWidth().FontSize(captionSize).TextColor(t.TextMuted)
	} else if v.failure != "" {
		ui.Text(c, i18n.Display(v.failure)).FillWidth().MaxLines(3).FontSize(captionSize).TextColor(t.Danger)
	}
	canConnect := strings.TrimSpace(v.target) != ""
	ui.Row(c).FillWidth().Gap(spaceS).Children(func() {
		if secondary.iconButton(c, backIcon, i18n.Text("action.back"), false).Disabled(v.connecting).DimDisabled(false).Clicked() {
			v.manual = false
			v.failure = ""
			c.Invalidate()
		}
		ui.Spacer(c)
		btn := primary.button(c, i18n.Text("action.connect"), !canConnect).Disabled(!canConnect || v.connecting).DimDisabled(!canConnect).MinWidth(pickerMinWidth)
		if canConnect && !v.connecting && (btn.Clicked() || enter) {
			s.joinTailPeer(v, v.target)
		}
	})
}

func (s *panel) tailPairConfirmBody(c *ui.Context, req api.TailPairRequest, outgoing, waiting bool, onReject, onApprove func()) {
	t := c.Theme()
	sf := surfaces(t)
	peer := req.PeerNode
	if peer == "" {
		peer = req.Name
	}
	title := i18n.Text("tailpair.incomingHeading", peer)
	rejectLabel := i18n.Text("action.decline")
	if outgoing {
		title = i18n.Text("tailpair.outgoingHeading", peer)
		rejectLabel = i18n.Text("action.cancel")
	}
	medallion(c, brandIcon, 52, t.Accent)
	ui.Text(c, title).MaxWidth(dialogWidth).TextAlign(ui.Center).FontSize(dialogSize).Bold()

	meta := req.PeerIP
	if req.PeerDNS != "" {
		meta = req.PeerDNS + " · " + req.PeerIP
	}
	if req.Name != "" && !strings.EqualFold(req.Name, peer) {
		meta = req.Name + " · " + meta
	}
	if req.PinPrefix != "" {
		meta += " · " + req.PinPrefix
	}
	ui.Text(c, meta).MaxWidth(dialogWidth).TextAlign(ui.Center).FontSize(captionSize).TextColor(t.TextMuted).Tooltip(meta)

	if !req.SameUser && req.PeerUser != "" {
		ui.Text(c, i18n.Text("tailpair.externalUser", req.PeerUser)).MaxWidth(dialogWidth).TextAlign(ui.Center).FontSize(captionSize).TextColor(t.Warning)
	} else if req.Tagged {
		ui.Text(c, i18n.Text("tailpair.taggedNotice")).MaxWidth(dialogWidth).TextAlign(ui.Center).FontSize(captionSize).TextColor(t.TextMuted)
	}

	ui.Box(c).Radius(14).Background(sf.subtle).Border(1, sf.borderStrong).Padding(spaceM, gutter).Children(func() {
		ui.Text(c, pairCodeText(req.Code)).Font("monospace").LetterSpacing(4).FontSize(codeSize).Bold().TextColor(t.Accent)
	})

	remaining := secondsLeft(c, req.Until)
	expired := remaining == 0
	message, color := i18n.Text("pair.compareHint"), t.TextMuted
	if expired {
		message, color = i18n.Text("tailpair.expired"), t.Warning
	} else if waiting {
		message = i18n.Text("pair.waiting")
	}
	ui.Column(c).FillWidth().MinHeight(40).Center().Children(func() {
		ui.Text(c, message).MaxWidth(dialogWidth).TextAlign(ui.Center).FontSize(bodySize).TextColor(color)
	})
	if !req.Until.IsZero() {
		ui.Text(c, i18n.Text("tailpair.remaining", remaining)).FontFeatures("tnum").FontSize(captionSize).TextColor(t.TextMuted)
	}

	ui.Row(c).MaxWidth(dialogWidth).Radius(cardRadius).Background(sf.subtle).Border(1, sf.borderSubtle).Padding(spaceS, spaceM).Gap(spaceS).AlignItems(ui.Center).Children(func() {
		icon(c, trustedIcon, iconSize, t.Success)
		ui.Text(c, i18n.Text("tailpair.trustNotice")).Grow(1).MinWidth(0).FontSize(captionSize).TextColor(t.TextMuted)
	})

	ui.Row(c).Gap(spaceM).Children(func() {
		if secondary.button(c, rejectLabel, false).Clicked() {
			onReject()
		}
		confirmBtn := primary.button(c, i18n.Text("tailpair.confirm"), expired).Disabled(waiting || expired).DimDisabled(false)
		if !waiting && !expired && confirmBtn.Clicked() {
			onApprove()
		}
	})
}

func (s *panel) tailPairOfferView(c *ui.Context) {
	if len(s.tailPairRequests) == 0 {
		return
	}
	req := s.tailPairRequests[0]
	key := commandKey{"tail-pair", req.ID}
	answering := s.commands[key]
	decide := func(allow bool) {
		svc, ok := s.d.(api.TailPairService)
		if !ok {
			return
		}
		code := ""
		if allow {
			code = req.Code
		}
		s.command(key, func() error { return svc.DecideTailPair(req.ID, code, allow) }, func(err error) {
			if err != nil {
				s.listNote = problem(err.Error())
			}
			s.tailPairRequests = removeTailRequest(s.tailPairRequests, req.ID)
			if err == nil && allow {
				s.deviceGen.Add(1)
				s.fileTask(func(post func(func())) {
					gen := s.deviceGen.Load()
					st, snapErr := api.ReadSnapshot(s.ctx, s.d)
					if snapErr == nil {
						post(func() { s.applyPolledSnapshot(st, gen) })
					}
				})
			}
		})
	}

	body := dialogBody(c.Key("tail-offer:" + req.ID)).Gap(spaceS)
	esc := body.OverlayShortcut(0, ui.KeyEscape)
	body.Children(func() {
		if len(s.tailPairRequests) > 1 {
			ui.Text(c, i18n.Text("tailpair.queueCount", len(s.tailPairRequests))).FontSize(captionSize).TextColor(c.Theme().TextMuted)
		}
		s.tailPairConfirmBody(c, req, false, answering, func() {
			if !answering {
				decide(false)
			}
		}, func() {
			if !answering && c.Now().Before(req.Until) {
				decide(true)
			}
		})
	})
	if esc && !answering {
		decide(false)
	}
}

func removeTailRequest(list []api.TailPairRequest, id string) []api.TailPairRequest {
	out := list[:0]
	for _, r := range list {
		if r.ID != id {
			out = append(out, r)
		}
	}
	return out
}

func (s *panel) tailDiscoverRow(c *ui.Context) {
	if !s.supportsTailPair() {
		return
	}
	checked := s.tailDiscoverable
	settingsToggleRow(c, "tail-discoverable", i18n.Text("tailpair.alwaysTitle"), i18n.Text("tailpair.alwaysHint"), &checked, func(v bool) {
		s.setTailDiscoverable(v)
	})
	if s.tailDiscover.failed && s.tailDiscover.errText != "" {
		ui.Text(c, i18n.Display(s.tailDiscover.errText)).FillWidth().Padding(0, spaceM, spaceS, spaceM).FontSize(captionSize).TextColor(c.Theme().Danger)
	}
}

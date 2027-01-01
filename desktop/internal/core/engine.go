package core

import (
	"context"
	"errors"
	"maps"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"flitkin/internal/api"
	"flitkin/internal/beacon"
	cs "flitkin/internal/clipsync"
	"flitkin/internal/diag"
	"flitkin/internal/files"
	"flitkin/internal/i18n"
	"flitkin/internal/share"
)

type controller struct {
	beacon           beaconWindow
	notice4, notice6 noticeGate
	event            *api.LANEvent
	lost             time.Time
	lastReply        time.Time
	bleLANFailedAt   time.Time
	listener         *net.TCPListener
	refreshLAN       chan struct{}
	focus            chan struct{}
	lastFocus        time.Time
	adaptive         bool
	lease            phoneLease
	lastRetry        time.Time
	refreshTail      chan struct{}
	pendingTail      tailWake
	tailStatus       tailAvailability
	lastTailHint     time.Time
	matchAfter       time.Time
	matchingTail     bool
	tailIssue        string
	lan              route
	lanTarget        string
	failedLANHint    netip.AddrPort
	failedLANNet     string
	failedLANAt      time.Time
	hintTarget       *route
	announced        string
	retryHint        time.Time
	sendingHint      bool
	phone            device
	state            api.Presence
	ctx              context.Context
	cancel           context.CancelFunc
}

type Engine struct {
	networks         networkMonitor
	clip             *clipHub
	broadcast        func(context.Context, api.Nearby) error
	recovery         *recovery
	recoveryChanged  chan struct{}
	foregroundBLE    int
	backgroundRadio  sync.Mutex // Never wait while holding mu.
	lanGeneration    uint64
	lanSince         time.Time
	lanID            string
	ctx              context.Context
	stop             context.CancelFunc
	d                *desktop
	cache            string
	wg               sync.WaitGroup
	mu               sync.Mutex
	phones           map[string]*controller
	tailIPs          []string
	routesChanged    chan struct{}
	tailWatchChanged chan struct{}
	tailMatches      chan struct{}
	lanChanged       chan struct{}
	advertiseChanged chan struct{}
	last             *api.Transfer
	settings         preferences
	preparing        bool
	jobs             []*batch
	playback         *playback
	search           searchCache
	tailPair         *tailPairHub
}

var _ api.Service = (*Engine)(nil)
var _ api.TailPairService = (*Engine)(nil)

func Start(parent context.Context, config, cache string) (*Engine, error) {
	d, err := loadDesktop(config)
	if err != nil {
		diag.Error(diag.Identity, err)
		return nil, err
	}
	list, err := d.devices()
	if err != nil {
		diag.Error(diag.Devices, err)
		return nil, err
	}
	ctx, stop := context.WithCancel(parent)
	e := &Engine{routesChanged: make(chan struct{}, 1), ctx: ctx, stop: stop, d: d, cache: cache, phones: make(map[string]*controller)}
	e.broadcast = beacon.Background()
	if err := e.loadPreferences(); err != nil {
		diag.Error(diag.Preferences, err)
		stop()
		return nil, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.clip = newDesktopClipHub(ctx, d)
	if e.clip != nil {
		e.wg.Go(e.clipConnections)
	}
	e.tailPair = newTailPairHub(e.settings.TailDiscoverable)
	e.tailWatchChanged = make(chan struct{}, 1)
	e.wg.Go(func() { e.watchTailPeers(streamTailEvents) })
	e.networks.poll(true)
	e.wg.Go(e.monitorNetworks)
	e.wg.Go(e.listenTails)
	e.wg.Go(e.listenTailPair)
	e.lanChanged = make(chan struct{}, 1)
	e.advertiseChanged = make(chan struct{}, 1)
	e.recoveryChanged = make(chan struct{}, 1)
	e.wg.Go(e.listenComputerQueries)
	e.wg.Go(e.advertiseLAN)
	e.wg.Go(e.watchRecovery)
	e.wg.Go(func() {
		defer diag.Catch()
		ticker := time.NewTicker(time.Hour)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				d.expireParts()
			}
		}
	})
	for _, p := range list {
		e.monitor(p)
	}
	return e, nil
}

func (e *Engine) Close() {
	e.mu.Lock()
	e.stop()
	e.search.close()
	e.d.pairs.Lock()
	e.d.browser.shutdown()
	e.d.pairs.Unlock()
	e.mu.Unlock()
	e.wg.Wait()
}

func (e *Engine) WhileIdle(update func()) {
	if !e.d.receiving.TryLock() {
		return
	}
	defer e.d.receiving.Unlock()
	e.mu.Lock()
	defer e.mu.Unlock()
	if !e.preparing && e.active() == nil && (e.playback == nil || e.playback.session == nil) && e.ctx.Err() == nil && !e.d.requests.awaitingContinuation() && (e.tailPair == nil || !e.tailPair.hasActivity()) {
		update()
	}
}

func public(p device) api.Device {
	if !p.Icon.Valid() {
		p.Icon = api.IconDefault
	}
	return api.Device{
		Expires: p.Expires, Pin: p.Pin, Name: p.Name, Icon: p.Icon, Policy: p.Policy, OS: p.OS,
		Manual: p.isComputer(), Inviter: p.isInviter(), Clipboard: p.Clipboard, ImageClipboard: p.ImageClipboard, ClipSync: p.ClipSync,
	}
}

func (e *Engine) supportsPairBLE() bool {
	return runtime.GOOS == "darwin" || (runtime.GOOS == "linux" || runtime.GOOS == "windows") && e.broadcast != nil
}

func (e *Engine) Snapshot() (api.Snapshot, error) {
	clipboard := true
	if runtime.GOOS == "linux" && e.clip == nil {
		clipboard = os.Getenv("WAYLAND_DISPLAY") != ""
		if clipboard {
			_, err := exec.LookPath("wl-copy")
			clipboard = err == nil
		}
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	s := api.Snapshot{
		LANGeneration: e.lanGeneration,
		Inbox:         e.d.inboxDir(), ClipboardAvailable: clipboard,
		Version: api.Version, IPCVersion: 1,
		Capabilities: []string{"aliases", "jobs", "pair", "inbox", "folders", "folder-write", "update-folder", "remote", api.RemoteTree, api.LiveSearch, api.ScanStats, api.ComputerLAN, "pair-local", api.TailPair, api.TailAuto, "lan-notices", "lan-events", api.AutomaticLAN, api.OneShotTransfer, api.FolderMedia, api.VideoPlayback, api.InboxThumbnails, api.HistoryThumbnails},
		Aliases:      maps.Clone(e.settings.Aliases), Offer: e.d.requests.snapshot(),
		TailDiscoverable: e.settings.TailDiscoverable,
		TailAvailable:    len(e.tailIPs) > 0 || len(e.networks.snapshot().tails) > 0,
		LocalPin:         fingerprint(e.d.cert.Certificate[0]), TailIPs: slices.Clone(e.tailIPs),
		PID: os.Getpid(), States: make(map[string]api.Presence), Received: e.last,
	}
	s.Receiving, s.Arrivals = e.d.arrivals.snapshot()
	if e.tailPair != nil {
		s.TailPairRequests = e.tailPair.pendingRequests()
	}
	if v := e.playback; v != nil && e.phones[v.state.Pin] != nil {
		status := v.state
		if v.session != nil {
			status = v.session.Status()
		}
		s.Playback = &status
	}
	if e.broadcast != nil {
		s.Capabilities = append(s.Capabilities, api.AutomaticBLE)
	}
	if e.supportsPairBLE() {
		s.Capabilities = append(s.Capabilities, api.PairBLE)
	}
	if e.clip != nil {
		s.Capabilities = append(s.Capabilities, "clip-sync")
	}
	for pin, c := range e.phones {
		dev := public(c.phone)
		ready, n := e.clip.notice(pin)
		dev.ClipReady, dev.ClipNotice, dev.ClipNoticeExpires = ready, n.token, n.displayUntil
		dev.ClipNoticeSize = n.Size
		dev.ClipNoticeImage, dev.ClipNoticeDirect = n.Format&cs.Image != 0, n.Format&cs.Private != 0
		s.Devices = append(s.Devices, dev)
		peer := e.d.tail(pin)
		state := tailPresence(peer, c.state)
		if c.state.TailPeer != "" && !state.Online {
			state.Online, state.Offline, state.Text = true, false, i18n.Wire("status.onlineTail")
		}
		if link := e.d.link(pin); link != nil {
			if n := link.presenceAt(); n != 0 {
				state = api.Presence{Online: true, Text: i18n.Wire("status.onlineLan"), At: time.Unix(0, n)}
				if ip := link.source.Load(); ip != nil {
					state.LANPeer = *ip
				}
			}
		}
		if c.state.Online && c.lan.remote != nil {
			state.LANPeer = c.lan.remote.String()
		}
		if peer != nil {
			if ip := peer.source.Load(); ip != nil && peer.presenceAt() != 0 {
				state.TailPeer = *ip
			}
			if sample := peer.lastTest.Load(); sample != nil {
				copy := *sample
				state.LastTest = &copy
			}
		}
		if failed := c.bleLANFailedAt; !state.Online && !state.Parked && !state.Sleeping &&
			!c.lost.IsZero() && failed.After(c.lost) && failed.After(e.lanSince) && time.Since(failed) < recoveryWindow &&
			(state.LANIssue == "" || state.LANIssue == i18n.Wire("phone.lan")) {
			state.LANIssue = i18n.Wire("phone.bleLAN")
		}
		if c.phone.Policy != "tail" && c.event != nil {
			event := *c.event
			state.LANEvent = &event
		}
		if c.listener != nil {
			state.LANEndpoint = c.listener.Addr().String()
		}
		state.HintSent = c.announced != "" && c.announced == advertisedAddress(e.tailIPs)
		state.TailIssue = e.tailRouteIssue(c, state, s.TailAvailable)
		s.States[pin] = state
	}
	slices.SortFunc(s.Devices, func(a, b api.Device) int { return strings.Compare(a.Pin, b.Pin) })
	if j := e.active(); j != nil {
		s.Running = j.ID
		if state, ok := s.States[j.pin]; ok && j.Active != nil && j.Started {
			if j.Kind == api.Download {
				state.Receiving = j.Active.Route
			} else {
				state.Sending = j.Active.Route
			}
			s.States[j.pin] = state
		}
	}
	e.d.incoming.Range(func(key, _ any) bool {
		file := key.(*incomingFile)
		if state, ok := s.States[file.pin]; ok {
			if state.Receiving == "" {
				state.Receiving = file.via
			} else if state.Receiving != file.via {
				state.Receiving = i18n.Wire("route.both")
			}
			s.States[file.pin] = state
		}
		return true
	})
	return s, nil
}

func (e *Engine) monitor(p device) {
	if prev := e.phones[p.Pin]; prev != nil {
		prev.cancel()
		if prev.listener != nil {
			prev.listener.Close()
		}
	}
	ctx, cancel := context.WithCancel(e.ctx)
	c := &controller{refreshLAN: make(chan struct{}, 1), focus: make(chan struct{}, 1), phone: p, ctx: ctx, cancel: cancel}
	if prev := e.phones[p.Pin]; prev != nil && p.Policy != "tail" && p.Discovery == prev.phone.Discovery && p.isInviter() == prev.phone.isInviter() {
		c.event = prev.event
	}
	c.lost = time.Now()
	c.beacon.start = c.lost
	e.phones[p.Pin] = c
	e.signalTailWatch()
	e.signalRecovery()
	e.clip.configure(p.Pin, cs.Grant(p.ClipSync), true)
	e.signalLAN()
	e.d.requests.clear(p.Pin)
	if p.Expires != 0 {
		e.wg.Go(func() { defer diag.Catch(); e.expire(c, p) })
	}
	e.d.tails.Delete(p.Pin)
	e.d.links.Delete(p.Pin)
	if p.Policy != "" && (!p.isComputer() || p.isInviter()) {
		peer := newReversePeer(ctx, p)
		if !p.isComputer() {
			peer.onStandby = func() {
				e.mu.Lock()
				defer e.mu.Unlock()
				if ctx.Err() == nil {
					e.phoneReady(c)
				}
			}
			peer.onScreen = func(sleeping bool) {
				e.clip.screenTail(p.Pin, sleeping)
			}
		}
		e.d.tails.Store(p.Pin, peer)
	}
	select {
	case e.routesChanged <- struct{}{}:
	default:
	}
	if p.isComputer() {
		c.state = api.Presence{Offline: true, Text: i18n.Wire("status.waitingComputer")}
		if p.isInviter() {
			if p.Policy != "tail" {
				peer := newReversePeer(ctx, p)
				peer.overlay = false
				e.d.links.Store(p.Pin, peer)
				e.wg.Go(func() { defer diag.Catch(); e.watchListener(c, peer) })
			}
		} else {
			if p.Policy != "tail" {
				e.wg.Go(func() { defer diag.Catch(); e.watchComputerLAN(c) })
			}
			if p.Policy != "" {
				c.refreshTail = make(chan struct{}, 1)
				if e.tailWatchChanged != nil && p.TailIP != "" {
					c.tailStatus = tailAwaitingStatus
				}
				e.wg.Go(func() { defer diag.Catch(); e.watchLink(ctx, c, true) })
			}
		}
		return
	}
	if p.Policy == "tail" {
		return
	}
	e.wg.Go(func() {
		defer diag.Catch()
		e.watchPhone(ctx, p, &c.lease, c.refreshLAN, c.focus, func(v presence) {
			e.mu.Lock()
			defer e.mu.Unlock()
			if ctx.Err() == nil {
				if c.hintTarget != v.hintTarget {
					c.hintTarget = v.hintTarget
					c.announced = ""
					c.retryHint = time.Time{}
					e.shareAddress(c)
				}
				if v.online && (!c.state.Online || !c.lan.remote.Equal(v.lan.remote)) {
					e.phoneReady(c)
					diag.Notice(diag.LAN, diag.Detail{PeerRef: p.diagnosticPeer()})
					next := e.d.latest(c.phone)
					c.recordLAN(v.method, c.phone.IP, v.lan.remote.String(), c.lost)
					if c.phone.Discovery != next.Discovery || c.phone.IP != next.IP {
						e.signalLAN()
					}
					c.phone = next
				} else if v.online {
					// A pong on the same route must not cancel the file channel's TLS handshake.
					e.stopRecovery(c)
				} else if c.lost.IsZero() {
					diag.Info(diag.LANOffline)
					c.lost = time.Now()
				}
				if c.state.Online && !v.online {
					c.beacon = beaconWindow{start: time.Now()}
				}
				if c.state.Online != v.online || c.state.Parked != v.parked || c.state.Sleeping != v.sleeping {
					e.signalRecovery()
				}
				if c.state.Online || v.online {
					e.clip.routeChanged(c)
				}
				if c.state.Sleeping != v.sleeping {
					e.clip.screen(p.Pin, v.sleeping)
				}
				c.lan = v.lan
				c.adaptive = v.adaptive
				if v.online {
					c.lanTarget = computerAddress(v.v4.String(), phonePort)
				}
				c.state = api.Presence{LostAt: c.lost, LANIssue: v.issue, Standby: v.standby, Sleeping: v.sleeping, Parked: v.parked, Text: v.text, Online: v.online, Offline: v.offline, At: v.at}
			}
		}, func(r transfer) {
			item := r.public()
			e.mu.Lock()
			e.last = &item
			e.mu.Unlock()
		})
	})
}

var errUnknown = errors.New(i18n.Wire("device.unknown"))

func (e *Engine) RefreshLAN(selected string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.refreshLAN(time.Now(), selected, false)
	return nil
}

func (e *Engine) refreshLAN(now time.Time, selected string, automatic bool) {
	for _, c := range e.phones {
		if c.state.Sleeping || c.state.Parked || c.lease.paused() || c.adaptive && c.state.Standby && c.state.Online {
			continue
		}
		// A selected device indicates window focus, not the periodic all-device poll.
		if selected != "" && selected == c.phone.Pin && e.broadcast != nil && now.Sub(c.beacon.start) >= recoveryWindow &&
			(e.recovery == nil || e.recovery.phone != c) && e.autoEligible(c) {
			c.beacon = beaconWindow{start: now}
			e.signalRecovery()
		}
		interval, fresh := 3*time.Second, 30*time.Second
		if automatic {
			interval, fresh = 15*time.Second, 15*time.Second
		} else if c.state.Standby {
			fresh = 12 * time.Second
		}
		if now.Sub(c.lastFocus) < interval || now.Sub(c.state.At) < fresh {
			continue
		}
		if automatic {
			if !c.state.Offline && !c.state.Standby || !e.canRetryPhone(c) {
				continue
			}
		} else if c.phone.isComputer() || c.phone.Policy == "tail" || c.phone.expired() ||
			c.state.Online && selected != "" && selected != c.phone.Pin {
			continue
		}
		select {
		case c.focus <- struct{}{}:
			c.lastFocus = now
		default:
		}
	}
}

func (e *Engine) Probe(ctx context.Context, pin string) error {
	e.mu.Lock()
	c := e.phones[pin]
	if c == nil {
		e.mu.Unlock()
		return errUnknown
	}
	p := c.phone
	p.diagnosticPeer()
	if ctx.Err() == nil {
		e.checkSleepingStandby(c)
	}
	e.mu.Unlock()
	check, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	stop := context.AfterFunc(c.ctx, cancel)
	defer stop()
	err := e.d.probe(check, p)
	if err == nil && !p.isComputer() {
		e.mu.Lock()
		e.wakePhone(c)
		e.mu.Unlock()
	}
	return err
}

func (e *Engine) Reconnect(pin string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	c := e.phones[pin]
	if c == nil || c.phone.expired() {
		return errUnknown
	}
	if !c.phone.isComputer() && c.phone.Policy != "tail" {
		e.retryPhone(c, nil)
		return nil
	}
	if b := e.active(); b != nil && b.pin == pin && !b.Waiting {
		return api.Fail("TRANSFER_BUSY", i18n.Wire("job.busy"))
	}
	if e.d.receivingFrom(pin, "") {
		return api.Fail("TRANSFER_BUSY", i18n.Wire("route.waitReceive"))
	}
	if c.state.Online && c.state.TailPeer == "" && c.phone.Policy == "auto" && c.refreshTail != nil {
		c.wakeTail(tailManual | tailSyncAddress)
		return nil
	}
	if tailPresence(e.d.tail(pin), c.state).Online || c.state.TailPeer != "" {
		return nil
	}
	if peer := e.d.link(pin); peer != nil && peer.presenceAt() != 0 {
		return nil
	}
	if !c.phone.isComputer() {
		select {
		case e.routesChanged <- struct{}{}:
		default:
		}
		return nil
	}
	e.monitor(c.phone)
	e.phones[pin].wakeTail(tailManual)
	return nil
}

func (e *Engine) Rename(pin, raw string) error {
	return e.updateDisplay(pin, raw, nil)
}

func (e *Engine) SetDeviceDisplay(pin, name string, icon api.DeviceIcon) error {
	if !icon.Valid() {
		return errors.New(i18n.Wire("device.invalidIcon"))
	}
	return e.updateDisplay(pin, name, &icon)
}

func (e *Engine) updateDisplay(pin, raw string, icon *api.DeviceIcon) error {
	name, err := api.DeviceName(raw)
	if err != nil {
		return err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	c := e.phones[pin]
	if c == nil {
		return errUnknown
	}
	e.d.pairs.Lock()
	defer e.d.pairs.Unlock()
	if !e.d.paired(pin) {
		return errUnknown
	}
	p, err := e.d.readPair(pin)
	if err != nil {
		return errors.New(i18n.Wire("device.load"))
	}
	p.Name = name
	if icon != nil {
		p.Icon = *icon
	}
	if err := e.d.save(p); err != nil {
		return errors.New(i18n.Wire("device.saveName"))
	}
	c.phone.Name, c.phone.Icon = p.Name, p.Icon
	return nil
}

func (e *Engine) Forget(pin string) (result error) {
	defer diag.Begin(diag.Revoke, 0, 0).Complete(&result)
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.forget(pin)
}
func (e *Engine) forget(pin string) error {
	c := e.phones[pin]
	if c == nil {
		return errUnknown
	}
	if err := e.d.forget(pin); err != nil && !c.phone.expired() {
		return err
	}
	c.cancel()
	e.search.invalidate(pin)
	e.clip.configure(pin, 0, true)
	delete(e.phones, pin)
	e.signalTailWatch()
	e.signalLAN()
	e.d.requests.clear(pin)
	e.d.tails.Delete(pin)
	e.d.links.Delete(pin)
	select {
	case e.routesChanged <- struct{}{}:
	default:
	}
	if j := e.active(); j != nil && j.pin == pin {
		j.revoke()
	}
	return nil
}

func localNet(address string) (*net.IPNet, error) {
	ip := net.ParseIP(address)
	for _, n := range files.Interfaces() {
		if n.IP.Equal(ip) {
			return n, nil
		}
	}
	return nil, errors.New(i18n.Wire("lan.select"))
}

func (e *Engine) Pair(ctx context.Context, req api.PairRequest, show func(api.Invite), confirm api.ConfirmPair) (device api.Device, result error) {
	task := diag.BeginContext(ctx, diag.Pair, 0, 0)
	defer task.Complete(&result)
	ctx = diag.WithTask(ctx, task)
	n, err := localNet(req.IP)
	if err != nil {
		return api.Device{}, err
	}
	i, err := e.d.invite(n)
	if err != nil {
		return api.Device{}, err
	}
	defer i.Close()
	if req.Dual && n.IP.To4() != nil {
		i.addIPv6(files.PairingIPv6For(n.IP))
	}
	if req.Discover {
		bluetooth := req.Bluetooth && e.supportsPairBLE()
		if bluetooth {
			defer e.useForegroundBLE()()
		}
		return e.localPair(ctx, i, bluetooth, req.PhoneRequests, show, confirm)
	}
	show(api.Invite{Text: i.text, Dual: i.extra != nil, Until: i.until, Port: i.Addr().(*net.TCPAddr).Port, Code: i.code})
	return e.finishPair(e.d.pair(ctx, i, confirm))
}

func (e *Engine) Join(ctx context.Context, req api.JoinRequest, confirm api.ConfirmPair) (device api.Device, result error) {
	task := diag.BeginContext(ctx, diag.Join, 0, 0)
	defer task.Complete(&result)
	ctx = diag.WithTask(ctx, task)
	return e.finishPair(e.d.join(ctx, req, confirm))
}

func (e *Engine) finishPair(p device, err error) (api.Device, error) {
	if p.Pin != "" {
		e.mu.Lock()
		if saved, readErr := e.d.readPair(p.Pin); readErr == nil && !saved.expired() {
			p = saved
			if job := e.active(); job != nil && job.pin == p.Pin {
				job.revoke()
			}
			e.monitor(p)
		} else {
			err = errUnknown
		}
		e.mu.Unlock()
	}
	return public(p), err
}

func (e *Engine) Share(ctx context.Context, req api.ShareRequest) (api.ShareSession, error) {
	n, err := localNet(req.IP)
	if err != nil {
		return nil, err
	}
	return share.Start(ctx, n, req)
}

func (r transfer) public() api.Transfer {
	return api.Transfer{
		FileVersion: r.FileVersion, BatchID: r.BatchID, Route: r.Route, Digest: r.digest, Direction: r.Direction, At: r.At, Path: r.Path, Name: r.Name, Peer: r.Peer,
		Pin: r.Pin, Size: r.Size, ElapsedMillis: r.ElapsedMillis, Status: r.Status, Reason: r.Reason,
		ID: r.id, Temporary: r.Temporary, OneShot: r.OneShot, Unsaved: r.saveErr != nil, Missing: r.missing,
	}
}

func (e *Engine) History() ([]api.Transfer, error) {
	return api.CollectHistory(e)
}

func (e *Engine) WalkHistory(ctx context.Context, visit func(api.Transfer) error) error {
	return e.d.walkHistory(ctx, func(r transfer) error { return visit(r.public()) })
}

func (e *Engine) Delete(ids []string) (map[string]bool, error) {
	removed := make(map[string]bool)
	for _, id := range ids {
		if e.d.deleteRecord(transfer{id: id}) == nil {
			removed[id] = true
		}
	}
	e.mu.Lock()
	if e.last != nil && removed[e.last.ID] {
		e.last = nil
	}
	e.mu.Unlock()
	e.d.arrivals.forget(removed)
	return removed, nil
}

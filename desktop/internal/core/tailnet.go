package core

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"flitkin/internal/api"
	cs "flitkin/internal/clipsync"
	"flitkin/internal/diag"
	"flitkin/internal/i18n"
)

const tailPort = 27484

var tail6 = netip.MustParsePrefix("fd7a:115c:a1e0::/48")

func tailIP(ip net.IP) bool {
	v := ip.To4()
	return v != nil && v[0] == 100 && v[1]&192 == 64
}

func tailAddress(ip net.IP) bool {
	a, ok := netip.AddrFromSlice(ip)
	return ok && (tailIP(ip) || tail6.Contains(a))
}

func localTails() []string {
	links, _ := net.Interfaces()
	return tailAddresses(links, (*net.Interface).Addrs)
}

func tailAddresses(links []net.Interface, addresses func(*net.Interface) ([]net.Addr, error)) []string {
	var out []string
	for _, l := range links {
		name := strings.ToLower(l.Name)
		if l.Flags&net.FlagUp == 0 || !(strings.HasPrefix(name, "utun") || strings.HasPrefix(name, "tailscale")) {
			continue
		}
		addrs, _ := addresses(&l)
		for _, a := range addrs {
			if n, ok := a.(*net.IPNet); ok && tailAddress(n.IP) {
				out = append(out, n.IP.String())
			}
		}
	}
	slices.Sort(out)
	return out
}

type standbySlot struct {
	conn   *channel
	screen bool
	reply  <-chan standbyFrame
	done   chan struct{}
}
type reversePeer struct {
	overlay     bool
	ctx         context.Context
	phone       device
	standbyGate chan struct{}
	onStandby   func()
	onScreen    func(bool)
	slots       chan standbySlot
	ready       atomic.Int64
	asleep      atomic.Bool
	deniedAt    atomic.Int64
	pings       chan chan api.Diagnostic
	source      atomic.Pointer[string]
	lastTest    atomic.Pointer[api.Diagnostic]
	lookup      func(context.Context, *api.Diagnostic)
}

func (d *desktop) tail(pin string) *reversePeer {
	v, _ := d.tails.Load(pin)
	peer, _ := v.(*reversePeer)
	return peer
}

func newReversePeer(ctx context.Context, p device) *reversePeer {
	return &reversePeer{
		overlay: true, ctx: ctx, phone: p, standbyGate: make(chan struct{}, 1),
		slots: make(chan standbySlot), pings: make(chan chan api.Diagnostic), lookup: enrich,
	}
}

func validPolicy(mode string) bool { return mode == "" || mode == "auto" || mode == "tail" }

func (e *Engine) SetRoute(pin, mode string) error {
	if !validPolicy(mode) {
		return errors.New(i18n.Wire("route.invalid"))
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	c := e.phones[pin]
	if c == nil {
		return errUnknown
	}
	if b := e.active(); b != nil && b.pin == pin {
		return errors.New(i18n.Wire("route.waitSend"))
	}
	if c.phone.Expires != 0 && mode != "" {
		return errors.New(i18n.Wire("route.temporary"))
	}
	if c.phone.isComputer() && mode == "tail" && !c.phone.isInviter() && c.phone.TailIP == "" {
		return errors.New(i18n.Wire("route.setup"))
	}
	if c.phone.Policy == mode {
		if mode != "" && c.refreshTail != nil && c.state.TailPeer == "" {
			c.wakeTail(tailManual | tailSyncAddress)
		}
		return nil
	}
	if e.d.receivingFrom(pin, "") {
		return errors.New(i18n.Wire("route.waitReceive"))
	}
	e.d.pairs.Lock()
	p := e.d.latest(c.phone)
	p.Policy = mode
	if mode == "" && p.TailIP != "" {
		p.TailHint, p.TailIP = p.TailIP, ""
	}
	err := e.d.save(p)
	if err == nil {
		e.d.browser.invalidateGrants(p.shared())
		e.d.browser.prune(pin, nil)
	}
	e.d.pairs.Unlock()
	if err != nil {
		return err
	}
	e.monitor(p)
	return nil
}

type tailListener struct {
	net.Listener
	failed atomic.Bool
}

func (l *tailListener) accept() (net.Conn, error) {
	c, err := l.Accept()
	if err != nil {
		l.failed.Store(true)
	}
	return c, err
}

// A sample can suppress a redundant check, never authorize a bind. Failed
// accepts and missing listeners still force a live retry on the next tick.
func (e *Engine) waitTailCheck(next, wake <-chan struct{}, listeners map[string]*tailListener, stable func()) {
	for {
		select {
		case <-e.ctx.Done():
			return
		case <-wake:
			return
		case <-next:
			s := e.networks.snapshot()
			next = s.next
			if len(s.tails) != len(listeners) {
				return
			}
			for ip, l := range listeners {
				if l.failed.Load() || !slices.Contains(s.tails, ip) {
					return
				}
			}
			if stable != nil {
				stable()
			}
		}
	}
}

func (e *Engine) listenTails() {
	defer diag.Catch()
	listeners := map[string]*tailListener{}
	var workers sync.WaitGroup
	defer func() {
		for _, l := range listeners {
			l.Close()
		}
		workers.Wait()
	}()
	limit := make(chan struct{}, 32)
	for e.ctx.Err() == nil {
		var next <-chan struct{}
		var addresses []string
		e.d.tails.Range(func(_, _ any) bool {
			next = e.networks.snapshot().next
			addresses = localTails()
			return false
		})
		for ip, l := range listeners {
			if l.failed.Load() || !slices.Contains(addresses, ip) {
				l.Close()
				delete(listeners, ip)
			}
		}
		for _, ip := range addresses {
			if listeners[ip] != nil {
				continue
			}
			socket, err := net.Listen("tcp", net.JoinHostPort(ip, strconv.Itoa(tailPort)))
			if err != nil {
				diag.Warn(diag.TailListen, err)
				continue
			}
			l := &tailListener{Listener: socket}
			listeners[ip] = l
			diag.Info(diag.TailListen)
			workers.Go(func() {
				defer diag.Catch()
				for {
					raw, err := l.accept()
					if err != nil {
						if e.ctx.Err() == nil && !errors.Is(err, net.ErrClosed) {
							diag.Warn(diag.TailListen, err)
						}
						return
					}
					if !tailAddress(raw.RemoteAddr().(*net.TCPAddr).IP) {
						raw.Close()
						continue
					}
					select {
					case limit <- struct{}{}:
						workers.Go(func() { defer diag.Catch(); defer func() { <-limit }(); e.serveTail(raw) })
					default:
						raw.Close()
					}
				}
			})
		}
		e.mu.Lock()
		e.tailIPs = nil
		for _, ip := range addresses {
			if l := listeners[ip]; l != nil && !l.failed.Load() {
				e.tailIPs = append(e.tailIPs, ip)
			}
		}
		e.mu.Unlock()
		e.shareTailAddresses()
		e.waitTailCheck(next, e.routesChanged, listeners, e.shareTailAddresses)
	}
}

func (e *Engine) shareTailAddresses() {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, phone := range e.phones {
		e.shareAddress(phone)
	}
}

func (e *Engine) serveTail(raw net.Conn) {
	defer raw.Close()
	stop := context.AfterFunc(e.ctx, func() { raw.Close() })
	defer stop()
	raw.SetDeadline(time.Now().Add(10 * time.Second))
	var peer *reversePeer
	conn := tls.Server(raw, &tls.Config{MinVersion: tls.VersionTLS13, NextProtos: []string{computerTailALPN, phoneDataALPN}, Certificates: []tls.Certificate{e.d.cert},
		ClientAuth: tls.RequireAnyClientCert, VerifyConnection: func(s tls.ConnectionState) error {
			if len(s.PeerCertificates) != 1 {
				return errUnknown
			}
			peer = e.d.tail(fingerprint(s.PeerCertificates[0].Raw))
			if peer == nil || peer.ctx.Err() != nil {
				return errUnknown
			}
			proto := phoneDataALPN
			if peer.phone.isComputer() {
				proto = computerTailALPN
			}
			if s.NegotiatedProtocol != proto {
				return errUnknown
			}
			return nil
		}})
	if err := conn.Handshake(); err != nil {
		diag.Warn(diag.Handshake, err)
		return
	}
	revoke := context.AfterFunc(peer.ctx, func() { raw.Close() })
	defer revoke()
	ops := []byte{tailProbe, tailUpload, tailStandby, tailBrowse, cs.Channel}
	if peer.phone.isComputer() {
		ops = append(ops, computerEndpoint)
	}
	c := acceptOpen(conn, ops...)
	if c == nil || peer.ctx.Err() != nil {
		return
	}
	switch c.op {
	case cs.Channel:
		e.acceptClip(peer.ctx, c, peer.phone, true)
	case computerEndpoint:
		e.sendComputerEndpoint(c, peer)
	case tailProbe:
		peer.probeDetails(c)
	case tailUpload:
		e.receiveLink(peer.ctx, c, peer.phone, "Tailscale")
	case tailStandby:
		e.standby(peer.ctx, peer, c)
	case tailBrowse:
		e.d.browse(peer.ctx, c, peer.phone, true)
	}
}

func (p *reversePeer) setAsleep(asleep bool) {
	if p.asleep.Swap(asleep) != asleep && p.onScreen != nil {
		p.onScreen(asleep)
	}
}

func (e *Engine) standby(ctx context.Context, p *reversePeer, c *channel) {
	if p.phone.isComputer() {
		e.rememberComputerOS(p.ctx, p.phone.Pin, c.peerOS)
	}
	p.phone.diagnosticPeer()
	select {
	case p.standbyGate <- struct{}{}:
		defer func() { <-p.standbyGate }()
	case <-ctx.Done():
		return
	case <-time.After(2 * time.Second):
		return
	}
	if ip, ok := c.RemoteAddr().(*net.TCPAddr); ok {
		name := ip.IP.String()
		p.source.Store(&name)
	} else {
		p.source.Store(nil)
	}
	screen := !p.phone.isComputer() && screenWire(c)
	p.asleep.Store(false)
	p.ready.Store(time.Now().UnixNano())
	p.deniedAt.Store(0)
	defer func() {
		p.setAsleep(false)
		p.ready.Store(0)
	}()
	if err := c.ready(); err != nil {
		return
	}
	if p.onStandby != nil {
		p.onStandby()
	}
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	tick := ticker.C
	asleep := false
	setSleep := func(next bool) {
		if asleep == next {
			return
		}
		asleep = next
		p.setAsleep(next)
		if next {
			ticker.Stop()
			tick = nil
		} else {
			ticker.Reset(30 * time.Second)
			tick = ticker.C
		}
	}
	for {
		c.SetDeadline(time.Time{})
		reply := make(chan standbyFrame, 1)
		go func() {
			defer diag.Catch()
			f, err := readStandby(c)
			if err != nil {
				f = standbyFrame{}
			}
			reply <- f
		}()
		slot := standbySlot{c, screen, reply, make(chan struct{})}
		var ping chan api.Diagnostic
		select {
		case b := <-reply:
			if !screen || b.typ != frameScreen {
				return
			}
			switch b.code {
			case screenSleep:
				setSleep(true)
			case screenActive:
				c.SetWriteDeadline(time.Now().Add(10 * time.Second))
				if err := writeStandby(c, frameScreenAck, screenActive); err != nil {
					return
				}
				setSleep(false)
				p.ready.Store(time.Now().UnixNano())
			default:
				return
			}
			continue
		case <-ctx.Done():
			return
		case p.slots <- slot:
			select {
			case <-slot.done:
			case <-ctx.Done():
			}
			return
		case ping = <-p.pings:
		case <-tick:
		}
		start := time.Now()
		c.SetDeadline(start.Add(10 * time.Second))
		if err := writeStandby(c, framePing, 0); err != nil {
			if ping != nil {
				close(ping)
			}
			return
		}
		ok := false
		wakeEcho := false
		for n := 0; n < 5; n++ {
			b := nextStandby(c, reply, n)
			if b.typ == framePong {
				ok = true
				break
			}
			if !screen || b.typ != frameScreen {
				break
			}
			if b.code == screenSleep {
				setSleep(true)
			} else {
				wakeEcho = true
				setSleep(false)
			}
		}
		if ok && wakeEcho {
			if err := writeStandby(c, frameScreenAck, screenActive); err != nil {
				ok = false
			}
		}
		if !ok {
			if ping != nil {
				close(ping)
			}
			return
		}
		if ping != nil {
			ping <- endpoints(c, start)
		}
		p.ready.Store(time.Now().UnixNano())
	}
}

func nextStandby(c net.Conn, first <-chan standbyFrame, n int) standbyFrame {
	if n == 0 {
		return <-first
	}
	f, err := readStandby(c)
	if err != nil {
		return standbyFrame{}
	}
	return f
}

func readStandbyReply(c net.Conn, first <-chan standbyFrame, offer byte, screen bool) bool {
	for n := 0; n < 5; n++ {
		b := nextStandby(c, first, n)
		if b.typ == frameAccept {
			return b.code == offer
		}
		if !screen || b.typ != frameScreen {
			return false
		}
	}
	return false
}

func (p *reversePeer) acquire(ctx context.Context) (*channel, error) { return p.claim(ctx, tailUpload) }
func (p *reversePeer) claim(ctx context.Context, offer byte) (*channel, error) {
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-p.ctx.Done():
		return nil, errUnknown
	case <-time.After(12 * time.Second):
		if p.phone.isComputer() {
			return nil, errors.New(i18n.Wire("route.computerNotReady"))
		}
		return nil, errors.New(i18n.Wire("route.phoneRemote"))
	case slot := <-p.slots:
		stop := context.AfterFunc(ctx, func() { slot.conn.NetConn().Close() })
		c := &channel{Conn: slot.conn.Conn, selected: slot.conn.selected, op: tailStandby, reverse: p, overlay: p.overlay, stop: func() bool { close(slot.done); return stop() }}
		c.SetDeadline(time.Now().Add(10 * time.Second))
		if err := writeStandby(c, frameOffer, offer); err != nil || !readStandbyReply(c, slot.reply, offer, slot.screen) {
			c.Close()
			return nil, errors.New(i18n.Wire("route.noReply"))
		}
		return c, nil
	}
}

func (d *desktop) fileChannel(ctx context.Context, p device) (*channel, error) {
	if p.isComputer() {
		return d.computerChannel(ctx, p, false)
	}
	peer := d.tail(p.Pin)
	if peer == nil {
		if p.Policy == "tail" {
			return nil, errUnknown
		}
		return d.connect(ctx, p, tailUpload)
	}
	if peer.phone.Policy == "tail" {
		return peer.acquire(ctx)
	}
	return peer.autoChannel(ctx, func(attempt context.Context) (*channel, error) { return d.connect(attempt, p, tailUpload) })
}

type openChannel func(context.Context) (*channel, error)

func (peer *reversePeer) autoChannel(ctx context.Context, dialLAN openChannel) (*channel, error) {
	return preferLAN(ctx, dialLAN, peer.acquire)
}

func preferLAN(ctx context.Context, lan, tail openChannel) (*channel, error) {
	type result struct {
		c     *channel
		err   error
		index int
	}
	ready := make(chan result)
	var cancel [2]context.CancelFunc
	launch := func(i int, open openChannel) {
		attempt, stop := context.WithCancel(ctx)
		cancel[i] = stop
		go func() {
			defer diag.Catch()
			c, err := open(attempt)
			select {
			case ready <- result{c, err, i}:
			case <-attempt.Done():
				if c != nil {
					c.Close()
				}
			}
		}()
	}
	defer func() {
		for _, stop := range cancel {
			if stop != nil {
				stop()
			}
		}
	}()
	launch(0, lan)
	timer := time.NewTimer(300 * time.Millisecond)
	defer timer.Stop()
	delay := timer.C
	var first error
	for {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-delay:
			delay = nil
			launch(1, tail)
		case r := <-ready:
			if r.err == nil {
				stop, release := r.c.stop, cancel[r.index]
				cancel[r.index] = nil
				r.c.stop = func() bool { defer release(); return stop() }
				return r.c, nil
			}
			if first != nil {
				return nil, errors.Join(first, r.err)
			}
			first = r.err
			if delay != nil {
				delay = nil
				launch(1, tail)
			}
		}
	}
}

func (p *reversePeer) presenceAt() int64 {
	if n := p.ready.Load(); n != 0 {
		return n
	}
	if n := p.deniedAt.Load(); n != 0 && time.Since(time.Unix(0, n)) < 2*time.Second && p.ctx.Err() == nil {
		return n
	}
	return p.ready.Load()
}

func tailPresence(p *reversePeer, lan api.Presence) api.Presence {
	if p != nil && !lan.Online {
		if n := p.presenceAt(); n != 0 {
			asleep := p.asleep.Load()
			text := i18n.Wire("status.onlineTail")
			if asleep {
				text = i18n.Wire("status.sleeping")
			}
			return api.Presence{Text: text, Online: true, Sleeping: asleep, At: time.Unix(0, n)}
		}
		if !p.phone.isComputer() && p.phone.Policy == "tail" {
			return api.Presence{Text: i18n.Wire("route.waitPhone"), Offline: true}
		}
	}
	return lan
}

func advertisedAddress(ips []string) string {
	var v6 string
	for _, s := range ips {
		ip := net.ParseIP(s)
		if !tailAddress(ip) {
			continue
		}
		if ip.To4() != nil {
			return ip.String()
		}
		if v6 == "" {
			v6 = ip.String()
		}
	}
	return v6
}

func (e *Engine) shareAddress(c *controller) {
	target := c.hintTarget
	if c.phone.Policy != "auto" || target == nil || c.sendingHint || c.ctx.Err() != nil {
		return
	}
	address := advertisedAddress(e.tailIPs)
	if address == "" || address == c.announced || time.Now().Before(c.retryHint) {
		return
	}
	c.sendingHint = true
	pin := c.phone.Pin
	e.wg.Go(func() {
		defer diag.Catch()
		ok := e.d.sendAddress(c.ctx, pin, *target, address)
		e.mu.Lock()
		defer e.mu.Unlock()
		c.sendingHint = false
		if target != c.hintTarget {
			return
		}
		if ok {
			c.announced = address
		} else {
			c.retryHint = time.Now().Add(30 * time.Second)
		}
	})
}

func (d *desktop) sendAddress(ctx context.Context, pin string, target route, address string) bool {
	ip := net.ParseIP(address)
	if !tailAddress(ip) || !d.paired(pin) {
		return false
	}
	if v4 := ip.To4(); v4 != nil {
		ip = v4
	}
	c, err := d.dialPhone(ctx, pin, target)
	if err != nil {
		return false
	}
	defer c.Close()
	stop := context.AfterFunc(ctx, func() { c.Close() })
	defer stop()
	return c.negotiate(phoneTailHint, phoneDataALPN, false, append([]byte{byte(len(ip))}, ip...)) == nil
}

package core

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"flitkin/internal/api"
	"flitkin/internal/diag"
	"flitkin/internal/i18n"
)

const (
	tailProbeNameBytes  = 64
	tailPairPort        = 27485
	tailDiscoverALPN    = "flitkin-tail-discover/1"
	tailPairALPN        = "flitkin-tail-pair/1"
	tailPairExporter    = "EXPORTER-FlitKin-tail-pair-v1"
	tailPairVersion     = byte(1)
	tailPairKindDesktop = byte(1)
	tailPairKindAndroid = byte(2)

	tailFlagAlways byte = 1 << 0
	tailFlagBusy   byte = 1 << 1

	tailStatusOK          byte = 1
	tailStatusBusy        byte = 2
	tailStatusRateLimited byte = 3
	tailStatusRejected    byte = 4
	tailStatusGlare       byte = 5

	tailApproveOK      byte = 1
	tailApproveDecline byte = 2

	tailDiscoveryTTL       = 5 * time.Minute
	tailPairTTL            = 2 * time.Minute
	tailPairMaxPending     = 4
	tailPairDeclineBackoff = 30 * time.Second
	tailPairMaxBackoff     = 2 * time.Minute
	tailPairRateWindow     = 10 * time.Second
	tailPairRateBurst      = 6
	tailProbeConcurrency   = 6
	tailProbeTimeout       = 2 * time.Second
)

type tailPairResult struct {
	device api.Device
	err    error
}

type tailForeground struct {
	id           uint64
	ctx          context.Context
	discoverCtx  context.Context
	until        time.Time
	claimed      bool
	stopDiscover func()
	discoverDone chan struct{}
	confirm      func(context.Context, api.TailPairRequest) bool
	complete     chan tailPairResult
}

type tailPending struct {
	req    api.TailPairRequest
	pin    string
	ip     string
	answer chan bool
}

type tailOutgoing struct {
	targetIPs []string
	peerPin   string
	cancel    context.CancelFunc
	confirmed bool
}

type tailCooldown struct {
	until   time.Time
	strikes int
	hits    []time.Time
}

type tailPairHub struct {
	mu            sync.Mutex
	ephemeralCert tls.Certificate
	hasEphemeral  bool
	wake          chan struct{}
	reconciled    chan struct{}
	always        bool
	bound         map[string]*tailListener
	boundChanged  chan struct{}
	bindErr       error
	nextSession   uint64
	temp          map[uint64]*tailForeground
	outgoing      *tailOutgoing
	pending       map[string]*tailPending
	cooldowns     map[string]*tailCooldown
	notify        func(api.TailPairRequest)

	// Injectable hooks for tests; zero values use real system calls.
	port      int
	statusCmd func(context.Context) ([]byte, error)
	localIPs  func() []string
	listen    func(network, address string) (net.Listener, error)
	dial      func(ctx context.Context, local, remote net.IP, port int) (net.Conn, error)
	lookupIP  func(ctx context.Context, host string) ([]net.IPAddr, error)
}

func newTailPairHub(always bool) *tailPairHub {
	return &tailPairHub{
		wake:         make(chan struct{}, 1),
		reconciled:   make(chan struct{}),
		boundChanged: make(chan struct{}),
		always:       always,
		temp:         make(map[uint64]*tailForeground),
		pending:      make(map[string]*tailPending),
		cooldowns:    make(map[string]*tailCooldown),
		port:         tailPairPort,
	}
}

func (h *tailPairHub) signal() {
	select {
	case h.wake <- struct{}{}:
	default:
	}
}

func (h *tailPairHub) listenPort() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.port != 0 {
		return h.port
	}
	return tailPairPort
}

func (h *tailPairHub) ephemeral() (tls.Certificate, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.hasEphemeral {
		return h.ephemeralCert, nil
	}
	cert, _, err := generate()
	if err != nil {
		return tls.Certificate{}, err
	}
	h.ephemeralCert, h.hasEphemeral = cert, true
	return cert, nil
}

func (h *tailPairHub) queryStatus(ctx context.Context) (*tailStatusSnapshot, error) {
	h.mu.Lock()
	fn := h.statusCmd
	h.mu.Unlock()
	if fn == nil {
		fn = runTailscaleStatus
	}
	raw, err := fn(ctx)
	if err != nil {
		return nil, err
	}
	return parseTailscaleStatus(raw)
}

func (h *tailPairHub) localAddresses(st *tailStatusSnapshot) []string {
	h.mu.Lock()
	fn := h.localIPs
	h.mu.Unlock()
	if fn != nil {
		return sortedTailIPStrings(parseIPList(fn()))
	}
	if st != nil && st.isRunning() {
		if ips := sortedTailIPStrings(st.Self.TailscaleIPs); len(ips) > 0 {
			return ips
		}
	}
	return sortedTailIPStrings(parseIPList(localTails()))
}

func parseIPList(items []string) []net.IP {
	out := make([]net.IP, 0, len(items))
	for _, s := range items {
		if ip := net.ParseIP(s); ip != nil {
			out = append(out, ip)
		}
	}
	return out
}

func (h *tailPairHub) dialTCP(ctx context.Context, local, remote net.IP, port int) (net.Conn, error) {
	h.mu.Lock()
	fn := h.dial
	h.mu.Unlock()
	if fn != nil {
		return fn(ctx, local, remote, port)
	}
	dialer := net.Dialer{LocalAddr: &net.TCPAddr{IP: local}, Timeout: 4 * time.Second}
	return dialer.DialContext(ctx, "tcp", (&net.TCPAddr{IP: remote, Port: port}).String())
}

func (h *tailPairHub) listenTCP(address string) (net.Listener, error) {
	h.mu.Lock()
	fn := h.listen
	h.mu.Unlock()
	if fn != nil {
		return fn("tcp", address)
	}
	return net.Listen("tcp", address)
}

func (h *tailPairHub) lookupHost(ctx context.Context, host string) ([]net.IPAddr, error) {
	h.mu.Lock()
	fn := h.lookupIP
	h.mu.Unlock()
	if fn != nil {
		return fn(ctx, host)
	}
	return net.DefaultResolver.LookupIPAddr(ctx, host)
}

func (h *tailPairHub) checkRateLocked(key string, now time.Time) bool {
	if key == "" {
		return true
	}
	c := h.cooldowns[key]
	if c == nil {
		c = &tailCooldown{}
		h.cooldowns[key] = c
	}
	if now.Before(c.until) {
		return false
	}
	kept := c.hits[:0]
	for _, ts := range c.hits {
		if now.Sub(ts) < tailPairRateWindow {
			kept = append(kept, ts)
		}
	}
	c.hits = kept
	if len(c.hits) >= tailPairRateBurst {
		return false
	}
	c.hits = append(c.hits, now)
	return true
}

func (h *tailPairHub) recordDeclineLocked(now time.Time, keys ...string) {
	if len(h.cooldowns) > 256 {
		for k, v := range h.cooldowns {
			if now.After(v.until) && (len(v.hits) == 0 || now.Sub(v.hits[len(v.hits)-1]) > tailPairRateWindow) {
				delete(h.cooldowns, k)
			}
		}
	}
	for _, key := range keys {
		if key == "" {
			continue
		}
		c := h.cooldowns[key]
		if c == nil {
			c = &tailCooldown{}
			h.cooldowns[key] = c
		}
		c.strikes++
		delay := tailPairDeclineBackoff << min(c.strikes-1, 2)
		if delay > tailPairMaxBackoff {
			delay = tailPairMaxBackoff
		}
		c.until = now.Add(delay)
	}
}

func (h *tailPairHub) clearCooldownLocked(keys ...string) {
	for _, key := range keys {
		delete(h.cooldowns, key)
	}
}

func (f *tailForeground) available() bool {
	return !f.claimed && f.discoverCtx.Err() == nil && time.Now().Before(f.until)
}

func (h *tailPairHub) activeLocked() bool {
	return h.always || !h.discoverableUntilLocked().IsZero()
}

func (h *tailPairHub) discoverableUntilLocked() time.Time {
	var latest time.Time
	for _, f := range h.temp {
		if f.available() && f.until.After(latest) {
			latest = f.until
		}
	}
	return latest
}

func (h *tailPairHub) busyLocked() bool {
	return h.always && len(h.pending) >= tailPairMaxPending && h.discoverableUntilLocked().IsZero()
}

func (h *tailPairHub) pendingRequests() []api.TailPairRequest {
	h.mu.Lock()
	defer h.mu.Unlock()
	now := time.Now()
	var out []api.TailPairRequest
	for _, p := range h.pending {
		if now.Before(p.req.Until) {
			out = append(out, p.req)
		}
	}
	slices.SortFunc(out, func(a, b api.TailPairRequest) int {
		if a.Until.Before(b.Until) {
			return -1
		}
		if a.Until.After(b.Until) {
			return 1
		}
		return strings.Compare(a.ID, b.ID)
	})
	return out
}

func (h *tailPairHub) hasActivity() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.pending) > 0 || len(h.temp) > 0 || h.outgoing != nil
}

func (e *Engine) tailHub() *tailPairHub {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.tailPair == nil {
		e.tailPair = newTailPairHub(e.settings.TailDiscoverable)
	}
	return e.tailPair
}

func (e *Engine) OnTailPairRequest(notify func(api.TailPairRequest)) {
	h := e.tailHub()
	h.mu.Lock()
	h.notify = notify
	h.mu.Unlock()
}

func (e *Engine) SetTailscaleDiscoverable(enabled bool) error {
	e.mu.Lock()
	p := e.settings
	if p.TailDiscoverable == enabled {
		e.mu.Unlock()
		return nil
	}
	p.TailDiscoverable = enabled
	err := e.savePreferences(p)
	e.mu.Unlock()
	if err != nil {
		return err
	}
	h := e.tailHub()
	h.mu.Lock()
	h.always = enabled
	h.mu.Unlock()
	h.signal()
	return nil
}

func (e *Engine) DecideTailPair(id, code string, allow bool) error {
	h := e.tailHub()
	h.mu.Lock()
	p := h.pending[id]
	if p == nil || !time.Now().Before(p.req.Until) {
		h.mu.Unlock()
		return api.Fail("OFFER_EXPIRED", i18n.Wire("tailpair.expired"))
	}
	if allow && strings.TrimSpace(code) != p.req.Code {
		h.mu.Unlock()
		return api.Fail("INVALID_ARGUMENT", i18n.Wire("tailpair.wrongCode"))
	}
	delete(h.pending, id)
	h.mu.Unlock()
	select {
	case p.answer <- allow:
	default:
	}
	return nil
}

func (e *Engine) listenTailPair() {
	defer diag.Catch()
	h := e.tailHub()
	listeners := map[string]*tailListener{}
	var workers sync.WaitGroup
	defer func() {
		for _, l := range listeners {
			l.Close()
		}
		workers.Wait()
	}()
	limit := make(chan struct{}, 16)
	for e.ctx.Err() == nil {
		h.mu.Lock()
		// A wait started during this pass must observe the next live interface scan.
		pass := h.reconciled
		h.reconciled = make(chan struct{})
		active := h.activeLocked()
		port := h.port
		if port == 0 {
			port = tailPairPort
		}
		h.mu.Unlock()
		var next <-chan struct{}
		var addresses []string
		if active {
			next = e.networks.snapshot().next
			addresses = h.localAddresses(nil)
		}
		for ip, l := range listeners {
			if l.failed.Load() || !slices.Contains(addresses, ip) {
				l.failed.Store(true)
				l.Close()
				delete(listeners, ip)
			}
		}
		var firstErr error
		for _, ip := range addresses {
			if listeners[ip] != nil {
				continue
			}
			socket, err := h.listenTCP(net.JoinHostPort(ip, strconv.Itoa(port)))
			if err != nil {
				if firstErr == nil {
					firstErr = err
				}
				diag.Warn(diag.TailListen, err)
				continue
			}
			l := &tailListener{Listener: socket}
			listeners[ip] = l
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
					remoteAddr, ok := raw.RemoteAddr().(*net.TCPAddr)
					if !ok || !tailAddress(remoteAddr.IP) {
						raw.Close()
						continue
					}
					select {
					case limit <- struct{}{}:
						workers.Go(func() {
							defer diag.Catch()
							defer func() { <-limit }()
							e.serveTailPair(raw)
						})
					default:
						raw.Close()
					}
				}
			})
		}
		h.mu.Lock()
		h.bound = maps.Clone(listeners)
		h.bindErr = firstErr
		close(h.boundChanged)
		h.boundChanged = make(chan struct{})
		close(pass)
		h.mu.Unlock()
		e.waitTailCheck(next, h.wake, listeners, nil)
	}
}

func (h *tailPairHub) bindingsLocked() ([]string, error) {
	var ips []string
	for ip, l := range h.bound {
		if !l.failed.Load() {
			ips = append(ips, ip)
		}
	}
	slices.Sort(ips)
	if len(ips) == 0 && h.activeLocked() {
		if h.bindErr != nil || len(h.bound) != 0 {
			return nil, errors.New(i18n.Wire("tailpair.bindFailed"))
		}
		return nil, errors.New(i18n.Wire("tailpair.unavailable"))
	}
	return ips, nil
}

func (e *Engine) waitTailPairBind(ctx context.Context, h *tailPairHub) error {
	h.mu.Lock()
	ch := h.reconciled
	h.mu.Unlock()
	h.signal()
	select {
	case <-ch:
		h.mu.Lock()
		_, err := h.bindingsLocked()
		h.mu.Unlock()
		return err
	case <-ctx.Done():
		return ctx.Err()
	case <-e.ctx.Done():
		return e.ctx.Err()
	case <-time.After(1500 * time.Millisecond):
		return errors.New(i18n.Wire("tailpair.bindFailed"))
	}
}

type tailProbeReply struct {
	OK     bool
	Always bool
	Busy   bool
	ID     string
	Name   string
	IP     string
}

func (e *Engine) serveTailPair(raw net.Conn) {
	defer raw.Close()
	h := e.tailHub()
	remoteAddr, ok := raw.RemoteAddr().(*net.TCPAddr)
	if !ok || !tailAddress(remoteAddr.IP) {
		return
	}
	stop := context.AfterFunc(e.ctx, func() { raw.Close() })
	defer stop()
	raw.SetDeadline(time.Now().Add(10 * time.Second))

	ephemeralCert, err := h.ephemeral()
	if err != nil {
		return
	}
	var discoverOnly bool
	tlsCfg := &tls.Config{
		MinVersion: tls.VersionTLS13,
		GetConfigForClient: func(chi *tls.ClientHelloInfo) (*tls.Config, error) {
			h.mu.Lock()
			active := h.activeLocked()
			h.mu.Unlock()
			if !active {
				return nil, errors.New(i18n.Wire("tailpair.ended"))
			}
			if slices.Contains(chi.SupportedProtos, tailDiscoverALPN) && !slices.Contains(chi.SupportedProtos, tailPairALPN) {
				discoverOnly = true
				return &tls.Config{
					MinVersion:   tls.VersionTLS13,
					Certificates: []tls.Certificate{ephemeralCert},
					NextProtos:   []string{tailDiscoverALPN},
				}, nil
			}
			return &tls.Config{
				MinVersion:   tls.VersionTLS13,
				Certificates: []tls.Certificate{e.d.cert},
				ClientAuth:   tls.RequireAnyClientCert,
				NextProtos:   []string{tailPairALPN},
			}, nil
		},
	}
	c := tls.Server(raw, tlsCfg)
	if err := c.HandshakeContext(e.ctx); err != nil {
		if e.ctx.Err() == nil {
			diag.Warn(diag.Handshake, err)
		}
		return
	}
	proto := c.ConnectionState().NegotiatedProtocol
	switch proto {
	case tailDiscoverALPN:
		if !discoverOnly {
			return
		}
		e.serveTailDiscover(c, h, remoteAddr.IP)
	case tailPairALPN:
		e.serveTailHandshake(c, h, remoteAddr.IP)
	}
}

func (e *Engine) serveTailDiscover(c *tls.Conn, h *tailPairHub, remoteIP net.IP) {
	h.mu.Lock()
	active := h.activeLocked()
	always := h.always
	busy := h.busyLocked()
	allowed := active && h.checkRateLocked("probe:"+remoteIP.String(), time.Now())
	h.mu.Unlock()
	if !allowed {
		return
	}
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return
	}
	id := localID(hex.EncodeToString(nonce[:]), fingerprint(e.d.cert.Certificate[0]))
	name := tailProbeName(localName())
	var flags byte
	if always {
		flags |= tailFlagAlways
	}
	if busy {
		flags |= tailFlagBusy
	}
	payload := make([]byte, 0, 4+len(id)+len(name))
	payload = append(payload, tailPairVersion, tailPairKindDesktop, flags)
	payload = append(payload, id...)
	payload = append(payload, byte(len(name)))
	payload = append(payload, name...)
	c.SetWriteDeadline(time.Now().Add(2 * time.Second))
	_, _ = c.Write(payload)
}

func tailProbeName(name string) string {
	if len(name) <= tailProbeNameBytes {
		return name
	}
	n := tailProbeNameBytes
	for n > 0 && !utf8.RuneStart(name[n]) {
		n--
	}
	return name[:n]
}

func tailPairKeys(cs tls.ConnectionState, hostPin, guestPin string) (check, discovery string, err error) {
	key, err := cs.ExportKeyingMaterial(tailPairExporter, []byte(hostPin+guestPin), 32)
	if err != nil {
		return "", "", err
	}
	check = fmt.Sprintf("%06d", binary.BigEndian.Uint64(tag(key, "check"))%1000000)
	discovery = hex.EncodeToString(tag(key, "FlitKin/5/computer-discovery"))
	return check, discovery, nil
}

func writeTailHello(w io.Writer, kind byte, name string) error {
	if len(name) > 128 {
		name = name[:128]
	}
	buf := make([]byte, 0, 3+len(name))
	buf = append(buf, tailPairVersion, kind, byte(len(name)))
	buf = append(buf, name...)
	_, err := w.Write(buf)
	return err
}

func readTailHello(r io.Reader) (kind byte, name string, err error) {
	var hdr [3]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return 0, "", err
	}
	if hdr[0] != tailPairVersion || hdr[2] == 0 || hdr[2] > 128 {
		return 0, "", errors.New(i18n.Wire("pair.identity"))
	}
	raw := make([]byte, hdr[2])
	if _, err := io.ReadFull(r, raw); err != nil {
		return 0, "", err
	}
	cleaned := clean(string(raw))
	if cleaned == "" {
		return 0, "", errors.New(i18n.Wire("pair.badName"))
	}
	return hdr[1], cleaned, nil
}

func (e *Engine) serveTailHandshake(c *tls.Conn, h *tailPairHub, remoteIP net.IP) {
	cs := c.ConnectionState()
	if len(cs.PeerCertificates) != 1 {
		return
	}
	localPin := fingerprint(e.d.cert.Certificate[0])
	peerPin := fingerprint(cs.PeerCertificates[0].Raw)
	if peerPin == localPin {
		_, _ = c.Write([]byte{tailStatusRejected})
		return
	}
	kind, peerName, err := readTailHello(c)
	computer := kind == tailPairKindDesktop
	if err != nil || !computer && kind != tailPairKindAndroid {
		_, _ = c.Write([]byte{tailStatusRejected})
		return
	}
	now := time.Now()
	ipStr := remoteIP.String()
	h.mu.Lock()
	if !h.activeLocked() {
		h.mu.Unlock()
		_, _ = c.Write([]byte{tailStatusRejected})
		return
	}
	if !h.checkRateLocked("ip:"+ipStr, now) || !h.checkRateLocked("pin:"+peerPin, now) {
		h.mu.Unlock()
		_, _ = c.Write([]byte{tailStatusRateLimited})
		return
	}
	// Resolve simultaneous initiation deterministically by certificate fingerprint.
	if out := h.outgoing; out != nil {
		samePeer := out.peerPin == peerPin || slices.Contains(out.targetIPs, ipStr)
		if !samePeer {
			h.mu.Unlock()
			_, _ = c.Write([]byte{tailStatusBusy})
			return
		}
		if localPin < peerPin || out.confirmed {
			h.mu.Unlock()
			_, _ = c.Write([]byte{tailStatusGlare})
			return
		}
		out.cancel()
		h.outgoing = nil
	}
	var fg *tailForeground
	for _, f := range h.temp {
		if f.available() {
			fg = f
			f.claimed = true
			f.stopDiscover()
			break
		}
	}
	h.mu.Unlock()

	parent := e.ctx
	var result tailPairResult
	if fg != nil {
		// Finish the claimed connection after the last discovery update.
		parent = fg.ctx
		result.err = errors.New(i18n.Wire("tailpair.unreachable"))
		defer func() { fg.complete <- result }()
		<-fg.discoverDone
	}
	closeOnCancel := context.AfterFunc(parent, func() { c.NetConn().Close() })
	defer closeOnCancel()

	check, discovery, err := tailPairKeys(cs, localPin, peerPin)
	if err != nil {
		_, _ = c.Write([]byte{tailStatusRejected})
		return
	}
	previous, err := e.d.tailPairPrevious(peerPin, computer)
	if err != nil {
		result.err = err
		_, _ = c.Write([]byte{tailStatusRejected})
		return
	}

	// Best-effort reverse lookup of caller in local Tailscale status so the user
	// sees the Tailscale-verified node/account instead of only a self-reported name.
	var peerNode, peerDNS, peerUser string
	var sameUser, tagged bool
	metaCtx, cancelMeta := context.WithTimeout(parent, time.Second)
	if st, err := h.queryStatus(metaCtx); err == nil {
		peerNode, peerDNS, peerUser, sameUser, tagged = st.peerMeta(remoteIP)
	}
	cancelMeta()

	until := time.Now().Add(tailPairTTL)
	req := api.TailPairRequest{
		ID:        rand.Text(),
		Name:      peerName,
		PeerNode:  peerNode,
		PeerDNS:   peerDNS,
		PeerIP:    ipStr,
		PeerUser:  peerUser,
		PinPrefix: peerPin[:8],
		Code:      check,
		SameUser:  sameUser,
		Tagged:    tagged,
		Until:     until,
	}

	var bg *tailPending
	var notify func(api.TailPairRequest)
	if fg == nil {
		h.mu.Lock()
		if !h.always || len(h.pending) >= tailPairMaxPending {
			h.mu.Unlock()
			_, _ = c.Write([]byte{tailStatusBusy})
			return
		}
		for _, existing := range h.pending {
			if existing.pin == peerPin || existing.ip == ipStr {
				h.mu.Unlock()
				_, _ = c.Write([]byte{tailStatusBusy})
				return
			}
		}
		bg = &tailPending{req: req, pin: peerPin, ip: ipStr, answer: make(chan bool, 1)}
		h.pending[req.ID] = bg
		notify = h.notify
		h.mu.Unlock()
		defer func() {
			h.mu.Lock()
			delete(h.pending, req.ID)
			h.mu.Unlock()
		}()
	}

	// Acknowledge readiness and send receiver identity.
	c.SetWriteDeadline(time.Now().Add(5 * time.Second))
	if _, err := c.Write([]byte{tailStatusOK}); err != nil {
		return
	}
	if err := writeTailHello(c, tailPairKindDesktop, localName()); err != nil {
		return
	}

	ctx, cancel := context.WithDeadline(parent, until)
	defer cancel()
	c.SetDeadline(until)
	if notify != nil {
		go diag.Invoke(func(context.Context) { notify(req) }, ctx)
	}

	var localApproved bool
	err = approveTailPair(ctx, c, func(wait context.Context) bool {
		if fg != nil {
			localApproved = fg.confirm != nil && fg.confirm(wait, req)
			return localApproved
		}
		select {
		case ok := <-bg.answer:
			localApproved = ok
			return ok
		case <-wait.Done():
			return false
		}
	})
	if err != nil {
		if !localApproved && ctx.Err() == nil {
			h.mu.Lock()
			h.recordDeclineLocked(time.Now(), "ip:"+ipStr, "pin:"+peerPin)
			h.mu.Unlock()
		}
		result.err = err
		return
	}

	if err := pairReceipt(c, false, i18n.Wire("pair.notSaved")); err != nil {
		result.err = err
		return
	}

	p := device{
		Pin:       peerPin,
		Name:      peerName,
		Policy:    "auto",
		Discovery: discovery,
		Computer:  computer,
		Inviter:   computer,
	}
	result.device, result.err = e.finishPair(e.saveTailPair(ctx, p, previous))
	if result.err == nil {
		_, result.err = c.Write([]byte{1})
	}
	if result.err == nil {
		h.mu.Lock()
		h.clearCooldownLocked("ip:"+ipStr, "pin:"+peerPin)
		h.mu.Unlock()
	}
}

func (d *desktop) tailPairPrevious(pin string, computer bool) (device, error) {
	p, err := d.readPair(pin)
	if errors.Is(err, os.ErrNotExist) || p.expired() {
		return device{}, nil
	}
	if err != nil || p.isComputer() != computer {
		return device{}, errors.New(i18n.Wire("pair.conflict"))
	}
	return p, nil
}

func (e *Engine) saveTailPair(ctx context.Context, p, previous device) (device, error) {
	// Serialize the trust and route recheck with SetTrusted, SetRoute and Forget.
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.ctx.Err(); err != nil {
		return device{}, err
	}
	if previous.Pin != "" {
		current, err := e.d.readPair(p.Pin)
		if err != nil || current.Expires != previous.Expires || current.Policy != previous.Policy {
			return device{}, errors.New(i18n.Wire("pair.statusChanged"))
		}
	}
	return e.d.saveConfirmed(ctx, p, previous.Pin != "")
}

func readTailApproval(ctx context.Context, c net.Conn) error {
	var reply [1]byte
	if _, err := io.ReadFull(c, reply[:]); err != nil || ctx.Err() != nil {
		return confirmFailure(ctx, err)
	}
	switch reply[0] {
	case tailApproveOK:
		return nil
	case tailApproveDecline:
		return errors.New(i18n.Wire("tailpair.declined"))
	default:
		return transferProblem("confirm", "protocol_mismatch", errPairCanceled, nil)
	}
}

func approveTailPair(ctx context.Context, c net.Conn, ask func(context.Context) bool) error {
	wait, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	remote := make(chan error, 1)
	go func() {
		defer diag.Catch()
		err := readTailApproval(ctx, c)
		if err != nil {
			stop(err)
		}
		remote <- err
	}()
	allow := ask(wait)
	if ctx.Err() != nil {
		return confirmFailure(ctx, nil)
	}
	if wait.Err() != nil {
		return context.Cause(wait)
	}
	if !allow {
		_, _ = c.Write([]byte{tailApproveDecline})
		return confirmFailure(ctx, nil)
	}
	if _, err := c.Write([]byte{tailApproveOK}); err != nil {
		return confirmFailure(ctx, err)
	}
	if err := <-remote; err != nil {
		return err
	}
	if ctx.Err() != nil {
		return confirmFailure(ctx, nil)
	}
	return nil
}

func (e *Engine) probeTailPeer(ctx context.Context, localIPs, targetIPs []string) tailProbeReply {
	h := e.tailHub()
	port := h.listenPort()
	for _, targetStr := range targetIPs {
		remote := net.ParseIP(targetStr)
		if !tailAddress(remote) {
			continue
		}
		local := matchingFamilyIP(localIPs, remote)
		if local == nil {
			continue
		}
		probeCtx, cancel := context.WithTimeout(ctx, tailProbeTimeout)
		raw, err := h.dialTCP(probeCtx, local, remote, port)
		if err != nil {
			cancel()
			continue
		}
		stop := context.AfterFunc(probeCtx, func() { raw.Close() })
		raw.SetDeadline(time.Now().Add(tailProbeTimeout))
		conn := tls.Client(raw, &tls.Config{
			MinVersion:         tls.VersionTLS13,
			NextProtos:         []string{tailDiscoverALPN},
			InsecureSkipVerify: true,
		})
		err = conn.HandshakeContext(probeCtx)
		if err != nil || conn.ConnectionState().NegotiatedProtocol != tailDiscoverALPN {
			stop()
			conn.Close()
			cancel()
			continue
		}
		var hdr [3 + 56 + 1]byte
		if _, err := io.ReadFull(conn, hdr[:]); err != nil || hdr[0] != tailPairVersion || hdr[1] != tailPairKindDesktop || hdr[59] > tailProbeNameBytes {
			stop()
			conn.Close()
			cancel()
			continue
		}
		name := make([]byte, hdr[59])
		if _, err := io.ReadFull(conn, name); err != nil {
			stop()
			conn.Close()
			cancel()
			continue
		}
		stop()
		conn.Close()
		cancel()
		return tailProbeReply{
			OK:     true,
			Always: hdr[2]&tailFlagAlways != 0,
			Busy:   hdr[2]&tailFlagBusy != 0,
			ID:     string(hdr[3:59]),
			Name:   clean(string(name)),
			IP:     targetStr,
		}
	}
	return tailProbeReply{}
}

func matchingFamilyIP(localIPs []string, remote net.IP) net.IP {
	wantV4 := remote.To4() != nil
	for _, s := range localIPs {
		ip := net.ParseIP(s)
		if tailAddress(ip) && (ip.To4() != nil) == wantV4 && !ip.Equal(remote) {
			return ip
		}
	}
	return nil
}

func (e *Engine) TailscaleDiscover(ctx context.Context) (api.TailscaleDiscovery, error) {
	h := e.tailHub()
	res := e.scanTailPeers(ctx, h)
	h.mu.Lock()
	res.AlwaysDiscoverable = h.always
	if h.activeLocked() {
		res.SelfIPs, _ = h.bindingsLocked()
		if len(res.SelfIPs) > 0 {
			res.DiscoverableUntil = h.discoverableUntilLocked()
		}
	}
	h.mu.Unlock()
	return res, nil
}

func (e *Engine) scanTailPeers(ctx context.Context, h *tailPairHub) api.TailscaleDiscovery {
	var res api.TailscaleDiscovery
	st, err := h.queryStatus(ctx)
	if ctx.Err() != nil {
		return res
	}
	if err != nil {
		local := h.localAddresses(nil)
		res.SelfIPs = local
		if len(local) > 0 {
			res.State = "cli_missing"
			res.Connected = true
		} else {
			res.State = "unavailable"
			res.Connected = false
		}
		return res
	}

	res.CLIAvailable = true
	res.State = st.stateCode()
	res.SelfName = st.Self.displayName()
	res.SelfDNS = st.Self.cleanDNS()
	res.SelfIPs = h.localAddresses(st)
	res.Connected = st.isRunning() && len(res.SelfIPs) > 0
	if !res.Connected {
		return res
	}

	localPin := fingerprint(e.d.cert.Certificate[0])
	var pairedPins []string
	if devices, err := e.d.devices(); err == nil {
		for _, p := range devices {
			pairedPins = append(pairedPins, p.Pin)
		}
	}

	candidates, onlineCount, truncated := st.candidatePeers()
	res.OnlineCount = onlineCount
	res.Truncated = truncated
	if len(candidates) == 0 {
		return res
	}

	results := make([]tailProbeReply, len(candidates))
	sem := make(chan struct{}, tailProbeConcurrency)
	var wg sync.WaitGroup
	for i, peer := range candidates {
		if ctx.Err() != nil {
			break
		}
		wg.Go(func() {
			defer diag.Catch()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				return
			}
			results[i] = e.probeTailPeer(ctx, res.SelfIPs, peer.IPs)
		})
	}
	wg.Wait()

	for i, probe := range results {
		if !probe.OK {
			continue
		}
		if matchesLocalID(probe.ID, localPin) {
			continue
		}
		peer := candidates[i]
		peer.IP = probe.IP
		peer.Discoverable = true
		peer.AlwaysDiscoverable = probe.Always
		peer.Busy = probe.Busy
		peer.LocalID = probe.ID
		peer.FlitKinName = probe.Name
		if peer.Name == "" {
			peer.Name = probe.Name
		}
		for _, pin := range pairedPins {
			if matchesLocalID(probe.ID, pin) {
				peer.Paired = true
				peer.PairedPin = pin
				break
			}
		}
		if peer.Paired {
			res.PairedCount++
			res.KnownPeers = append(res.KnownPeers, peer)
		} else {
			res.Peers = append(res.Peers, peer)
		}
	}
	return res
}

func (e *Engine) TailscaleListen(parent context.Context, show func(api.TailscaleDiscovery), confirm func(context.Context, api.TailPairRequest) bool) (paired api.Device, result error) {
	task := diag.BeginContext(parent, diag.Pair, 0, 0)
	defer task.Complete(&result)
	h := e.tailHub()

	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	defer context.AfterFunc(e.ctx, cancel)()
	until := time.Now().Add(tailDiscoveryTTL)
	discoverCtx, stopDiscover := context.WithDeadline(ctx, until)
	defer stopDiscover()
	fg := &tailForeground{
		ctx:          ctx,
		discoverCtx:  discoverCtx,
		until:        until,
		stopDiscover: stopDiscover,
		discoverDone: make(chan struct{}),
		confirm:      confirm,
		complete:     make(chan tailPairResult, 1),
	}
	h.mu.Lock()
	h.nextSession++
	fg.id = h.nextSession
	h.temp[fg.id] = fg
	h.mu.Unlock()
	// A slow client callback must not hold the discovery sockets open.
	context.AfterFunc(discoverCtx, h.signal)
	defer func() {
		h.mu.Lock()
		delete(h.temp, fg.id)
		h.mu.Unlock()
	}()

	err := e.watchTailDiscovery(h, fg, show)
	stopDiscover()
	h.mu.Lock()
	claimed := fg.claimed
	h.mu.Unlock()
	if claimed {
		res := <-fg.complete
		return res.device, res.err
	}
	if ctx.Err() != nil {
		return api.Device{}, confirmFailure(ctx, nil)
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return api.Device{}, errors.New(i18n.Wire("tailpair.ended"))
	}
	return api.Device{}, err
}

func (e *Engine) watchTailDiscovery(h *tailPairHub, fg *tailForeground, show func(api.TailscaleDiscovery)) error {
	defer close(fg.discoverDone)
	ctx := fg.discoverCtx
	if err := e.waitTailPairBind(ctx, h); err != nil {
		return err
	}
	var updates chan api.TailscaleDiscovery
	if show != nil {
		updates = make(chan api.TailscaleDiscovery)
		go func() {
			defer diag.Catch()
			ticker := time.NewTicker(8 * time.Second)
			defer ticker.Stop()
			for ctx.Err() == nil {
				d := e.scanTailPeers(ctx, h)
				select {
				case <-ctx.Done():
					return
				case updates <- d:
				}
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
				}
			}
		}()
	}

	info := api.TailscaleDiscovery{State: "running", Connected: true}
	for ctx.Err() == nil {
		h.mu.Lock()
		ips, err := h.bindingsLocked()
		changed := h.boundChanged
		always := h.always
		h.mu.Unlock()
		if err != nil {
			return err
		}
		updated := !slices.Equal(ips, info.SelfIPs) || info.AlwaysDiscoverable != always
		if show != nil && updated && len(ips) != 0 && ctx.Err() == nil {
			info.SelfIPs = ips
			info.AlwaysDiscoverable = always
			info.DiscoverableUntil = fg.until
			show(info)
		}
		select {
		case <-ctx.Done():
		case <-changed:
		case info = <-updates:
			// The CLI reports interface addresses, not necessarily bound sockets.
			info.SelfIPs = nil
		}
	}
	return ctx.Err()
}

func (e *Engine) TailscaleJoin(parent context.Context, target string, confirm func(context.Context, api.TailPairRequest) bool) (paired api.Device, result error) {
	task := diag.BeginContext(parent, diag.Join, 0, 0)
	defer task.Complete(&result)
	h := e.tailHub()

	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	defer context.AfterFunc(e.ctx, cancel)()
	setup, stopSetup := context.WithTimeout(ctx, 2*time.Minute)
	defer stopSetup()
	st, _ := h.queryStatus(setup)
	localIPs := h.localAddresses(st)
	if len(localIPs) == 0 || (st != nil && !st.isRunning()) {
		return api.Device{}, errors.New(i18n.Wire("tailpair.unavailable"))
	}

	targetIPs, meta, err := resolveTailTarget(setup, target, st, h.lookupHost)
	if err != nil {
		return api.Device{}, err
	}
	targetStrs := make([]string, len(targetIPs))
	for i, ip := range targetIPs {
		targetStrs[i] = ip.String()
	}

	out := &tailOutgoing{targetIPs: targetStrs, cancel: cancel}
	h.mu.Lock()
	if h.outgoing != nil {
		h.mu.Unlock()
		return api.Device{}, errors.New(i18n.Wire("tailpair.busyLocal"))
	}
	h.outgoing = out
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		if h.outgoing == out {
			h.outgoing = nil
		}
		h.mu.Unlock()
	}()

	port := h.listenPort()
	var conn *tls.Conn
	var remoteIP net.IP
	var dialErr error
	for _, candidate := range targetIPs {
		if setup.Err() != nil {
			return api.Device{}, confirmFailure(setup, dialErr)
		}
		local := matchingFamilyIP(localIPs, candidate)
		if local == nil {
			continue
		}
		raw, err := h.dialTCP(setup, local, candidate, port)
		if err != nil {
			dialErr = err
			continue
		}
		stop := context.AfterFunc(ctx, func() { raw.Close() })
		raw.SetDeadline(time.Now().Add(8 * time.Second))
		tc := tls.Client(raw, &tls.Config{
			MinVersion:         tls.VersionTLS13,
			NextProtos:         []string{tailPairALPN},
			Certificates:       []tls.Certificate{e.d.cert},
			InsecureSkipVerify: true,
		})
		if err := tc.HandshakeContext(setup); err != nil {
			stop()
			tc.Close()
			dialErr = err
			continue
		}
		if tc.ConnectionState().NegotiatedProtocol != tailPairALPN || len(tc.ConnectionState().PeerCertificates) != 1 {
			stop()
			tc.Close()
			dialErr = errors.New(i18n.Wire("tailpair.unreachable"))
			continue
		}
		conn = tc
		remoteIP = candidate
		defer func() { stop(); tc.Close() }()
		break
	}
	if conn == nil {
		if ctx.Err() != nil {
			return api.Device{}, confirmFailure(ctx, dialErr)
		}
		return api.Device{}, errors.New(i18n.Wire("tailpair.unreachable"))
	}

	localPin := fingerprint(e.d.cert.Certificate[0])
	peerPin := fingerprint(conn.ConnectionState().PeerCertificates[0].Raw)
	if peerPin == localPin {
		return api.Device{}, errors.New(i18n.Wire("pair.self"))
	}
	h.mu.Lock()
	out.peerPin = peerPin
	h.mu.Unlock()
	previous, err := e.d.tailPairPrevious(peerPin, true)
	if err != nil {
		return api.Device{}, err
	}

	if err := writeTailHello(conn, tailPairKindDesktop, localName()); err != nil {
		return api.Device{}, errors.New(i18n.Wire("tailpair.unreachable"))
	}
	var status [1]byte
	if _, err := io.ReadFull(conn, status[:]); err != nil {
		if ctx.Err() != nil {
			return api.Device{}, confirmFailure(ctx, err)
		}
		return api.Device{}, errors.New(i18n.Wire("tailpair.unreachable"))
	}
	switch status[0] {
	case tailStatusOK:
	case tailStatusBusy:
		return api.Device{}, errors.New(i18n.Wire("tailpair.busy"))
	case tailStatusRateLimited:
		return api.Device{}, errors.New(i18n.Wire("tailpair.rateLimited"))
	case tailStatusGlare:
		return api.Device{}, errors.New(i18n.Wire("tailpair.glare"))
	default:
		return api.Device{}, errors.New(i18n.Wire("tailpair.rejected"))
	}

	kind, serverName, err := readTailHello(conn)
	if err != nil || kind != tailPairKindDesktop {
		return api.Device{}, errors.New(i18n.Wire("pair.identity"))
	}
	check, discovery, err := tailPairKeys(conn.ConnectionState(), peerPin, localPin)
	if err != nil {
		return api.Device{}, err
	}

	stopSetup()
	until := time.Now().Add(tailPairTTL)
	ctx, stopConfirm := context.WithDeadline(ctx, until)
	defer stopConfirm()
	req := api.TailPairRequest{
		ID:        rand.Text(),
		Name:      serverName,
		PeerIP:    remoteIP.String(),
		PinPrefix: peerPin[:8],
		Code:      check,
		Until:     until,
	}
	if meta != nil {
		req.PeerNode = meta.Name
		req.PeerDNS = meta.DNSName
		req.PeerUser = meta.UserLogin
		req.SameUser = meta.SameUser
		req.Tagged = meta.Tagged
	}

	conn.SetDeadline(until)
	err = approveTailPair(ctx, conn, func(wait context.Context) bool {
		ok := confirm != nil && confirm(wait, req)
		if ok {
			h.mu.Lock()
			out.confirmed = true
			h.mu.Unlock()
		}
		return ok
	})
	if err != nil {
		return api.Device{}, err
	}

	p := device{
		Pin:       peerPin,
		Name:      serverName,
		Policy:    "auto",
		Expires:   0,
		Discovery: discovery,
		TailIP:    remoteIP.String(),
		Computer:  true,
		Inviter:   false,
	}
	saved, err := e.saveTailPair(ctx, p, previous)
	if err != nil {
		return api.Device{}, err
	}
	return e.finishPair(saved, pairReceipt(conn, true, i18n.Wire("pair.receipt")))
}

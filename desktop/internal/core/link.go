package core

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"sync"
	"time"

	"flitkin/internal/api"
	cs "flitkin/internal/clipsync"
	"flitkin/internal/diag"
	"flitkin/internal/i18n"
)

func (d *desktop) link(pin string) *reversePeer {
	v, _ := d.links.Load(pin)
	peer, _ := v.(*reversePeer)
	return peer
}

type computerSessions struct {
	workers sync.WaitGroup
	mu      sync.Mutex
	active  map[*net.TCPConn]context.CancelFunc
}

func (s *computerSessions) prune(nets []*net.IPNet) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for c, cancel := range s.active {
		r := route{c.LocalAddr().(*net.TCPAddr).IP, c.RemoteAddr().(*net.TCPAddr).IP}
		if !computerRouteAvailable(nets, r) {
			cancel()
		}
	}
}

func (e *Engine) acceptLinks(ctx context.Context, l *net.TCPListener, peer *reversePeer, key []byte, sessions *computerSessions) {
	stop := context.AfterFunc(ctx, func() { l.Close() })
	defer stop()
	for {
		raw, err := l.AcceptTCP()
		if err != nil {
			return
		}
		sessions.mu.Lock()
		if ctx.Err() != nil || len(sessions.active) >= 8 {
			sessions.mu.Unlock()
			raw.Close()
			continue
		}
		if sessions.active == nil {
			sessions.active = make(map[*net.TCPConn]context.CancelFunc)
		}
		session, cancel := context.WithCancel(peer.ctx)
		sessions.active[raw] = cancel
		sessions.mu.Unlock()
		sessions.workers.Go(func() {
			defer diag.Catch()
			defer func() {
				cancel()
				sessions.mu.Lock()
				delete(sessions.active, raw)
				sessions.mu.Unlock()
			}()
			e.serveLink(session, raw, peer, key)
		})
	}
}

func (e *Engine) serveLink(ctx context.Context, raw net.Conn, peer *reversePeer, key []byte) {
	defer raw.Close()
	p := peer.phone
	n, err := localNet(raw.LocalAddr().(*net.TCPAddr).IP.String())
	if err != nil || !sameLAN(n, raw.RemoteAddr().(*net.TCPAddr).IP) {
		return
	}
	stop := context.AfterFunc(ctx, func() { raw.Close() })
	defer stop()
	raw.SetDeadline(time.Now().Add(6 * time.Second))
	conn := tls.Server(raw, &tls.Config{
		MinVersion: tls.VersionTLS13, NextProtos: []string{linkALPN}, Certificates: []tls.Certificate{e.d.cert},
		ClientAuth: tls.RequireAnyClientCert, VerifyConnection: func(cs tls.ConnectionState) error {
			if cs.NegotiatedProtocol != linkALPN || len(cs.PeerCertificates) != 1 || fingerprint(cs.PeerCertificates[0].Raw) != p.Pin {
				return errUnknown
			}
			return ctx.Err()
		},
	})
	if conn.Handshake() != nil {
		return
	}
	c := acceptOpen(conn, tailProbe, tailUpload, tailStandby, tailBrowse, linkAddress, computerEnroll, cs.Channel)
	if c == nil || ctx.Err() != nil {
		return
	}
	switch c.op {
	case cs.Channel:
		e.acceptClip(ctx, c, p, false)
	case computerEnroll:
		c.ready(key...)
	case tailBrowse:
		e.d.browse(ctx, c, p, false)
	case linkAddress:
		if p.Policy == "auto" {
			e.mu.Lock()
			address := advertisedAddress(e.tailIPs)
			e.mu.Unlock()
			if address != "" {
				c.ready(net.ParseIP(address).To16()...)
			}
		}
	case tailProbe:
		c.ready()
	case tailUpload:
		e.receiveLink(ctx, c, p, i18n.Wire("route.lan"))
	case tailStandby:
		e.rememberJoiner(peer, raw.RemoteAddr().(*net.TCPAddr).IP)
		e.standby(ctx, peer, c)
	}
}

func (e *Engine) receiveLink(ctx context.Context, c net.Conn, p device, via string) error {
	return e.d.receiveVia(ctx, c, p, "", via, func(r transfer) {
		t := r.public()
		e.mu.Lock()
		e.last = &t
		e.mu.Unlock()
	})
}

func (d *desktop) openLink(ctx context.Context, p device, op byte, tail bool) (*channel, error) {
	if !d.paired(p.Pin) {
		return nil, errUnknown
	}
	var c *channel
	var err error
	proto := linkALPN
	if tail {
		if p.Policy == "" || p.Expires != 0 || !tailAddress(net.ParseIP(p.TailIP)) {
			return nil, errors.New(i18n.Wire("tail.sync"))
		}
		c, err = d.dialTail(ctx, p)
		proto = computerTailALPN
	} else {
		if p.Policy == "tail" {
			return nil, errors.New(i18n.Wire("tail.only"))
		}
		if p.IP == "" || p.Port == 0 {
			return nil, errors.New(i18n.Wire("pair.unreachable"))
		}
		c, err = d.dialLAN(ctx, p.IP, p.Port, linkALPN, p.Pin)
	}
	if err != nil {
		return nil, err
	}
	if err = c.negotiate(op, proto, false, nil); err != nil {
		c.Close()
		if op == cs.Channel {
			return nil, &clipHandshakeError{err}
		}
		return nil, errors.New(i18n.Wire("connection.rejected"))
	}
	c.overlay = tail
	return c, nil
}

func (d *desktop) testLink(ctx context.Context, p device, tail bool) (api.Diagnostic, error) {
	var s api.Diagnostic
	if p.isInviter() {
		peer := d.link(p.Pin)
		if tail {
			peer = d.tail(p.Pin)
		}
		if peer == nil || peer.ready.Load() == 0 {
			return s, errors.New(i18n.Wire("connection.pending"))
		}
		var err error
		s, err = peer.ping(ctx)
		if err != nil {
			return s, err
		}
	} else {
		start := time.Now()
		c, err := d.openLink(ctx, p, tailProbe, tail)
		if err != nil {
			return s, err
		}
		defer c.Close()
		s = endpoints(c, start)
	}
	s.Origin = i18n.Wire("route.lan")
	if tail {
		s.Origin = i18n.Wire("diagnostics.savedTail")
		if p.isInviter() {
			s.Origin = i18n.Wire("diagnostics.inbound")
		}
	}
	return s, nil
}

func (e *Engine) watchLink(ctx context.Context, ctrl *controller, tail bool) {
	var delay time.Duration
	var enrolled, connected bool
	var retries int
	online, lost := diag.LAN, diag.LANLost
	refresh := ctrl.refreshLAN
	if tail {
		online, lost = diag.Tail, diag.TailLost
		refresh = ctrl.refreshTail
	}
	for ctx.Err() == nil {
		if tail {
			if !connected && e.waitTailRetry(ctx, ctrl, delay) {
				delay = 0
			}
			if ctx.Err() != nil {
				return
			}
		} else {
			select {
			case <-refresh:
				delay = 0
			default:
			}
		}
		e.mu.Lock()
		p := ctrl.phone
		e.mu.Unlock()
		var c *channel
		var err error
		if tail {
			if p.Policy == "auto" && (delay > 0 || p.TailIP == "") {
				p.TailIP = e.syncComputerAddress(ctrl, p)
			}
			c, err = e.d.openLink(ctx, p, tailStandby, true)
		} else {
			c, err = e.openComputerLAN(ctx, ctrl, p)
			if err == errComputerRefresh {
				delay = 0
				continue
			}
		}
		if err == nil {
			e.rememberComputerOS(ctrl.ctx, p.Pin, c.peerOS)
			if !connected {
				diag.Notice(online, diag.Detail{Stage: "connected", PeerRef: p.diagnosticPeer(), Retries: retries})
				retries = 0
				connected = true
			}
			if !tail && !enrolled {
				enrolled = e.enrollComputer(ctx, ctrl, p)
			}
			e.mu.Lock()
			if tail && ctrl.phone.TailIP != p.TailIP || !tail && (ctrl.phone.IP != p.IP || ctrl.phone.Port != p.Port) {
				e.mu.Unlock()
				c.Close()
				delay = 0
				continue
			}
			if tail {
				ctrl.pendingTail = 0
				if ctrl.state.TailPeer == "" {
					ctrl.lastTailHint = time.Time{}
				}
				ctrl.state.TailPeer = c.remote.String()
				ctrl.tailIssue = ""
			} else {
				if !ctrl.state.Online && ctrl.state.TailPeer == "" && p.Policy == "auto" {
					ctrl.wakeTail(tailSyncAddress)
				}
				ctrl.lanTarget = computerAddress(p.IP, p.Port)
				ctrl.recordLAN("cache", "", ctrl.lanTarget, ctrl.lost)
				ctrl.lan = c.route
				ctrl.state.Online, ctrl.state.Offline, ctrl.state.Text = true, false, i18n.Wire("status.onlineLan")
			}
			ctrl.state.At = time.Now()
			e.clip.routeChanged(ctrl)
			e.mu.Unlock()
			delay = 0
			err = e.awaitLink(ctx, c, p, refresh)
			c.Close()
			if err == nil || err == errComputerRefresh {
				continue
			}
		}
		e.mu.Lock()
		tailConnected := ctrl.state.TailPeer != ""
		status := ctrl.tailStatus
		if tail && tailConnected || !tail && ctrl.state.Online {
			e.clip.routeChanged(ctrl)
		}
		if tail {
			ctrl.state.TailPeer = ""
			e.retryTailMatch(ctrl, p, err)
		} else {
			if ctrl.lost.IsZero() {
				ctrl.lost = time.Now()
			}
			ctrl.state.Online, ctrl.state.Offline, ctrl.state.Text = false, true, i18n.Wire("status.offlineComputer")
		}
		e.mu.Unlock()
		connected = false
		previous := delay
		maxDelay := 10 * time.Second
		if tail || tailConnected && p.Policy == "auto" {
			maxDelay = time.Minute
		}
		delay = min(max(time.Second, 2*delay), maxDelay)
		retries++
		if ctx.Err() == nil && (previous != delay || retries%30 == 0) {
			wait := delay
			if tail {
				wait = status.retryDelay(delay)
			}
			diag.Note(lost, err, diag.Detail{Reason: "retry", PeerRef: diag.Peer(p.Pin), RetryMS: int(wait.Milliseconds()), Retries: retries})
		}
		if tail {
			continue
		}
		select {
		case <-ctx.Done():
		case <-refresh:
			delay = 0
		case <-time.After(delay):
		}
	}
}

func readLinkOffer(c *channel) (byte, error) {
	for {
		c.SetDeadline(time.Now().Add(75 * time.Second))
		f, err := readStandby(c)
		if err != nil {
			return 0, err
		}
		if f.typ == frameOffer {
			return f.code, nil
		}
		if f.typ != framePing {
			return 0, errUnknown
		}
		if err := writeStandby(c, framePong, 0); err != nil {
			return 0, err
		}
	}
}

func (e *Engine) awaitLink(ctx context.Context, c *channel, p device, refresh <-chan struct{}) error {
	var op byte
	var err error
	if c.overlay {
		op, err = readLinkOffer(c)
	} else {
		done := make(chan struct{})
		go func() {
			defer diag.Catch()
			defer close(done)
			op, err = readLinkOffer(c)
		}()
		select {
		case <-done:
		case <-refresh:
			select {
			case <-done:
			default:
				c.Close()
				<-done
				return errComputerRefresh
			}
		}
	}
	if err != nil {
		return err
	}
	switch op {
	case browseOffer:
		return e.d.browse(ctx, c, p, c.overlay)
	case tailUpload:
		via := i18n.Wire("route.lan")
		if c.overlay {
			via = "Tailscale"
		}
		err := e.receiveLink(ctx, c, p, via)
		if errors.Is(err, errClipboardDenied) || errors.Is(err, errClipboardRevoked) {
			return nil
		}
		return err
	default:
		return errors.New(i18n.Wire("job.invalid"))
	}
}

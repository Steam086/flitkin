package core

import (
	"context"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"slices"
	"strings"
	"sync"
	"time"

	"flitkin/internal/diag"
	fileops "flitkin/internal/files"
	"flitkin/internal/i18n"
)

type phoneHandshakeError struct{ cause error }

func (e *phoneHandshakeError) Error() string { return i18n.Wire("phone.handshake", e.cause) }
func (e *phoneHandshakeError) Unwrap() error { return e.cause }

func phoneIssue(err error) string {
	if err == nil {
		return ""
	}
	var handshake *phoneHandshakeError
	if !errors.As(err, &handshake) {
		return i18n.Wire("phone.lan")
	}
	if strings.Contains(handshake.cause.Error(), "remote error: tls: unknown certificate") {
		return i18n.Wire("phone.certificate")
	}
	var timeout net.Error
	if errors.As(err, &timeout) && timeout.Timeout() {
		return i18n.Wire("phone.timeout")
	}
	return i18n.Wire("phone.verify")
}

const phonePort = 27481
const wakeInbox byte = 12

type route struct{ local, remote net.IP }

type channel struct {
	op       byte
	selected uint64
	reverse  *reversePeer
	*tls.Conn
	route
	v4         net.IP
	overlay    bool
	peerOS     string
	method     string
	tailHints  bool
	passive    bool
	asleep     bool
	stop       func() bool
	closed     sync.Once
	onTransfer func(request context.Context, op byte)
}

func (c *channel) Close() error {
	var err error
	c.closed.Do(func() {
		if c.stop != nil {
			c.stop()
		}
		err = c.NetConn().Close()
	})
	return err
}

func (d *desktop) open(ctx context.Context, pin string, r route, kind byte) (*channel, error) {
	c, err := d.dialPhone(ctx, pin, r)
	if err != nil {
		return nil, err
	}
	return c.beginPhone(ctx, kind)
}

func (d *desktop) dialPhone(ctx context.Context, pin string, r route) (*channel, error) {
	dialer := net.Dialer{KeepAlive: -1, Timeout: 3 * time.Second, LocalAddr: &net.TCPAddr{IP: r.local}}
	if err := scopePhoneDial(&dialer, r); err != nil {
		return nil, err
	}
	raw, err := dialer.DialContext(ctx, "tcp", (&net.TCPAddr{IP: r.remote, Port: phonePort}).String())
	if err != nil {
		return nil, err
	}
	return d.authenticatePhone(ctx, raw, pin, r)
}

func (d *desktop) authenticatePhone(ctx context.Context, raw net.Conn, pin string, r route) (*channel, error) {
	raw.SetDeadline(time.Now().Add(5 * time.Second))
	conn := tls.Client(raw, &tls.Config{
		MinVersion: tls.VersionTLS13, NextProtos: []string{phoneDataALPN}, Certificates: []tls.Certificate{d.cert},
		InsecureSkipVerify: true,
		VerifyConnection: func(cs tls.ConnectionState) error {
			if cs.NegotiatedProtocol != phoneDataALPN || len(cs.PeerCertificates) != 1 || fingerprint(cs.PeerCertificates[0].Raw) != pin {
				return errors.New(i18n.Wire("phone.mismatch"))
			}
			return nil
		},
	})
	if err := conn.HandshakeContext(ctx); err != nil {
		if ctx.Err() == nil {
			diag.Warn(diag.Handshake, err)
		}
		raw.Close()
		return nil, &phoneHandshakeError{err}
	}
	return &channel{Conn: conn, route: r}, nil
}

func (c *channel) beginPhone(ctx context.Context, kind byte) (*channel, error) {
	conn := c.Conn
	c.stop = context.AfterFunc(ctx, func() { conn.NetConn().Close() })
	if ctx.Err() != nil {
		c.Close()
		return nil, ctx.Err()
	}
	conn.SetDeadline(time.Now().Add(5 * time.Second))
	wake := kind == wakeInbox
	if wake {
		kind = tailStandby
	}
	err := c.negotiate(kind, phoneDataALPN, wake, nil)
	if err == nil && (kind == tailProbe || kind == phoneControl || kind == phoneCallback) {
		c.v4, err = c.address(kind == phoneControl)
	}
	if err != nil {
		c.Close()
		switch kind {
		case tailBrowse:
			return nil, errors.New(i18n.Wire("phone.share"))
		case tailUpload:
			return nil, errors.New(i18n.Wire("phone.denied"))
		}
		return nil, &phoneHandshakeError{err}
	}
	return c, nil
}

func (c *channel) address(control bool) (net.IP, error) {
	ip := make(net.IP, 4)
	if control {
		f, err := readStandby(c)
		if err != nil {
			return nil, err
		}
		if f.typ != frameStatus {
			return nil, errUnknown
		}
		copy(ip, f.ipv4[:])
		c.passive = f.state&statePassive != 0
		c.asleep = c.passive && f.state&stateAsleep != 0
		c.tailHints = f.state&stateTailHints != 0
	} else if _, err := io.ReadFull(c, ip); err != nil {
		return nil, err
	}
	if !ip.IsPrivate() || c.remote.To4() != nil && !ip.Equal(c.remote) {
		return nil, errors.New(i18n.Wire("phone.address"))
	}
	return ip, nil
}

func cachedPeer(n *net.IPNet, peer net.IP) bool {
	// Only paired hints and gated BLE invitations may use the wider /46.
	if n.IP.To4() != nil {
		return sameLAN(n, peer)
	}
	return len(n.IP) == net.IPv6len && n.IP[0]&0xe0 == 0x20 &&
		(&net.IPNet{IP: n.IP, Mask: net.CIDRMask(46, 128)}).Contains(peer)
}

func routes(nets []*net.IPNet, addresses []string, allowed func(*net.IPNet, net.IP) bool) []route {
	var result []route
	for _, addr := range addresses {
		ip := net.ParseIP(addr)
		if ip == nil || !(ip.To4() != nil && ip.IsPrivate() || ip.To4() == nil && ip[0]&0xe0 == 0x20) {
			continue
		}
		for _, n := range nets {
			if allowed(n, ip) {
				result = append(result, route{n.IP, ip})
				break
			}
		}
	}
	return result
}

// Cover distinct IPv6 prefixes before spending more slots on the same /64.
func phoneLANs(nets []*net.IPNet, preferred net.IP) []*net.IPNet {
	if preferred != nil {
		if i := slices.IndexFunc(nets, func(n *net.IPNet) bool { return preferred.Equal(n.IP) }); i > 0 {
			nets = slices.Concat(nets[i:i+1], nets[:i], nets[i+1:])
		}
	}
	counts := make(map[[8]byte]int)
	seen := make(map[[16]byte]bool)
	var rounds [][]*net.IPNet
	for _, n := range nets {
		round := 0
		if n.IP.To4() == nil && len(n.IP) == net.IPv6len {
			if seen[[16]byte(n.IP)] {
				continue
			}
			seen[[16]byte(n.IP)] = true
			prefix := [8]byte(n.IP)
			round = counts[prefix]
			counts[prefix]++
		}
		if round == len(rounds) {
			rounds = append(rounds, nil)
		}
		rounds[round] = append(rounds[round], n)
	}
	return slices.Concat(rounds...)
}

func phoneRoutes(nets []*net.IPNet, addresses []string, preferred net.IP, allowed func(*net.IPNet, net.IP) bool) []route {
	nets = phoneLANs(nets, preferred)
	var rounds [phoneDialLimit][]route
	for _, r := range routes(nets, addresses, allowed) {
		if slices.ContainsFunc(rounds[0], func(prev route) bool { return prev.remote.Equal(r.remote) }) {
			continue
		}
		rounds[0] = append(rounds[0], r)
		if r.remote.To4() != nil {
			continue
		}
		i := 1
		for _, n := range nets {
			if n.IP.Equal(r.local) || n.IP.Equal(r.remote) || !allowed(n, r.remote) {
				continue
			}
			rounds[i] = append(rounds[i], route{n.IP, r.remote})
			i++
			if i == len(rounds) {
				break
			}
		}
	}
	// Keep every phone listener and IPv4 ahead of alternate sources.
	result := slices.Concat(rounds[:]...)
	return result[:min(len(result), phoneDialLimit)]
}

func lanFamily(ip net.IP) int {
	if ip.To4() != nil {
		return 4
	}
	return 6
}

func dialStage(err error, callback bool) diag.LANStage {
	var tlsFailure *phoneHandshakeError
	if errors.As(err, &tlsFailure) || err == nil {
		if callback {
			return "callback_tls"
		}
		return "tls"
	}
	if callback {
		return "callback_tcp"
	}
	return "tcp"
}

func (d *desktop) connect(ctx context.Context, p device, kind byte) (_ *channel, result error) {
	var trace *diag.LANTrace
	stage, family := diag.LANStage("policy"), 0
	if kind == phoneControl {
		trace = diag.StartLANContext(ctx, diag.LANProbe, "search")
		defer func() { trace.End(stage, family, result) }()
	}
	if !d.paired(p.Pin) {
		return nil, errors.New(i18n.Wire("phone.unpaired"))
	}
	p = d.latest(p)
	if p.Policy == "tail" {
		return nil, errUnknown
	}
	stage = "search"
	c, err := d.findPhone(ctx, p, trace)
	if err != nil {
		return nil, err
	}
	stage, family = "policy", lanFamily(c.remote)
	if !d.paired(p.Pin) || d.latest(p).Policy == "tail" {
		c.Close()
		return nil, errUnknown
	}
	stage = "protocol"
	if _, err := c.beginPhone(ctx, kind); err != nil {
		return nil, err
	}
	if kind == 0 || kind == phoneControl {
		next := p
		next.IP = c.remote.String()
		next.IPv4 = c.v4.String()
		if c.remote.To4() == nil {
			next.IPv6 = next.IP
		}
		d.enroll(ctx, &next, c.route)
		if next != p {
			_ = d.updateRoute(ctx, next)
		}
	}
	return c, nil
}

func phoneHints(p device) []string {
	return []string{p.IP, p.IPv6, p.IPv4}
}

func (d *desktop) phoneCandidates(nets []*net.IPNet, p device) []phoneRoute {
	var preferred net.IP
	if last, ok := d.phonePaths.Load(p.Pin); ok {
		r := last.(route)
		if r.remote.Equal(net.ParseIP(p.IP)) {
			preferred = r.local
		}
	}
	var cached []phoneRoute
	for _, r := range phoneRoutes(nets, phoneHints(p), preferred, cachedPeer) {
		cached = append(cached, phoneRoute{r, "cache"})
	}
	return cached
}

func (d *desktop) findPhone(ctx context.Context, p device, trace *diag.LANTrace) (*channel, error) {
	nets := fileops.Interfaces()
	if len(nets) == 0 {
		return nil, errNoPhoneLAN
	}
	return racePhone(ctx, d.phoneCandidates(nets, p), func(ctx context.Context, emit func(phoneRoute)) {
		discover(ctx, nets, p.Discovery, emit)
	}, func(ctx context.Context, r route) (*channel, error) {
		if trace == nil {
			return d.dialPhone(ctx, p.Pin, r)
		}
		attempt := trace.Start(lanFamily(r.remote))
		conn, err := d.dialPhone(ctx, p.Pin, r)
		attempt.End(dialStage(err, false), err)
		return conn, err
	})
}

func (d *desktop) enroll(ctx context.Context, p *device, r route) {
	d.phonePaths.Store(p.Pin, r)
	c, err := d.open(ctx, p.Pin, r, computerEnroll)
	if err != nil {
		return
	}
	defer c.Close()
	var reply [48]byte
	if _, err = io.ReadFull(c, reply[:]); err != nil {
		return
	}
	ip := net.IP(reply[32:])
	next := *p
	next.Discovery = hex.EncodeToString(reply[:32])
	if ip.IsUnspecified() {
		next.IPv6 = ""
	} else if ip[0]&0xe0 == 0x20 {
		next.IPv6 = ip.String()
	} else {
		return
	}
	*p = next
}

func (d *desktop) probe(ctx context.Context, p device) error {
	if p.isComputer() {
		p = d.latest(p)
		if p.Policy != "tail" {
			_, err := d.testLink(ctx, p, false)
			if err == nil || p.Policy == "" {
				return err
			}
		}
		_, err := d.testLink(ctx, p, true)
		return err
	}
	if peer := d.tail(p.Pin); peer != nil && peer.ready.Load() != 0 {
		return nil
	}
	if p.Policy == "tail" {
		return errors.New(i18n.Wire("tail.wait"))
	}
	c, err := d.connect(ctx, p, 0)
	if err == nil {
		c.Close()
	}
	return err
}

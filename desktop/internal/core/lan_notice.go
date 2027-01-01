package core

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"net/netip"
	"strconv"
	"time"

	"flitkin/internal/api"
	"flitkin/internal/diag"
	"flitkin/internal/files"
)

const (
	mobileNotice   byte = 1
	desktopNotice  byte = 2
	inviterNotice  byte = 3
	joinerNotice   byte = 4
	mobileNotice6  byte = 5
	transferNotice byte = 6
	noticeSize          = 79
)

func computerAddress(ip string, port int) string { return net.JoinHostPort(ip, strconv.Itoa(port)) }

func (c *controller) recordLAN(method, old, addr string, start time.Time) {
	c.lost = time.Time{}
	if c.event != nil && (method == "listen") == (c.event.Method == "listen") {
		if c.event.Endpoint == addr {
			return
		}
		old = c.event.Endpoint
	}
	if old == addr {
		old = ""
	}
	now := time.Now()
	if start.IsZero() {
		start = now
	}
	c.event = &api.LANEvent{Method: method, Previous: old, Endpoint: addr, At: now, ElapsedMS: max(0, now.Sub(start).Milliseconds())}
}

func makeNotice(key []byte, role byte, local net.IP, addr *net.TCPAddr, now time.Time) []byte {
	body := binary.BigEndian.AppendUint64(append([]byte("FK5!"), role), uint64(now.Unix()))
	var nonce [12]byte
	rand.Read(nonce[:])
	body = append(body, nonce[:]...)
	body = append(body, local.To4()...)
	body = append(body, encodeEndpoint(addr)...)
	return append(body, tag(key, "FlitKin/5/notice", body)...)
}

func readNotice(data, key []byte, role byte, src net.IP, now time.Time) netip.AddrPort {
	if len(data) != noticeSize || string(data[:4]) != "FK5!" || data[4] != role || len(key) != 32 ||
		!validNoticeSource(data, role, src) ||
		!hmac.Equal(data[47:], tag(key, "FlitKin/5/notice", data[:47])) {
		return netip.AddrPort{}
	}
	stamp := int64(binary.BigEndian.Uint64(data[5:13]))
	if stamp < now.Unix()-120 || stamp > now.Unix()+120 {
		return netip.AddrPort{}
	}
	addr := decodeEndpoint(data[29:47])
	if addr.Addr().Is4() && !src.Equal(net.IP(addr.Addr().AsSlice())) {
		return netip.AddrPort{}
	}
	return addr
}

func validNoticeSource(data []byte, role byte, src net.IP) bool {
	if role == mobileNotice6 {
		return len(src) == net.IPv6len && src[0]&0xe0 == 0x20 &&
			binary.BigEndian.Uint32(data[25:29]) == 0 && src.Equal(net.IP(data[29:45]))
	}
	return src.IsPrivate() && src.Equal(net.IP(data[25:29]))
}

type lanPeer struct {
	ctrl   *controller
	p      device
	key    []byte
	role   byte
	listen *net.TCPAddr
}

func (e *Engine) lanPeers() []lanPeer {
	e.mu.Lock()
	defer e.mu.Unlock()
	var peers []lanPeer
	for _, c := range e.phones {
		p := c.phone
		if c.ctx.Err() != nil || p.Policy == "tail" || p.expired() {
			continue
		}
		key, err := hex.DecodeString(p.Discovery)
		if err != nil || len(key) != 32 {
			continue
		}
		v := lanPeer{ctrl: c, p: p, key: key, role: desktopNotice}
		if p.isComputer() {
			v.role = joinerNotice
			if p.isInviter() {
				if c.listener == nil {
					continue
				}
				v.role, v.listen = inviterNotice, c.listener.Addr().(*net.TCPAddr)
			}
		}
		peers = append(peers, v)
	}
	return peers
}

func (v lanPeer) packet(n *net.IPNet) []byte {
	if v.ctrl.ctx.Err() != nil || v.p.expired() || n.IP.To4() == nil {
		return nil
	}
	addr := v.listen
	if addr == nil {
		addr = &net.TCPAddr{IP: n.IP, Port: computerUDP}
	} else if !addr.IP.Equal(n.IP) && (addr.IP.To4() != nil || interfaceName(addr.IP) != interfaceName(n.IP)) {
		return nil
	}
	return makeNotice(v.key, v.role, n.IP, addr, time.Now())
}

func transferNotices(ctx context.Context, send func(bool)) {
	start := time.Now()
	for i, offset := range [...]time.Duration{
		500 * time.Millisecond, 3500 * time.Millisecond, 8500 * time.Millisecond,
		20 * time.Second, 45 * time.Second, 90 * time.Second,
	} {
		delay := time.Until(start.Add(offset))
		if delay < 0 && i > 0 {
			continue
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
			if ctx.Err() != nil {
				return
			}
			send(i%2 == 1)
		}
	}
}

func (e *Engine) notifyWaitingPhone(ctx context.Context, p device, wide bool) {
	for _, peer := range e.lanPeers() {
		if peer.p.Pin != p.Pin || peer.p.Discovery != p.Discovery || peer.p.Expires != 0 || peer.role != desktopNotice {
			continue
		}
		peer.role = transferNotice
		for _, n := range files.Interfaces() {
			if ctx.Err() != nil {
				return
			}
			if target := transferTarget(n, peer.p, wide); target != nil {
				peer.notify(n, target)
			}
		}
		return
	}
}

func transferTarget(n *net.IPNet, p device, wide bool) net.IP {
	bits, _ := n.Mask.Size()
	if n.IP.To4() == nil || !n.IP.IsPrivate() || bits <= 0 || bits > 30 {
		return nil
	}
	if !wide {
		for _, addr := range []string{p.IP, p.IPv4} {
			if ip := net.ParseIP(addr); ip.To4() != nil && sameLAN(n, ip) && !ip.Equal(n.IP) {
				return ip
			}
		}
	}
	return broadcast(n)
}

func (v lanPeer) notify(n *net.IPNet, target net.IP) {
	if target == nil || target.To4() == nil || !sameLAN(n, target) || target.Equal(n.IP) {
		return
	}
	data := v.packet(n)
	if data == nil {
		return
	}
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: n.IP})
	if err != nil {
		return
	}
	defer conn.Close()
	conn.WriteToUDP(data, &net.UDPAddr{IP: target, Port: computerUDP})
}

func (e *Engine) rememberJoiner(peer *reversePeer, remote net.IP) {
	e.mu.Lock()
	defer e.mu.Unlock()
	c := e.phones[peer.phone.Pin]
	if c == nil || e.d.link(peer.phone.Pin) != peer || c.phone.IP == remote.String() {
		return
	}
	old := c.phone.IP
	next := c.phone
	next.IP = remote.String()
	if e.saveLANLocked(c, c.phone, next) == nil {
		c.recordLAN("inbound", old, next.IP, time.Time{})
		e.signalLAN()
	}
}

func (c *controller) usingLANEndpoint(addr netip.AddrPort) bool {
	if !c.state.Online {
		return false
	}
	if !c.phone.isComputer() && addr.Addr().Is6() && addr.Port() == phonePort {
		return c.lan.remote.Equal(net.IP(addr.Addr().AsSlice()))
	}
	return c.lanTarget == addr.String()
}

type noticeGate struct {
	last, prior time.Time
	endpoint    netip.AddrPort
	running     bool
	next        *noticeProbe
}

type noticeProbe struct {
	peer lanPeer
	want byte
	addr netip.AddrPort
	src  net.IP
	net  *net.IPNet
	at   time.Time
}

func (c *controller) queueNotice(p noticeProbe) *noticeGate {
	g := &c.notice4
	if p.src.To4() == nil {
		g = &c.notice6
	}
	if p.addr == g.endpoint && (g.running || p.at.Sub(g.last) < 3*time.Second) {
		return nil
	}
	g.next = &p
	if g.running {
		return nil
	}
	g.running = true
	return g
}

func (g *noticeGate) take(now time.Time) (*noticeProbe, time.Duration) {
	if g.next == nil {
		g.running = false
		return nil, 0
	}
	if left := g.prior.Add(3 * time.Second).Sub(now); left > 0 {
		return nil, left
	}
	p := g.next
	g.prior, g.last, g.endpoint, g.next = g.last, now, p.addr, nil
	return p, 0
}

func (g *noticeGate) committed(old device, addr netip.AddrPort) {
	if g.next == nil {
		return
	}
	p := &g.next.peer.p
	if p.IP == old.IP && p.Port == old.Port {
		p.IP = addr.Addr().String()
		if p.isComputer() {
			p.Port = int(addr.Port())
		}
	}
}

func (e *Engine) receiveNotice(data []byte, src net.IP, now time.Time) {
	if len(data) != noticeSize || string(data[:4]) != "FK5!" {
		return
	}
	for _, v := range e.lanPeers() {
		want := mobileNotice
		if src.To4() == nil {
			if v.role != desktopNotice {
				continue
			}
			want = mobileNotice6
		}
		if v.role == joinerNotice {
			want = inviterNotice
		}
		if v.role == inviterNotice {
			want = joinerNotice
		}
		addr := readNotice(data, v.key, want, src, now)
		if !addr.IsValid() {
			continue
		}
		for _, n := range files.Interfaces() {
			if !cachedPeer(n, src) || n.IP.Equal(src) {
				continue
			}
			if (want == mobileNotice || want == mobileNotice6) &&
				(addr.Port() != phonePort || addr.Addr().Is4() != (want == mobileNotice)) {
				return
			}
			e.mu.Lock()
			if v.ctrl.ctx.Err() == nil {
				if gate := v.ctrl.queueNotice(noticeProbe{v, want, addr, src, n, now}); gate != nil {
					e.wg.Go(func() { e.runNotices(v.ctrl, gate) })
				}
			}
			e.mu.Unlock()
			return
		}
	}
}

func (e *Engine) runNotices(c *controller, gate *noticeGate) {
	defer diag.Catch()
	for {
		e.mu.Lock()
		p, wait := gate.take(time.Now())
		e.mu.Unlock()
		if wait > 0 {
			select {
			case <-c.ctx.Done():
				return
			case <-time.After(wait):
				continue
			}
		}
		if p == nil {
			return
		}
		e.probeNotice(*p, gate)
	}
}

func (e *Engine) probeNotice(p noticeProbe, gate *noticeGate) {
	v, addr := p.peer, p.addr
	c := v.ctrl
	e.mu.Lock()
	same, generation := c.usingLANEndpoint(addr), c.state.At
	if c.ctx.Err() != nil || e.phones[v.p.Pin] != c || c.phone.expired() ||
		c.phone.Discovery != v.p.Discovery || c.phone.Policy == "tail" ||
		same && (v.role != desktopNotice || !c.state.Standby) || e.d.receivingLAN(v.p.Pin) {
		e.mu.Unlock()
		return
	}
	e.mu.Unlock()
	ctx, cancel := context.WithTimeout(c.ctx, 8*time.Second)
	defer cancel()
	switch p.want {
	case joinerNotice:
		v.notify(p.net, p.src)
		return
	case inviterNotice:
		if e.verifyComputerLAN(ctx, c, v.p, addr, "notice") != nil {
			return
		}
	case mobileNotice, mobileNotice6:
		for attempt := 0; ; attempt++ {
			ok, err := e.verifyMobileNotice(ctx, v, route{p.net.IP, p.src}, p.at, same)
			if ok {
				break
			}
			var networkError net.Error
			transient := errors.As(err, &networkError) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF)
			if !transient || attempt == 2 {
				return
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(time.Duration(attempt+1) * time.Second):
			}
			e.mu.Lock()
			unchanged := !c.state.Online
			if same {
				unchanged = c.state.Standby && c.state.At == generation && c.usingLANEndpoint(addr)
			}
			current := unchanged && gate.next == nil && e.phones[v.p.Pin] == c && c.phone.Discovery == v.p.Discovery &&
				c.phone.IP == v.p.IP && e.canRetryPhone(c)
			e.mu.Unlock()
			if !current {
				return
			}
		}
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if !same {
		gate.committed(v.p, addr)
	}
	if same && (!c.state.Standby || c.state.At != generation) {
		return
	}
	if c.ctx.Err() != nil || !same && c.usingLANEndpoint(addr) || e.d.receivingLAN(v.p.Pin) {
		return
	}
	c.lease.resume()
	select {
	case c.refreshLAN <- struct{}{}:
	default:
	}
}

func (e *Engine) verifyMobileNotice(ctx context.Context, v lanPeer, r route, start time.Time, same bool) (bool, error) {
	candidates := []phoneRoute{{r, "notice"}}
	if r.remote.To4() == nil {
		candidates = nil
		for _, target := range phoneRoutes(files.Interfaces(), []string{r.remote.String()}, r.local, cachedPeer) {
			candidates = append(candidates, phoneRoute{target, "notice"})
		}
	}
	probe, err := racePhone(ctx, candidates, func(context.Context, func(phoneRoute)) {},
		func(ctx context.Context, target route) (*channel, error) {
			return e.d.dialPhone(ctx, v.p.Pin, target)
		})
	if err != nil {
		return false, err
	}
	_, err = probe.beginPhone(ctx, phoneCallback)
	if err != nil {
		return false, err
	}
	if same {
		defer probe.Close()
		if !replyByte(probe, 1) {
			return false, nil
		}
		e.d.phonePaths.Store(v.p.Pin, probe.route)
		return true, nil
	}
	probe.Close()
	e.mu.Lock()
	defer e.mu.Unlock()
	c := v.ctrl
	if ctx.Err() != nil || e.phones[v.p.Pin] != c || c.state.Online && c.state.At.After(start) || e.d.receivingLAN(v.p.Pin) {
		return false, nil
	}
	e.d.pairs.Lock()
	defer e.d.pairs.Unlock()
	p, err := e.d.readPair(v.p.Pin)
	if err != nil || p.isComputer() || p.Policy == "tail" || p.expired() || p.Discovery != v.p.Discovery || p.IP != v.p.IP {
		return false, nil
	}
	p.IP, p.IPv4 = r.remote.String(), probe.v4.String()
	if r.remote.To4() == nil {
		p.IPv6 = p.IP
	}
	if e.d.save(p) != nil {
		return false, nil
	}
	if !c.lost.IsZero() {
		start = c.lost
	}
	e.d.phonePaths.Store(v.p.Pin, probe.route)
	c.recordLAN("notice", v.p.IP, p.IP, start)
	c.phone = p
	e.wakeBatch(c)
	return true, nil
}

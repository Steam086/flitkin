package core

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"net/netip"
	"slices"
	"strings"
	"time"

	"flitkin/internal/diag"
	"flitkin/internal/files"
	"flitkin/internal/i18n"
)

func computerRouteAvailable(nets []*net.IPNet, r route) bool {
	return slices.ContainsFunc(nets, func(n *net.IPNet) bool {
		return n.IP.Equal(r.local) && sameLAN(n, r.remote)
	})
}

func (e *Engine) watchComputerLAN(ctrl *controller) {
	e.networks.watch(ctrl.ctx, nil, func(nets []*net.IPNet) bool {
		e.mu.Lock()
		defer e.mu.Unlock()
		return ctrl.state.Online && computerRouteAvailable(nets, ctrl.lan)
	}, func(ctx context.Context) { e.watchLink(ctx, ctrl, false) })
}

func computerBind(p device, nets []*net.IPNet) net.IP {
	const (
		sameFamily = 1 << iota
		peerSubnet
		previousAddress
		preferredInterface
	)
	var best net.IP
	bestScore := -1
	old, remote := net.ParseIP(p.Bind), net.ParseIP(p.IP)
	for _, n := range nets {
		score := 0
		if p.LANInterface != "" && interfaceName(n.IP) == p.LANInterface {
			score |= preferredInterface
		}
		if old.Equal(n.IP) {
			score |= previousAddress
		}
		if sameLAN(n, remote) {
			score |= peerSubnet
		}
		if old != nil && (old.To4() == nil) == (n.IP.To4() == nil) || old == nil && n.IP.To4() != nil {
			score |= sameFamily
		}
		if score > bestScore {
			best, bestScore = n.IP, score
		}
	}
	return best
}

func (e *Engine) watchListener(ctrl *controller, peer *reversePeer) {
	var sessions computerSessions
	defer sessions.workers.Wait()
	e.networks.watch(ctrl.ctx, nil, func(nets []*net.IPNet) bool {
		sessions.prune(nets)
		e.mu.Lock()
		p, l := ctrl.phone, ctrl.listener
		e.mu.Unlock()
		return l != nil && computerBind(p, nets).Equal(l.Addr().(*net.TCPAddr).IP)
	}, func(ctx context.Context) {
		for ctx.Err() == nil {
			e.listenComputer(ctx, ctrl, peer, &sessions)
			select {
			case <-ctx.Done():
				return
			case <-time.After(3 * time.Second):
			}
		}
	})
}

func (e *Engine) listenComputer(ctx context.Context, ctrl *controller, peer *reversePeer, sessions *computerSessions) {
	e.mu.Lock()
	p := ctrl.phone
	e.mu.Unlock()
	nets := files.Interfaces()
	sessions.prune(nets)
	ip := computerBind(p, nets)
	if ip == nil || ctx.Err() != nil {
		return
	}
	detail := diag.Detail{Stage: "bind", Family: lanFamily(ip), PeerRef: diag.Peer(p.Pin)}
	l, err := net.ListenTCP("tcp", &net.TCPAddr{IP: ip, Port: p.Port})
	if err != nil {
		detail.Reason = "ephemeral"
		diag.Note(diag.Listener, err, detail)
		detail.Stage = "bind_fallback"
		l, err = net.ListenTCP("tcp", &net.TCPAddr{IP: ip})
		if err != nil {
			detail.RetryMS = 3000
			diag.Note(diag.Listener, err, detail)
			return
		}
	}
	defer l.Close()
	next := p
	next.Bind, next.Port = ip.String(), l.Addr().(*net.TCPAddr).Port
	if next.LANInterface == "" {
		next.LANInterface = interfaceName(ip)
	}
	key, err := hex.DecodeString(p.Discovery)
	if err != nil || len(key) != 32 {
		key = make([]byte, 32)
		rand.Read(key)
		next.Discovery = hex.EncodeToString(key)
	}
	e.mu.Lock()
	if ctx.Err() != nil || e.saveLANLocked(ctrl, p, next) != nil {
		e.mu.Unlock()
		return
	}
	ctrl.listener = l
	ctrl.recordLAN("listen", computerAddress(p.Bind, p.Port), l.Addr().String(), ctrl.lost)
	e.mu.Unlock()
	diag.Notice(diag.Listener, detail)
	e.signalLAN()
	e.acceptLinks(ctx, l, peer, key, sessions)
	e.mu.Lock()
	ctrl.listener = nil
	ctrl.lost = time.Now()
	e.mu.Unlock()
	e.signalLAN()
}

func (p *device) setLAN(next device) {
	p.IP, p.Port, p.Bind, p.Discovery, p.LANInterface = next.IP, next.Port, next.Bind, next.Discovery, next.LANInterface
}

func (e *Engine) saveLANLocked(ctrl *controller, old, next device) error {
	if ctrl.ctx.Err() != nil || e.phones[old.Pin] != ctrl || !old.isComputer() || old.Policy == "tail" {
		return errUnknown
	}
	e.d.pairs.Lock()
	defer e.d.pairs.Unlock()
	p, err := e.d.readPair(old.Pin)
	if err != nil {
		diag.Note(diag.Listener, err, diag.Detail{Stage: "persist_endpoint", PeerRef: diag.Peer(old.Pin)})
		return errUnknown
	}
	if p.expired() || p.Policy != old.Policy || p.Expires != old.Expires || p.IP != old.IP || p.Port != old.Port || p.Bind != old.Bind || p.Discovery != old.Discovery {
		return errUnknown
	}
	if p.IP == next.IP && p.Port == next.Port && p.Bind == next.Bind && p.Discovery == next.Discovery && p.LANInterface == next.LANInterface {
		return nil
	}
	p.setLAN(next)
	if err := e.d.save(p); err != nil {
		diag.Note(diag.Listener, err, diag.Detail{Stage: "persist_endpoint", PeerRef: diag.Peer(p.Pin)})
		return errors.New(i18n.Wire("lan.save"))
	}
	ctrl.phone = p
	if old.Discovery != next.Discovery {
		e.signalLAN()
	}
	return nil
}

func (e *Engine) enrollComputer(ctx context.Context, ctrl *controller, p device) bool {
	c, err := e.d.openLink(ctx, p, computerEnroll, false)
	if err != nil {
		return false
	}
	defer c.Close()
	var key [32]byte
	if _, err := io.ReadFull(c, key[:]); err != nil {
		return false
	}
	next := p
	next.Discovery = hex.EncodeToString(key[:])
	e.mu.Lock()
	defer e.mu.Unlock()
	return ctx.Err() == nil && e.saveLANLocked(ctrl, p, next) == nil
}

func encodeEndpoint(a *net.TCPAddr) []byte {
	var data [18]byte
	copy(data[:16], a.IP.To16())
	binary.BigEndian.PutUint16(data[16:], uint16(a.Port))
	return data[:]
}

func decodeEndpoint(data []byte) netip.AddrPort {
	if len(data) != 18 {
		return netip.AddrPort{}
	}
	ip := netip.AddrFrom16([16]byte(data[:16])).Unmap()
	port := binary.BigEndian.Uint16(data[16:])
	addr := netip.AddrPortFrom(ip, port)
	if !validComputerEndpoint(addr) {
		return netip.AddrPort{}
	}
	return addr
}

func validComputerEndpoint(addr netip.AddrPort) bool {
	ip := addr.Addr()
	return addr.Port() != 0 && ip.Zone() == "" && (ip.Is4() && ip.IsPrivate() || ip.Is6() && ip.As16()[0]&0xe0 == 0x20)
}

func (e *Engine) sendComputerEndpoint(w *channel, peer *reversePeer) {
	p := peer.phone
	if !p.isComputer() || !p.isInviter() || p.Policy != "auto" || p.Expires != 0 {
		return
	}
	e.mu.Lock()
	ctrl := e.phones[p.Pin]
	if ctrl == nil || ctrl.ctx.Err() != nil || ctrl.listener == nil || e.d.tail(p.Pin) != peer {
		e.mu.Unlock()
		return
	}
	addr := ctrl.listener.Addr().(*net.TCPAddr)
	e.mu.Unlock()
	w.ready(encodeEndpoint(addr)...)
}

func (d *desktop) computerHint(ctx context.Context, p device) netip.AddrPort {
	if p.Policy != "auto" || !p.isComputer() || p.isInviter() || p.Expires != 0 {
		return netip.AddrPort{}
	}
	c, err := d.openLink(ctx, p, computerEndpoint, true)
	if err != nil {
		return netip.AddrPort{}
	}
	defer c.Close()
	var buf [18]byte
	if _, err := io.ReadFull(c, buf[:]); err != nil {
		return netip.AddrPort{}
	}
	return decodeEndpoint(buf[:])
}

func (d *desktop) probeComputerLAN(ctx context.Context, p device, addr netip.AddrPort) error {
	p.IP, p.Port = addr.Addr().String(), int(addr.Port())
	c, err := d.openLink(ctx, p, tailProbe, false)
	if err != nil {
		return i18n.Error("lan.verify", err)
	}
	c.Close()
	return nil
}

func (e *Engine) verifyComputerLAN(ctx context.Context, ctrl *controller, p device, addr netip.AddrPort, method string) error {
	start := time.Now()
	if err := e.d.probeComputerLAN(ctx, p, addr); err != nil {
		return err
	}
	return e.commitComputerLAN(ctx, ctrl, p, addr, method, start)
}

func (e *Engine) commitComputerLAN(ctx context.Context, ctrl *controller, p device, addr netip.AddrPort, method string, start time.Time) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	next := p
	next.IP, next.Port = addr.Addr().String(), int(addr.Port())
	if err := e.saveLANLocked(ctrl, p, next); err != nil {
		return err
	}
	if !ctrl.lost.IsZero() && method != "manual" {
		start = ctrl.lost
	}
	ctrl.recordLAN(method, computerAddress(p.IP, p.Port), addr.String(), start)
	return nil
}

func (e *Engine) SetComputerLAN(ctx context.Context, pin, endpoint string) error {
	addr, err := netip.ParseAddrPort(strings.TrimSpace(endpoint))
	if err != nil || !validComputerEndpoint(addr) {
		return errors.New(i18n.Wire("lan.inviter"))
	}
	e.mu.Lock()
	ctrl := e.phones[pin]
	if ctrl == nil || !ctrl.phone.isComputer() || ctrl.phone.isInviter() || ctrl.phone.Policy == "tail" || ctrl.state.Online {
		e.mu.Unlock()
		return errors.New(i18n.Wire("lan.updateOnly"))
	}
	p := ctrl.phone
	e.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	stop := context.AfterFunc(ctrl.ctx, cancel)
	defer stop()
	if err := e.verifyComputerLAN(ctx, ctrl, p, addr, "manual"); err != nil {
		return err
	}
	select {
	case ctrl.refreshLAN <- struct{}{}:
	default:
	}
	return nil
}

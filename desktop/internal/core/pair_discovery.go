package core

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net"
	"net/netip"
	"slices"
	"sync"
	"time"

	"flitkin/internal/api"
	"flitkin/internal/diag"
	"flitkin/internal/i18n"
)

func localID(nonce, pin string) string {
	sum := sha256.Sum256([]byte("FlitKin/pair/1|" + nonce + "|" + pin))
	return nonce + hex.EncodeToString(sum[:12])
}

func matchesLocalID(id, pin string) bool {
	return len(id) == 56 && localID(id[:32], pin) == id
}

type pairEndpoint struct {
	lan   *net.IPNet
	addr  netip.AddrPort
	iface *net.Interface
}

func pairingEndpoint(l pairListener) (pairEndpoint, error) {
	iface, err := net.InterfaceByName(interfaceName(l.local.IP))
	if err != nil {
		return pairEndpoint{}, errors.New(i18n.Wire("pair.lanChanged"))
	}
	a := l.Addr().(*net.TCPAddr).AddrPort()
	return pairEndpoint{l.local, netip.AddrPortFrom(a.Addr().Unmap(), a.Port()), iface}, nil
}

func (e *Engine) localPair(parent context.Context, i *invitation, bluetooth bool, requests <-chan string, show func(api.Invite), confirm approval) (api.Device, error) {
	peers, err := e.d.devices()
	if err != nil {
		return api.Device{}, err
	}
	pin := fingerprint(e.d.cert.Certificate[0])
	known := []string{pin}
	for _, p := range peers {
		known = append(known, p.Pin)
	}
	var nonce [16]byte
	rand.Read(nonce[:])
	id := localID(hex.EncodeToString(nonce[:]), pin)
	primary, err := pairingEndpoint(i.pairListener)
	if err != nil {
		return api.Device{}, err
	}
	endpoints := []pairEndpoint{primary}
	if i.extra != nil {
		if extra, err := pairingEndpoint(*i.extra); err == nil {
			endpoints = append(endpoints, extra)
		}
	}
	ctx, cancel := context.WithCancelCause(parent)
	defer cancel(nil)
	search, stop := context.WithDeadline(ctx, i.until)
	done := make(chan struct{})
	i.stopDiscovery = func() { stop(); <-done }
	defer i.stopDiscovery()
	inv := api.Invite{LocalID: id, Until: i.until, Code: i.code, Dual: len(endpoints) == 2}
	if bluetooth {
		i.bleChallenge = make([]byte, 16)
		rand.Read(i.bleChallenge)
		inv.Beacon = pairBeacon(id, i.bleChallenge, i.until, endpoints)
	}
	phones := &phoneDiscovery{localID: id, requests: requests}
	if requests != nil {
		i.phones = phones
	}
	show(inv)
	inv.Beacon = nil
	go func() {
		defer diag.Catch()
		defer close(done)
		browsePairs(search, endpoints, id, known, bluetooth, phones, cancel, func(list []api.PairCandidate) {
			next := inv
			next.Candidates = list
			show(next)
		})
	}()
	p, err := e.d.pair(ctx, i, confirm)
	if err != nil && context.Cause(ctx) != nil {
		err = context.Cause(ctx)
	}
	return e.finishPair(p, err)
}

type pairHint struct {
	id     string
	addr   netip.AddrPort
	remove bool
}

type visiblePair struct {
	api.PairCandidate
	seen4, seen6 time.Time
}

type pairList struct {
	known []string
	rows  []visiblePair
}

func (l *pairList) observe(h pairHint, now time.Time) {
	if len(h.id) != 56 || !h.addr.IsValid() || h.addr.Port() < 1024 {
		return
	}
	index := slices.IndexFunc(l.rows, func(p visiblePair) bool { return p.ID == h.id })
	if index < 0 {
		if h.remove || len(l.rows) >= 32 {
			return
		}
		for _, pin := range l.known {
			if matchesLocalID(h.id, pin) {
				return
			}
		}
		index = len(l.rows)
		l.rows = append(l.rows, visiblePair{PairCandidate: api.PairCandidate{ID: h.id}})
	}
	p := &l.rows[index]
	addr, seen := &p.V4, &p.seen4
	if h.addr.Addr().Is6() {
		addr, seen = &p.V6, &p.seen6
	}
	if h.remove {
		if *addr == h.addr {
			*seen = time.Time{}
		}
	} else if now.Sub(*seen) >= 10*time.Second || *addr == h.addr {
		*addr, *seen = h.addr, now
	}
}

func (l *pairList) snapshot(now time.Time) []api.PairCandidate {
	var out []api.PairCandidate
	live := l.rows[:0]
	for _, p := range l.rows {
		if now.Sub(p.seen4) >= 10*time.Second {
			p.V4 = netip.AddrPort{}
		}
		if now.Sub(p.seen6) >= 10*time.Second {
			p.V6 = netip.AddrPort{}
		}
		if p.V4.IsValid() || p.V6.IsValid() {
			live = append(live, p)
			out = append(out, p.PairCandidate)
		}
	}
	l.rows = live
	return out
}

func browsePairs(ctx context.Context, endpoints []pairEndpoint, id string, known []string, bluetooth bool, phones *phoneDiscovery, cancel context.CancelCauseFunc, show func([]api.PairCandidate)) {
	hints := make(chan pairHint, 64)
	var wg sync.WaitGroup
	for _, ep := range endpoints {
		wg.Go(func() { defer diag.Catch(); ep.pairMDNS(ctx, id, hints) })
		if ep.addr.Addr().Is4() {
			wg.Go(func() { defer diag.Catch(); ep.pairUDP(ctx, id, hints) })
		}
	}
	done := make(chan struct{})
	go func() { defer diag.Catch(); wg.Wait(); close(done) }()
	defer func() { <-done }()
	available := done
	requests := phones.requests
	list := pairList{known: known}
	var previous []api.PairCandidate
	publish := time.NewTicker(250 * time.Millisecond)
	defer publish.Stop()
	check := time.NewTicker(2 * time.Second)
	defer check.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-available:
			if bluetooth || phones.requests != nil {
				available = nil
				continue
			}
			if ctx.Err() == nil {
				cancel(errors.New(i18n.Wire("pair.discovery")))
			}
			return
		case <-check.C:
			for _, ep := range endpoints {
				addrs, _ := ep.iface.Addrs()
				if !slices.ContainsFunc(addrs, func(a net.Addr) bool {
					n, ok := a.(*net.IPNet)
					return ok && n.String() == ep.lan.String()
				}) {
					cancel(errors.New(i18n.Wire("pair.lanChanged")))
					return
				}
			}
		case phone, ok := <-requests:
			if !ok {
				requests = nil
				continue
			}
			phones.request(phone)
		case h := <-hints:
			list.observe(h, time.Now())
		case now := <-publish.C:
			next := phones.appendTo(list.snapshot(now))
			if !slices.Equal(previous, next) && ctx.Err() == nil {
				show(next)
				previous = next
			}
		}
	}
}

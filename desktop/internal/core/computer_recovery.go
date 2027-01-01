package core

import (
	"context"
	"encoding/hex"
	"errors"
	"net"
	"net/netip"
	"sync"
	"time"

	"flitkin/internal/diag"
	"flitkin/internal/files"
	"flitkin/internal/i18n"
)

const (
	computerCacheHeadStart = 200 * time.Millisecond
	computerStagger        = 100 * time.Millisecond
)

var errComputerRefresh = errors.New("computer LAN endpoint refreshed")

type computerCandidate struct {
	addr   netip.AddrPort
	method string
}

type computerLookup struct {
	method string
	find   func(context.Context) netip.AddrPort
}

func (d *desktop) computerLookups(p device) []computerLookup {
	if p.Policy == "tail" || !p.isComputer() || p.isInviter() || p.expired() {
		return nil
	}
	var sources []computerLookup
	if key, err := hex.DecodeString(p.Discovery); err == nil && len(key) == 32 {
		nets := files.Interfaces()
		sources = append(sources,
			computerLookup{"udp", func(ctx context.Context) netip.AddrPort { return discoverComputer(ctx, nets, key) }},
			computerLookup{"mdns", func(ctx context.Context) netip.AddrPort { return findDesktopMDNS(ctx, nets, key) }})
	}
	if p.Policy == "auto" && p.Expires == 0 && tailAddress(net.ParseIP(p.TailIP)) {
		preferLocal := len(sources) != 0
		sources = append(sources, computerLookup{"tailscale", func(ctx context.Context) netip.AddrPort {
			if preferLocal {
				select {
				case <-ctx.Done():
					return netip.AddrPort{}
				case <-time.After(computerStagger):
				}
			}
			return d.computerHint(ctx, p)
		}})
	}
	return sources
}

// A remote LAN hint opens its own TLS session. Local discovery stays on its
// usual schedule even when the two computers have been apart for hours.
func (e *Engine) allowTailHint(ctrl *controller, ip string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	if ctrl.state.TailPeer != ip {
		return false
	}
	now := time.Now()
	var interval time.Duration
	switch elapsed := now.Sub(ctrl.lost); {
	case elapsed >= 30*time.Minute:
		interval = 15 * time.Minute
	case elapsed >= 5*time.Minute:
		interval = 5 * time.Minute
	case elapsed >= time.Minute:
		interval = time.Minute
	}
	if now.Sub(ctrl.lastTailHint) < interval {
		return false
	}
	ctrl.lastTailHint = now
	return true
}

func (e *Engine) openComputerLAN(ctx context.Context, ctrl *controller, p device) (*channel, error) {
	start := time.Now()
	c, hint, err := raceComputerLAN(ctx, ctrl.refreshLAN, func(ctx context.Context) (*channel, error) {
		return e.d.openLink(ctx, p, tailStandby, false)
	}, func(ctx context.Context) computerCandidate {
		lookup := p
		if p.TailIP != "" && !e.allowTailHint(ctrl, p.TailIP) {
			lookup.TailIP = ""
		}
		return findComputerLAN(ctx, p, e.d.computerLookups(lookup), func(ctx context.Context, addr netip.AddrPort) error {
			e.mu.Lock()
			skipped := ctrl.failedLANHint == addr && ctrl.failedLANNet == networkID(files.Interfaces()) && time.Since(ctrl.failedLANAt) < 5*time.Minute
			e.mu.Unlock()
			if skipped {
				return errors.New(i18n.Wire("pair.unreachable"))
			}
			err := e.d.probeComputerLAN(ctx, p, addr)
			e.mu.Lock()
			if err != nil {
				ctrl.failedLANHint = addr
				ctrl.failedLANNet = networkID(files.Interfaces())
				ctrl.failedLANAt = time.Now()
			} else {
				ctrl.failedLANHint = netip.AddrPort{}
				ctrl.failedLANNet = ""
				ctrl.failedLANAt = time.Time{}
			}
			e.mu.Unlock()
			return err
		})
	})
	if !hint.addr.IsValid() {
		return c, err
	}
	if err := e.commitComputerLAN(ctx, ctrl, p, hint.addr, hint.method, start); err != nil {
		return nil, err
	}
	return nil, errComputerRefresh
}

func raceComputerLAN(ctx context.Context, refresh <-chan struct{}, open openChannel, search func(context.Context) computerCandidate) (winner *channel, hint computerCandidate, err error) {
	if ctx.Err() != nil {
		return nil, hint, ctx.Err()
	}
	var workers sync.WaitGroup
	defer workers.Wait()
	cache, cancel := context.WithCancel(ctx)
	defer func() {
		if winner == nil {
			cancel()
		} else {
			stop := winner.stop
			winner.stop = func() bool { defer cancel(); return stop == nil || stop() }
		}
	}()
	type result struct {
		c   *channel
		err error
	}
	ready := make(chan result)
	workers.Go(func() {
		defer diag.Catch()
		c, err := open(cache)
		select {
		case ready <- result{c, err}:
		case <-cache.Done():
			if c != nil {
				c.Close()
			}
		}
	})
	start := time.After(computerCacheHeadStart)
	var found <-chan computerCandidate
	var failure error
	for failure == nil || found != nil {
		select {
		case <-ctx.Done():
			return nil, hint, ctx.Err()
		case <-refresh:
			return nil, hint, errComputerRefresh
		case r := <-ready:
			if ctx.Err() != nil {
				if r.c != nil {
					r.c.Close()
				}
				return nil, hint, ctx.Err()
			}
			if r.err == nil {
				return r.c, hint, nil
			}
			failure = r.err
			if start == nil {
				continue
			}
		case h := <-found:
			if ctx.Err() != nil {
				return nil, hint, ctx.Err()
			}
			if h.addr.IsValid() {
				return nil, h, nil
			}
			found = nil
			continue
		case <-start:
		}
		start = nil
		lookup, stop := context.WithCancel(ctx)
		defer stop()
		results := make(chan computerCandidate, 1)
		found = results
		workers.Go(func() { defer diag.Catch(); results <- search(lookup) })
	}
	return nil, hint, failure
}

func findComputerLAN(ctx context.Context, p device, sources []computerLookup, probe func(context.Context, netip.AddrPort) error) computerCandidate {
	if len(sources) == 0 || ctx.Err() != nil {
		return computerCandidate{}
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	var workers sync.WaitGroup
	defer workers.Wait()
	defer cancel()
	found := make(chan computerCandidate, len(sources))
	verified := make(chan computerCandidate, len(sources))
	for _, source := range sources {
		workers.Go(func() {
			defer diag.Catch()
			found <- computerCandidate{source.find(ctx), source.method}
		})
	}
	seen := make(map[netip.AddrPort]bool)
	if p.Port != 0 {
		if ip, err := netip.ParseAddr(p.IP); err == nil {
			seen[netip.AddrPortFrom(ip.Unmap(), uint16(p.Port))] = true
		}
	}
	var queue []computerCandidate
	var next <-chan time.Time
	for pending := len(sources); pending > 0 && ctx.Err() == nil; {
		if next == nil && len(queue) > 0 {
			h := queue[0]
			queue = queue[1:]
			workers.Go(func() {
				defer diag.Catch()
				if probe(ctx, h.addr) != nil {
					h = computerCandidate{}
				}
				verified <- h
			})
			next = time.After(computerStagger)
		}
		select {
		case <-ctx.Done():
			return computerCandidate{}
		case <-next:
			next = nil
		case h := <-found:
			if !validComputerEndpoint(h.addr) || seen[h.addr] {
				pending--
				continue
			}
			seen[h.addr] = true
			queue = append(queue, h)
		case h := <-verified:
			if h.addr.IsValid() && ctx.Err() == nil {
				return h
			}
			pending--
			next = nil
		}
	}
	return computerCandidate{}
}

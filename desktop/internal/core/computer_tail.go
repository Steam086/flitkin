package core

import (
	"context"
	"errors"
	"io"
	"net"
	"strings"
	"time"

	"flitkin/internal/i18n"
)

func (e *Engine) syncComputerAddress(ctrl *controller, p device) string {
	e.mu.Lock()
	online := ctrl.state.Online
	e.mu.Unlock()
	if !online {
		return p.TailIP
	}
	c, err := e.d.openLink(ctrl.ctx, p, linkAddress, false)
	if err != nil {
		return p.TailIP
	}
	defer c.Close()
	addr := make(net.IP, net.IPv6len)
	if _, err = io.ReadFull(c, addr); err != nil || !tailAddress(addr) || addr.String() == p.TailIP {
		return p.TailIP
	}
	if e.saveComputerAddress(ctrl, p.TailIP, addr.String(), false) != nil {
		return p.TailIP
	}
	return addr.String()
}

func (d *desktop) dialComputerTail(ctx context.Context, p device) (*channel, error) {
	remote := net.ParseIP(p.TailIP)
	for _, s := range localTails() {
		local := net.ParseIP(s)
		if (local.To4() == nil) == (remote.To4() == nil) && !local.Equal(remote) {
			return d.dialPinned(ctx, route{local, remote}, tailPort, computerTailALPN, p.Pin)
		}
	}
	return nil, errors.New(i18n.Wire("tail.missing"))
}

func (d *desktop) computerChannel(ctx context.Context, p device, browse bool) (*channel, error) {
	offer, op := byte(1), tailUpload
	if browse {
		offer, op = browseOffer, tailBrowse
	}
	if p.isInviter() {
		lan, tail := d.link(p.Pin), d.tail(p.Pin)
		if p.Policy == "tail" {
			if tail == nil {
				return nil, errUnknown
			}
			return tail.claim(ctx, offer)
		}
		if lan == nil {
			return nil, errUnknown
		}
		if p.Policy == "auto" && tail != nil {
			return preferLAN(ctx, func(ctx context.Context) (*channel, error) { return lan.claim(ctx, offer) }, func(ctx context.Context) (*channel, error) { return tail.claim(ctx, offer) })
		}
		return lan.claim(ctx, offer)
	}
	p = d.latest(p)
	if p.Policy == "tail" {
		return d.openLink(ctx, p, op, true)
	}
	if p.Policy == "" || p.TailIP == "" {
		return d.openLink(ctx, p, op, false)
	}
	return preferLAN(ctx, func(ctx context.Context) (*channel, error) {
		return d.openLink(ctx, p, op, false)
	}, func(ctx context.Context) (*channel, error) {
		return d.openLink(ctx, p, op, true)
	})
}

func (e *Engine) SetComputerTailIP(ctx context.Context, pin, raw string) error {
	e.mu.Lock()
	ctrl := e.phones[pin]
	if ctrl == nil || !ctrl.phone.isComputer() || ctrl.phone.isInviter() || ctrl.phone.Policy == "" || ctrl.phone.Expires != 0 {
		e.mu.Unlock()
		return errors.New(i18n.Wire("tail.auto"))
	}
	p, active := ctrl.phone, ctrl.state.TailPeer
	e.mu.Unlock()
	if active != "" {
		if p.TailIP == active && active == strings.TrimSpace(raw) {
			return nil
		}
		return errors.New(i18n.Wire("tail.auto"))
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	stop := context.AfterFunc(ctrl.ctx, cancel)
	defer stop()
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return errors.New(i18n.Wire("tail.inviter"))
	}
	var st *tailStatusSnapshot
	var lookup func(context.Context, string) ([]net.IPAddr, error)
	if net.ParseIP(raw) == nil {
		h := e.tailHub()
		st, _ = h.queryStatus(ctx)
		lookup = h.lookupHost
	}
	ips, _, err := resolveTailTarget(ctx, raw, st, lookup)
	if err != nil {
		return err
	}
	for _, ip := range ips {
		if ctx.Err() != nil {
			break
		}
		err := e.probeTailTarget(ctx, p, ip.String())
		if errors.Is(err, errUnknown) {
			return errors.New(i18n.Wire("tail.identityMismatch"))
		}
		if err == nil && ctx.Err() == nil {
			return e.saveComputerAddress(ctrl, p.TailIP, ip.String(), true)
		}
	}
	return errors.New(i18n.Wire("tail.verify"))
}

func (e *Engine) saveComputerAddress(ctrl *controller, previous, address string, manual bool) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	p := ctrl.phone
	if ctrl.ctx.Err() != nil || e.phones[p.Pin] != ctrl || p.Policy == "" || p.Expires != 0 {
		return errUnknown
	}
	if p.TailIP != previous || ctrl.state.TailPeer != "" {
		if address != "" && p.TailIP == address {
			return nil
		}
		return errUnknown
	}
	e.d.pairs.Lock()
	defer e.d.pairs.Unlock()
	current, err := e.d.readPair(p.Pin)
	if err != nil || current.Policy == "" || current.Expires != 0 || current.isInviter() || !current.isComputer() || current.TailIP != p.TailIP {
		return errUnknown
	}
	current.TailIP, current.TailHint = address, ""
	if e.d.save(current) != nil {
		return errors.New(i18n.Wire("tail.save"))
	}
	ctrl.phone.TailIP, ctrl.phone.TailHint = address, ""
	ctrl.tailIssue = ""
	ctrl.tailStatus = tailUnknown
	ctrl.lastTailHint = time.Time{}
	if manual {
		ctrl.wakeTail(tailManual)
	}
	e.signalTailWatch()
	e.clip.routeChanged(ctrl)
	return nil
}

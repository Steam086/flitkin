package core

import (
	"bytes"
	"context"
	"io"
	"net"
	"time"

	cs "flitkin/internal/clipsync"
	"flitkin/internal/diag"
)

type clipHandshakeError struct{ error }

func clipOpenFailure(ctx context.Context, pin string, tail bool, err error) {
	switch e := err.(type) {
	case *clipHandshakeError:
		clipChannelFailure(ctx, pin, tail, "handshake", e.error)
	case *phoneHandshakeError:
		clipChannelFailure(ctx, pin, tail, "handshake", e.cause)
	default:
		clipChannelFailure(ctx, pin, tail, "dial", err)
	}
}

func clipChannelFailure(ctx context.Context, pin string, tail bool, stage string, err error) {
	if ctx.Err() != nil {
		return
	}
	route := "lan"
	if tail {
		route = "tail"
	}
	detail := diag.Detail{Stage: stage, Route: route, PeerRef: diag.Peer(pin)}
	if err == nil || err == errUnknown {
		detail.Reason = "protocol_mismatch"
	}
	diag.Note(diag.ClipChannel, err, detail)
}

func (e *Engine) acceptClip(ctx context.Context, c *channel, p device, tail bool) {
	if e.clip == nil || p.Expires != 0 || !hasCap(c, capClip|capClipCodec) {
		return
	}
	e.clip.Lock()
	allowed := e.clip.grants[p.Pin].Enabled()
	e.clip.Unlock()
	if !allowed || c.ready() != nil {
		return
	}
	e.clip.serve(ctx, c, p.Pin, tail, !p.isComputer())
}

func (h *clipHub) serve(ctx context.Context, c net.Conn, pin string, tail, mobile bool) bool {
	stop := context.AfterFunc(ctx, func() { c.Close() })
	defer stop()
	l := &clipLink{pin: pin, conn: c, tail: tail, out: make(chan cs.Frame, 8), done: make(chan struct{})}
	h.Lock()
	if !h.grants[pin].Enabled() || ctx.Err() != nil {
		h.Unlock()
		return false
	}
	if old := h.links[pin]; old != nil {
		if !old.tail && tail {
			h.Unlock()
			return false
		}
		old.finish(errClipDisconnected)
		delete(h.pending, pin)
		delete(h.waiting, pin)
		go old.conn.Close()
	}
	h.links[pin] = l
	h.state(l)
	h.Unlock()
	defer func() {
		h.Lock()
		if h.links[pin] == l {
			delete(h.links, pin)
			delete(h.waiting, pin)
			delete(h.pending, pin)
		}
		l.finish(errClipDisconnected)
		l.directed = cs.Slot{}
		close(l.done)
		h.Unlock()
	}()
	report := func(stage string, err error) {
		h.Lock()
		active := h.links[pin] == l
		h.Unlock()
		if active {
			clipChannelFailure(ctx, pin, tail, stage, err)
		}
	}
	c.SetDeadline(time.Time{})
	go func() {
		defer diag.Catch()
		defer c.Close()
		var tick <-chan time.Time
		if !mobile {
			timer := time.NewTicker(30 * time.Second)
			defer timer.Stop()
			tick = timer.C
		}
		for {
			select {
			case <-l.done:
				return
			case <-tick:
				h.Lock()
				if h.links[pin] == l {
					h.state(l)
				}
				h.Unlock()
			case f := <-l.out:
				h.Lock()
				ok := h.links[pin] == l
				if f.Op == cs.State {
					ok = ok && f.Format&31 == h.grants[pin].Advertised()
				}
				if f.Op == cs.Notify || f.Op == cs.Reply || f.Op == cs.Selected || f.Op == cs.Data || f.Op == cs.Direct {
					slot := h.slot
					if f.Format&cs.Private != 0 {
						slot = l.directed
					} else {
						ok = ok && h.audience[pin]
					}
					now := h.now()
					if f.Op == cs.Notify || f.Op == cs.Direct {
						ok = ok && !l.sleeping
					}
					ok = ok && slot.Meta == f.Meta && slot.Alive(now) && l.remote.Reads(f.Format) && now < l.activeUntil
					f.Age = now - slot.Born
				}
				h.Unlock()
				if !ok {
					continue
				}
				c.SetWriteDeadline(time.Now().Add(8 * time.Second))
				if err := f.Write(c); err != nil {
					report("write", err)
					return
				}
			}
		}
	}()
	for {
		c.SetReadDeadline(time.Time{})
		var first [1]byte
		if _, err := io.ReadFull(c, first[:]); err != nil {
			report("read_header", err)
			return l.remoteEpoch != 0
		}
		c.SetReadDeadline(time.Now().Add(10 * time.Second))
		f, err := cs.Read(io.MultiReader(bytes.NewReader(first[:]), c))
		if err != nil || !h.handle(l, f) {
			report("read_body", err)
			return l.remoteEpoch != 0 && err != nil && err != cs.ErrFrame
		}
	}
}

type clipRetry struct {
	next time.Time
	fast int
}

func (r *clipRetry) finish(start, now time.Time, established bool) {
	const normal = 30 * time.Second
	// A flapping channel must not earn a new burst on every handshake.
	if established && now.Sub(start) >= normal {
		r.fast = 0
	}
	if (established || r.fast > 0) && r.fast < 4 {
		r.next = now.Add(time.Second << r.fast)
		r.fast++
	} else {
		r.next = start.Add(normal)
	}
}

func (e *Engine) clipConnections() {
	defer diag.Catch()
	type attempt struct {
		route
		ip         string
		port       int
		tail       bool
		grant      uint8
		wanted     bool
		cancel     context.CancelFunc
		done       chan struct{}
		retry      clipRetry
		controller *controller
	}
	running := map[string]*attempt{}
	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		select {
		case <-e.ctx.Done():
			return
		case <-timer.C:
		case <-e.clip.changed:
		}
		e.mu.Lock()
		var deadline time.Time
		for pin, ctrl := range e.phones {
			p := ctrl.phone
			if p.Expires != 0 || p.isInviter() || !cs.Grant(p.ClipSync).Enabled() {
				continue
			}
			tail := !ctrl.state.Online && p.isComputer() && ctrl.state.TailPeer != "" && p.Policy != ""
			r := ctrl.lan
			if !tail && (!ctrl.state.Online || p.Policy == "tail" || !p.isComputer() && r.remote == nil) {
				continue
			}
			ip, port := p.IP, p.Port
			if tail {
				ip, port, r = p.TailIP, tailPort, route{}
			}
			var retry clipRetry
			if old := running[pin]; old != nil && old.controller == ctrl && old.tail == tail &&
				old.ip == ip && old.port == port && old.local.Equal(r.local) && old.remote.Equal(r.remote) {
				old.wanted = true
				select {
				case <-old.done:
					retry = old.retry
					if old.grant == p.ClipSync && time.Until(retry.next) > 0 {
						if deadline.IsZero() || retry.next.Before(deadline) {
							deadline = retry.next
						}
						continue
					}
				default:
					old.grant = p.ClipSync
					continue
				}
			}
			if ctrl.state.Sleeping || ctrl.state.Parked || ctrl.lease.paused() {
				continue
			}
			if old := running[pin]; old != nil {
				old.cancel()
			}
			ctx, cancel := context.WithCancel(ctrl.ctx)
			a := &attempt{route: r, ip: ip, port: port, tail: tail, grant: p.ClipSync, wanted: true,
				cancel: cancel, done: make(chan struct{}), retry: retry, controller: ctrl}
			running[pin] = a
			e.wg.Go(func() {
				defer diag.Catch()
				start := time.Now()
				established := false
				defer func() {
					a.retry.finish(start, time.Now(), established)
					close(a.done)
					e.clip.signal()
				}()
				defer cancel()
				var c *channel
				var err error
				if !p.isComputer() {
					c, err = e.d.open(ctx, p.Pin, r, cs.Channel)
				} else {
					c, err = e.d.openLink(ctx, p, cs.Channel, tail)
				}
				if err != nil {
					clipOpenFailure(ctx, pin, tail, err)
					return
				}
				defer c.Close()
				established = e.clip.serve(ctx, c, pin, tail, !p.isComputer())
			})
		}
		for pin, a := range running {
			if !a.wanted {
				a.cancel()
				delete(running, pin)
			}
			a.wanted = false
		}
		e.mu.Unlock()
		if deadline.IsZero() {
			timer.Stop()
		} else {
			timer.Reset(time.Until(deadline))
		}
	}
}

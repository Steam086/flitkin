package core

import (
	"context"
	"errors"
	"net"
	"slices"
	"strings"
	"sync"
	"time"

	"flitkin/internal/diag"
	fileops "flitkin/internal/files"
	"flitkin/internal/i18n"
)

type presence struct {
	issue            string
	method           string
	lan              route
	v4               net.IP
	hintTarget       *route
	standby          bool
	adaptive         bool
	sleeping, parked bool
	text             string
	online           bool
	offline          bool
	at               time.Time
}

func networkID(nets []*net.IPNet) string {
	names := make([]string, len(nets))
	for i, n := range nets {
		names[i] = n.String()
	}
	slices.Sort(names)
	return strings.Join(names, ",")
}

func (e *Engine) watchPhone(ctx context.Context, p device, lease *phoneLease, refresh, focus <-chan struct{}, update func(presence), saved func(transfer)) {
	var mu sync.Mutex
	var current route
	e.networks.watch(ctx, refresh, func(nets []*net.IPNet) bool {
		mu.Lock()
		defer mu.Unlock()
		return slices.ContainsFunc(nets, func(n *net.IPNet) bool {
			return n.IP.Equal(current.local) && cachedPeer(n, current.remote)
		})
	}, func(network context.Context) {
		e.d.reconnect(network, p, lease, focus, func(v presence) {
			mu.Lock()
			current = v.lan
			mu.Unlock()
			update(v)
		}, saved)
	})
}

func (m *networkMonitor) watch(ctx context.Context, refresh <-chan struct{}, keep func([]*net.IPNet) bool, run func(context.Context)) {
	for ctx.Err() == nil {
		s := m.snapshot()
		id := networkID(fileops.Interfaces())
		changed := s.changed
		if id != s.id {
			// A fresh read between two polls can see a short-lived network.
			changed = s.next
		}
		network, cancel := context.WithCancel(ctx)
		var workers sync.WaitGroup
		workers.Go(func() { defer diag.Catch(); run(network) })
	wait:
		for {
			select {
			case <-ctx.Done():
				break wait
			case <-refresh:
				break wait
			case <-changed:
				s = m.snapshot()
				changed = s.changed
				if s.id != id {
					if keep == nil || !keep(s.lan) {
						break wait
					}
					id = s.id
				}
			}
		}
		cancel()
		workers.Wait()
	}
}

func (d *desktop) reconnect(ctx context.Context, p device, lease *phoneLease, focus <-chan struct{}, update func(presence), saved func(transfer)) {
	var publish func(route, bool)
	var stopInbox context.CancelFunc

	stop := func() {
		if stopInbox != nil {
			stopInbox()
			stopInbox, publish = nil, nil
		}
	}
	defer stop()
	var delay time.Duration
	var issue string

	for ctx.Err() == nil {
		if !lease.wait(ctx, nil, focus, delay, issue, update) || ctx.Err() != nil {
			return
		}
		if delay > 0 {
			update(presence{offline: true, issue: issue, text: i18n.Wire("status.retry")})
		} else {
			update(presence{text: i18n.Wire("status.connecting")})
		}
		select {
		case <-focus:
		default:
		}
		c, err := d.connect(ctx, p, phoneControl)
		if err != nil {
			issue = phoneIssue(err)
			delay = retryDelay(delay)
			continue
		}
		family := "IPv6"
		if c.remote.To4() != nil {
			family = "IPv4"
		}
		var hintTarget *route
		if c.tailHints && p.Policy == "auto" {
			target := c.route
			hintTarget = &target
		}
		if c.passive {
			stop()
			quiet := presence{method: c.method, lan: c.route, v4: c.v4, hintTarget: hintTarget, standby: true, adaptive: true, text: i18n.Wire("status.standby", family), online: true}
			c.Close()
			if c.asleep && screenWire(c) {
				lease.report(true, true)
			}
			var opened time.Time
			health := inboxHealth{adaptive: true, asleep: c.asleep}
			err = d.quietInbox(ctx, p, c.route, wakeInbox, focus, &health, func() {
				lease.report(health.screen, health.asleep)
				quiet.sleeping = health.screen && health.asleep
				quiet.text = i18n.Wire("status.standby", family)
				quiet.hintTarget = hintTarget
				if quiet.sleeping {
					quiet.text = i18n.Wire("status.sleeping")
					quiet.hintTarget = nil
				}
				quiet.at = time.Now()
				if opened.IsZero() {
					opened = quiet.at
				}
				update(quiet)
			}, saved)
			if ctx.Err() != nil {
				return
			}
			if inboxUnavailable(err) {
				issue = inboxProblem(err)
				delay = 200 * time.Millisecond
				continue
			}
			if opened.IsZero() {
				diag.Warn(diag.LANInbox, err)
			} else {
				diag.Warn(diag.LANLost, err)
			}
			issue = i18n.Wire("status.phoneResume")
			var handshake *phoneHandshakeError
			if errors.As(err, &handshake) {
				issue = phoneIssue(err)
			}
			delay = inboxRetryDelay(delay, opened, time.Now())
			continue
		}
		lease.report(false, false)
		if publish == nil {
			publish, stopInbox = d.startInbox(ctx, p, saved)
		}
		connected := func(fresh bool) {
			publish(c.route, fresh)
			update(presence{method: c.method, lan: c.route, v4: c.v4, hintTarget: hintTarget, text: i18n.Wire("status.onlineVia", family), online: true, at: time.Now()})
		}
		connected(true)
		issue = ""
		delay = 0
		since := time.Now()
		beat := 30 * time.Second
		err = c.keepFocused(ctx, beat, focus, func() bool {
			connected(false)
			return !c.passive
		})
		c.Close()
		if time.Since(since) < time.Second {
			delay = 5 * time.Second
		}
		if err != nil && ctx.Err() == nil {
			diag.Note(diag.LANLost, err, diag.Detail{Stage: "heartbeat", Family: lanFamily(c.remote), PeerRef: diag.Peer(p.Pin), RetryMS: int(delay.Milliseconds()), ElapsedMS: time.Since(since).Milliseconds()})
		}
	}
}

func retryDelay(previous time.Duration) time.Duration {
	return min(max(previous*2, 5*time.Second), time.Minute)
}

func inboxRetryDelay(previous time.Duration, opened, now time.Time) time.Duration {
	if opened.IsZero() {
		return retryDelay(previous)
	}
	if now.Sub(opened) >= 5*time.Second {
		return 200 * time.Millisecond
	}
	return 5 * time.Second
}

func (c *channel) keep(ctx context.Context, interval time.Duration, alive func() bool) error {
	return c.keepFocused(ctx, interval, nil, alive)
}

const focusTimeout = 1500 * time.Millisecond

func (c *channel) keepFocused(ctx context.Context, interval time.Duration, focus <-chan struct{}, alive func() bool) error {
	c.SetDeadline(time.Time{})
	replies := make(chan error, 1)
	read := func() {
		defer diag.Catch()
		v4, err := c.address(true)
		if err == nil && !c.v4.Equal(v4) {
			err = transferProblem("heartbeat", "network_changed", errors.New(i18n.Wire("status.wifiChanged")), nil)
		}
		replies <- err
	}
	for {
		go read()
		timeout := 6 * time.Second
		select {
		case <-ctx.Done():
			return ctx.Err()
		case err := <-replies:
			if err == nil {
				return transferProblem("heartbeat", "invalid_heartbeat", errors.New(i18n.Wire("status.heartbeat")), nil)
			}
			return err
		case <-time.After(interval):
		case <-focus:
			timeout = focusTimeout
		}
		c.SetDeadline(time.Now().Add(timeout))
		if err := writeStandby(c, framePing, 0); err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case err := <-replies:
			if err != nil {
				return err
			}
		}
		if !alive() {
			return nil
		}
		c.SetDeadline(time.Time{})
	}
}

type inboxTarget struct {
	route
	idle         context.Context
	supplemental bool
}

func inboxRoutes(session context.Context) (<-chan inboxTarget, func(route, bool)) {
	routes := make(chan inboxTarget, 1)
	var target inboxTarget
	var retire context.CancelFunc
	publish := func(r route, fresh bool) {
		if fresh || retire == nil {
			if retire != nil {
				retire()
			}
			target.idle, retire = context.WithCancel(session)
		}
		target.route = r
		select {
		case <-routes:
		default:
		}
		routes <- target
	}
	return routes, publish
}

func (d *desktop) startInbox(ctx context.Context, p device, saved func(transfer)) (func(route, bool), context.CancelFunc) {
	session, stop := context.WithCancel(ctx)
	routes, publish := inboxRoutes(session)
	var inbox sync.WaitGroup
	inbox.Go(func() { defer diag.Catch(); d.watchInbox(session, ctx, p, routes, saved) })
	return publish, func() { stop(); inbox.Wait() }
}

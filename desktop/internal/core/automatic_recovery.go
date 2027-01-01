package core

import (
	"time"

	"flitkin/internal/diag"
)

var beaconStarts = [...]time.Duration{500 * time.Millisecond, 20 * time.Second, time.Minute, 100 * time.Second}

type beaconWindow struct {
	start time.Time
	next  int
}

func (w *beaconWindow) due(now time.Time) time.Time {
	if w.start.IsZero() || w.next == len(beaconStarts) || now.Sub(w.start) >= recoveryWindow {
		return time.Time{}
	}
	return w.start.Add(beaconStarts[w.next])
}

func (e *Engine) signalRecovery() {
	select {
	case e.recoveryChanged <- struct{}{}:
	default:
	}
}

func (e *Engine) interruptRecovery() {
	if r := e.recovery; r != nil {
		if !r.autoStarted.IsZero() {
			r.cancel()
		} else if r.interrupt != nil {
			r.interrupt()
		}
	}
}

func (e *Engine) recoverLAN(now time.Time, refresh bool) {
	e.interruptRecovery()
	e.signalRecovery()
	if refresh {
		e.wakeComputerTails()
	}
	if e.lanID == "" {
		return
	}
	for _, c := range e.phones {
		asleep, _ := c.lease.window()
		if asleep || c.state.Sleeping || !e.canRetryPhone(c) {
			continue
		}
		if !c.state.Online && (e.recovery == nil || e.recovery.phone != c || !e.recovery.autoStarted.IsZero()) {
			c.beacon = beaconWindow{start: now}
		}
		if !refresh {
			continue
		}
		c.lastFocus = now
		if !c.state.Online {
			e.wakePhone(c)
		} else {
			c.lease.resume()
			e.clip.routeChanged(c)
			select {
			case c.focus <- struct{}{}:
			default:
			}
		}
	}
}

func (e *Engine) watchRecovery() {
	defer diag.Catch()
	last := time.Now()
	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		select {
		case <-e.ctx.Done():
			return
		case <-e.recoveryChanged:
		case <-timer.C:
		}
		now := time.Now()
		e.mu.Lock()
		delay := e.recoveryTick(last, now)
		e.mu.Unlock()
		last = now
		timer.Reset(delay)
	}
}

func (e *Engine) autoEligible(c *controller) bool {
	return c.ctx.Err() == nil && e.phones[c.phone.Pin] == c && len(c.phone.Discovery) == 64 &&
		!c.state.Parked && !c.state.Sleeping && !c.lease.paused() && e.offlinePhone(c)
}

func (e *Engine) recoveryTick(last, now time.Time) time.Duration {
	const tick = 3 * time.Second
	// Wall time advances during suspend even when the monotonic clock stops.
	if now.Round(0).Sub(last.Round(0)) >= 4*tick {
		e.recoverLAN(now, true)
		e.signalLAN()
	}
	if e.lanID == "" {
		return tick
	}
	e.refreshLAN(now, "", true)
	r := e.recovery
	if e.broadcast == nil || e.foregroundBLE != 0 || r != nil && r.autoStarted.IsZero() {
		return tick
	}
	if r != nil && !e.autoEligible(r.phone) {
		r.cancel()
		return tick
	}
	var candidate *controller
	var first time.Time
	for _, c := range e.phones {
		if r != nil && r.phone == c {
			continue
		}
		due := c.beacon.due(now)
		if !due.IsZero() && (first.IsZero() || due.Before(first)) && e.autoEligible(c) {
			first, candidate = due, c
		}
	}
	if candidate == nil {
		return tick
	}
	if first.After(now) {
		return min(tick, first.Sub(now))
	}
	if r != nil {
		// The background helper accepts one phone per ticket. Give other phones a turn.
		if now.Sub(r.autoStarted) >= 12*time.Second {
			r.cancel()
		}
		return tick
	}
	w := &candidate.beacon
	for w.next < len(beaconStarts) && now.Sub(w.start) >= beaconStarts[w.next] {
		w.next++
	}
	e.startRecovery(candidate, nil, w.start.Add(recoveryWindow), now)
	return tick
}

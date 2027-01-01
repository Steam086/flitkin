package core

import (
	"context"
	"time"

	"flitkin/internal/api"
	"flitkin/internal/diag"
)

const recoveryWindow = 2 * time.Minute

type recovery struct {
	autoStarted time.Time
	phone       *controller
	batch       *batch
	cancel      context.CancelFunc
	interrupt   context.CancelFunc
}

func (e *Engine) stopRecovery(c *controller) {
	c.beacon = beaconWindow{}
	if r := e.recovery; r != nil && r.phone == c {
		r.cancel()
		e.recovery = nil
		e.signalRecovery()
	}
}

func (e *Engine) phoneReady(c *controller) {
	e.stopRecovery(c)
	e.wakeBatch(c)
}

func (e *Engine) wakeBatch(c *controller) {
	if b := e.active(); b != nil && b.Waiting && c != nil && b.pin == c.phone.Pin && e.phones[b.pin] == c {
		select {
		case b.ready <- struct{}{}:
		default:
		}
	}
}

func (e *Engine) wakePhone(c *controller) {
	e.wakeBatch(c)
	if c == nil || e.phones[c.phone.Pin] != c || !e.offlinePhone(c) {
		return
	}
	c.lease.resume()
	select {
	case c.refreshLAN <- struct{}{}:
		diag.Info(diag.LANRefresh)
	default:
	}
}

func (e *Engine) canRetryPhone(c *controller) bool {
	p := c.phone
	tail := e.d.tail(p.Pin)
	return !p.isComputer() && p.Policy != "tail" && !p.expired() &&
		(tail == nil || tail.presenceAt() == 0) && !e.d.receivingLAN(p.Pin)
}

func (e *Engine) offlinePhone(c *controller) bool {
	return !c.state.Online && e.canRetryPhone(c)
}

func (e *Engine) checkSleepingStandby(c *controller) {
	if c.state.Online && c.state.Standby && c.state.Sleeping && e.canRetryPhone(c) {
		c.requestLANCheck()
	}
}

func (c *controller) requestLANCheck() bool {
	if time.Since(c.lastRetry) < 3*time.Second && !(c.state.Sleeping && c.state.At.After(c.lastRetry)) {
		return false
	}
	c.lastRetry = time.Now()
	// A failed in-place check must be able to redial. A sleeping pong parks the lease again.
	c.lease.resume()
	signal := c.refreshLAN
	if c.state.Online {
		signal = c.focus
	}
	select {
	case signal <- struct{}{}:
		diag.Info(diag.LANRefresh)
		return true
	default:
		return false
	}
}

func (e *Engine) retryPhone(c *controller, b *batch) {
	if (c.state.Online && !c.state.Standby) || !e.canRetryPhone(c) {
		return
	}
	if c.requestLANCheck() && !c.state.Online && b == nil {
		e.signalLAN()
	}
	if e.broadcast == nil {
		return
	}
	if old := e.recovery; old != nil {
		if old.autoStarted.IsZero() && old.phone == c && old.batch == nil && b != nil {
			old.batch = b
			return
		}
		if old.autoStarted.IsZero() && b == nil && (old.batch != nil || old.phone == c || c.state.Online) {
			return
		}
		old.cancel()
	}
	deadline := time.Now().Add(recoveryWindow)
	if b != nil && !b.connectUntil.IsZero() && b.connectUntil.Before(deadline) {
		deadline = b.connectUntil
	}
	c.beacon = beaconWindow{}
	e.startRecovery(c, b, deadline, time.Time{})
}

func (e *Engine) startRecovery(c *controller, b *batch, deadline, autoStarted time.Time) {
	ctx, cancel := context.WithDeadline(c.ctx, deadline)
	r := &recovery{phone: c, batch: b, cancel: cancel, autoStarted: autoStarted}
	e.recovery = r
	e.wg.Go(func() {
		defer diag.Catch()
		defer cancel()
		defer func() {
			e.mu.Lock()
			defer e.mu.Unlock()
			if e.recovery == r {
				e.recovery = nil
				e.signalRecovery()
			}
		}()
		if !autoStarted.IsZero() {
			e.broadcastRecovery(ctx, c)
		} else {
			e.recoverPhone(ctx, r)
		}
	})
}

func (e *Engine) recoverPhone(ctx context.Context, r *recovery) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(500 * time.Millisecond):
		}
		e.mu.Lock()
		if r.phone.state.Online && r.phone.state.Standby {
			e.mu.Unlock()
			continue
		}
		if ctx.Err() != nil || !e.offlinePhone(r.phone) {
			e.mu.Unlock()
			return
		}
		if e.foregroundBLE > 0 || (e.lanGeneration != 0 && e.lanID == "") {
			e.mu.Unlock()
			continue
		}
		attempt, stop := context.WithCancel(ctx)
		r.interrupt = stop
		e.mu.Unlock()
		e.broadcastRecovery(attempt, r.phone)
		e.mu.Lock()
		interrupted := attempt.Err() != nil
		r.interrupt = nil
		e.mu.Unlock()
		stop()
		if !interrupted {
			return
		}
	}
}

func (e *Engine) broadcastRecovery(parent context.Context, c *controller) {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	var done chan struct{}
	_, _ = e.rediscover(ctx, "", c, func(n api.Nearby) {
		done = make(chan struct{})
		go func() {
			defer diag.Catch()
			defer close(done)
			defer cancel()
			e.backgroundRadio.Lock()
			defer e.backgroundRadio.Unlock()
			if ctx.Err() != nil {
				return
			}
			if err := e.broadcast(ctx, n); err != nil && ctx.Err() == nil {
				diag.Note(diag.LANBluetooth, err, diag.Detail{Stage: "beacon"})
			}
		}()
	})
	cancel()
	if done != nil {
		<-done
	}
}

func (e *Engine) useForegroundBLE() func() {
	e.mu.Lock()
	e.foregroundBLE++
	e.interruptRecovery()
	e.mu.Unlock()
	e.backgroundRadio.Lock()
	e.backgroundRadio.Unlock()
	return func() {
		e.mu.Lock()
		e.foregroundBLE--
		e.signalRecovery()
		e.mu.Unlock()
	}
}

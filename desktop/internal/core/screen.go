package core

import (
	"context"
	"net"
	"sync"
	"time"

	"flitkin/internal/i18n"
)

const (
	screenSleep  byte = 1
	screenActive byte = 0
	activeLease       = 90 * time.Second
)

func (h *inboxHealth) accept(c net.Conn) bool {
	h.screen = h.adaptive && screenWire(c)
	if !h.screen {
		return true
	}
	f, err := readStandby(c)
	if err != nil || f.typ != frameScreen {
		return false
	}
	h.asleep = f.code == screenSleep
	return true
}

type phoneLease struct {
	mu       sync.Mutex
	sleeping bool
	until    time.Time
}

func (l *phoneLease) report(enabled, sleeping bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.sleeping = enabled && sleeping
	l.until = time.Time{}
	if enabled {
		l.until = time.Now().Add(activeLease)
	}
}

func (l *phoneLease) resume() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.until.IsZero() {
		l.sleeping = false
		l.until = time.Now().Add(activeLease)
	}
}

func (l *phoneLease) window() (sleeping bool, remaining time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.until.IsZero() {
		return false, 1<<63 - 1
	}
	return l.sleeping, time.Until(l.until)
}

func (l *phoneLease) paused() bool {
	asleep, remaining := l.window()
	return asleep || remaining <= 0
}

func (l *phoneLease) wait(ctx context.Context, wake, focus <-chan struct{}, delay time.Duration, issue string, update func(presence)) bool {
	for {
		asleep, left := l.window()
		if asleep || left <= 0 {
			text := i18n.Wire("status.waitPhone")
			if asleep {
				text = i18n.Wire("status.sleeping")
			}
			update(presence{offline: true, sleeping: asleep, parked: true, text: text})
			// A request against the previous online snapshot may have resumed the lease.
			if !l.paused() {
				return true
			}
			select {
			case <-ctx.Done():
				return false
			case <-wake:
				l.resume()
				return true
			}
		}
		if delay <= 0 {
			return true
		}
		if delay > left {
			delay = left
		}
		update(presence{offline: true, issue: issue, text: i18n.Wire("status.retryIn", delay.String())})
		select {
		case <-ctx.Done():
			return false
		case <-wake:
			l.resume()
		case <-focus:
		case <-time.After(delay):
		}
		delay = 0
	}
}

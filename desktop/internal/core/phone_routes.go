package core

import (
	"context"
	"errors"
	"slices"
	"sync"
	"time"

	"flitkin/internal/diag"
	"flitkin/internal/i18n"
)

type phoneRoute struct {
	route
	method string
}

var (
	errPhoneNotFound = errors.New(i18n.Wire("phone.notFound"))
	errNoPhoneLAN    = errors.New(i18n.Wire("lan.required"))
)

const (
	phoneStagger   = 100 * time.Millisecond
	phoneDialLimit = 10
)

func racePhone(parent context.Context, cached []phoneRoute, search func(context.Context, func(phoneRoute)),
	dial func(context.Context, route) (*channel, error)) (*channel, error) {
	ctx, cancel := context.WithTimeout(parent, 20*time.Second)
	var workers sync.WaitGroup
	defer workers.Wait()
	defer cancel()

	type result struct {
		c   *channel
		err error
	}
	ready := make(chan result)
	found := make(chan phoneRoute)
	seen := make(map[string]bool)
	var signed, known, public []phoneRoute
	enqueue := func(h phoneRoute) {
		key := h.local.String() + "/" + h.remote.String()
		if seen[key] {
			if h.method == "udp" {
				for _, queue := range []*[]phoneRoute{&known, &public} {
					for i, other := range *queue {
						if other.local.Equal(h.local) && other.remote.Equal(h.remote) {
							*queue = slices.Delete(*queue, i, i+1)
							signed = append(signed, h)
							return
						}
					}
				}
			}
			return
		}
		if h.method == "mdns" {
			if len(public) >= 12 {
				return
			}
			public = append(public, h)
		} else if h.method == "udp" {
			signed = append(signed, h)
		} else {
			known = append(known, h)
		}
		seen[key] = true
	}
	for _, h := range cached {
		enqueue(h)
	}
	var last error
	var next <-chan time.Time
	searching := false
	active, attempts := 0, 0
	for {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if !searching && (active == 0 && len(known)+len(signed) == 0 || attempts > 0 && next == nil) {
			searching = true
			workers.Go(func() {
				defer diag.Catch()
				defer close(found)
				search(ctx, func(h phoneRoute) {
					select {
					case found <- h:
					case <-ctx.Done():
					}
				})
			})
		}
		reserved := found != nil && (active >= 2 || attempts >= phoneDialLimit-2)
		pending := len(signed) + len(known) + len(public)
		if attempts < phoneDialLimit && active < 3 && next == nil && pending > 0 && (!reserved || len(signed) > 0) {
			var h phoneRoute
			if len(signed) > 0 {
				h, signed = signed[0], signed[1:]
			} else if len(known) > 0 {
				h, known = known[0], known[1:]
			} else {
				h, public = public[0], public[1:]
			}
			active++
			attempts++
			workers.Go(func() {
				defer diag.Catch()
				c, err := dial(ctx, h.route)
				if c != nil {
					c.method = h.method
				}
				select {
				case ready <- result{c, err}:
				case <-ctx.Done():
					if c != nil {
						c.Close()
					}
				}
			})
			next = time.After(phoneStagger)
		}
		if active == 0 && (attempts == phoneDialLimit || found == nil && pending == 0) {
			break
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-next:
			next = nil
		case h, ok := <-found:
			if !ok {
				found = nil
			} else {
				enqueue(h)
			}
		case r := <-ready:
			active--
			if r.err == nil {
				if ctx.Err() != nil {
					r.c.Close()
					return nil, ctx.Err()
				}
				return r.c, nil
			}
			var handshake *phoneHandshakeError
			if !errors.As(last, &handshake) || errors.As(r.err, &handshake) {
				last = r.err
			}
			next = nil
		}
	}
	if last != nil {
		return nil, i18n.Error("phone.connect", last)
	}
	return nil, errPhoneNotFound
}

package core

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"flitkin/internal/api"
	"flitkin/internal/i18n"
	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
)

type liveSearch struct {
	ctx        context.Context
	queries    <-chan string
	emit       func(api.SearchUpdate) error
	query      string
	previous   *searchIndex
	refresh    bool
	onDemand   bool
	singleSlot func(route string) bool
}

var searchSessions = make(chan struct{}, 2)

func (e *Engine) Search(ctx context.Context, pin string, q api.RemoteRequest, queries <-chan string, emit func(api.SearchUpdate) error) error {
	if q.Op != "search" && q.Op != "refresh-search" {
		return errPath
	}
	select {
	case searchSessions <- struct{}{}:
		defer func() { <-searchSessions }()
	default:
		return api.Fail("BUSY", i18n.Wire("search.busy"))
	}
	ctx, cancel := context.WithCancel(ctx)
	live := &liveSearch{onDemand: true, ctx: ctx, queries: queries, emit: emit, refresh: q.Op == "refresh-search"}
	defer cancel()
	e.mu.Lock()
	peer := e.phones[pin]
	if peer == nil {
		e.mu.Unlock()
		return errUnknown
	}
	p := peer.phone
	e.mu.Unlock()
	live.singleSlot = func(route string) bool {
		return p.isInviter() || !p.isComputer() && route == "Tailscale"
	}
	stop := context.AfterFunc(peer.ctx, cancel)
	defer stop()
	q.Op = "search"
	if err := live.awaitQuery(nil, nil); err != nil {
		return err
	}
	for {
		_, err := e.resolveWith(ctx, pin, q, live)
		if err == errEmptySearch {
			if err = live.awaitQuery(nil, nil); err != nil {
				return err
			}
			continue
		}
		if err != errRefreshSearch {
			switch api.Code(err) {
			case "ACCESS_LOST", "ACCESS_DENIED", "UNKNOWN_DEVICE", "ROUTE_CHANGED":
				e.search.invalidateWith(pin, err)
			}
			return err
		}
		if err := live.emit(api.SearchUpdate{Query: live.query, Refreshing: true}); err != nil {
			return err
		}
	}
}

func (live *liveSearch) awaitQuery(r *remoteResolver, key *searchIndex) error {
	var checks <-chan time.Time
	if key != nil {
		timer := time.NewTicker(api.SearchAccessInterval)
		defer timer.Stop()
		checks = timer.C
	}
	var settle <-chan time.Time
	for {
		select {
		case <-live.ctx.Done():
			return live.ctx.Err()
		case <-checks:
			if err := r.validate(live.ctx, key); err != nil {
				return err
			}
		case q, ok := <-live.queries:
			if !ok {
				return context.Canceled
			}
			if len(q) > api.MaxSearchQueryBytes {
				return api.Fail("INVALID_ARGUMENT", i18n.Wire("search.limit"))
			}
			live.query = q
			settle = nil
			if strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(q), "?")) != "" {
				settle = time.After(300 * time.Millisecond)
			} else {
				checks = nil
			}
		case <-settle:
			return nil
		}
	}
}

var errEmptySearch = errors.New("empty search")
var errRefreshSearch = errors.New("search index invalidated")

func (r *remoteResolver) validate(ctx context.Context, key *searchIndex) error {
	page, err := r.roots(ctx)
	if err == nil && (page.More || page.Route != key.route || !slices.Equal(page.Items, key.roots)) {
		err = errAccess
	}
	if err != nil && ctx.Err() == nil {
		r.cache.invalidateWith(key.pin, err)
	}
	return err
}

func (r *remoteResolver) session(key *searchIndex, l *searchLoad) error {
	live := r.live
	ctx := live.ctx
	refreshing := live.previous != nil
	live.previous = key
	check := time.NewTicker(api.SearchAccessInterval)
	defer check.Stop()
	tick := time.NewTicker(90 * time.Millisecond)
	defer tick.Stop()
	fold := cases.Fold()
	pattern := func() string {
		needle := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(live.query), "?"))
		return fold.String(norm.NFC.String(needle))
	}
	rank := newRanking("")
	rank.reset(pattern())
	var idx searchIndex
	var last time.Time
	var partial string
	checking, dirty, shown := false, false, false
	changed := readySearch
	for {
		var step <-chan struct{}
		if rank.scanned < idx.count {
			step = readySearch
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-l.stale:
			return l.reason
		case q, ok := <-live.queries:
			if !ok {
				return nil
			}
			if len(q) > api.MaxSearchQueryBytes {
				return api.Fail("INVALID_ARGUMENT", i18n.Wire("search.limit"))
			}
			live.query = q
			rank.reset(pattern())
			if live.onDemand && len(rank.pattern) == 0 {
				return errEmptySearch
			}
			shown = false
			last = time.Time{}
			dirty = true
		case <-changed:
			r.cache.mu.Lock()
			idx, changed = l.view, l.updated
			err := l.err
			r.cache.mu.Unlock()
			if err != nil {
				select {
				case <-l.stale:
					return l.reason
				default:
				}
				if refreshing || err != errTreeScan && err != errSearchLimit && err != errTreeLost {
					return err
				}
				if err == errTreeLost {
					if e := live.emit(api.SearchUpdate{Query: live.query, Partial: i18n.Wire("search.checking")}); e != nil {
						return e
					}
				}
				if e := r.validate(ctx, key); e != nil {
					return e
				}
				partial = err.Error()
			}
			dirty = true
		case <-check.C:
			if changed == nil || l.crossed.Load() && !checking {
				if changed != nil && live.singleSlot(key.route) {
					// Defer verification while the scan owns the only reverse slot.
					checking = true
					if err := live.emit(api.SearchUpdate{Query: live.query, Partial: i18n.Wire("search.checking")}); err != nil {
						return err
					}
				} else if err := r.validate(ctx, key); err != nil {
					return err
				}
			}
		case <-step:
		case <-tick.C:
		}
		if rank.scanned < idx.count {
			rank.advance(&idx, min(idx.count, rank.scanned+chunkSize))
			dirty = true
		}
		complete := changed == nil && rank.scanned == idx.count
		if !complete && (checking || refreshing) {
			continue
		}
		if complete && refreshing && !l.crossed.Load() {
			if err := r.validate(ctx, key); err != nil {
				return err
			}
		}
		if dirty && (complete || !shown && rank.total > 0 || time.Since(last) >= 90*time.Millisecond) {
			select {
			case <-l.stale:
				return l.reason
			default:
			}
			page := api.FolderPage{Route: key.route}
			spans := rank.page(&page, true)
			if err := live.emit(api.SearchUpdate{Query: live.query, Scanned: rank.scanned, Total: rank.total, Done: complete, Partial: partial, Page: page, Spans: spans}); err != nil {
				return err
			}
			if complete {
				refreshing, checking = false, false
			}
			last = time.Now()
			shown = rank.total > 0
			dirty = false
		}
	}
}

var readySearch = func() <-chan struct{} { c := make(chan struct{}); close(c); return c }()

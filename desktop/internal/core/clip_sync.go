package core

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"net"
	"sync"
	"time"

	cs "flitkin/internal/clipsync"
	"flitkin/internal/diag"
	"flitkin/internal/files"
	"flitkin/internal/i18n"
)

type clipHub struct {
	sync.Mutex
	ctx                 context.Context
	changed             chan struct{}
	grants              map[string]cs.Grant
	links               map[string]*clipLink
	epoch, seq, version uint64
	slot                cs.Slot
	audience            map[string]bool
	applied             cs.Meta
	ledger              cs.Ledger
	waiting             map[string]cs.Candidate
	round               *time.Timer
	pending             map[string]clipNotice
	generation          uint64
	watchCancel         context.CancelFunc
	now                 func() int64
	watchClip           func(context.Context, byte, func(clipEvent))
	read                func(context.Context) clipEvent
	write               func(context.Context, byte, []byte, uint64) error
}
type clipNotice struct {
	cs.Candidate
	token        string
	displayUntil int64
	shared       *cs.Candidate
}
type clipLink struct {
	pin         string
	conn        net.Conn
	tail        bool
	out         chan cs.Frame
	done        chan struct{}
	remote      cs.Grant
	sleeping    bool
	activeUntil int64
	remoteEpoch uint64
	directed    cs.Slot
	request     uint64
	version     uint64
	pulling     bool
	expected    cs.Meta
	fetchBorn   int64
	result      chan error
}

var (
	errClipMissing      = i18n.Error("sync.missing")
	errClipDisconnected = i18n.Error("sync.disconnected")
	errClipExpired      = i18n.Error("sync.expired")
)

func newClipHub(ctx context.Context) *clipHub {
	var b [8]byte
	rand.Read(b[:])
	h := &clipHub{ctx: ctx, changed: make(chan struct{}, 1), grants: make(map[string]cs.Grant), links: make(map[string]*clipLink), epoch: binary.BigEndian.Uint64(b[:]) | 1, waiting: make(map[string]cs.Candidate), pending: make(map[string]clipNotice), now: clipClock}
	h.read = readClip
	h.initClipboard()
	return h
}

func (h *clipHub) signal() {
	select {
	case h.changed <- struct{}{}:
	default:
	}
}

func (h *clipHub) routeChanged(c *controller) {
	if h != nil && !c.phone.isInviter() && cs.Grant(c.phone.ClipSync).Enabled() {
		h.signal()
	}
}

func (h *clipHub) configure(pin string, grant cs.Grant, reset bool) {
	if h == nil {
		return
	}
	h.Lock()
	defer h.Unlock()
	h.signal()
	old := h.grants[pin]
	if old == grant && !reset {
		return
	}
	delete(h.pending, pin)
	delete(h.waiting, pin)
	if reset || !grant.Shares(h.slot.Format) || !old.Shares(h.slot.Format) {
		delete(h.audience, pin)
	}
	if len(h.audience) == 0 {
		h.slot = cs.Slot{}
	}
	if grant.Enabled() {
		h.grants[pin] = grant
	} else {
		delete(h.grants, pin)
	}
	if l := h.links[pin]; l != nil {
		l.directed = cs.Slot{}
		l.finish(i18n.Error("sync.permissionsChanged"))
		if reset || !grant.Enabled() {
			delete(h.links, pin)
			go l.conn.Close()
		} else {
			h.state(l)
		}
	}
	if !grant.Enabled() {
		delete(h.ledger.Seen, pin)
	}
	if old&3 != grant&3 || (old&15 == 0) != (grant&15 == 0) || reset && grant.Capture() {
		h.watch()
	}
}

type clipEvent struct {
	version  uint64
	format   byte
	body     []byte
	baseline bool
}

func (h *clipHub) watch() {
	h.generation++
	if h.watchCancel != nil {
		h.watchCancel()
		h.watchCancel = nil
	}
	h.version = 0
	var combined cs.Grant
	for _, g := range h.grants {
		combined |= g
	}
	if combined&15 == 0 {
		return
	}
	capture := byte(combined) & 3
	ctx, cancel := context.WithCancel(h.ctx)
	h.watchCancel = cancel
	gen := h.generation
	go func() {
		defer diag.CatchWorker("clipboard")
		for ctx.Err() == nil {
			var observed int64
			h.watchClip(ctx, capture, func(ev clipEvent) {
				h.Lock()
				defer h.Unlock()
				if ctx.Err() != nil || gen != h.generation {
					return
				}
				now := h.now()
				h.version = ev.version
				if ev.baseline {
					return
				}
				if ev.format == 0 {
					observed = now
					h.ledger.Observe(now)
					clear(h.waiting)
					return
				}
				if observed != 0 && now-observed < cs.Retention {
					h.publish(ev.format, ev.body, observed)
				}
			})
			select {
			case <-ctx.Done():
				return
			case <-time.After(5 * time.Second):
			}
		}
	}()
}

func (h *clipHub) screen(pin string, sleeping bool) {
	h.setScreen(pin, false, sleeping)
}

func (h *clipHub) screenTail(pin string, sleeping bool) {
	h.setScreen(pin, true, sleeping)
}

func (h *clipHub) setScreen(pin string, tail, sleeping bool) {
	if h == nil {
		return
	}
	h.Lock()
	defer h.Unlock()
	if l := h.links[pin]; l != nil && l.tail == tail {
		l.sleeping = sleeping
		if sleeping {
			l.activeUntil = 0
		}
	}
}

func (h *clipHub) publish(kind byte, body []byte, now int64) {
	if !cs.Content(kind, body) {
		return
	}
	h.seq++
	h.slot = cs.NewSlot(cs.Key{Epoch: h.epoch, Seq: h.seq}, kind, now, body)
	h.audience = make(map[string]bool)
	for pin, g := range h.grants {
		if !g.Shares(kind) {
			continue
		}
		h.audience[pin] = true
		if l := h.links[pin]; l != nil && !l.sleeping && h.now() < l.activeUntil && l.remote.Reads(kind) {
			l.send(h.slot.Offer(cs.Notify, 0, now, l.remote&cs.Auto != 0))
		}
	}
	h.expire(h.slot, nil)
}
func (h *clipHub) expire(slot cs.Slot, l *clipLink) {
	key := slot.Key
	time.AfterFunc(time.Duration(slot.Lifetime()-(h.now()-slot.Born))*time.Millisecond, func() {
		h.Lock()
		defer h.Unlock()
		if l == nil {
			if h.slot.Key == key {
				h.slot = cs.Slot{}
			}
		} else if l.directed.Key == key {
			l.directed = cs.Slot{}
		}
	})
}
func (l *clipLink) send(f cs.Frame) {
	select {
	case l.out <- f:
	default:
		go l.conn.Close()
	}
}
func (l *clipLink) finish(err error) {
	if l.result != nil {
		l.result <- err
		l.result = nil
	}
	l.expected = cs.Meta{}
	l.fetchBorn = 0
}
func (h *clipHub) state(l *clipLink) {
	l.send(cs.Frame{Op: cs.State, Meta: cs.Meta{Format: h.grants[l.pin].Advertised() | cs.Active, Key: cs.Key{Epoch: h.epoch}}})
}
func (h *clipHub) notice(pin string) (bool, clipNotice) {
	if h == nil {
		return false, clipNotice{}
	}
	h.Lock()
	defer h.Unlock()
	l := h.links[pin]
	if l == nil {
		delete(h.pending, pin)
		return false, clipNotice{}
	}
	now := h.now()
	if n := h.pending[pin]; n.token != "" && now-n.Born >= n.Lifetime() {
		h.dismissNotice(pin)
	}
	n := h.pending[pin]
	if n.token != "" {
		// Keep snapshots stable across clock sampling jitter, but follow wall clock adjustments.
		until := time.Now().UnixMilli() + n.Lifetime() - (now - n.Born)
		if drift := until - n.displayUntil; drift >= 1000 || drift <= -1000 {
			n.displayUntil = until
			h.pending[pin] = n
		}
	}
	return !l.sleeping && now < l.activeUntil && l.remote&(cs.ReadText|cs.ReadImage) != 0, n
}

func (h *clipHub) handle(l *clipLink, f cs.Frame) bool {
	h.Lock()
	defer h.Unlock()
	pin := l.pin
	grant, now := h.grants[pin], h.now()
	if h.links[pin] != l || !grant.Enabled() {
		return false
	}
	if f.Op == cs.State {
		if f.Epoch == 0 || l.remoteEpoch != 0 && l.remoteEpoch != f.Epoch {
			return false
		}
		first := l.remoteEpoch == 0
		old := l.remote
		l.remoteEpoch = f.Epoch
		l.remote = cs.Grant(f.Format & 31)
		l.activeUntil = 0
		if f.Format&cs.Active != 0 {
			l.activeUntil = now + cs.Lease
		} else {
			delete(h.waiting, pin)
			l.finish(errClipDisconnected)
		}
		if old != l.remote {
			delete(h.pending, pin)
			delete(h.waiting, pin)
			l.finish(i18n.Error("sync.permissionsChanged"))
		}
		if (first || old != l.remote) && l.activeUntil > now && byte(l.remote)&(byte(grant)>>2)&3 != 0 {
			l.send(cs.Frame{Op: cs.Probe})
		}
		return true
	}
	if l.remoteEpoch == 0 {
		return false
	}
	if now >= l.activeUntil {
		return true
	}
	switch f.Op {
	case cs.Probe, cs.Manual, cs.Fetch:
		s := h.slot
		allowed := h.audience[pin] && grant.Shares(s.Format)
		if f.Op == cs.Fetch && f.Format&cs.Private != 0 {
			s = l.directed
			allowed = grant&cs.DirectSend != 0
		}
		if allowed && l.remote.Reads(s.Format) && s.Alive(now) && (f.Op != cs.Fetch || f.Meta == s.Meta) {
			op := cs.Reply
			if f.Op == cs.Manual {
				op = cs.Selected
			} else if f.Op == cs.Fetch {
				op = cs.Data
			}
			l.send(s.Offer(op, f.ID, now, op == cs.Reply && f.ID != 0 && l.remote&cs.Auto != 0))
		} else {
			l.send(cs.Frame{Op: cs.Miss, ID: f.ID})
		}
	case cs.Notify, cs.Reply, cs.Direct, cs.Selected:
		if f.Epoch != l.remoteEpoch || !grant.Reads(f.Format) || f.Op != cs.Direct && !l.remote.Shares(f.Format) {
			return true
		}
		c := cs.Candidate{Pin: pin, Frame: f, Born: now - f.Age}
		if f.Op == cs.Selected {
			if f.ID != l.request || l.result == nil || !l.pulling || l.expected.Seq != 0 {
				return true
			}
			h.fetch(l, c)
			return true
		}
		if f.Op == cs.Direct {
			h.prompt(c)
			l.send(cs.Frame{Op: cs.Ack, ID: f.ID})
			return true
		}
		if old, ok := h.waiting[pin]; !ok || old.Seq < c.Seq {
			h.waiting[pin] = c
		}
		if h.round == nil {
			h.round = time.AfterFunc(100*time.Millisecond, h.resolve)
		}
	case cs.Data:
		if l.result == nil || f.ID != l.request || f.Meta != l.expected || !grant.Reads(f.Format) {
			return true
		}
		if f.Format&cs.Private == 0 && !l.remote.Shares(f.Format) {
			l.finish(i18n.Error("sync.permissionsChanged"))
			return true
		}
		// The sender's age excludes time in transit. Never extend the original offer.
		until := min(l.fetchBorn, now-f.Age) + f.Lifetime()
		var err error
		switch {
		case now >= until:
			err = errClipExpired
		case l.version != h.version:
			err = i18n.Error("sync.changed")
		default:
			err = h.apply(f, l.version, until)
		}
		l.finish(err)
		if err == nil || err == errClipExpired {
			h.retireNotice(pin, f.Meta)
		}
	case cs.Ack, cs.Miss:
		if f.ID == l.request && l.result != nil {
			if f.Op == cs.Ack && !l.pulling && l.directed.Seq == f.ID && l.expected.Seq == 0 {
				l.finish(nil)
			} else if f.Op == cs.Miss {
				if l.expected.Seq != 0 {
					h.retireNotice(pin, l.expected)
				}
				l.finish(i18n.Error("sync.noCopy"))
			}
		}
	}
	return true
}
func (h *clipHub) prompt(c cs.Candidate) {
	c.Body = nil
	n := h.pending[c.Pin]
	// Keep only the latest shared metadata behind a directed offer.
	if c.Format&cs.Private == 0 && n.Format&cs.Private != 0 {
		n.shared = &c
	} else {
		if c.Format&cs.Private != 0 && n.Format&cs.Private == 0 && n.Seq != 0 {
			shared := n.Candidate
			n.shared = &shared
		}
		n.Candidate, n.token, n.displayUntil = c, rand.Text(), 0
	}
	h.pending[c.Pin] = n
}
func (h *clipHub) dismissNotice(pin string) {
	shared := h.pending[pin].shared
	delete(h.pending, pin)
	if shared == nil || h.now()-shared.Born >= shared.Lifetime() {
		return
	}
	l := h.links[pin]
	if l != nil && l.remoteEpoch == shared.Epoch && l.remote.Shares(shared.Format) && h.grants[pin].Reads(shared.Format) {
		h.prompt(*shared)
	}
}
func (h *clipHub) retireNotice(pin string, resolved cs.Meta) {
	n := h.pending[pin]
	obsolete := func(m cs.Meta) bool {
		return m == resolved || (m.Format|resolved.Format)&cs.Private == 0 && m.Epoch == resolved.Epoch && m.Seq < resolved.Seq
	}
	if obsolete(n.Meta) {
		h.dismissNotice(pin)
	} else if n.shared != nil && obsolete(n.shared.Meta) {
		n.shared = nil
		h.pending[pin] = n
	}
}
func (h *clipHub) chooseWaiting() (cs.Candidate, bool) {
	items := make([]cs.Candidate, 0, len(h.waiting))
	for _, c := range h.waiting {
		items = append(items, c)
	}
	clear(h.waiting)
	return h.ledger.Choose(items, h.now(), false)
}
func (h *clipHub) resolve() {
	h.Lock()
	defer h.Unlock()
	h.round = nil
	c, ok := h.chooseWaiting()
	if !ok {
		return
	}
	// Automatic writes would invalidate the clipboard version captured at confirmation.
	for _, l := range h.links {
		if l.expected.Format&cs.Private != 0 {
			h.prompt(c)
			return
		}
	}
	if c.Op != cs.Notify || h.grants[c.Pin]&cs.Auto == 0 || h.version == 0 || len(c.Body) == 0 || h.apply(c.Frame, h.version, c.Born+cs.Automatic) != nil {
		h.prompt(c)
	} else {
		h.retireNotice(c.Pin, c.Meta)
	}
}
func (h *clipHub) apply(f cs.Frame, expected uint64, until int64) error {
	body := f.Body
	if f.Format&cs.Image != 0 {
		var err error
		body, err = files.ClipboardPNG(body, nil)
		if err != nil {
			return err
		}
	}
	remaining := until - h.now()
	if remaining <= 0 {
		return errClipExpired
	}
	ctx, cancel := context.WithTimeout(h.ctx, min(3*time.Second, time.Duration(remaining)*time.Millisecond))
	defer cancel()
	if err := h.write(ctx, f.Format&3, body, expected); err != nil {
		if h.now() >= until {
			return errClipExpired
		}
		return i18n.Error("sync.writeFailed")
	}
	h.applied = f.Meta
	h.version = 0
	// Preserve offers still in the selection window without overwriting the confirmed copy.
	if f.Format&cs.Private != 0 && len(h.waiting) != 0 {
		if c, ok := h.chooseWaiting(); ok {
			h.prompt(c)
		}
	} else {
		clear(h.waiting)
	}
	h.ledger.Observe(h.now())
	return nil
}
func (h *clipHub) fetch(l *clipLink, c cs.Candidate) {
	l.expected = c.Meta
	l.fetchBorn = c.Born
	l.send(cs.Frame{Op: cs.Fetch, Meta: c.Meta, ID: l.request})
}

func (h *clipHub) actionLink(pin, action string) (*clipLink, error) {
	if action == "push" && h.grants[pin]&cs.DirectSend == 0 {
		return nil, i18n.Error("sync.allowDirect")
	}
	l := h.links[pin]
	if l == nil || l.sleeping || l.remoteEpoch == 0 || h.now() >= l.activeUntil {
		return nil, errClipDisconnected
	}
	if action == "push" && !l.remote.Reads(cs.Text|cs.Image) {
		return nil, i18n.Error("sync.noReceiver")
	}
	if l.result != nil {
		return nil, errClipMissing
	}
	return l, nil
}

func (e *Engine) ClipAction(pin, action, token string) error {
	h := e.clip
	if h == nil {
		return errClipMissing
	}
	if action == "dismiss" {
		h.Lock()
		defer h.Unlock()
		n := h.pending[pin]
		if token == "" || n.token != token {
			return errClipExpired
		}
		// Dismiss locally even if the sender has gone to sleep.
		if l := h.links[pin]; l != nil && l.expected == n.Meta {
			l.finish(errClipExpired)
		}
		h.dismissNotice(pin)
		if h.now()-n.Born >= n.Lifetime() {
			return errClipExpired
		}
		return nil
	}
	var ev clipEvent
	if action == "push" {
		h.Lock()
		_, err := h.actionLink(pin, action)
		h.Unlock()
		if err != nil {
			return err
		}
		ctx, cancel := context.WithTimeout(h.ctx, 3*time.Second)
		defer cancel()
		ev = h.read(ctx)
		if len(ev.body) > cs.Limit {
			return i18n.Error("sync.tooLarge")
		}
		if !cs.Content(ev.format, ev.body) {
			return i18n.Error("sync.unreadable")
		}
	}
	h.Lock()
	l, err := h.actionLink(pin, action)
	if err != nil {
		h.Unlock()
		return err
	}
	if action == "push" && !l.remote.Reads(ev.format) {
		h.Unlock()
		if ev.format == cs.Image {
			return i18n.Error("sync.receiveImage")
		}
		return i18n.Error("sync.receiveText")
	}
	// Directed offers are independent of background sharing.
	if action == "pull" && token == "" && !h.grants[pin].Reads(byte(l.remote)) {
		h.Unlock()
		return i18n.Error("sync.noShare")
	}
	now := h.now()
	h.seq++
	id := h.seq
	result := make(chan error, 1)
	l.request, l.result, l.version = id, result, h.version
	l.pulling = action == "pull"
	switch action {
	case "push":
		l.directed = cs.NewSlot(cs.Key{Epoch: h.epoch, Seq: id}, ev.format|cs.Private, now, ev.body)
		h.expire(l.directed, l)
		l.send(l.directed.Offer(cs.Direct, id, now, false))
	case "pull":
		if token != "" {
			n := h.pending[pin]
			if n.token != token || now-n.Born >= n.Lifetime() {
				if n.token == token {
					h.dismissNotice(pin)
				}
				l.finish(errClipExpired)
			} else {
				h.fetch(l, n.Candidate)
			}
		} else {
			l.send(cs.Frame{Op: cs.Manual, ID: id})
		}
	default:
		l.finish(errClipMissing)
	}
	h.Unlock()
	select {
	case err := <-result:
		return err
	case <-time.After(9 * time.Second):
	case <-h.ctx.Done():
	}
	h.Lock()
	if l.result == result {
		l.finish(i18n.Error("sync.timeout"))
	}
	h.Unlock()
	return <-result
}

func (e *Engine) SetClipSync(pin string, field int, allow bool) error {
	if e.clip == nil || field < 0 || field > 5 {
		return errUnknown
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	ctrl := e.phones[pin]
	if ctrl == nil {
		return errUnknown
	}
	e.d.pairs.Lock()
	defer e.d.pairs.Unlock()
	p, err := e.d.readPair(pin)
	if err != nil || p.Expires != 0 {
		return errUnknown
	}
	p.ClipSync &^= 1 << field
	if allow {
		p.ClipSync |= 1 << field
	}
	if err = e.d.save(p); err != nil {
		return err
	}
	ctrl.phone.ClipSync = p.ClipSync
	e.clip.configure(pin, cs.Grant(p.ClipSync), false)
	return nil
}

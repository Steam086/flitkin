package core

import (
	"context"
	"encoding/json"
	"io"
	"net/netip"
	"os/exec"
	"time"

	"flitkin/internal/diag"
)

type tailAvailability byte

const (
	tailUnknown tailAvailability = iota
	tailAwaitingStatus
	tailOffline
	tailOnline
)

// Only scheduling hints cross from the local IPN stream into a controller.
type tailEvent struct {
	InitialStatus *struct {
		Peer map[string]struct {
			NodeID       int64
			TailscaleIPs []netip.Addr
			Online       *bool
		}
	}
	PeersChanged []struct {
		ID        int64
		Addresses []netip.Prefix
		Online    *bool
	}
	PeerChangedPatch []struct {
		NodeID int64
		Online *bool
	}
	PeersRemoved []int64
	Suspended    bool
	ErrMessage   *string
}

func streamTailEvents(ctx context.Context, events chan<- tailEvent) {
	watchTailCommand(ctx, tailscaleCLI(), events)
}

func watchTailCommand(parent context.Context, path string, events chan<- tailEvent) {
	report := func(reason string, err error) {
		if parent.Err() == nil {
			diag.Note(diag.TailListen, err, diag.Detail{Stage: "ipn_watch", Reason: reason})
		}
	}
	if path == "" {
		report("cli_missing", exec.ErrNotFound)
		return
	}
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, "debug", "watch-ipn", "--initial-status", "--peer-changes", "--peer-patches")
	cmd.SysProcAttr = tailWatchAttrs
	cmd.WaitDelay = time.Second
	out, err := cmd.StdoutPipe()
	if err != nil {
		report("helper_pipe", err)
		return
	}
	if err = cmd.Start(); err != nil {
		report("helper_start", err)
		return
	}
	timer := time.AfterFunc(5*time.Second, cancel)
	stopRead := context.AfterFunc(ctx, func() { out.Close() })
	reason := "cancelled"
	defer func() {
		timer.Stop()
		stopRead()
		if ctx.Err() != nil {
			reason = "timeout"
		}
		if reason == "helper_exit" {
			// EOF may precede process exit. Bound the wait without losing the exit status.
			defer time.AfterFunc(time.Second, cancel).Stop()
		} else {
			cancel()
		}
		report(reason, cmd.Wait())
	}()
	reason = readTailEvents(ctx, out, func(event tailEvent) {
		timer.Stop()
		select {
		case events <- event:
		case <-ctx.Done():
		}
	})
}

func readTailEvents(ctx context.Context, r io.Reader, emit func(tailEvent)) string {
	input := &io.LimitedReader{R: r}
	dec := json.NewDecoder(input)
	for first := true; ctx.Err() == nil; first = false {
		// Bound each multi-line notification without limiting the life of the stream.
		input.N = maxStatusOutput
		var event tailEvent
		start := dec.InputOffset()
		err := dec.Decode(&event)
		switch {
		case dec.InputOffset()-start > maxStatusOutput || err != nil && input.N == 0:
			return "frame_limit"
		case err == io.EOF:
			return "helper_exit"
		case err != nil:
			return "invalid_status"
		case event.Suspended:
			return "suspended"
		case event.ErrMessage != nil:
			return "watch_error"
		case first && event.InitialStatus == nil:
			return "missing_status"
		}
		emit(event)
	}
	return "cancelled"
}

type tailPeerIndex struct {
	addresses map[int64][]netip.Addr
	status    map[netip.Addr]tailPeerStatus
}

type tailPeerStatus struct {
	id           int64
	availability tailAvailability
}

func (m *tailPeerIndex) replace(id int64, ips []netip.Addr, online *bool) {
	if id == 0 {
		return
	}
	m.remove(id)
	m.addresses[id] = ips
	for _, ip := range ips {
		m.status[ip] = tailPeerStatus{id: id}
	}
	m.set(id, online)
}

func (m *tailPeerIndex) remove(id int64) {
	for _, ip := range m.addresses[id] {
		if m.status[ip].id == id {
			delete(m.status, ip)
		}
	}
	delete(m.addresses, id)
}

func (m *tailPeerIndex) set(id int64, online *bool) {
	if online == nil {
		return
	}
	status := tailOffline
	if *online {
		status = tailOnline
	}
	for _, ip := range m.addresses[id] {
		if m.status[ip].id == id {
			m.status[ip] = tailPeerStatus{id, status}
		}
	}
}

func (m *tailPeerIndex) apply(n tailEvent) {
	if n.InitialStatus != nil {
		m.addresses = make(map[int64][]netip.Addr)
		m.status = make(map[netip.Addr]tailPeerStatus)
		for _, peer := range n.InitialStatus.Peer {
			m.replace(peer.NodeID, peer.TailscaleIPs, peer.Online)
		}
	}
	for _, id := range n.PeersRemoved {
		m.remove(id)
	}
	for _, p := range n.PeersChanged {
		var ips []netip.Addr
		for _, prefix := range p.Addresses {
			if prefix.IsSingleIP() {
				ips = append(ips, prefix.Addr())
			}
		}
		m.replace(p.ID, ips, p.Online)
	}
	for _, p := range n.PeerChangedPatch {
		m.set(p.NodeID, p.Online)
	}
}

type tailWake byte

const (
	tailRetry tailWake = 1 << iota
	tailSyncAddress
	tailManual
)

// Under Engine.mu, coalesce requests without losing a manual override.
func (c *controller) wakeTail(reason tailWake) {
	if reason&tailManual != 0 {
		c.matchAfter = time.Time{}
	}
	c.pendingTail |= reason
	select {
	case c.refreshTail <- struct{}{}:
	default:
	}
}

func (e *Engine) wakeComputerTails() {
	for _, c := range e.phones {
		if c.refreshTail == nil {
			continue
		}
		if c.state.TailPeer == "" {
			c.matchAfter = time.Time{}
			c.wakeTail(tailRetry)
		} else if !c.state.Online && c.phone.Policy == "auto" {
			c.lastTailHint = time.Time{}
			select {
			case c.refreshLAN <- struct{}{}:
			default:
			}
		}
	}
}

func (e *Engine) signalTailWatch() {
	select {
	case e.tailWatchChanged <- struct{}{}:
	default:
	}
}

func (e *Engine) updateTailPeers(index tailPeerIndex, pending bool) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	needed := false
	for _, c := range e.phones {
		if c.refreshTail == nil || c.phone.TailIP == "" || c.ctx.Err() != nil {
			continue
		}
		needed = true
		if pending {
			continue
		}
		ip, _ := netip.ParseAddr(c.phone.TailIP)
		old, next := c.tailStatus, index.status[ip].availability
		c.tailStatus = next
		if c.state.TailPeer == "" && old != next && (next == tailOnline ||
			next == tailUnknown && (old == tailAwaitingStatus || old == tailOffline)) {
			c.wakeTail(tailRetry)
		}
	}
	return needed
}

func (e *Engine) watchTailPeers(stream func(context.Context, chan<- tailEvent)) {
	defer diag.Catch()
	var index tailPeerIndex
	var events chan tailEvent
	var cancel context.CancelFunc
	var retry <-chan time.Time
	var delay time.Duration
	var started time.Time
	stop := func() {
		if events != nil {
			cancel()
			for range events {
			}
			events = nil
		}
		index = tailPeerIndex{}
	}
	defer stop()
	for {
		select {
		case <-e.ctx.Done():
			return
		case <-e.tailWatchChanged:
		case <-retry:
			retry = nil
		case event, ok := <-events:
			if ok {
				index.apply(event)
			} else {
				stop()
				if time.Since(started) >= time.Minute {
					delay = 0
				}
				delay = min(max(5*time.Second, delay*2), 5*time.Minute)
				retry = time.After(delay)
			}
		}
		if !e.updateTailPeers(index, index.status == nil && retry == nil) {
			stop()
			delay, retry = 0, nil
		} else if events == nil && retry == nil {
			started = time.Now()
			ctx, stopWatch := context.WithCancel(e.ctx)
			cancel = stopWatch
			events = make(chan tailEvent)
			go func(out chan tailEvent) {
				defer close(out)
				defer stopWatch()
				defer diag.Catch()
				stream(ctx, out)
			}(events)
		}
	}
}

func (s tailAvailability) retryDelay(delay time.Duration) time.Duration {
	switch s {
	case tailAwaitingStatus:
		return max(delay, 500*time.Millisecond)
	case tailOffline:
		return 5 * time.Minute
	}
	return delay
}

// An offline update may arrive during backoff. Recheck it before dialing, but
// never let a missing notification block a verified connection indefinitely.
func (e *Engine) waitTailRetry(ctx context.Context, c *controller, delay time.Duration) bool {
	start := time.Now()
	for ctx.Err() == nil {
		e.mu.Lock()
		wake, p, status := c.pendingTail, c.phone, c.tailStatus
		c.pendingTail = 0
		e.mu.Unlock()
		// LAN authentication can reveal a new address while the old one is offline.
		if wake&tailSyncAddress != 0 {
			if e.syncComputerAddress(c, p) != p.TailIP {
				return true
			}
			e.mu.Lock()
			status = c.tailStatus
			e.mu.Unlock()
		}
		if wake&tailManual != 0 || wake&tailRetry != 0 && status != tailOffline && status != tailAwaitingStatus {
			return true
		}
		remaining := status.retryDelay(delay) - time.Since(start)
		if remaining <= 0 {
			return false
		}
		select {
		case <-ctx.Done():
			return false
		case <-c.refreshTail:
		case <-time.After(remaining):
		}
	}
	return false
}

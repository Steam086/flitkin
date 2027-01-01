package core

import (
	"context"
	"errors"
	"net"
	"slices"
	"strings"
	"sync"
	"time"

	"flitkin/internal/api"
	"flitkin/internal/diag"
	"flitkin/internal/i18n"
)

func (e *Engine) tailRouteIssue(c *controller, state api.Presence, available bool) string {
	p := c.phone
	if p.Policy == "" || p.Expires != 0 || state.TailPeer != "" {
		return ""
	}
	if c.tailIssue == i18n.Wire("tail.identityMismatch") || c.tailIssue == i18n.Wire("tail.keyExpired") {
		return c.tailIssue
	}
	if !available {
		return i18n.Wire("route.enableTail")
	}
	if p.isInviter() || !p.isComputer() {
		if len(e.tailIPs) == 0 {
			return i18n.Wire("address.waitTail")
		}
		if p.isInviter() {
			return i18n.Wire("tail.enableOther")
		}
		if state.LastTest != nil || state.HintSent {
			return ""
		}
		return i18n.Wire("tail.setupPhone")
	}
	if c.tailStatus == tailOffline {
		return i18n.Wire("tail.nodeOffline")
	}
	if c.tailIssue != "" {
		return c.tailIssue
	}
	if p.TailIP == "" {
		return i18n.Wire("tail.sync")
	}
	return ""
}

// Called under Engine.mu. Discovery cannot block LAN recovery or an ordinary retry.
func (e *Engine) retryTailMatch(c *controller, p device, err error) {
	if c.ctx.Err() != nil || c.phone.TailIP != p.TailIP || !p.isComputer() || p.isInviter() || p.Policy == "" || p.Expires != 0 {
		return
	}
	if errors.Is(err, errUnknown) {
		c.tailIssue = i18n.Wire("tail.identityMismatch")
		return
	}
	if c.tailIssue == "" && p.TailIP != "" {
		c.tailIssue = i18n.Wire("tail.verify")
	}
	if e.tailPair == nil || c.matchingTail || time.Now().Before(c.matchAfter) {
		return
	}
	if e.tailMatches == nil {
		e.tailMatches = make(chan struct{}, 1)
	}
	c.matchingTail = true
	c.matchAfter = time.Now().Add(5 * time.Minute)
	if p.TailIP == "" {
		c.matchAfter = time.Now().Add(time.Minute)
	}
	e.wg.Go(func() {
		defer diag.Catch()
		select {
		case e.tailMatches <- struct{}{}:
			defer func() { <-e.tailMatches }()
		case <-c.ctx.Done():
			return
		}
		e.mu.Lock()
		current := c.ctx.Err() == nil && c.phone.TailIP == p.TailIP && c.state.TailPeer == ""
		e.mu.Unlock()
		var issue string
		if current {
			issue = e.matchComputerTail(c, p)
		}
		e.mu.Lock()
		defer e.mu.Unlock()
		c.matchingTail = false
		if c.ctx.Err() == nil && c.phone.TailIP == p.TailIP && c.state.TailPeer == "" && issue != "" {
			c.tailIssue = issue
		}
	})
}

func (p tailStatusNode) keyExpired() bool {
	return p.Expired || !p.KeyExpiry.IsZero() && !time.Now().Before(p.KeyExpiry)
}

// Only use candidates from the local tailnet inventory. A node name or an IP
// is not identity: every candidate must pass the original pinned data probe.
func (e *Engine) matchComputerTail(c *controller, p device) string {
	ctx, cancel := context.WithTimeout(c.ctx, 15*time.Second)
	defer cancel()
	h := e.tailPair
	local := h.localAddresses(nil)
	if len(local) == 0 {
		return i18n.Wire("route.enableTail")
	}
	if p.TailHint != "" {
		if err := e.probeTailTarget(ctx, p, p.TailHint); err == nil {
			if e.saveComputerAddress(c, p.TailIP, p.TailHint, true) != nil {
				return i18n.Wire("tail.save")
			}
			return ""
		} else if errors.Is(err, errUnknown) {
			return i18n.Wire("tail.identityMismatch")
		}
	}
	st, err := h.queryStatus(ctx)
	if err != nil {
		if p.TailIP != "" {
			return i18n.Wire("tail.verify")
		}
		return i18n.Wire("tail.sync")
	}
	if st.Self.keyExpired() {
		return i18n.Wire("tail.keyExpired")
	}
	if !st.isRunning() {
		return i18n.Wire("route.enableTail")
	}
	var oldHost, issue string
	if saved := net.ParseIP(p.TailIP); saved != nil {
		for _, node := range st.Peer {
			if !slices.ContainsFunc(node.TailscaleIPs, saved.Equal) {
				continue
			}
			if node.keyExpired() {
				return i18n.Wire("tail.keyExpired")
			}
			if node.Online {
				return i18n.Wire("tail.verify")
			}
			// Re-registering a server can leave the old address listed offline.
			// Restrict retries to matching names rather than probing unrelated nodes.
			oldHost, issue = clean(node.HostName), i18n.Wire("tail.nodeOffline")
			break
		}
	}
	peers, _, _ := st.candidatePeers()
	var preferred, others []string
	for _, peer := range peers {
		named := strings.EqualFold(peer.Name, p.Name) || strings.EqualFold(peer.HostName, p.Name) || oldHost != "" && strings.EqualFold(peer.HostName, oldHost)
		if issue != "" && !named {
			continue
		}
		for _, ip := range peer.IPs {
			if len(preferred)+len(others) >= 2*maxAutoProbePeers {
				break
			}
			if ip == p.TailHint || ip == p.TailIP || slices.Contains(local, ip) || matchingFamilyIP(local, net.ParseIP(ip)) == nil || slices.Contains(preferred, ip) || slices.Contains(others, ip) {
				continue
			}
			if named {
				preferred = append(preferred, ip)
			} else {
				others = append(others, ip)
			}
		}
	}
	candidates := append(preferred, others...)
	if len(candidates) == 0 && issue == "" {
		return i18n.Wire("tail.sync")
	}
	if ip := e.findTailAddress(ctx, p, candidates); ip != "" && ctx.Err() == nil {
		if e.saveComputerAddress(c, p.TailIP, ip, true) != nil {
			return i18n.Wire("tail.save")
		}
		return ""
	}
	if issue != "" {
		return issue
	}
	return i18n.Wire("tail.notMatched")
}

func (e *Engine) probeTailTarget(ctx context.Context, p device, ip string) error {
	p.TailIP = ip
	_, err := e.d.testLink(ctx, p, true)
	return err
}

func (e *Engine) findTailAddress(parent context.Context, p device, ips []string) string {
	ctx, cancel := context.WithCancel(parent)
	var wg sync.WaitGroup
	defer cancel()
	jobs := make(chan string, len(ips))
	for _, ip := range ips {
		jobs <- ip
	}
	close(jobs)
	success := make(chan string, 1)
	for range min(len(ips), tailProbeConcurrency) {
		wg.Go(func() {
			defer diag.Catch()
			for ip := range jobs {
				if ctx.Err() != nil {
					return
				}
				probe, stop := context.WithTimeout(ctx, tailProbeTimeout)
				err := e.probeTailTarget(probe, p, ip)
				ok := err == nil && probe.Err() == nil
				stop()
				if ok {
					select {
					case success <- ip:
						cancel()
					default:
					}
					return
				}
			}
		})
	}
	wg.Wait()
	select {
	case ip := <-success:
		return ip
	default:
		return ""
	}
}

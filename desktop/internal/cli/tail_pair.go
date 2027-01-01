package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"

	"flitkin/internal/api"
	"flitkin/internal/diag"
	"flitkin/internal/i18n"
	"github.com/skip2/go-qrcode"
)

func (c *command) tailHints() bool {
	return c.tty && c.state.IPCVersion == 1 && slices.Contains(c.state.Capabilities, api.TailAuto)
}

func (c *command) printTailSetup(d api.Device) {
	state := c.state.States[d.Pin]
	switch {
	case d.Expires != 0:
		fmt.Fprintln(c.log, i18n.Text("route.temporary"))
	case d.Policy == "":
		fmt.Fprintln(c.log, i18n.Text("cliTail.auto", d.Pin))
	case state.TailIssue != "":
		fmt.Fprintln(c.log, i18n.Display(state.TailIssue))
		if d.Manual && !d.Inviter && (state.TailIssue == i18n.Wire("tail.notMatched") || state.TailIssue == i18n.Wire("tail.sync")) {
			fmt.Fprintln(c.log, i18n.Text("cliTail.manual", d.Pin))
		}
	case !c.state.TailAvailable:
		fmt.Fprintln(c.log, i18n.Text("tail.missing"))
	case d.Manual && state.TailPeer == "":
		fmt.Fprintln(c.log, i18n.Text("diagnostics.tailHelp"))
	}
	if !d.Manual && d.Expires == 0 {
		fmt.Fprintln(c.log, i18n.Text("cliTail.mobile"))
	}
}

func (c *command) tailPairService() (api.TailPairService, error) {
	if err := c.require(api.TailPair); err != nil {
		return nil, err
	}
	svc, ok := c.Service.(api.TailPairService)
	if !ok {
		return nil, api.Fail("UNSUPPORTED_CAPABILITY", i18n.Text("cli.upgrade"))
	}
	return svc, nil
}

func formatTailCode(code string) string {
	if len(code) == 6 {
		return code[:3] + " " + code[3:]
	}
	return code
}

func (c *command) printTailRequest(req api.TailPairRequest) {
	peer := req.Name
	if req.PeerNode != "" && !strings.EqualFold(req.PeerNode, req.Name) {
		peer = fmt.Sprintf("%s (%s)", req.PeerNode, req.Name)
	} else if req.PeerNode != "" {
		peer = req.PeerNode
	}
	fmt.Fprintln(c.log, i18n.Text("cli.tailRequest", peer, req.PeerIP, req.PinPrefix))
	if req.PeerDNS != "" {
		fmt.Fprintln(c.log, i18n.Text("cli.tailDNS", req.PeerDNS))
	}
	if req.PeerUser != "" && !req.SameUser {
		fmt.Fprintln(c.log, i18n.Text("cli.tailExternalUser", req.PeerUser))
	} else if req.Tagged {
		fmt.Fprintln(c.log, i18n.Text("cli.tailTaggedNode"))
	}
	fmt.Fprintln(c.log, i18n.Text("cli.tailTrustNotice"))
}

func (c *command) askLine(ctx context.Context, prompt string) string {
	if !c.tty {
		return ""
	}
	fmt.Fprint(c.log, prompt)
	line := make(chan string, 1)
	go func() {
		defer diag.Catch()
		var buf [1]byte
		var out strings.Builder
		for out.Len() < 256 {
			n, err := c.in.Read(buf[:])
			if n > 0 {
				if buf[0] == '\n' {
					break
				}
				if buf[0] != '\r' {
					out.WriteByte(buf[0])
				}
			}
			if err != nil {
				if !errors.Is(err, io.EOF) {
					out.Reset()
				}
				break
			}
		}
		line <- strings.TrimSpace(out.String())
	}()
	select {
	case <-ctx.Done():
		return ""
	case s := <-line:
		return s
	}
}

func (c *command) confirmTailPair(ctx context.Context, req api.TailPairRequest) bool {
	if !c.tty || len(req.Code) != 6 || !time.Now().Before(req.Until) {
		return false
	}
	ctx, cancel := context.WithDeadline(ctx, req.Until)
	defer cancel()
	c.printTailRequest(req)
	prompt := i18n.Text("cli.tailVerify", formatTailCode(req.Code), req.Until.Local().Format(i18n.Text("date.clock")))
	got := strings.ReplaceAll(c.askLine(ctx, prompt), " ", "")
	return got == req.Code && ctx.Err() == nil
}

func (c *command) printTailInvite(info api.TailscaleDiscovery) {
	addr := strings.Join(info.SelfIPs, ", ")
	if info.SelfName != "" {
		addr = info.SelfName + " (" + addr + ")"
	}
	fmt.Fprintln(c.log, i18n.Text("cli.tailListening", addr, info.DiscoverableUntil.Local().Format(i18n.Text("date.clock"))))
	if info.AlwaysDiscoverable {
		fmt.Fprintln(c.log, i18n.Text("cliTail.always"))
	} else if c.tailHints() {
		fmt.Fprintln(c.log, i18n.Text("cliTail.timing"))
	}
	var target string
	for _, ip := range info.SelfIPs {
		if a, err := netip.ParseAddr(ip); err == nil {
			target = ip
			if a.Is4() {
				break
			}
		}
	}
	if target != "" {
		fmt.Fprintln(c.log, i18n.Text("cliTail.join", target))
	}
	if !c.has("qr") {
		if c.tailHints() {
			fmt.Fprintln(c.log, i18n.Text("cliTail.android"))
		}
		return
	}
	text := api.TailPairQR(c.state.LocalPin, target)
	if text != "" {
		if qr, err := qrcode.New(text, qrcode.Medium); err == nil {
			fmt.Fprintln(c.log, i18n.Text("cliTail.scan"))
			fmt.Fprint(c.log, qr.ToSmallString(false))
			return
		}
	}
	fmt.Fprintln(c.log, i18n.Text("cliTail.noQR"))
}

func (c *command) finishTailPair(d api.Device, err error) error {
	if err != nil {
		if c.ctx.Err() != nil {
			return api.Fail("CANCELLED", i18n.Text("pair.canceled"))
		}
		return err
	}
	c.out["device"] = c.deviceOutput(d)
	if c.tailHints() {
		fmt.Fprintln(c.log, i18n.Text("cliTail.checking"))
		message := api.CheckTailPair(c.ctx, c.Service, d)
		fmt.Fprintln(c.log, i18n.Display(message))
		if !d.Manual {
			fmt.Fprintln(c.log, i18n.Text("cliTail.mobile"))
		} else if message == i18n.Wire("tail.dataFailed") {
			fmt.Fprintln(c.log, i18n.Text("cliTail.retry", d.Pin))
		}
	}
	return nil
}

func (c *command) printKnownTailPeers(peers []api.TailPeer) {
	for _, p := range peers {
		for _, d := range c.state.Devices {
			if d.Pin != p.PairedPin {
				continue
			}
			fmt.Fprintln(c.log, i18n.Text("cliTail.known", d.Name))
			if d.Policy == "" || d.Expires != 0 {
				c.printTailSetup(d)
			} else {
				fmt.Fprintln(c.log, i18n.Text("cliTail.retry", d.Pin))
			}
			break
		}
	}
}

func (c *command) tailPairing() error {
	a := c.args
	switch {
	case len(a) == 2 && a[1] == "pending" && c.valid(2, 2):
		if _, err := c.tailPairService(); err != nil {
			return err
		}
		list := make([]result, 0, len(c.state.TailPairRequests))
		for _, r := range c.state.TailPairRequests {
			item := result{
				"id":                r.ID,
				"name":              r.Name,
				"peer_node":         r.PeerNode,
				"peer_dns":          r.PeerDNS,
				"peer_ip":           r.PeerIP,
				"peer_user":         r.PeerUser,
				"same_user":         r.SameUser,
				"tagged":            r.Tagged,
				"pin_prefix":        r.PinPrefix,
				"remaining_seconds": max(0, int(time.Until(r.Until).Seconds())),
			}
			if c.tty {
				item["code"] = r.Code
			}
			list = append(list, item)
		}
		c.out["discoverable"] = c.state.TailDiscoverable
		c.out["requests"] = list
		return nil

	case len(a) == 3 && (a[1] == "accept" || a[1] == "reject") && c.valid(3, 3):
		svc, err := c.tailPairService()
		if err != nil {
			return err
		}
		if a[1] == "accept" && !c.tty {
			return approval()
		}
		var req *api.TailPairRequest
		for i := range c.state.TailPairRequests {
			r := &c.state.TailPairRequests[i]
			if r.ID == a[2] && time.Now().Before(r.Until) {
				req = r
				break
			}
		}
		if req == nil {
			return api.Fail("OFFER_EXPIRED", i18n.Text("tailpair.expired"))
		}
		if a[1] == "reject" {
			return c.receipt(svc.DecideTailPair(req.ID, "", false), "rejected", "", req.ID)
		}
		if !c.confirmTailPair(c.ctx, *req) {
			return approval()
		}
		return c.receipt(svc.DecideTailPair(req.ID, req.Code, true), "accepted", "", req.ID)

	case len(a) >= 2 && a[1] == "discoverable" && (c.valid(2, 2) || c.valid(3, 3, "yes")):
		svc, err := c.tailPairService()
		if err != nil {
			return err
		}
		if len(a) == 2 {
			c.out["discoverable"] = c.state.TailDiscoverable
			return nil
		}
		if a[2] != "on" && a[2] != "off" {
			return usage()
		}
		enable := a[2] == "on"
		promptKey := "cli.tailDiscoverOff"
		if enable {
			promptKey = "cli.tailDiscoverOn"
		}
		if !c.confirm(i18n.Text(promptKey)) {
			return confirmationRequired()
		}
		if err := svc.SetTailscaleDiscoverable(enable); err != nil {
			return err
		}
		c.out["discoverable"] = enable
		return nil

	case len(a) == 1 && c.valid(1, 1, "tailscale", "qr") && c.has("tailscale"):
		svc, err := c.tailPairService()
		if err != nil {
			return err
		}
		if c.has("qr") {
			if err := c.require(api.TailAuto); err != nil {
				return err
			}
		}
		if !c.tty {
			return approval()
		}
		var shown []string
		d, err := svc.TailscaleListen(c.ctx, func(info api.TailscaleDiscovery) {
			if len(info.SelfIPs) > 0 && !slices.Equal(shown, info.SelfIPs) {
				shown = slices.Clone(info.SelfIPs)
				c.printTailInvite(info)
			}
		}, c.confirmTailPair)
		return c.finishTailPair(d, err)

	case len(a) >= 2 && a[1] == "join" && c.valid(2, 3, "tailscale") && c.has("tailscale"):
		svc, err := c.tailPairService()
		if err != nil {
			return err
		}
		if !c.tty {
			return approval()
		}
		var target string
		if len(a) == 3 {
			target = strings.TrimSpace(a[2])
		} else {
			fmt.Fprintln(c.log, i18n.Text("cli.tailSearching"))
			info, err := svc.TailscaleDiscover(c.ctx)
			if err != nil {
				return err
			}
			if !info.Connected {
				return errors.New(i18n.Text("tailpair.unavailable"))
			}
			var known []api.TailPeer
			if c.tailHints() {
				known = info.KnownPeers
				c.printKnownTailPeers(known)
			}
			if len(info.Peers) == 0 {
				prompt := "cli.tailEnterTarget"
				if len(known) != 0 {
					prompt = "cliTail.other"
				} else if !info.CLIAvailable {
					fmt.Fprintln(c.log, i18n.Text("cli.tailNoCLI"))
				} else {
					fmt.Fprintln(c.log, i18n.Text("cli.tailNoneFound"))
				}
				target = strings.TrimSpace(c.ask(c.ctx, i18n.Text(prompt)))
				if len(known) > 0 && target == "" {
					return api.Fail("CANCELLED", i18n.Text("pair.canceled"))
				}
			} else {
				for i, p := range info.Peers {
					meta := p.IP
					if p.OS != "" {
						meta = p.OS + " · " + meta
					}
					if p.FlitKinName != "" && !strings.EqualFold(p.FlitKinName, p.Name) {
						fmt.Fprintf(c.log, "%d) %s (%s)  %s\n", i+1, p.Name, p.FlitKinName, meta)
					} else {
						fmt.Fprintf(c.log, "%d) %s  %s\n", i+1, p.Name, meta)
					}
				}
				if info.Truncated {
					fmt.Fprintln(c.log, i18n.Text("cli.tailTruncated"))
				}
				raw := strings.TrimSpace(c.ask(c.ctx, i18n.Text("cli.tailSelect")))
				if idx, err := strconv.Atoi(raw); err == nil && idx >= 1 && idx <= len(info.Peers) {
					target = info.Peers[idx-1].IP
				} else {
					target = raw
				}
			}
			for _, p := range known {
				dns := strings.TrimSuffix(p.DNSName, ".")
				if target == p.IP || slices.Contains(p.IPs, target) || dns != "" && strings.EqualFold(strings.TrimSuffix(target, "."), dns) {
					return api.Fail("ALREADY_PAIRED", i18n.Text("cliTail.known", p.Name))
				}
			}
		}
		if target == "" {
			return usage()
		}
		fmt.Fprintln(c.log, i18n.Text("pair.connecting"))
		return c.finishTailPair(svc.TailscaleJoin(c.ctx, target, c.confirmTailPair))
	}
	return usage()
}

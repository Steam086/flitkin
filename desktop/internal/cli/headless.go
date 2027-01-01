package cli

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"flitkin/internal/api"
	"flitkin/internal/beacon"
	"flitkin/internal/diag"
	"flitkin/internal/files"
	"flitkin/internal/i18n"
	"github.com/skip2/go-qrcode"
)

var (
	advertisePair     func(context.Context, api.Nearby, func(), bool) error
	scanPair          func(context.Context, string, func([16]byte, []byte)) error
	beaconAvailable   func() bool
	browseNearbyPairs = browseLANPairs
	pairingInterfaces = files.PairingInterfaces
	allInterfaces     = files.Interfaces
)

func (c *command) startPairBeacon(inv api.Invite) func() {
	ctx, cancel := context.WithDeadline(c.ctx, inv.Until)
	done := make(chan struct{})
	go func() {
		defer diag.Catch()
		defer close(done)
		ready := func() { fmt.Fprintln(c.log, i18n.Text("pair.broadcast")) }
		if err := advertisePair(ctx, *inv.Beacon, ready, false); err != nil && ctx.Err() == nil {
			fmt.Fprintln(c.log, i18n.Text("pair.lanFallback", i18n.Display(err.Error())))
		}
	}()
	return func() {
		cancel()
		<-done
	}
}

func (c *command) pairing() error {
	if err := c.require("pair"); err != nil {
		return err
	}
	a := c.args
	if a[0] == "pair" && (c.has("tailscale") || len(a) >= 2 && (a[1] == "pending" || a[1] == "accept" || a[1] == "reject" || a[1] == "discoverable")) {
		return c.tailPairing()
	}
	if a[0] != "pair" {
		if !c.canConfirm() {
			return confirmationRequired()
		}
		if len(a) < 2 {
			return usage()
		}
		d, err := c.device(a[1])
		if err != nil {
			return err
		}
		switch {
		case a[0] == "trust" && c.valid(3, 3, "yes") && (a[2] == "trusted" || a[2] == "temporary"):
			if !c.confirm(i18n.Text("cli.changeTrust", d.Name, d.Pin, valueLabel(a[2]))) {
				return confirmationRequired()
			}
			return c.receipt(c.SetTrusted(d.Pin, a[2] == "trusted"), "updated", d.Pin, "")
		case a[0] == "forget" && c.valid(2, 2, "yes"):
			if !c.confirm(i18n.Text("cli.unpair", d.Name, d.Pin)) {
				return confirmationRequired()
			}
			return c.receipt(c.Forget(d.Pin), "removed", d.Pin, "")
		case a[0] == "route" && c.valid(3, 3, "yes") && slices.Contains([]string{"lan", "auto", "tail"}, a[2]):
			if !c.confirm(i18n.Text("cli.route", d.Name, d.Pin, valueLabel(a[2]))) {
				return confirmationRequired()
			}
			mode := a[2]
			if mode == "lan" {
				mode = ""
			}
			if err := c.SetRoute(d.Pin, mode); err != nil {
				return err
			}
			if mode == "auto" && c.tailHints() {
				if !c.state.TailAvailable {
					fmt.Fprintln(c.log, i18n.Text("tail.missing"))
				}
				if d.Manual {
					fmt.Fprintln(c.log, i18n.Text("cliTail.match", d.Pin))
				} else {
					fmt.Fprintln(c.log, i18n.Text("cliTail.mobile"))
				}
			}
			return c.receipt(nil, "updated", d.Pin, "")
		}
		return usage()
	}
	if !c.tty {
		return approval()
	}
	var stopBeacon func()
	stopBroadcast := func() {
		if stopBeacon != nil {
			stopBeacon()
			stopBeacon = nil
		}
	}
	defer stopBroadcast()
	confirm := func(ctx context.Context, name, code string) api.PairDecision {
		stopBroadcast()
		if api.PairCodeInput(c.askLine(ctx, i18n.Text("cli.verify", name, code))) != code {
			return api.PairDecision{}
		}
		choice := c.ask(ctx, i18n.Text("cli.trust"))
		return api.PairDecision{Allow: choice == "temporary" || choice == "trusted", Trusted: choice == "trusted"}
	}
	var d api.Device
	var err error
	switch {
	case c.valid(2, 2, "nearby", "ip") && a[1] == "join" && c.has("nearby"):
		d, err = c.joinNearby(confirm)
	case c.valid(2, 2) && a[1] == "join":
		q, ok := api.ParseJoinText(c.askLine(c.ctx, i18n.Text("cli.invite")))
		if !ok {
			return usage()
		}
		if q.Code == "" {
			q.Code = api.PairCodeInput(c.askLine(c.ctx, i18n.Text("cli.code")))
		}
		if _, err = q.Endpoint(); err != nil {
			return err
		}
		d, err = c.Join(c.ctx, q, confirm)
	case c.valid(1, 1, "ip", "qr", "nearby"):
		discover := c.has("nearby")
		if discover {
			if err := c.require("pair-local"); err != nil {
				return err
			}
		}
		dual := (discover || c.has("qr")) && !c.has("ip")
		ip := c.flags["ip"]
		if ip == "" {
			nets := files.PairingInterfaces()
			if len(nets) == 0 {
				return api.Fail("NO_LAN", i18n.Text("cli.noLan"))
			}
			ip = nets[0].IP.String()
			sameInterface := false
			if dual && len(nets) == 2 {
				v6 := files.PairingIPv6For(nets[0].IP)
				sameInterface = v6 != nil && v6.IP.Equal(nets[1].IP)
			}
			if len(nets) > 1 && !sameInterface {
				for _, n := range nets {
					fmt.Fprintln(c.log, n.IP)
				}
				ip = c.ask(c.ctx, i18n.Text("cli.selectIP"))
			}
		}
		bluetooth := discover && advertisePair != nil && slices.Contains(c.state.Capabilities, api.PairBLE)
		req := api.PairRequest{IP: ip, Dual: dual, Discover: discover, Bluetooth: bluetooth}
		shown := false
		d, err = c.Pair(c.ctx, req, func(i api.Invite) {
			if discover {
				if !shown {
					shown = true
					label := i18n.Text("nearby.computer", strings.ToUpper(i.LocalID[:min(6, len(i.LocalID))]))
					fmt.Fprintf(c.log, i18n.Text("cli.nearbyInvite"), label, i.Code, i.Until.Local().Format(i18n.Text("date.clock")))
					fmt.Fprintln(c.log, i18n.Text("nearby.instructions"))
					if bluetooth && i.Beacon != nil {
						stopBeacon = c.startPairBeacon(i)
					}
				}
				return
			}
			if c.has("qr") {
				if i.Dual {
					fmt.Fprintln(c.log, i18n.Text("cli.dualQR"))
				}
				if qr, e := qrcode.New(i.Text, qrcode.Medium); e == nil {
					fmt.Fprintln(c.log, qr.ToSmallString(false))
				}
			}
			fmt.Fprintf(c.log, i18n.Text("cli.inviteDetails"), ip, i.Port, i.Code, i.Until.Local().Format(i18n.Text("date.clock")))
		}, confirm)
	default:
		return usage()
	}
	if err != nil && c.ctx.Err() != nil {
		return api.Fail("CANCELLED", i18n.Text("pair.canceled"))
	}
	if err == nil {
		c.out["device"] = c.deviceOutput(d)
	}
	return err
}

func (c *command) joinNearby(confirm api.ConfirmPair) (api.Device, error) {
	if err := c.require("pair-local"); err != nil {
		return api.Device{}, err
	}
	var nets []*net.IPNet
	if ipText := c.flags["ip"]; ipText != "" {
		ip := net.ParseIP(ipText)
		for _, n := range allInterfaces() {
			if n.IP.Equal(ip) {
				nets = append(nets, n)
				break
			}
		}
		if len(nets) == 0 {
			return api.Device{}, errors.New(i18n.Text("lan.select"))
		}
	} else {
		nets = pairingInterfaces()
		if len(nets) == 0 {
			return api.Device{}, api.Fail("NO_LAN", i18n.Text("cli.noLan"))
		}
	}
	bluetooth := scanPair != nil && (beaconAvailable == nil || beaconAvailable())
	discoverCtx, stopDiscover := context.WithTimeout(c.ctx, 2*time.Minute)

	var live sync.Mutex
	var lanList []api.PairCandidate
	var beacons beacon.PairBeacons
	updates := make(chan []api.PairCandidate, 8)
	// Stopping discovery may drop a display update, never a withdrawal.
	publish := func(change func()) {
		live.Lock()
		change()
		list := beacons.Candidates(lanList, time.Now())
		live.Unlock()
		select {
		case updates <- list:
		case <-discoverCtx.Done():
		}
	}
	bleErrCh := make(chan error, 1)
	lanErrCh := make(chan error, 1)

	var wg sync.WaitGroup
	wg.Go(func() {
		defer diag.Catch()
		err := browseNearbyPairs(discoverCtx, nets, c.state.LocalPin, c.state.Devices, bluetooth, func(list []api.PairCandidate) {
			publish(func() { lanList = slices.Clone(list) })
		})
		if err != nil && discoverCtx.Err() == nil {
			publish(func() { lanList = nil })
			select {
			case lanErrCh <- err:
			default:
			}
		}
	})
	if bluetooth {
		wg.Go(func() {
			defer diag.Catch()
			if err := scanPair(discoverCtx, "", func(service [16]byte, data []byte) {
				publish(func() {
					beacons.Observe(service, data, time.Now(), nets, c.state.LocalPin, c.state.Devices)
				})
			}); err != nil && discoverCtx.Err() == nil {
				select {
				case bleErrCh <- err:
				default:
				}
			}
		})
	}
	stopAll := func() {
		stopDiscover()
		wg.Wait()
	}
	defer stopAll()

	if bluetooth {
		fmt.Fprintln(c.log, i18n.Text("cli.searchingNearbyBLE"))
	} else {
		fmt.Fprintln(c.log, i18n.Text("nearby.searching"))
	}

	type choice struct {
		id   string
		addr netip.AddrPort
	}
	var choices []choice
	seen := make(map[choice]bool)
	var inputCh chan string
	lanFailed := false
	bleFailed := !bluetooth

	addCandidates := func(merged []api.PairCandidate) {
		added := false
		for _, p := range merged {
			for _, a := range []netip.AddrPort{p.V4, p.V6} {
				if !a.IsValid() {
					continue
				}
				item := choice{id: p.ID, addr: a}
				if seen[item] {
					continue
				}
				seen[item] = true
				choices = append(choices, item)
				label := i18n.Text("nearby.computer", strings.ToUpper(p.ID[:min(6, len(p.ID))]))
				if inputCh != nil && !added {
					fmt.Fprintln(c.log)
				}
				fmt.Fprintf(c.log, "%d) %s  %s\n", len(choices), label, a.String())
				added = true
			}
		}
		if added {
			if inputCh == nil {
				inputCh = make(chan string, 1)
				fmt.Fprint(c.log, i18n.Text("cli.selectComputer"))
				go func() {
					defer diag.Catch()
					var s string
					if _, err := fmt.Fscanln(c.in, &s); err != nil {
						s = ""
					}
					inputCh <- s
				}()
			} else {
				fmt.Fprint(c.log, i18n.Text("cli.selectComputer"))
			}
		}
	}

	var selected choice
	for {
		select {
		case <-discoverCtx.Done():
			if c.ctx.Err() != nil {
				return api.Device{}, c.ctx.Err()
			}
			return api.Device{}, errors.New(i18n.Text("nearby.ended"))
		case list := <-updates:
			addCandidates(list)
		case err := <-bleErrCh:
			bleFailed = true
			if inputCh != nil {
				fmt.Fprintln(c.log)
			}
			fmt.Fprintln(c.log, i18n.Text("pair.lanFallback", i18n.Display(err.Error())))
			if inputCh != nil {
				fmt.Fprint(c.log, i18n.Text("cli.selectComputer"))
			}
			if lanFailed && len(choices) == 0 {
				return api.Device{}, errors.New(i18n.Text("pair.discovery"))
			}
		case err := <-lanErrCh:
			lanFailed = true
			if bleFailed && len(choices) == 0 {
				return api.Device{}, err
			}
		case raw := <-inputCh:
			if discoverCtx.Err() != nil {
				continue
			}
			stopAll()
			idx, err := strconv.Atoi(strings.TrimSpace(raw))
			if err != nil || idx < 1 || idx > len(choices) {
				return api.Device{}, usage()
			}
			selected = choices[idx-1]
			goto joinSelected
		}
	}

joinSelected:
	if c.ctx.Err() != nil {
		return api.Device{}, c.ctx.Err()
	}
	live.Lock()
	current := beacons.Candidates(lanList, time.Now())
	live.Unlock()
	if !slices.ContainsFunc(current, func(p api.PairCandidate) bool {
		return p.ID == selected.id && (p.V4 == selected.addr || p.V6 == selected.addr)
	}) {
		return api.Device{}, errors.New(i18n.Text("pair.expired"))
	}
	label := i18n.Text("nearby.computer", strings.ToUpper(selected.id[:min(6, len(selected.id))]))
	code := c.askLine(c.ctx, i18n.Text("cli.enterDeviceCode", label))
	q := api.JoinRequest{
		LocalID: selected.id,
		IP:      selected.addr.Addr().String(),
		Port:    strconv.Itoa(int(selected.addr.Port())),
		Code:    api.PairCodeInput(code),
	}
	if _, err := q.Endpoint(); err != nil {
		return api.Device{}, err
	}
	return c.Join(c.ctx, q, confirm)
}

func (c *command) inbox() error {
	if err := c.require("inbox"); err != nil {
		return err
	}
	a := c.args
	if !c.valid(2, 3, "yes") || c.has("yes") && (len(a) != 3 || a[1] != "dir" && a[1] != "accept") {
		return usage()
	}
	if a[1] == "dir" {
		if len(a) == 3 {
			dir, err := filepath.Abs(a[2])
			if err != nil {
				return err
			}
			if !c.confirm(i18n.Text("cli.inbox", dir)) {
				return confirmationRequired()
			}
			if err = c.SetInbox(dir); err != nil {
				return err
			}
			c.state, err = api.ReadSnapshot(c.ctx, c.Service)
			if err != nil {
				return err
			}
		}
		c.out["inbox"] = c.state.Inbox
		return nil
	}
	if a[1] == "progress" && len(a) == 2 {
		c.out["active"] = c.state.Receiving != nil
		if r := c.state.Receiving; r != nil {
			c.out["name"], c.out["peer"] = r.Name, r.Peer
			c.out["count"], c.out["saved"] = r.Count, r.Saved
			c.out["transferred"], c.out["total"] = r.Done, r.Total
		}
		return nil
	}
	offer := c.state.Offer
	if a[1] == "pending" && len(a) == 2 {
		c.out["offer"] = c.offerOutput(offer)
		if offer != nil {
			c.out["remaining_seconds"] = max(0, int(time.Until(offer.Until).Seconds()))
		}
		return nil
	}
	if len(a) != 3 || a[1] != "accept" && a[1] != "reject" {
		return usage()
	}
	if a[1] == "accept" && !c.canConfirm() {
		return confirmationRequired()
	}
	if offer == nil || offer.ID != a[2] || !time.Now().Before(offer.Until) {
		return api.Fail("OFFER_EXPIRED", i18n.Text("inbox.expired"))
	}
	status := "rejected"
	if a[1] == "accept" {
		if !c.has("yes") {
			printResult(c.log, result{"offer": offer})
		}
		if !c.confirm(i18n.Text("cli.approveBatch")) {
			return confirmationRequired()
		}
		status = "accepted"
	}
	return c.receipt(c.Decide(offer.ID, a[1] == "accept"), status, offer.Pin, offer.ID)
}

func (c *command) folder() error {
	if err := c.require("folders"); err != nil {
		return err
	}
	a := c.args
	if len(a) < 3 {
		return usage()
	}
	d, err := c.device(a[2])
	if err != nil {
		return err
	}
	switch {
	case a[1] == "list" && c.valid(3, 3):
		var grants []api.FolderGrant
		grants, err = c.Folders(d.Pin)
		c.out["folders"] = c.folderOutput(grants)
	case a[1] == "activity" && c.valid(3, 3):
		var rows []api.FolderAccess
		rows, err = c.FolderActivity(d.Pin, false)
		c.out["activity"] = c.activityOutput(rows)
	case (a[1] == "pause" || a[1] == "resume") && c.valid(4, 4, "yes"), a[1] == "update" && c.valid(4, 4, "access", "lan-only", "tailscale", "ttl", "yes"):
		return c.updateFolder(d, a[1], a[3])
	case a[1] == "revoke" && c.valid(4, 4):
		return c.receipt(c.RevokeFolder(d.Pin, a[3]), "revoked", d.Pin, a[3])
	case a[1] == "grant" && c.valid(4, 4, "name", "access", "ttl", "tailscale", "yes"):
		return c.grant(d, a[3])
	default:
		return usage()
	}
	return err
}

func validGrantTTL(ttl string) bool {
	return slices.Contains([]string{"10m", "1h", "24h", "forever"}, ttl)
}

func grantExpiry(ttl string) int64 {
	if ttl == "forever" {
		return 0
	}
	dur, _ := time.ParseDuration(ttl)
	return time.Now().Add(dur).UnixMilli()
}

func (c *command) grant(d api.Device, path string) error {
	access := c.flags["access"]
	switch access {
	case "", "read":
		access = ""
	case api.AddFiles, api.DropOnly:
		if err := c.require("folder-write"); err != nil {
			return err
		}
	default:
		return usage()
	}
	ttl := c.flags["ttl"]
	if ttl == "" {
		ttl = "1h"
	}
	if !validGrantTTL(ttl) {
		return usage()
	}
	if !c.canConfirm() {
		return confirmationRequired()
	}
	if d.Expires != 0 {
		return api.Fail("TRUST_REQUIRED", i18n.Text("cli.shareTrusted"))
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	info, err := os.Lstat(abs)
	if err != nil || !info.IsDir() || !files.Shareable(info) {
		return api.Fail("INVALID_DIRECTORY", i18n.Text("cli.regularFolder"))
	}
	real, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return err
	}
	name := c.flags["name"]
	if name == "" {
		name = filepath.Base(real)
	}
	g := api.FolderGrant{Path: real, Name: name, Access: access, Tail: c.has("tailscale")}
	label := access
	if label == "" {
		label = "read"
	}
	if !c.confirm(i18n.Text("cli.grant", d.Name, d.Pin, real, name, valueLabel(label), yesNo(g.Tail), valueLabel(ttl))) {
		return confirmationRequired()
	}
	now, err := os.Lstat(real)
	if err != nil || !os.SameFile(info, now) {
		return api.Fail("FILE_CHANGED", i18n.Text("folder.changed"))
	}
	g.Until = grantExpiry(ttl)
	return c.receipt(c.GrantFolder(d.Pin, g), "granted", d.Pin, "")
}

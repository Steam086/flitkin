package cli

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"net"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/dns/dnsmessage"
	"golang.org/x/net/ipv4"
	"golang.org/x/net/ipv6"

	"flitkin/internal/api"
	"flitkin/internal/beacon"
	"flitkin/internal/diag"
	"flitkin/internal/i18n"
)

const (
	lanPairService = "_flitkin-pair._tcp.local."
	lanPairUDPPort = 27485
	lanPairPacket  = 54
)

var (
	lanMDNSGroupV4 = &net.UDPAddr{IP: net.IPv4(224, 0, 0, 251), Port: 5353}
	lanPollDelays  = [...]time.Duration{600 * time.Millisecond, 600 * time.Millisecond}
)

type lanPairHint struct {
	id     string
	addr   netip.AddrPort
	remove bool
}

type lanPairEndpoint struct {
	lan   *net.IPNet
	v6    bool
	iface *net.Interface
}

func lanInterfaceFor(ip net.IP) *net.Interface {
	links, _ := net.Interfaces()
	for i := range links {
		addrs, _ := links[i].Addrs()
		for _, addr := range addrs {
			if n, ok := addr.(*net.IPNet); ok && ip.Equal(n.IP) {
				link := links[i]
				return &link
			}
		}
	}
	return nil
}

// browseLANPairs queries nearby LAN pairing invitations without publishing a local invite.
func browseLANPairs(ctx context.Context, nets []*net.IPNet, self string, known []api.Device, bluetooth bool, show func([]api.PairCandidate)) error {
	var endpoints []lanPairEndpoint
	for _, n := range nets {
		if n == nil {
			continue
		}
		iface := lanInterfaceFor(n.IP)
		if iface == nil {
			continue
		}
		endpoints = append(endpoints, lanPairEndpoint{lan: n, v6: n.IP.To4() == nil, iface: iface})
	}
	if len(endpoints) == 0 {
		return errors.New(i18n.Text("pair.lanChanged"))
	}
	pins := make([]string, 0, len(known)+1)
	if self != "" {
		pins = append(pins, self)
	}
	for _, d := range known {
		if d.Pin != "" {
			pins = append(pins, d.Pin)
		}
	}
	browseCtx, cancel := context.WithCancel(ctx)
	hints := make(chan lanPairHint, 64)
	var wg sync.WaitGroup
	for _, ep := range endpoints {
		wg.Go(func() { defer diag.Catch(); ep.queryMDNS(browseCtx, hints) })
		if !ep.v6 {
			wg.Go(func() { defer diag.Catch(); ep.queryUDP(browseCtx, hints) })
		}
	}
	go func() { defer diag.Catch(); wg.Wait(); close(hints) }()
	defer wg.Wait()
	defer cancel()
	return trackLANPairs(browseCtx, endpoints, pins, bluetooth, hints, show)
}

func trackLANPairs(ctx context.Context, endpoints []lanPairEndpoint, pins []string, bluetooth bool, hints <-chan lanPairHint, show func([]api.PairCandidate)) error {
	type row struct {
		api.PairCandidate
		seen4, seen6 time.Time
	}
	var rows []row
	var previous []api.PairCandidate
	const lifetime = 10 * time.Second
	observe := func(h lanPairHint) {
		if len(h.id) != 56 || !h.addr.IsValid() || h.addr.Port() < 1024 {
			return
		}
		now := time.Now()
		index := slices.IndexFunc(rows, func(r row) bool { return r.ID == h.id })
		if index < 0 {
			if h.remove || len(rows) >= 32 {
				return
			}
			if slices.ContainsFunc(pins, func(pin string) bool { return beacon.MatchesLocalID(h.id, pin) }) {
				return
			}
			index = len(rows)
			rows = append(rows, row{PairCandidate: api.PairCandidate{ID: h.id}})
		}
		p := &rows[index]
		addr, seen := &p.V4, &p.seen4
		if h.addr.Addr().Is6() {
			addr, seen = &p.V6, &p.seen6
		}
		if h.remove {
			if *addr == h.addr {
				*seen = time.Time{}
			}
		} else if now.Sub(*seen) >= lifetime || *addr == h.addr {
			*addr, *seen = h.addr, now
		}
	}
	refresh := func(now time.Time) {
		var next []api.PairCandidate
		live := rows[:0]
		for _, p := range rows {
			if now.Sub(p.seen4) >= lifetime {
				p.V4 = netip.AddrPort{}
			}
			if now.Sub(p.seen6) >= lifetime {
				p.V6 = netip.AddrPort{}
			}
			if p.V4.IsValid() || p.V6.IsValid() {
				live = append(live, p)
				next = append(next, p.PairCandidate)
			}
		}
		rows = live
		if !slices.Equal(previous, next) {
			show(next)
			previous = next
		}
	}

	publish := time.NewTicker(250 * time.Millisecond)
	defer publish.Stop()
	check := time.NewTicker(2 * time.Second)
	defer check.Stop()

	for {
		select {
		case <-ctx.Done():
			// Selection can arrive between refreshes. Include withdrawals already read by the scanners.
			if hints != nil {
				for h := range hints {
					observe(h)
				}
			}
			refresh(time.Now())
			return ctx.Err()
		case <-check.C:
			for _, ep := range endpoints {
				addrs, _ := ep.iface.Addrs()
				if !slices.ContainsFunc(addrs, func(a net.Addr) bool {
					n, ok := a.(*net.IPNet)
					return ok && n.String() == ep.lan.String()
				}) {
					return errors.New(i18n.Text("pair.lanChanged"))
				}
			}
		case h, ok := <-hints:
			if !ok {
				hints = nil
				if !bluetooth && ctx.Err() == nil {
					return errors.New(i18n.Text("pair.discovery"))
				}
				continue
			}
			observe(h)
		case now := <-publish.C:
			refresh(now)
		}
	}
}

func pollLANPackets(ctx context.Context, c *net.UDPConn, poll func(), receive func([]byte, *net.UDPAddr)) {
	stop := context.AfterFunc(ctx, func() { c.SetReadDeadline(time.Now()) })
	defer stop()
	var buf [4096]byte
	var next time.Time
	step := 0
	for ctx.Err() == nil {
		if !time.Now().Before(next) {
			poll()
			delay := 3 * time.Second
			if step < len(lanPollDelays) {
				delay = lanPollDelays[step]
				step++
			}
			next = time.Now().Add(delay)
		}
		end := time.Now().Add(time.Second)
		if next.Before(end) {
			end = next
		}
		c.SetReadDeadline(end)
		for range 96 {
			if ctx.Err() != nil {
				return
			}
			n, src, err := c.ReadFromUDP(buf[:])
			if err != nil {
				if e, ok := err.(net.Error); ok && e.Timeout() {
					break
				}
				return
			}
			if ctx.Err() != nil {
				return
			}
			if src.Port >= 1024 {
				receive(buf[:n], src)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Until(end)):
		}
	}
}

func (ep lanPairEndpoint) queryUDP(ctx context.Context, hints chan<- lanPairHint) {
	client, err := net.ListenUDP("udp4", &net.UDPAddr{IP: ep.lan.IP})
	if err != nil {
		return
	}
	defer client.Close()
	var ask [lanPairPacket]byte
	copy(ask[:], "FP1?")
	pollLANPackets(ctx, client, func() {
		rand.Read(ask[4:20])
		client.WriteToUDP(ask[:], &net.UDPAddr{IP: beacon.BroadcastIPv4(ep.lan), Port: lanPairUDPPort})
	}, func(data []byte, src *net.UDPAddr) {
		if src.Port != lanPairUDPPort || !beacon.AcceptsLAN(ep.lan, src.IP) {
			return
		}
		if len(data) != lanPairPacket || string(data[:4]) != "FP1!" || !bytes.Equal(data[4:20], ask[4:20]) || !src.IP.Equal(net.IP(data[50:])) {
			return
		}
		port := binary.BigEndian.Uint16(data[48:50])
		a := netip.AddrFrom4([4]byte(data[50:]))
		if port < 1024 || !a.IsPrivate() {
			return
		}
		select {
		case hints <- lanPairHint{id: hex.EncodeToString(data[20:48]), addr: netip.AddrPortFrom(a, port)}:
		default:
		}
	})
}

func (ep lanPairEndpoint) queryMDNS(ctx context.Context, hints chan<- lanPairHint) {
	family, group := "udp4", lanMDNSGroupV4
	if ep.v6 {
		family, group = "udp6", &net.UDPAddr{IP: net.ParseIP("ff02::fb"), Port: 5353, Zone: ep.iface.Name}
	}
	c, err := net.ListenMulticastUDP(family, ep.iface, group)
	if err != nil {
		return
	}
	defer c.Close()
	if family == "udp4" {
		pc := ipv4.NewPacketConn(c)
		if pc.SetMulticastInterface(ep.iface) != nil || pc.SetMulticastTTL(255) != nil {
			return
		}
		pc.SetMulticastLoopback(true)
	} else {
		pc := ipv6.NewPacketConn(c)
		if pc.SetMulticastInterface(ep.iface) != nil || pc.SetMulticastHopLimit(255) != nil {
			return
		}
		pc.SetMulticastLoopback(true)
	}
	query, _ := (&dnsmessage.Message{Questions: []dnsmessage.Question{{
		Name: dnsmessage.MustNewName(lanPairService), Type: dnsmessage.TypePTR, Class: dnsmessage.ClassINET,
	}}}).Pack()
	pollLANPackets(ctx, c, func() {
		c.WriteToUDP(query, group)
	}, func(packet []byte, src *net.UDPAddr) {
		if src.Port != 5353 || (!beacon.AcceptsLAN(ep.lan, src.IP) && !(ep.v6 && src.IP.IsLinkLocalUnicast())) {
			return
		}
		var msg dnsmessage.Message
		if msg.Unpack(packet) != nil || !msg.Response || len(msg.Answers)+len(msg.Additionals) > 32 {
			return
		}
		records := append(msg.Answers, msg.Additionals...)
		for _, rr := range records {
			srv, ok := rr.Body.(*dnsmessage.SRVResource)
			if !ok || srv.Port < 1024 {
				continue
			}
			label, service, _ := strings.Cut(rr.Header.Name.String(), ".")
			if service != lanPairService || len(label) != 61 || !strings.HasPrefix(label, "FK-") || srv.Target.String() != label+".local." {
				continue
			}
			id := label[3:59]
			if _, err := hex.DecodeString(id); err != nil || id != strings.ToLower(id) {
				continue
			}
			for _, r := range records {
				if r.Header.Name.String() != srv.Target.String() {
					continue
				}
				var ip netip.Addr
				switch a := r.Body.(type) {
				case *dnsmessage.AResource:
					if label[59:] != "-4" {
						continue
					}
					ip = netip.AddrFrom4(a.A)
				case *dnsmessage.AAAAResource:
					if label[59:] != "-6" {
						continue
					}
					ip = netip.AddrFrom16(a.AAAA)
				default:
					continue
				}
				if ip.Is6() != ep.v6 || ip.Is4In6() || !beacon.AcceptsLAN(ep.lan, ip.AsSlice()) ||
					!src.IP.Equal(ip.AsSlice()) && !(ip.Is6() && src.IP.IsLinkLocalUnicast()) {
					continue
				}
				select {
				case hints <- lanPairHint{id: id, addr: netip.AddrPortFrom(ip, srv.Port), remove: rr.Header.TTL == 0 || r.Header.TTL == 0}:
				case <-ctx.Done():
				}
				return
			}
		}
	})
}

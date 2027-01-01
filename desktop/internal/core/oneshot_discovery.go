package core

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/dns/dnsmessage"
	"golang.org/x/net/ipv4"
	"golang.org/x/net/ipv6"

	"flitkin/internal/api"
	"flitkin/internal/diag"
	fileops "flitkin/internal/files"
)

const (
	oneShotService    = "_flitkin-oneshot._tcp.local."
	oneShotUDPPort    = 27486
	oneShotPacketSize = 42
)

type oneShotHint struct {
	id     string
	addr   netip.AddrPort
	until  time.Time
	remove bool
}

func writeOneShotUDPReply(buf []byte, shortID []byte, port uint16, ip net.IP, until time.Time) {
	copy(buf[0:4], "FT1!")
	copy(buf[20:28], shortID)
	binary.BigEndian.PutUint16(buf[28:30], port)
	copy(buf[30:34], ip.To4())
	binary.BigEndian.PutUint64(buf[34:42], uint64(until.Unix()))
}

func parseOneShotUDPReply(b, nonce []byte, srcIP net.IP, now time.Time) (oneShotHint, bool) {
	if len(b) != oneShotPacketSize || string(b[:4]) != "FT1!" || !bytes.Equal(b[4:20], nonce) {
		return oneShotHint{}, false
	}
	v4 := net.IP(b[30:34])
	if !srcIP.Equal(v4) || !v4.IsPrivate() {
		return oneShotHint{}, false
	}
	port := binary.BigEndian.Uint16(b[28:30])
	if port < 1024 {
		return oneShotHint{}, false
	}
	exp := int64(binary.BigEndian.Uint64(b[34:42]))
	until := time.Unix(exp, 0)
	if !until.After(now) {
		return oneShotHint{}, false
	}
	addr := netip.AddrFrom4([4]byte(b[30:34]))
	return oneShotHint{
		id:    hex.EncodeToString(b[20:28]),
		addr:  netip.AddrPortFrom(addr, port),
		until: until,
	}, true
}

func oneShotMDNSRecord(id string, addr netip.AddrPort, until time.Time, ttl uint32) dnsmessage.Message {
	label := "FT-" + id + "-4"
	if addr.Addr().Is6() {
		label = "FT-" + id + "-6"
	}
	name := dnsmessage.MustNewName(label + "." + oneShotService)
	host := dnsmessage.MustNewName(label + ".local.")
	rr := func(key dnsmessage.Name, body dnsmessage.ResourceBody) dnsmessage.Resource {
		return dnsmessage.Resource{Header: dnsmessage.ResourceHeader{Name: key, Class: dnsmessage.ClassINET, TTL: ttl}, Body: body}
	}
	records := []dnsmessage.Resource{
		rr(dnsmessage.MustNewName(oneShotService), &dnsmessage.PTRResource{PTR: name}),
		rr(name, &dnsmessage.SRVResource{Port: addr.Port(), Target: host}),
		rr(name, &dnsmessage.TXTResource{TXT: []string{"v=1", "exp=" + strconv.FormatInt(until.Unix(), 10)}}),
	}
	if addr.Addr().Is4() {
		records = append(records, rr(host, &dnsmessage.AResource{A: addr.Addr().As4()}))
	} else {
		records = append(records, rr(host, &dnsmessage.AAAAResource{AAAA: addr.Addr().As16()}))
	}
	return dnsmessage.Message{Header: dnsmessage.Header{Response: true, Authoritative: true}, Answers: records}
}

func parseOneShotMDNS(lan *net.IPNet, msg dnsmessage.Message, src net.IP, now time.Time) (oneShotHint, bool) {
	var h oneShotHint
	if !msg.Response || len(msg.Answers)+len(msg.Additionals) > 32 {
		return h, false
	}
	records := append(msg.Answers, msg.Additionals...)
	for _, rr := range records {
		srv, ok := rr.Body.(*dnsmessage.SRVResource)
		if !ok || srv.Port < 1024 {
			continue
		}
		label, svc, _ := strings.Cut(rr.Header.Name.String(), ".")
		if svc != oneShotService || len(label) != 21 || !strings.HasPrefix(label, "FT-") ||
			srv.Target.String() != label+".local." {
			continue
		}
		id := label[3:19]
		if _, err := hex.DecodeString(id); err != nil || id != strings.ToLower(id) {
			continue
		}
		var until time.Time
		versionOK := false
		for _, r := range records {
			if r.Header.Name.String() != rr.Header.Name.String() {
				continue
			}
			txt, ok := r.Body.(*dnsmessage.TXTResource)
			if !ok {
				continue
			}
			for _, kv := range txt.TXT {
				if kv == "v=1" {
					versionOK = true
				} else if expStr, ok := strings.CutPrefix(kv, "exp="); ok {
					if exp, err := strconv.ParseInt(expStr, 10, 64); err == nil {
						until = time.Unix(exp, 0)
					}
				}
			}
		}
		if !versionOK {
			continue
		}
		for _, r := range records {
			if r.Header.Name.String() != srv.Target.String() {
				continue
			}
			var ip netip.Addr
			switch a := r.Body.(type) {
			case *dnsmessage.AResource:
				if label[19:] != "-4" {
					continue
				}
				ip = netip.AddrFrom4(a.A)
			case *dnsmessage.AAAAResource:
				if label[19:] != "-6" {
					continue
				}
				ip = netip.AddrFrom16(a.AAAA)
			default:
				continue
			}
			if ip.Is4() != (lan.IP.To4() != nil) || ip.Is4In6() {
				continue
			}
			if lan.IP.Equal(ip.AsSlice()) || !sameLAN(lan, ip.AsSlice()) {
				continue
			}
			if !src.Equal(ip.AsSlice()) && !(ip.Is6() && src.IsLinkLocalUnicast()) {
				continue
			}
			remove := rr.Header.TTL == 0 || r.Header.TTL == 0
			if !remove && !until.After(now) {
				continue
			}
			return oneShotHint{
				id:     id,
				addr:   netip.AddrPortFrom(ip, srv.Port),
				until:  until,
				remove: remove,
			}, true
		}
	}
	return h, false
}

func advertiseOneShot(ctx context.Context, endpoints []pairEndpoint, shortIDHex string, until time.Time) {
	shortID, err := hex.DecodeString(shortIDHex)
	if err != nil || len(shortID) != 8 {
		return
	}
	var wg sync.WaitGroup
	for _, ep := range endpoints {
		if ep.addr.Addr().Is4() {
			wg.Go(func() {
				defer diag.Catch()
				server, err := net.ListenUDP("udp4", &net.UDPAddr{Port: oneShotUDPPort})
				if err != nil {
					return
				}
				defer server.Close()
				pairPackets(ctx, server, nil, func(data []byte, src *net.UDPAddr) {
					if len(data) != oneShotPacketSize || string(data[:4]) != "FT1?" || !ep.accepts(src.IP) {
						return
					}
					var resp [oneShotPacketSize]byte
					copy(resp[4:20], data[4:20])
					writeOneShotUDPReply(resp[:], shortID, ep.addr.Port(), ep.lan.IP, until)
					server.WriteToUDP(resp[:], src)
				})
			})
		}
		wg.Go(func() {
			defer diag.Catch()
			family, group := "udp4", mdnsGroup
			if ep.addr.Addr().Is6() {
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
			rec := oneShotMDNSRecord(shortIDHex, ep.addr, until, 10)
			data, err := rec.Pack()
			if err != nil || ctx.Err() != nil {
				return
			}
			defer func() {
				goodbye := oneShotMDNSRecord(shortIDHex, ep.addr, until, 0)
				if b, err := goodbye.Pack(); err == nil {
					c.SetWriteDeadline(time.Now().Add(100 * time.Millisecond))
					c.WriteToUDP(b, group)
				}
			}()
			var last time.Time
			pairPackets(ctx, c, func() {
				c.WriteToUDP(data, group)
				last = time.Now()
			}, func(packet []byte, src *net.UDPAddr) {
				if src.Port != 5353 || (!ep.accepts(src.IP) && !(family == "udp6" && src.IP.IsLinkLocalUnicast())) {
					return
				}
				if time.Since(last) < 500*time.Millisecond {
					return
				}
				var msg dnsmessage.Message
				if msg.Unpack(packet) != nil || msg.Response {
					return
				}
				for _, q := range msg.Questions {
					for _, rr := range rec.Answers {
						if strings.EqualFold(q.Name.String(), rr.Header.Name.String()) {
							c.WriteToUDP(data, group)
							last = time.Now()
							return
						}
					}
				}
			})
		})
	}
	wg.Wait()
}

type visibleOneShot struct {
	api.OneShotCandidate
	seen4, seen6 time.Time
}

type oneShotList struct {
	rows []visibleOneShot
}

func (l *oneShotList) observe(h oneShotHint, now time.Time) {
	if len(h.id) != 16 || !h.addr.IsValid() || h.addr.Port() < 1024 {
		return
	}
	idx := slices.IndexFunc(l.rows, func(v visibleOneShot) bool { return v.ID == h.id })
	if idx < 0 {
		if h.remove || len(l.rows) >= 32 {
			return
		}
		idx = len(l.rows)
		l.rows = append(l.rows, visibleOneShot{OneShotCandidate: api.OneShotCandidate{ID: h.id, Until: h.until}})
	}
	v := &l.rows[idx]
	if h.until.After(v.Until) {
		v.Until = h.until
	}
	addr, seen := &v.V4, &v.seen4
	if h.addr.Addr().Is6() {
		addr, seen = &v.V6, &v.seen6
	}
	if h.remove {
		if *addr == h.addr {
			*seen = time.Time{}
		}
	} else if now.Sub(*seen) >= 10*time.Second || *addr == h.addr {
		*addr, *seen = h.addr, now
	}
}

func (l *oneShotList) snapshot(now time.Time) []api.OneShotCandidate {
	var out []api.OneShotCandidate
	live := l.rows[:0]
	for _, v := range l.rows {
		if !v.Until.After(now) {
			continue
		}
		if now.Sub(v.seen4) >= 10*time.Second {
			v.V4 = netip.AddrPort{}
		}
		if now.Sub(v.seen6) >= 10*time.Second {
			v.V6 = netip.AddrPort{}
		}
		if v.V4.IsValid() || v.V6.IsValid() {
			live = append(live, v)
			out = append(out, v.OneShotCandidate)
		}
	}
	l.rows = live
	return out
}

func browseOneShot(ctx context.Context, show func([]api.OneShotCandidate)) error {
	nets := fileops.Interfaces()
	hints := make(chan oneShotHint, 64)
	var wg sync.WaitGroup
	for _, n := range nets {
		lan := n
		if lan.IP.To4() != nil {
			wg.Go(func() {
				defer diag.Catch()
				client, err := net.ListenUDP("udp4", &net.UDPAddr{IP: lan.IP})
				if err != nil {
					return
				}
				defer client.Close()
				var ask [oneShotPacketSize]byte
				copy(ask[:], "FT1?")
				pairPackets(ctx, client, func() {
					rand.Read(ask[4:20])
					client.WriteToUDP(ask[:], &net.UDPAddr{IP: broadcast(lan), Port: oneShotUDPPort})
				}, func(data []byte, src *net.UDPAddr) {
					if src.Port != oneShotUDPPort || lan.IP.Equal(src.IP) || !sameLAN(lan, src.IP) {
						return
					}
					if h, ok := parseOneShotUDPReply(data, ask[4:20], src.IP, time.Now()); ok {
						select {
						case hints <- h:
						default:
						}
					}
				})
			})
		}
		ifaceName := interfaceName(lan.IP)
		if ifaceName == "" {
			continue
		}
		iface, err := net.InterfaceByName(ifaceName)
		if err != nil {
			continue
		}
		wg.Go(func() {
			defer diag.Catch()
			family, group := "udp4", mdnsGroup
			if lan.IP.To4() == nil {
				family, group = "udp6", &net.UDPAddr{IP: net.ParseIP("ff02::fb"), Port: 5353, Zone: iface.Name}
			}
			c, err := net.ListenMulticastUDP(family, iface, group)
			if err != nil {
				return
			}
			defer c.Close()
			if family == "udp4" {
				pc := ipv4.NewPacketConn(c)
				if pc.SetMulticastInterface(iface) != nil || pc.SetMulticastTTL(255) != nil {
					return
				}
			} else {
				pc := ipv6.NewPacketConn(c)
				if pc.SetMulticastInterface(iface) != nil || pc.SetMulticastHopLimit(255) != nil {
					return
				}
			}
			query := serviceQuery(oneShotService)
			pairPackets(ctx, c, func() {
				c.WriteToUDP(query, group)
			}, func(packet []byte, src *net.UDPAddr) {
				if src.Port != 5353 {
					return
				}
				var msg dnsmessage.Message
				if msg.Unpack(packet) != nil || !msg.Response {
					return
				}
				if h, ok := parseOneShotMDNS(lan, msg, src.IP, time.Now()); ok {
					select {
					case hints <- h:
					default:
					}
				}
			})
		})
	}
	done := make(chan struct{})
	go func() { defer diag.Catch(); wg.Wait(); close(done) }()
	defer func() { <-done }()

	var list oneShotList
	var prev []api.OneShotCandidate
	publish := time.NewTicker(250 * time.Millisecond)
	defer publish.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case h := <-hints:
			list.observe(h, time.Now())
		case now := <-publish.C:
			next := list.snapshot(now)
			if !slices.Equal(prev, next) {
				show(next)
				prev = next
			}
		}
	}
}

package core

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"net"
	"net/netip"
	"strings"
	"time"

	"golang.org/x/net/dns/dnsmessage"
	"golang.org/x/net/ipv4"
	"golang.org/x/net/ipv6"

	"flitkin/internal/diag"
)

const (
	pairService = "_flitkin-pair._tcp.local."
	pairUDPPort = 27485
	pairPacket  = 54
)

var pairPollDelays = [...]time.Duration{600 * time.Millisecond, 600 * time.Millisecond}

const pairPollInterval = 3 * time.Second

func pairPackets(ctx context.Context, c *net.UDPConn, poll func(), receive func([]byte, *net.UDPAddr)) {
	stop := context.AfterFunc(ctx, func() { c.SetReadDeadline(time.Now()) })
	defer stop()
	var buf [4096]byte
	var next time.Time
	step := 0
	for ctx.Err() == nil {
		if !time.Now().Before(next) {
			delay := pairPollInterval
			if poll != nil {
				poll()
				if step < len(pairPollDelays) {
					delay = pairPollDelays[step]
					step++
				}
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

func (ep pairEndpoint) accepts(ip net.IP) bool {
	if ep.lan.IP.Equal(ip) || !sameLAN(ep.lan, ip) {
		return false
	}
	if ip.To4() == nil {
		return ip[0]&0xe0 == 0x20
	}
	return !ip.Equal(broadcast(ep.lan)) && !ip.Equal(ep.lan.IP.Mask(ep.lan.Mask))
}

func (ep pairEndpoint) pairUDP(ctx context.Context, id string, hints chan<- pairHint) {
	server, err := net.ListenUDP("udp4", &net.UDPAddr{Port: pairUDPPort})
	if err != nil {
		return
	}
	defer server.Close()
	client, err := net.ListenUDP("udp4", &net.UDPAddr{IP: ep.lan.IP})
	if err != nil {
		return
	}
	defer client.Close()
	done := make(chan struct{})
	go func() {
		defer diag.Catch()
		defer close(done)
		pairPackets(ctx, server, nil, func(data []byte, src *net.UDPAddr) {
			if len(data) != pairPacket || string(data[:4]) != "FP1?" || !ep.accepts(src.IP) {
				return
			}
			ep.writeReply(data, id)
			server.WriteToUDP(data, src)
		})
	}()
	var ask [pairPacket]byte
	copy(ask[:], "FP1?")
	pairPackets(ctx, client, func() {
		rand.Read(ask[4:20])
		client.WriteToUDP(ask[:], &net.UDPAddr{IP: broadcast(ep.lan), Port: pairUDPPort})
	}, func(data []byte, src *net.UDPAddr) {
		if src.Port != pairUDPPort || !ep.accepts(src.IP) {
			return
		}
		if h, ok := udpPairHint(data, ask[4:20], src.IP); ok {
			select {
			case hints <- h:
			default:
			}
		}
	})
	server.Close()
	<-done
}

func (ep pairEndpoint) writeReply(data []byte, id string) {
	copy(data, "FP1!")
	hex.Decode(data[20:48], []byte(id))
	binary.BigEndian.PutUint16(data[48:50], ep.addr.Port())
	copy(data[50:], ep.lan.IP.To4())
}

func udpPairHint(b, nonce []byte, ip net.IP) (pairHint, bool) {
	if len(b) != pairPacket || string(b[:4]) != "FP1!" || !bytes.Equal(b[4:20], nonce) ||
		!ip.Equal(net.IP(b[50:])) {
		return pairHint{}, false
	}
	port := binary.BigEndian.Uint16(b[48:50])
	a := netip.AddrFrom4([4]byte(b[50:]))
	return pairHint{id: hex.EncodeToString(b[20:48]), addr: netip.AddrPortFrom(a, port)}, port >= 1024 && a.IsPrivate()
}

func pairRecord(id string, addr netip.AddrPort, ttl uint32) dnsmessage.Message {
	label := "FK-" + id + "-4"
	if addr.Addr().Is6() {
		label = "FK-" + id + "-6"
	}
	name := dnsmessage.MustNewName(label + "." + pairService)
	host := dnsmessage.MustNewName(label + ".local.")
	rr := func(key dnsmessage.Name, body dnsmessage.ResourceBody) dnsmessage.Resource {
		return dnsmessage.Resource{Header: dnsmessage.ResourceHeader{Name: key, Class: dnsmessage.ClassINET, TTL: ttl}, Body: body}
	}
	records := []dnsmessage.Resource{
		rr(dnsmessage.MustNewName(pairService), &dnsmessage.PTRResource{PTR: name}),
		rr(name, &dnsmessage.SRVResource{Port: addr.Port(), Target: host}),
		rr(name, &dnsmessage.TXTResource{TXT: []string{"v=1"}}),
	}
	if addr.Addr().Is4() {
		records = append(records, rr(host, &dnsmessage.AResource{A: addr.Addr().As4()}))
	} else {
		records = append(records, rr(host, &dnsmessage.AAAAResource{AAAA: addr.Addr().As16()}))
	}
	return dnsmessage.Message{Header: dnsmessage.Header{Response: true, Authoritative: true}, Answers: records}
}

func (ep pairEndpoint) mdnsPairHint(msg dnsmessage.Message, src net.IP) (pairHint, bool) {
	var h pairHint
	if !msg.Response || len(msg.Answers)+len(msg.Additionals) > 32 {
		return h, false
	}
	records := append(msg.Answers, msg.Additionals...)
	for _, rr := range records {
		srv, ok := rr.Body.(*dnsmessage.SRVResource)
		if !ok || srv.Port < 1024 {
			continue
		}
		label, service, _ := strings.Cut(rr.Header.Name.String(), ".")
		if service != pairService || len(label) != 61 || !strings.HasPrefix(label, "FK-") ||
			srv.Target.String() != label+".local." {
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
			if ip.Is4() != ep.addr.Addr().Is4() || ip.Is4In6() || !ep.accepts(ip.AsSlice()) ||
				!src.Equal(ip.AsSlice()) && !(ip.Is6() && src.IsLinkLocalUnicast()) {
				continue
			}
			return pairHint{id: id, addr: netip.AddrPortFrom(ip, srv.Port), remove: rr.Header.TTL == 0 || r.Header.TTL == 0}, true
		}
	}
	return h, false
}

func (ep pairEndpoint) pairMDNS(ctx context.Context, id string, hints chan<- pairHint) {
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
	record := pairRecord(id, ep.addr, 10)
	data, err := record.Pack()
	if err != nil {
		return
	}
	if ctx.Err() != nil {
		return
	}
	defer func() {
		goodbye := pairRecord(id, ep.addr, 0)
		if b, err := goodbye.Pack(); err == nil {
			c.SetWriteDeadline(time.Now().Add(100 * time.Millisecond))
			c.WriteToUDP(b, group)
		}
	}()
	query := serviceQuery(pairService)
	var last time.Time
	pairPackets(ctx, c, func() {
		c.WriteToUDP(query, group)
		c.WriteToUDP(data, group)
		last = time.Now()
	}, func(packet []byte, src *net.UDPAddr) {
		if src.Port != 5353 || (!ep.accepts(src.IP) && !(family == "udp6" && src.IP.IsLinkLocalUnicast())) {
			return
		}
		var msg dnsmessage.Message
		if msg.Unpack(packet) != nil {
			return
		}
		if msg.Response {
			if h, ok := ep.mdnsPairHint(msg, src.IP); ok && h.id != id {
				select {
				case hints <- h:
				default:
				}
			}
			return
		}
		if time.Since(last) < 500*time.Millisecond {
			return
		}
		for _, q := range msg.Questions {
			for _, rr := range record.Answers {
				if strings.EqualFold(q.Name.String(), rr.Header.Name.String()) {
					c.WriteToUDP(data, group)
					last = time.Now()
					return
				}
			}
		}
	})
}

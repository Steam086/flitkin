package core

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"net"
	"net/netip"
	"strings"
	"sync"
	"time"

	"flitkin/internal/diag"
	"flitkin/internal/files"
	"golang.org/x/net/dns/dnsmessage"
	"golang.org/x/net/ipv4"
)

const desktopService = "_flitkin._udp.local."

var mdnsGroup = &net.UDPAddr{IP: net.IPv4(224, 0, 0, 251), Port: 5353}

type desktopServiceRecord struct {
	peer       lanPeer
	name, host dnsmessage.Name
}

func newRegistration(v lanPeer) desktopServiceRecord {
	var id [10]byte
	rand.Read(id[:])
	name := "FK-" + hex.EncodeToString(id[:])
	return desktopServiceRecord{v, dnsmessage.MustNewName(name + "." + desktopService), dnsmessage.MustNewName(name + ".local.")}
}

func (r desktopServiceRecord) message(ip net.IP, data []byte, ttl uint32) dnsmessage.Message {
	header := func(name dnsmessage.Name, t dnsmessage.Type) dnsmessage.ResourceHeader {
		return dnsmessage.ResourceHeader{Name: name, Type: t, Class: dnsmessage.ClassINET, TTL: ttl}
	}
	return dnsmessage.Message{
		Header: dnsmessage.Header{Response: true, Authoritative: true},
		Answers: []dnsmessage.Resource{
			{Header: header(dnsmessage.MustNewName(desktopService), dnsmessage.TypePTR), Body: &dnsmessage.PTRResource{PTR: r.name}},
			{Header: header(r.name, dnsmessage.TypeSRV), Body: &dnsmessage.SRVResource{Port: computerUDP, Target: r.host}},
			{Header: header(r.name, dnsmessage.TypeTXT), Body: &dnsmessage.TXTResource{TXT: []string{"fk5=" + base64.RawURLEncoding.EncodeToString(data)}}},
			{Header: header(r.host, dnsmessage.TypeA), Body: &dnsmessage.AResource{A: [4]byte(ip.To4())}},
		},
	}
}

func (r desktopServiceRecord) matches(q dnsmessage.Question) bool {
	name := q.Name.String()
	return (strings.EqualFold(name, desktopService) && (q.Type == dnsmessage.TypePTR || q.Type == dnsmessage.TypeALL)) ||
		strings.EqualFold(name, r.name.String()) || strings.EqualFold(name, r.host.String())
}

func (e *Engine) observeLAN(id string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.lanGeneration != 0 && e.lanID == id {
		return
	}
	e.lanGeneration++
	e.lanID = id
	for _, c := range e.phones {
		c.bleLANFailedAt = time.Time{}
	}
	e.recoverLAN(time.Now(), e.lanGeneration > 1)
}

func (e *Engine) advertiseLAN() {
	defer diag.Catch()
	e.networks.watch(e.ctx, e.advertiseChanged, nil, func(ctx context.Context) {
		nets := files.Interfaces()
		e.observeLAN(networkID(nets))
		peers := e.lanPeers()
		var wg sync.WaitGroup
		for _, n := range nets {
			if n.IP.To4() == nil {
				continue
			}
			var services []desktopServiceRecord
			for _, v := range peers {
				target := net.ParseIP(v.p.IP)
				if !v.p.isComputer() && target.To4() == nil {
					target = net.ParseIP(v.p.IPv4)
				}
				if !v.ctrl.lease.paused() {
					v.notify(n, target)
				}
				if v.role != joinerNotice && v.packet(n) != nil {
					services = append(services, newRegistration(v))
				}
			}
			if len(services) > 0 {
				wg.Go(func() { defer diag.Catch(); serveMDNS(ctx, n, services) })
			}
		}
		wg.Wait()
	})
}

func serveMDNS(ctx context.Context, n *net.IPNet, records []desktopServiceRecord) {
	iface, err := net.InterfaceByName(interfaceName(n.IP))
	if err != nil || iface.Flags&net.FlagMulticast == 0 {
		return
	}
	conn, err := net.ListenMulticastUDP("udp4", iface, mdnsGroup)
	if err != nil {
		return
	}
	defer conn.Close()
	pc := ipv4.NewPacketConn(conn)
	if pc.SetMulticastInterface(iface) != nil || pc.SetMulticastTTL(255) != nil {
		return
	}
	pc.SetMulticastLoopback(true)
	stop := context.AfterFunc(ctx, func() { conn.SetReadDeadline(time.Now()) })
	defer stop()
	send := func(r desktopServiceRecord, dst *net.UDPAddr, ttl uint32, q *dnsmessage.Message) {
		data := r.peer.packet(n)
		if ttl > 0 && data == nil {
			return
		}
		msg := r.message(n.IP, data, ttl)
		if q != nil && dst.Port != 5353 {
			msg.ID = q.ID
			msg.Questions = q.Questions
		}
		buf, err := msg.Pack()
		if err == nil && len(buf) < 1400 {
			conn.WriteToUDP(buf, dst)
		}
	}
	for _, r := range records {
		send(r, mdnsGroup, 60, nil)
	}
	defer func() {
		for _, r := range records {
			send(r, mdnsGroup, 0, nil)
		}
	}()
	var buf [4096]byte
	var window time.Time
	var count int
	for ctx.Err() == nil {
		size, src, err := conn.ReadFromUDP(buf[:])
		if err != nil {
			return
		}
		if !sameLAN(n, src.IP) || size < 12 || buf[2]&128 != 0 {
			continue
		}
		if time.Since(window) > time.Second {
			window = time.Now()
			count = 0
		}
		if count >= 32 {
			continue
		}
		count++
		var msg dnsmessage.Message
		if msg.Unpack(buf[:size]) != nil || msg.Response || len(msg.Questions) > 16 {
			continue
		}
		for _, r := range records {
			for _, q := range msg.Questions {
				if !r.matches(q) {
					continue
				}
				dst := mdnsGroup
				if src.Port != 5353 || q.Class&0x8000 != 0 {
					dst = src
				}
				ttl := uint32(60)
				if src.Port != 5353 {
					ttl = 10
				}
				send(r, dst, ttl, &msg)
				break
			}
		}
	}
}

func desktopHint(packet, key []byte, src net.IP, now time.Time) netip.AddrPort {
	var msg dnsmessage.Message
	if msg.Unpack(packet) != nil || !msg.Response {
		return netip.AddrPort{}
	}
	for _, rr := range append(msg.Answers, msg.Additionals...) {
		txt, ok := rr.Body.(*dnsmessage.TXTResource)
		if !ok || rr.Header.TTL == 0 || !strings.HasSuffix(strings.ToLower(rr.Header.Name.String()), "."+desktopService) {
			continue
		}
		for _, s := range txt.TXT {
			if !strings.HasPrefix(s, "fk5=") {
				continue
			}
			data, err := base64.RawURLEncoding.DecodeString(s[4:])
			if err == nil {
				if a := readNotice(data, key, inviterNotice, src, now); a.IsValid() {
					return a
				}
			}
		}
	}
	return netip.AddrPort{}
}

func findDesktopMDNS(ctx context.Context, nets []*net.IPNet, key []byte) netip.AddrPort {
	select {
	case <-ctx.Done():
		return netip.AddrPort{}
	case <-time.After(200 * time.Millisecond):
	}
	ctx, cancel := context.WithTimeout(ctx, 1200*time.Millisecond)
	defer cancel()
	var wg sync.WaitGroup
	var result netip.AddrPort
	var first sync.Once
	for _, n := range nets {
		if n.IP.To4() == nil {
			continue
		}
		wg.Go(func() {
			defer diag.Catch()
			c, err := net.ListenUDP("udp4", &net.UDPAddr{IP: n.IP})
			if err != nil {
				return
			}
			defer c.Close()
			stop := context.AfterFunc(ctx, func() { c.Close() })
			defer stop()
			if iface, err := net.InterfaceByName(interfaceName(n.IP)); err == nil {
				pc := ipv4.NewPacketConn(c)
				pc.SetMulticastInterface(iface)
				pc.SetMulticastTTL(255)
			}
			if _, err := c.WriteToUDP(serviceQuery(desktopService), mdnsGroup); err != nil {
				return
			}
			var buf [4096]byte
			for range 32 {
				size, src, err := c.ReadFromUDP(buf[:])
				if err != nil {
					return
				}
				if src.Port != 5353 || !sameLAN(n, src.IP) {
					continue
				}
				addr := desktopHint(buf[:size], key, src.IP, time.Now())
				if addr.IsValid() {
					first.Do(func() { result = addr; cancel() })
					return
				}
			}
		})
	}
	wg.Wait()
	return result
}

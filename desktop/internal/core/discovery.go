package core

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"net"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/dns/dnsmessage"

	"flitkin/internal/diag"
)

func tag(key []byte, label string, parts ...[]byte) []byte {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(label))
	for _, part := range parts {
		mac.Write(part)
	}
	return mac.Sum(nil)
}

func query(key, nonce []byte) []byte {
	return append(append([]byte("FK3?"), nonce...), tag(key, "FlitKin/3/find", nonce)...)
}

func reply(data, key, nonce []byte, source net.IP) []string {
	if len(data) != 52 || len(key) != 32 || !source.Equal(net.IP(data[:4])) ||
		!hmac.Equal(data[20:], tag(key, "FlitKin/3/here", nonce, data[:20])) {
		return nil
	}
	return []string{source.String(), net.IP(data[4:20]).String()}
}

const service = "_flitkin._tcp.local."

func browseQuery() []byte { return serviceQuery(service) }
func serviceQuery(name string) []byte {
	msg := dnsmessage.Message{Questions: []dnsmessage.Question{{
		Name: dnsmessage.MustNewName(name), Type: dnsmessage.TypePTR, Class: dnsmessage.ClassINET,
	}}}
	b, _ := msg.Pack()
	return b
}

func bonjour(packet []byte, source net.IP) []string {
	var msg dnsmessage.Message
	if msg.Unpack(packet) != nil || !msg.Response {
		return nil
	}
	for _, rr := range append(msg.Answers, msg.Additionals...) {
		txt, ok := rr.Body.(*dnsmessage.TXTResource)
		if !ok || rr.Header.TTL == 0 || !strings.HasSuffix(strings.ToLower(rr.Header.Name.String()), "."+service) {
			continue
		}
		for _, v := range txt.TXT {
			if len(v) != 68 || !strings.HasPrefix(v, "fk1=") {
				continue
			}
			b, err := base64.RawURLEncoding.DecodeString(v[4:])
			if err != nil || len(b) != 48 {
				continue
			}
			v4, v6 := net.IP(b[12:16]), net.IP(b[16:32])
			if v4.IsPrivate() && (source.Equal(v4) || source.Equal(v6)) {
				return []string{v4.String(), v6.String()}
			}
		}
	}
	return nil
}

func broadcast(n *net.IPNet) net.IP {
	ip := n.IP.Mask(n.Mask).To4()
	for i := range ip {
		ip[i] |= ^n.Mask[len(n.Mask)-4+i]
	}
	return ip
}

func discoveredRoutes(nets []*net.IPNet, receivedOn *net.IPNet, addresses []string, method string) []route {
	allowed := cachedPeer
	if method == "mdns" {
		allowed = sameLAN
	}
	return phoneRoutes(nets, addresses, receivedOn.IP, allowed)
}

func discover(ctx context.Context, nets []*net.IPNet, secret string, emit func(phoneRoute)) {
	key, _ := hex.DecodeString(secret)
	nonce := make([]byte, 16)
	rand.Read(nonce)
	publish := func(n *net.IPNet, addresses []string, method string) {
		for _, r := range discoveredRoutes(nets, n, addresses, method) {
			emit(phoneRoute{r, method})
		}
	}
	var wg sync.WaitGroup
	for _, n := range nets {
		if ctx.Err() != nil {
			break
		}
		wg.Go(func() {
			defer diag.Catch()
			conn, err := net.ListenUDP("udp", &net.UDPAddr{IP: n.IP})
			if err != nil {
				return
			}
			defer conn.Close()
			stop := context.AfterFunc(ctx, func() { conn.Close() })
			defer stop()
			deadline := time.Now().Add(1200 * time.Millisecond)
			conn.SetDeadline(deadline)
			mdns := &net.UDPAddr{IP: net.ParseIP("224.0.0.251"), Port: 5353}
			if n.IP.To4() != nil {
				if len(key) == 32 {
					conn.WriteToUDP(query(key, nonce), &net.UDPAddr{IP: broadcast(n), Port: 27483})
				}
			} else {
				mdns.IP = net.ParseIP("ff02::fb")
				mdns.Zone = interfaceName(n.IP)
				if mdns.Zone == "" {
					return
				}
			}
			delayed := n.IP.To4() != nil && len(key) == 32
			multicastAt := time.Now().Add(phoneStagger)
			if delayed {
				conn.SetReadDeadline(multicastAt)
			} else {
				conn.WriteToUDP(browseQuery(), mdns)
			}
			var buf [4096]byte
			for range 32 {
				size, src, err := conn.ReadFromUDP(buf[:])
				if delayed && !time.Now().Before(multicastAt) {
					delayed = false
					conn.SetReadDeadline(deadline)
					conn.WriteToUDP(browseQuery(), mdns)
					if err != nil && ctx.Err() == nil {
						continue
					}
				}
				if err != nil {
					return
				}
				if !sameLAN(n, src.IP) {
					continue
				}
				switch src.Port {
				case 27483:
					if found := reply(buf[:size], key, nonce, src.IP); found != nil {
						publish(n, found, "udp")
						return
					}
				case 5353:
					if found := bonjour(buf[:size], src.IP); found != nil {
						publish(n, found, "mdns")
					}
				}
			}
		})
	}
	wg.Wait()
}

func interfaceName(ip net.IP) string {
	links, _ := net.Interfaces()
	for _, link := range links {
		addrs, _ := link.Addrs()
		for _, addr := range addrs {
			if n, ok := addr.(*net.IPNet); ok && ip.Equal(n.IP) {
				return link.Name
			}
		}
	}
	return ""
}

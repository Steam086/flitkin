package core

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"encoding/hex"
	"net"
	"net/netip"
	"sync"
	"time"

	"flitkin/internal/diag"
	"flitkin/internal/files"
)

const computerUDP = 27483

func computerQuery(key, nonce []byte) []byte {
	return append(append([]byte("FK5?"), nonce...), tag(key, "FlitKin/5/find", nonce)...)
}

func computerReply(key, nonce []byte, src net.IP, addr *net.TCPAddr) []byte {
	body := make([]byte, 4, 54)
	copy(body, src.To4())
	body = append(body, encodeEndpoint(addr)...)
	return append(body, tag(key, "FlitKin/5/here", nonce, body)...)
}

func readComputerReply(buf, key, nonce []byte, src net.IP) netip.AddrPort {
	if len(buf) != 54 || len(key) != 32 || !src.Equal(net.IP(buf[:4])) || !hmac.Equal(buf[22:], tag(key, "FlitKin/5/here", nonce, buf[:22])) {
		return netip.AddrPort{}
	}
	addr := decodeEndpoint(buf[4:22])
	if addr.Addr().Is4() && !src.Equal(net.IP(addr.Addr().AsSlice())) {
		return netip.AddrPort{}
	}
	return addr
}

func discoverComputer(ctx context.Context, nets []*net.IPNet, key []byte) netip.AddrPort {
	ctx, cancel := context.WithTimeout(ctx, 1200*time.Millisecond)
	defer cancel()
	var nonce [16]byte
	rand.Read(nonce[:])
	query := computerQuery(key, nonce[:])
	var wg sync.WaitGroup
	var result netip.AddrPort
	var first sync.Once
	for _, n := range nets {
		if n.IP.To4() == nil || ctx.Err() != nil {
			continue
		}
		wg.Go(func() {
			defer diag.Catch()
			conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: n.IP})
			if err != nil {
				return
			}
			defer conn.Close()
			stop := context.AfterFunc(ctx, func() { conn.Close() })
			defer stop()
			if _, err := conn.WriteToUDP(query, &net.UDPAddr{IP: broadcast(n), Port: computerUDP}); err != nil {
				return
			}
			var buf [55]byte
			for range 32 {
				size, src, err := conn.ReadFromUDP(buf[:])
				if err != nil {
					return
				}
				if src.Port != computerUDP || !sameLAN(n, src.IP) {
					continue
				}
				addr := readComputerReply(buf[:size], key, nonce[:], src.IP)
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

func (e *Engine) signalLAN() {
	select {
	case e.advertiseChanged <- struct{}{}:
	default:
	}
	select {
	case e.lanChanged <- struct{}{}:
	default:
	}
}

func (e *Engine) listenComputerQueries() {
	defer diag.Catch()
	var conn *net.UDPConn
	var done chan struct{}
	closeSocket := func() {
		if conn != nil {
			conn.Close()
			<-done
			conn, done = nil, nil
		}
	}
	defer closeSocket()
	for e.ctx.Err() == nil {
		var retry <-chan time.Time
		e.mu.Lock()
		active := false
		for _, ctrl := range e.phones {
			if ctrl.listener != nil || !ctrl.phone.isInviter() && ctrl.phone.Policy != "tail" && ctrl.phone.Discovery != "" {
				active = true
				break
			}
		}
		e.mu.Unlock()
		if active && conn == nil {
			l, err := net.ListenUDP("udp", &net.UDPAddr{Port: computerUDP})
			if err != nil {
				l, err = net.ListenUDP("udp4", &net.UDPAddr{Port: computerUDP})
			}
			if err != nil {
				retry = time.After(3 * time.Second)
			} else {
				conn = l
				done = make(chan struct{})
				go func() {
					defer diag.Catch()
					defer close(done)
					e.answerComputers(l)
				}()
			}
		} else if !active && conn != nil {
			closeSocket()
		}
		select {
		case <-e.ctx.Done():
			return
		case <-e.lanChanged:
		case <-done:
			closeSocket()
			select {
			case <-e.ctx.Done():
				return
			case <-time.After(time.Second):
			}
		case <-retry:
		}
	}
}

func (e *Engine) answerComputers(l *net.UDPConn) {
	var buf [noticeSize + 1]byte
	var window time.Time
	var count int
	for {
		size, src, err := l.ReadFromUDP(buf[:])
		if err != nil {
			return
		}
		if src.Port == 0 {
			continue
		}
		if src.IP.To4() == nil {
			if size != noticeSize || buf[4] != mobileNotice6 || src.IP[0]&0xe0 != 0x20 {
				continue
			}
		} else if !src.IP.IsPrivate() || (size != 52 || string(buf[:4]) != "FK5?") && size != noticeSize {
			continue
		}
		now := time.Now()
		if now.Sub(window) >= time.Second {
			window, count = now, 0
		}
		if count >= 32 {
			continue
		}
		count++
		if size == noticeSize {
			e.receiveNotice(buf[:size], src.IP, now)
			continue
		}
		candidate, key, addr := e.matchComputer(buf[:size], now)
		if addr == nil {
			continue
		}
		for _, n := range files.Interfaces() {
			if n.IP.To4() == nil || !sameLAN(n, src.IP) {
				continue
			}
			if addr.IP.To4() != nil {
				if !addr.IP.Equal(n.IP) {
					continue
				}
			} else if name := interfaceName(addr.IP); name == "" || name != interfaceName(n.IP) {
				continue
			}
			e.mu.Lock()
			active := candidate.ctx.Err() == nil && candidate.listener != nil && candidate.listener.Addr() == addr
			if active {
				candidate.lastReply = now
			}
			e.mu.Unlock()
			if active {
				l.WriteToUDP(computerReply(key, buf[4:20], n.IP, addr), src)
			}
			break
		}
	}
}

func (e *Engine) matchComputer(query []byte, now time.Time) (*controller, []byte, *net.TCPAddr) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, ctrl := range e.phones {
		if ctrl.listener == nil || ctrl.ctx.Err() != nil || ctrl.phone.expired() || ctrl.phone.Policy == "tail" || now.Sub(ctrl.lastReply) < 500*time.Millisecond {
			continue
		}
		key, err := hex.DecodeString(ctrl.phone.Discovery)
		if err != nil || len(key) != 32 || !hmac.Equal(query[20:], tag(key, "FlitKin/5/find", query[4:20])) {
			continue
		}
		return ctrl, key, ctrl.listener.Addr().(*net.TCPAddr)
	}
	return nil, nil, nil
}

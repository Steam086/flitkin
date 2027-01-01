package core

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/subtle"
	"crypto/tls"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"time"

	"flitkin/internal/api"
	"flitkin/internal/diag"
	"flitkin/internal/files"
	"flitkin/internal/i18n"
)

const reconnectMagic = "FKR1"

type nearbyListener struct {
	*net.TCPListener
	network *net.IPNet
}

func (n nearbyListener) appendTo(buf []byte) []byte {
	ip := n.network.IP
	if v4 := ip.To4(); v4 != nil {
		ip = v4
	}
	buf = append(buf, byte(len(ip)))
	buf = append(buf, ip...)
	return binary.BigEndian.AppendUint16(buf, uint16(n.Addr().(*net.TCPAddr).Port))
}

func uuidText(id []byte) string {
	return fmt.Sprintf("%x-%x-%x-%x-%x", id[:4], id[4:6], id[6:8], id[8:10], id[10:16])
}

func nearbyRecord(key, service, packet []byte) (string, []byte) {
	id := tag(key, "FlitKin/nearby/id", service)
	block, err := aes.NewCipher(tag(key, "FlitKin/nearby/key"))
	if err != nil {
		panic(err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		panic(err)
	}
	return uuidText(id), aead.Seal(nil, service[4:], packet, service)
}

type nearbySession struct {
	e         *Engine
	token     [16]byte
	peers     map[string]*controller
	committed bool
}

func (e *Engine) Rediscover(parent context.Context, pin string, show func(api.Nearby)) (api.Device, error) {
	if pin == "" {
		defer e.useForegroundBLE()()
	}
	return e.rediscover(parent, pin, nil, show)
}

func (e *Engine) rediscover(parent context.Context, pin string, target *controller, show func(api.Nearby)) (device api.Device, result error) {
	mode := diag.LANStage("ble")
	if pin != "" {
		mode = "qr"
	}
	trace := diag.StartLANContext(parent, diag.LANNearby, mode)
	stage := diag.LANStage("listen")
	var stopped error
	defer func() {
		if stopped != nil {
			trace.End(stage, 0, stopped)
		} else {
			trace.End(stage, 0, result)
		}
	}()
	var empty api.Device
	session := &nearbySession{e: e, peers: make(map[string]*controller)}
	rand.Read(session.token[:])
	info := api.Nearby{Until: time.Now().Add(recoveryWindow)}
	if deadline, ok := parent.Deadline(); target != nil && ok && deadline.Before(info.Until) {
		info.Until = deadline
	}
	var service [16]byte
	if pin == "" {
		copy(service[:], "FKB\x01")
		rand.Read(service[4:])
		info.Service = uuidText(service[:])
		info.Records = make(map[string][]byte)
	}
	returns := make(map[string]*nearbyReturn)
	var listeners []nearbyListener
	packet := []byte(reconnectMagic)
	desktopPin, _ := hex.DecodeString(fingerprint(e.d.cert.Certificate[0]))
	packet = append(packet, desktopPin...)
	packet = binary.BigEndian.AppendUint64(packet, uint64(info.Until.Unix()))
	packet = append(packet, session.token[:]...)
	var v4, v6 int
	for _, n := range phoneLANs(files.Interfaces(), nil) {
		count := &v6
		if n.IP.To4() != nil {
			count = &v4
		}
		if *count >= 4 {
			continue
		}
		tcp, err := listenPhoneLAN(parent, n.IP)
		trace.Listener(lanFamily(n.IP), "listen", err)
		if err != nil {
			continue
		}
		entry := nearbyListener{tcp, n}
		listeners = append(listeners, entry)
		packet = entry.appendTo(packet)
		*count++
	}
	if len(listeners) == 0 {
		return empty, errors.New(i18n.Wire("nearby.network"))
	}
	ctx, cancel := context.WithDeadline(parent, info.Until)
	var jobs sync.WaitGroup
	defer func() {
		cancel()
		for _, l := range listeners {
			l.Close()
		}
		jobs.Wait()
	}()
	stage = "eligible"
	e.mu.Lock()
	for id, c := range e.phones {
		if target != nil && (c != target || ctx.Err() != nil || !e.offlinePhone(c)) {
			continue
		}
		if c.phone.isComputer() || c.phone.Policy == "tail" || c.phone.expired() || (pin != "" && id != pin) {
			continue
		}
		if pin == "" {
			if c.state.Online || target == nil && c.state.Parked {
				continue
			}
			key, err := hex.DecodeString(e.d.latest(c.phone).Discovery)
			if err != nil || len(key) != 32 {
				continue
			}
			name, record := nearbyRecord(key, service[:], packet)
			info.Records[name] = record
			returns[name] = &nearbyReturn{pin: id, key: key}
		} else {
			info.Code = reconnectMagic + "|" + base64.RawURLEncoding.EncodeToString(packet)
		}
		session.peers[id] = c
	}
	e.mu.Unlock()
	if len(session.peers) == 0 {
		return empty, errors.New(i18n.Wire("nearby.notFound"))
	}
	done := make(chan api.Device, 1)
	if pin == "" {
		info.ReplyID = uuidText(append([]byte("FKB\x02"), service[4:]...))
		inbox := make(chan []byte, 8)
		info.Reply = func(packet []byte) {
			if len(packet) != api.NearbyReplySize || ctx.Err() != nil {
				return
			}
			select {
			case inbox <- append([]byte(nil), packet...):
			default:
			}
		}
		jobs.Go(func() {
			defer diag.Catch()
			session.serveReturns(ctx, service[:], returns, inbox, done)
		})
	}
	limit := make(chan struct{}, 12)
	for _, l := range listeners {
		jobs.Go(func() {
			defer diag.Catch()
			for ctx.Err() == nil {
				raw, err := l.AcceptTCP()
				if err != nil {
					if ctx.Err() == nil {
						trace.Listener(lanFamily(l.network.IP), "accept", err)
					}
					return
				}
				attempt := trace.Start(lanFamily(l.network.IP))
				if !cachedPeer(l.network, raw.RemoteAddr().(*net.TCPAddr).IP) {
					attempt.End("scope", errUnknown)
					raw.Close()
					continue
				}
				select {
				case limit <- struct{}{}:
					jobs.Go(func() {
						defer diag.Catch()
						defer func() { <-limit }()
						defer raw.Close()
						if p, ok := session.accept(ctx, raw, attempt); ok {
							done <- p
						}
					})
				default:
					attempt.End("capacity", errors.New("busy"))
					raw.Close()
				}
			}
		})
	}
	stage = "wait"
	show(info)
	select {
	case p := <-done:
		e.mu.Lock()
		e.wakeBatch(session.peers[p.Pin])
		e.mu.Unlock()
		stage = "committed"
		return p, nil
	case <-ctx.Done():
		stopped = ctx.Err()
		if pin == "" {
			return empty, errors.New(i18n.Wire("nearby.reconnectHint"))
		}
		return empty, errors.New(i18n.Wire("nearby.timeout"))
	}
}

func (s *nearbySession) accept(ctx context.Context, raw net.Conn, attempt diag.Attempt) (api.Device, bool) {
	var empty api.Device
	e := s.e
	stop := context.AfterFunc(ctx, func() { raw.Close() })
	defer stop()
	raw.SetDeadline(time.Now().Add(8 * time.Second))
	conn := tls.Server(raw, &tls.Config{MinVersion: tls.VersionTLS13, NextProtos: []string{phoneDataALPN}, Certificates: []tls.Certificate{e.d.cert},
		ClientAuth: tls.RequireAnyClientCert, VerifyConnection: func(cs tls.ConnectionState) error {
			if cs.NegotiatedProtocol != phoneDataALPN || len(cs.PeerCertificates) != 1 || s.peers[fingerprint(cs.PeerCertificates[0].Raw)] == nil {
				return errUnknown
			}
			return nil
		}})
	if err := conn.Handshake(); err != nil {
		attempt.End("tls", err)
		return empty, false
	}
	c := acceptOpen(conn, phoneCallback)
	if c == nil {
		attempt.End("hello", errUnknown)
		return empty, false
	}
	var hello [20]byte
	if _, err := io.ReadFull(conn, hello[:]); err != nil {
		stage := diag.LANStage("tls")
		if conn.ConnectionState().HandshakeComplete {
			stage = "hello"
		}
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		attempt.End(stage, err)
		return empty, false
	}
	if string(hello[:4]) != reconnectMagic || subtle.ConstantTimeCompare(hello[4:], s.token[:]) != 1 {
		attempt.End("ticket", errUnknown)
		return empty, false
	}
	pin := fingerprint(conn.ConnectionState().PeerCertificates[0].Raw)
	ctrl := s.peers[pin]
	if ctrl.ctx.Err() != nil {
		attempt.End("controller", ctrl.ctx.Err())
		return empty, false
	}
	r := route{raw.LocalAddr().(*net.TCPAddr).IP, raw.RemoteAddr().(*net.TCPAddr).IP}
	// Verify the phone on the LAN listener. Ignore targets supplied in the payload.
	callback, err := e.d.dialPhone(ctx, pin, r)
	if err != nil {
		attempt.End(dialStage(err, true), err)
		return empty, false
	}
	probe, err := callback.beginPhone(ctx, phoneCallback)
	if err != nil {
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		attempt.End("callback_protocol", err)
		return empty, false
	}
	probe.Close()
	p, err := s.commit(ctx, pin, probe, nil)
	if err != nil {
		attempt.End("commit", err)
		return empty, false
	}
	err = c.ready()
	attempt.End("ack", err)
	return p, true
}

func (s *nearbySession) commit(ctx context.Context, pin string, probe *channel, replyKey []byte) (api.Device, error) {
	e := s.e
	e.mu.Lock()
	defer e.mu.Unlock()
	ctrl := s.peers[pin]
	if s.committed || ctx.Err() != nil || ctrl == nil || e.phones[pin] != ctrl || ctrl.ctx.Err() != nil ||
		replyKey != nil && (ctrl.state.Online || e.d.receivingLAN(pin)) {
		return api.Device{}, context.Canceled
	}
	e.d.pairs.Lock()
	defer e.d.pairs.Unlock()
	p, err := e.d.readPair(pin)
	if err != nil || p.isComputer() || p.Policy == "tail" || p.expired() ||
		replyKey != nil && p.Discovery != hex.EncodeToString(replyKey) {
		return api.Device{}, errUnknown
	}
	r := probe.route
	p.IP, p.IPv4 = r.remote.String(), probe.v4.String()
	if r.remote.To4() == nil {
		p.IPv6 = p.IP
	}
	if err := e.d.save(p); err != nil {
		return api.Device{}, err
	}
	e.d.phonePaths.Store(pin, r)
	ctrl.recordLAN("nearby", ctrl.phone.IP, p.IP, ctrl.lost)
	ctrl.phone = p
	s.committed = true
	if (!ctrl.state.Online || !ctrl.lan.remote.Equal(r.remote)) && !e.d.receivingLAN(pin) {
		ctrl.lease.resume()
		select {
		case ctrl.refreshLAN <- struct{}{}:
		default:
		}
	}
	return public(p), nil
}

func (d *desktop) receivingLAN(pin string) bool {
	return d.receivingFrom(pin, i18n.Wire("route.lan"))
}

func (d *desktop) receivingFrom(pin, via string) bool {
	busy := false
	d.incoming.Range(func(key, _ any) bool {
		file := key.(*incomingFile)
		busy = file.pin == pin && (via == "" || file.via == via)
		return !busy
	})
	return busy
}

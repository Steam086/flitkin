package core

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/hex"
	"errors"
	"net"
	"slices"
	"time"

	"flitkin/internal/api"
	"flitkin/internal/diag"
	"flitkin/internal/files"
)

type nearbyReturn struct {
	pin  string
	key  []byte
	seen [][12]byte
}

func (v *nearbyReturn) open(service, token, packet []byte) []byte {
	if len(packet) != api.NearbyReplySize || len(v.seen) >= 4 || len(v.key) != 32 {
		return nil
	}
	nonce := [12]byte(packet[16:28])
	if slices.Contains(v.seen, nonce) {
		return nil
	}
	block, err := aes.NewCipher(tag(v.key, "FlitKin/nearby/return", service))
	if err != nil {
		return nil
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil
	}
	body, err := aead.Open(nil, nonce[:], packet[28:], token)
	if err != nil {
		return nil
	}
	v.seen = append(v.seen, nonce)
	return body
}

func returnRoutes(nets []*net.IPNet, body []byte) []phoneRoute {
	if len(body) != 36 {
		return nil
	}
	var ips []string
	for _, ip := range []net.IP{body[4:20], body[:4], body[20:]} {
		if len(ip) == 16 && ip.To4() != nil || !ip.IsGlobalUnicast() ||
			slices.ContainsFunc(nets, func(n *net.IPNet) bool { return n.IP.Equal(ip) }) {
			continue
		}
		ips = append(ips, ip.String())
	}
	var out []phoneRoute
	for _, r := range phoneRoutes(nets, ips, nil, cachedPeer) {
		out = append(out, phoneRoute{r, "nearby"})
	}
	return out
}

func (s *nearbySession) serveReturns(ctx context.Context, service []byte, peers map[string]*nearbyReturn, inbox <-chan []byte, done chan<- api.Device) {
	for {
		select {
		case <-ctx.Done():
			return
		case packet := <-inbox:
			if len(packet) != api.NearbyReplySize {
				continue
			}
			v := peers[uuidText(packet[:16])]
			if v == nil {
				continue
			}
			body := v.open(service, s.token[:], packet)
			if body == nil {
				continue
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(500 * time.Millisecond):
			}
			if p, err := s.recoverReturn(ctx, v, returnRoutes(files.Interfaces(), body)); err == nil {
				done <- p
				return
			}
		}
	}
}

func (s *nearbySession) recoverReturn(ctx context.Context, v *nearbyReturn, targets []phoneRoute) (_ api.Device, result error) {
	trace := diag.StartLAN(diag.LANProbe, "ble_return")
	stage := diag.LANStage("policy")
	defer func() { trace.End(stage, 0, result) }()
	ctrl := s.peers[v.pin]
	p, err := s.e.d.readPair(v.pin)
	if err != nil || ctx.Err() != nil || ctrl == nil || ctrl.ctx.Err() != nil || p.isComputer() || p.expired() ||
		p.Policy == "tail" || p.Discovery != hex.EncodeToString(v.key) {
		return api.Device{}, errUnknown
	}
	stage = "race"
	if len(targets) == 0 {
		return api.Device{}, errUnknown
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	stop := context.AfterFunc(ctrl.ctx, cancel)
	defer stop()
	// A network change and the next probe can share a clock tick.
	s.e.mu.Lock()
	generation := s.e.lanGeneration
	started := time.Now()
	s.e.mu.Unlock()
	conn, err := racePhone(ctx, targets, func(context.Context, func(phoneRoute)) {}, func(ctx context.Context, r route) (*channel, error) {
		attempt := trace.Start(lanFamily(r.remote))
		c, err := s.e.d.dialPhone(ctx, v.pin, r)
		attempt.End(dialStage(err, true), err)
		return c, err
	})
	if err != nil {
		var handshake *phoneHandshakeError
		if !errors.As(err, &handshake) {
			s.e.mu.Lock()
			if ctx.Err() == nil && !s.committed && generation == s.e.lanGeneration &&
				s.e.phones[v.pin] == ctrl && s.e.offlinePhone(ctrl) {
				ctrl.bleLANFailedAt = started
			}
			s.e.mu.Unlock()
		}
		return api.Device{}, err
	}
	stage = "protocol"
	probe, err := conn.beginPhone(ctx, phoneCallback)
	if err != nil {
		return api.Device{}, err
	}
	probe.Close()
	stage = "committed"
	return s.commit(ctx, v.pin, probe, v.key)
}

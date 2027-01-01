package core

import (
	"context"
	"crypto/tls"
	"encoding/hex"
	"io"
	"net"
	"slices"
	"sync"
	"time"

	"flitkin/internal/api"
)

const phoneDiscoveryALPN = "flitkin-phone-discover/1"

type phoneDiscovery struct {
	localID  string
	requests <-chan string
	mu       sync.Mutex
	phones   []*nearbyPhone
}

type nearbyPhone struct {
	candidate api.PairCandidate
	request   chan struct{}
}

// Only the discovery protocol can connect without disclosing a client identity.
func configurePhoneDiscovery(config *tls.Config) {
	discovery := config.Clone()
	discovery.ClientAuth = tls.NoClientCert
	discovery.NextProtos = []string{phoneDiscoveryALPN}
	discovery.SessionTicketsDisabled = true
	config.GetConfigForClient = func(hello *tls.ClientHelloInfo) (*tls.Config, error) {
		if len(hello.SupportedProtos) == 1 && hello.SupportedProtos[0] == phoneDiscoveryALPN {
			return discovery, nil
		}
		return nil, nil
	}
}

func (p *phoneDiscovery) register(c *tls.Conn, local *net.IPNet, challenge []byte) *nearbyPhone {
	var msg [45]byte
	if _, err := io.ReadFull(c, msg[:]); err != nil || hex.EncodeToString(msg[:28]) != p.localID {
		return nil
	}
	remote := c.RemoteAddr().(*net.TCPAddr)
	switch msg[44] {
	case 0:
		if !sameLAN(local, remote.IP) {
			return nil
		}
	case 1:
		if !blePairSource(local, remote.IP, challenge) || !readBeaconProof(c, challenge) {
			return nil
		}
	default:
		return nil
	}
	id := hex.EncodeToString(msg[28:44])
	phone := &nearbyPhone{candidate: api.PairCandidate{ID: id, Phone: remote.AddrPort().Addr().Unmap()}, request: make(chan struct{}, 1)}
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.phones) >= 16 || slices.ContainsFunc(p.phones, func(other *nearbyPhone) bool { return other.candidate.ID == id }) {
		return nil
	}
	p.phones = append(p.phones, phone)
	return phone
}

func (p *phoneDiscovery) serve(ctx context.Context, c *tls.Conn, phone *nearbyPhone) {
	defer func() {
		p.mu.Lock()
		p.phones = slices.DeleteFunc(p.phones, func(other *nearbyPhone) bool { return other == phone })
		p.mu.Unlock()
		c.NetConn().Close()
	}()
	stop := context.AfterFunc(ctx, func() { c.NetConn().Close() })
	defer stop()
	tick := time.NewTicker(3 * time.Second)
	defer tick.Stop()
	var status byte
	for {
		c.SetDeadline(time.Now().Add(5 * time.Second))
		if _, err := c.Write([]byte{status}); err != nil {
			return
		}
		var echo [1]byte
		if _, err := io.ReadFull(c, echo[:]); err != nil || echo[0] != status {
			return
		}
		if status == 1 {
			p.mu.Lock()
			phone.candidate.Requested = true
			p.mu.Unlock()
		}
		select {
		case <-ctx.Done():
			return
		case <-phone.request:
			status = 1
		case <-tick.C:
		}
	}
}

func (p *phoneDiscovery) request(id string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, phone := range p.phones {
		if phone.candidate.ID == id && !phone.candidate.Requested {
			select {
			case phone.request <- struct{}{}:
			default:
			}
		}
	}
}

func (p *phoneDiscovery) appendTo(list []api.PairCandidate) []api.PairCandidate {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, phone := range p.phones {
		list = append(list, phone.candidate)
	}
	return list
}

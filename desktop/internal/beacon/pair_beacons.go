package beacon

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"net"
	"net/netip"
	"slices"
	"time"

	"flitkin/internal/api"
)

// FKP1 has a 56-byte prefix and one or both IPv4 (7) and IPv6 (19) endpoints.
const (
	pairBeaconMin = 56 + 7
	pairBeaconMax = 56 + 7 + 19
)

func LocalID(nonce, pin string) string {
	sum := sha256.Sum256([]byte("FlitKin/pair/1|" + nonce + "|" + pin))
	return nonce + hex.EncodeToString(sum[:12])
}

func MatchesLocalID(id, pin string) bool {
	return len(id) == 56 && LocalID(id[:32], pin) == id
}

func BroadcastIPv4(n *net.IPNet) net.IP {
	ip := n.IP.Mask(n.Mask).To4()
	for i := range ip {
		ip[i] |= ^n.Mask[len(n.Mask)-4+i]
	}
	return ip
}

func sameLAN(n *net.IPNet, peer net.IP) bool {
	if n.IP.To4() != nil {
		return n.Contains(peer) && (peer.IsPrivate() || n.IP.IsLoopback() && peer.IsLoopback())
	}
	return peer.To4() == nil && (&net.IPNet{IP: n.IP, Mask: net.CIDRMask(48, 128)}).Contains(peer)
}

func AcceptsLAN(lan *net.IPNet, ip net.IP) bool {
	if lan.IP.Equal(ip) || !sameLAN(lan, ip) {
		return false
	}
	if ip.To4() == nil {
		return ip[0]&0xe0 == 0x20
	}
	return !ip.Equal(BroadcastIPv4(lan)) && !ip.Equal(lan.IP.Mask(lan.Mask))
}

// PairBeacons supplements LAN discovery only while a nearby invitation is open.
type PairBeacons []pairBeaconResult

type pairBeaconResult struct {
	peer  api.PairCandidate
	until time.Time
}

var pairSightingLifetime = 10 * time.Second

func (b *PairBeacons) Observe(service [16]byte, data []byte, now time.Time, nets []*net.IPNet, self string, known []api.Device) {
	if len(data) < pairBeaconMin || len(data) > pairBeaconMax || string(data[:4]) != "FKP1" || string(service[:4]) != "FKP\x01" || !bytes.Equal(service[4:], data[4:16]) {
		return
	}
	until := time.Unix(int64(binary.BigEndian.Uint64(data[32:40])), 0)
	if !until.After(now) || until.After(now.Add(150*time.Second)) {
		return
	}
	peer := api.PairCandidate{ID: hex.EncodeToString(data[4:32])}
	if MatchesLocalID(peer.ID, self) || slices.ContainsFunc(known, func(d api.Device) bool { return MatchesLocalID(peer.ID, d.Pin) }) {
		return
	}
	// The desktop join uses the original LAN protocol. Never extend its routing scope.
	var seen4, seen6 bool
	for rest := data[56:]; len(rest) > 0; {
		size := int(rest[0])
		if size != 4 && size != 16 || len(rest) < size+3 {
			return
		}
		addr, _ := netip.AddrFromSlice(rest[1 : 1+size])
		port := binary.BigEndian.Uint16(rest[1+size:])
		rest = rest[3+size:]
		dst := &peer.V4
		if addr.Is4() {
			if seen4 || !addr.IsPrivate() {
				return
			}
			seen4 = true
		} else {
			if seen6 || addr.As16()[0]&0xe0 != 0x20 {
				return
			}
			seen6 = true
			dst = &peer.V6
		}
		if port < 1024 {
			return
		}
		for _, n := range nets {
			if AcceptsLAN(n, addr.AsSlice()) {
				*dst = netip.AddrPortFrom(addr, port)
				break
			}
		}
	}
	if !peer.V4.IsValid() && !peer.V6.IsValid() {
		return
	}
	*b = slices.DeleteFunc(*b, func(p pairBeaconResult) bool { return !now.Before(p.until) })
	if limit := now.Add(pairSightingLifetime); limit.Before(until) {
		until = limit
	}
	for i, row := range *b {
		if row.peer.ID == peer.ID {
			(*b)[i] = pairBeaconResult{peer, until}
			return
		}
	}
	if len(*b) < 32 {
		*b = append(*b, pairBeaconResult{peer, until})
	}
}

func (b PairBeacons) Candidates(lan []api.PairCandidate, now time.Time) []api.PairCandidate {
	if len(b) == 0 {
		return lan
	}
	result := slices.Clone(lan)
	for _, heard := range b {
		if !now.Before(heard.until) {
			continue
		}
		index := slices.IndexFunc(result, func(p api.PairCandidate) bool { return p.ID == heard.peer.ID })
		if index < 0 {
			if len(result) < 32 {
				result = append(result, heard.peer)
			}
			continue
		}
		p := &result[index]
		if !p.V4.IsValid() {
			p.V4 = heard.peer.V4
		}
		if !p.V6.IsValid() {
			p.V6 = heard.peer.V6
		}
	}
	return result
}

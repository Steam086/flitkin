package core

import (
	"crypto/subtle"
	"crypto/tls"
	"encoding/binary"
	"encoding/hex"
	"io"
	"net"
	"time"

	"flitkin/internal/api"
	"flitkin/internal/beacon"
)

const (
	pairField    = "464b5001-0000-0000-0000-000000000001"
	blePhoneALPN = "flitkin-ble-pair/1"
	bleExporter  = "EXPORTER-FlitKin-ble-pair-v1"
)

func pairBeacon(id string, challenge []byte, until time.Time, endpoints []pairEndpoint) *api.Nearby {
	session, _ := hex.DecodeString(id)
	service := uuidText(append([]byte("FKP\x01"), session[:12]...))
	packet := append([]byte("FKP1"), session...)
	packet = binary.BigEndian.AppendUint64(packet, uint64(until.Unix()))
	packet = append(packet, challenge...)
	for _, ep := range endpoints {
		addr := ep.addr.Addr().AsSlice()
		packet = append(packet, byte(len(addr)))
		packet = append(packet, addr...)
		packet = binary.BigEndian.AppendUint16(packet, ep.addr.Port())
	}
	return &api.Nearby{Service: service, Records: map[string][]byte{pairField: packet}, Until: until}
}

func blePairSource(local *net.IPNet, peer net.IP, challenge []byte) bool {
	return len(challenge) == 16 && cachedPeer(local, peer)
}

func readBeaconProof(conn *tls.Conn, challenge []byte) bool {
	cs := conn.ConnectionState()
	if (cs.NegotiatedProtocol != blePhoneALPN && cs.NegotiatedProtocol != phoneDiscoveryALPN) || len(challenge) != 16 {
		return false
	}
	want, err := cs.ExportKeyingMaterial(bleExporter, challenge, 32)
	if err != nil {
		return false
	}
	var got [32]byte
	_, err = io.ReadFull(conn, got[:])
	return err == nil && subtle.ConstantTimeCompare(got[:], want) == 1
}

// PairBeacons supplements LAN discovery only while a nearby invitation is open.
type PairBeacons = beacon.PairBeacons

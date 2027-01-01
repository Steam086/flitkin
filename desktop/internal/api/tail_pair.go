package api

import (
	"context"
	"encoding/hex"
	"net/netip"
	"strings"
	"time"

	"flitkin/internal/i18n"
)

const TailPair = "tail-pair"
const TailAuto = "tail-auto"

type TailPeer struct {
	Name               string
	FlitKinName        string `json:",omitempty"`
	HostName           string `json:",omitempty"`
	DNSName            string `json:",omitempty"`
	OS                 string `json:",omitempty"`
	IP                 string
	IPs                []string `json:",omitempty"`
	UserLogin          string   `json:",omitempty"`
	SameUser           bool     `json:",omitempty"`
	Tagged             bool     `json:",omitempty"`
	Tags               []string `json:",omitempty"`
	Online             bool     `json:",omitempty"`
	Discoverable       bool     `json:",omitempty"`
	AlwaysDiscoverable bool     `json:",omitempty"`
	PairedPin          string   `json:",omitempty"`
	Paired             bool     `json:",omitempty"`
	Busy               bool     `json:",omitempty"`
	LocalID            string   `json:",omitempty"`
}

type TailscaleDiscovery struct {
	State              string
	CLIAvailable       bool
	Connected          bool
	SelfName           string     `json:",omitempty"`
	SelfDNS            string     `json:",omitempty"`
	SelfIPs            []string   `json:",omitempty"`
	AlwaysDiscoverable bool       `json:",omitempty"`
	DiscoverableUntil  time.Time  `json:",omitzero"`
	KnownPeers         []TailPeer `json:",omitempty"`
	Peers              []TailPeer `json:",omitempty"`
	OnlineCount        int        `json:",omitempty"`
	PairedCount        int        `json:",omitempty"`
	Truncated          bool       `json:",omitempty"`
	Error              string     `json:",omitempty"`
}

type TailPairRequest struct {
	ID        string
	Name      string
	PeerNode  string `json:",omitempty"`
	PeerDNS   string `json:",omitempty"`
	PeerIP    string
	PeerUser  string `json:",omitempty"`
	PinPrefix string `json:",omitempty"`
	Code      string
	SameUser  bool `json:",omitempty"`
	Tagged    bool `json:",omitempty"`
	Until     time.Time
}

type TailPairService interface {
	TailscaleDiscover(ctx context.Context) (TailscaleDiscovery, error)
	TailscaleListen(ctx context.Context, show func(TailscaleDiscovery), confirm func(context.Context, TailPairRequest) bool) (Device, error)
	TailscaleJoin(ctx context.Context, target string, confirm func(context.Context, TailPairRequest) bool) (Device, error)
	SetTailscaleDiscoverable(enabled bool) error
	DecideTailPair(id, code string, allow bool) error
}

func tailIP(ip string) bool {
	a, err := netip.ParseAddr(ip)
	return err == nil && a.Zone() == "" && (netip.MustParsePrefix("100.64.0.0/10").Contains(a) || netip.MustParsePrefix("fd7a:115c:a1e0::/48").Contains(a))
}

// A QR supplies a target and pin, never permission to pair.
func TailPairQR(pin, ip string) string {
	if !tailIP(ip) {
		return ""
	}
	if _, err := hex.DecodeString(pin); len(pin) != 64 || err != nil || strings.ToLower(pin) != pin {
		return ""
	}
	return "flitkin-tail:1:" + pin + ":" + ip
}

type TailPairCheck struct {
	Message, Issue string
	Probe          *Diagnostic
}

func CheckTailPair(ctx context.Context, svc Service, d Device) string {
	return VerifyTailData(ctx, svc, d).Message
}

// The pairing receipt proves persistence, not that the separate data port works.
func VerifyTailData(ctx context.Context, svc Service, d Device) TailPairCheck {
	// The phone can probe immediately after the receipt, before the UI reads it.
	earliest := time.Now().Add(-5 * time.Second)
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var issue string
	if d.Manual && !d.Inviter {
		probe, err := svc.Diagnose(ctx, d.Pin, true)
		if err == nil {
			return TailPairCheck{Message: i18n.Wire("tail.dataVerified"), Probe: &probe}
		}
		issue = err.Error()
	}
	// Give the background standby or the phone's on-demand probe time to arrive.
	for delay := 150 * time.Millisecond; ctx.Err() == nil; delay = min(delay*2, time.Second) {
		snapshot, err := ReadSnapshot(ctx, svc)
		if err != nil || ctx.Err() != nil {
			break
		}
		state, ok := snapshot.States[d.Pin]
		if !ok {
			break
		}
		test := state.LastTest
		phoneProbe := !d.Manual && test != nil && test.Origin != i18n.Wire("route.lan") && !test.At.Before(earliest) &&
			!test.At.After(time.Now()) && tailIP(test.PhoneIP) && tailIP(test.DesktopIP)
		if tailIP(state.TailPeer) || phoneProbe {
			return TailPairCheck{Message: i18n.Wire("tail.dataVerified")}
		}
		if state.TailIssue != "" && issue != i18n.Wire("tail.identityMismatch") {
			issue = state.TailIssue
		}
		select {
		case <-ctx.Done():
		case <-time.After(delay):
		}
	}
	if !d.Manual {
		return TailPairCheck{Message: i18n.Wire("tail.phoneDemand"), Issue: issue}
	}
	return TailPairCheck{Message: i18n.Wire("tail.dataFailed"), Issue: issue}
}

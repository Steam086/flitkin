package core

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/netip"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"time"

	"flitkin/internal/api"
	"flitkin/internal/i18n"
)

const maxAutoProbePeers = 24

type tailStatusUser struct {
	LoginName   string
	DisplayName string
}

type tailStatusNode struct {
	HostName       string
	DNSName        string
	OS             string
	UserID         int64
	TailscaleIPs   []net.IP
	Online         bool
	Active         bool
	ShareeNode     bool
	Expired        bool
	KeyExpiry      time.Time
	ExitNode       bool
	ExitNodeOption bool
	Tags           []string
}

type tailStatusSnapshot struct {
	BackendState string
	Self         tailStatusNode
	Peer         map[string]tailStatusNode
	User         map[string]tailStatusUser
}

func runTailscaleStatus(ctx context.Context) ([]byte, error) {
	path := tailscaleCLI()
	if path == "" {
		return nil, errTailCLIMissing
	}
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, "status", "--json")
	cmd.WaitDelay = 250 * time.Millisecond
	var output bytes.Buffer
	cmd.Stdout = &boundedWriter{dst: &output, remaining: maxStatusOutput}
	if err := cmd.Run(); err != nil {
		return nil, err
	}
	return output.Bytes(), nil
}

var errTailCLIMissing = errors.New("tailscale cli missing")

func parseTailscaleStatus(data []byte) (*tailStatusSnapshot, error) {
	var st tailStatusSnapshot
	if err := json.Unmarshal(data, &st); err != nil {
		return nil, err
	}
	return &st, nil
}

func (s *tailStatusSnapshot) isRunning() bool {
	return s != nil && strings.EqualFold(s.BackendState, "Running")
}

func (s *tailStatusSnapshot) stateCode() string {
	if s == nil {
		return "unavailable"
	}
	switch strings.ToLower(strings.TrimSpace(s.BackendState)) {
	case "running":
		return "running"
	case "stopped":
		return "stopped"
	case "needslogin", "needsmachineauth":
		return "needs_login"
	case "":
		return "unavailable"
	default:
		return strings.ToLower(strings.TrimSpace(s.BackendState))
	}
}

func sortedTailIPStrings(ips []net.IP) []string {
	var v4, v6 []string
	seen := make(map[string]bool, len(ips))
	for _, ip := range ips {
		if !tailAddress(ip) {
			continue
		}
		norm := ip.String()
		if seen[norm] {
			continue
		}
		seen[norm] = true
		if ip.To4() != nil {
			v4 = append(v4, norm)
		} else {
			v6 = append(v6, norm)
		}
	}
	slices.Sort(v4)
	slices.Sort(v6)
	return append(v4, v6...)
}

func (n tailStatusNode) displayName() string {
	dns := strings.TrimSuffix(strings.TrimSpace(n.DNSName), ".")
	if label, _, _ := strings.Cut(dns, "."); label != "" {
		if c := clean(label); c != "" {
			return c
		}
	}
	if c := clean(n.HostName); c != "" {
		return c
	}
	return ""
}

func (n tailStatusNode) cleanDNS() string {
	return strings.TrimSuffix(strings.TrimSpace(n.DNSName), ".")
}

func (n tailStatusNode) isMullvad() bool {
	dns := strings.ToLower(n.cleanDNS())
	if strings.HasSuffix(dns, ".mullvad.ts.net") {
		return true
	}
	for _, t := range n.Tags {
		if strings.Contains(strings.ToLower(t), "mullvad") {
			return true
		}
	}
	return false
}

func isMobileTailOS(osName string) bool {
	return strings.EqualFold(osName, "android") || strings.EqualFold(osName, "ios")
}

func normalizeTailOS(osName string) string {
	switch strings.ToLower(strings.TrimSpace(osName)) {
	case "macos", "darwin":
		return "macOS"
	case "windows":
		return "Windows"
	case "linux", "freebsd", "openbsd", "netbsd":
		return "Linux"
	case "android":
		return "Android"
	case "ios":
		return "iOS"
	default:
		return clean(osName)
	}
}

func (s *tailStatusSnapshot) userLabel(userID int64) string {
	if s == nil || userID == 0 {
		return ""
	}
	u, ok := s.User[strconv.FormatInt(userID, 10)]
	if !ok {
		return ""
	}
	if v := clean(u.LoginName); v != "" {
		return v
	}
	return clean(u.DisplayName)
}

func (s *tailStatusSnapshot) sameUser(n tailStatusNode) bool {
	return s != nil && s.Self.UserID != 0 && n.UserID == s.Self.UserID && len(n.Tags) == 0 && !n.ShareeNode
}

func (s *tailStatusSnapshot) peerMeta(remote net.IP) (node, dns, user string, sameUser, tagged bool) {
	if s == nil || !tailAddress(remote) {
		return "", "", "", false, false
	}
	for _, p := range s.Peer {
		if !slices.ContainsFunc(p.TailscaleIPs, func(a net.IP) bool { return a.Equal(remote) }) {
			continue
		}
		tagged = len(p.Tags) > 0
		sameUser = s.sameUser(p)
		return p.displayName(), p.cleanDNS(), s.userLabel(p.UserID), sameUser, tagged
	}
	return "", "", "", false, false
}

func (s *tailStatusSnapshot) candidatePeers() (candidates []api.TailPeer, onlineCount int, truncated bool) {
	if s == nil {
		return nil, 0, false
	}
	type ranked struct {
		tier int
		peer api.TailPeer
	}
	var list []ranked
	for _, p := range s.Peer {
		if !p.Online || p.keyExpired() || p.isMullvad() {
			continue
		}
		ips := sortedTailIPStrings(p.TailscaleIPs)
		if len(ips) == 0 {
			continue
		}
		onlineCount++
		if isMobileTailOS(p.OS) {
			continue
		}
		same := s.sameUser(p)
		tagged := len(p.Tags) > 0
		tier := 2
		switch {
		case same:
			tier = 0
		case tagged && !p.ShareeNode:
			tier = 1
		}
		name := p.displayName()
		if name == "" {
			name = ips[0]
		}
		list = append(list, ranked{
			tier: tier,
			peer: api.TailPeer{
				Name:      name,
				HostName:  clean(p.HostName),
				DNSName:   p.cleanDNS(),
				OS:        normalizeTailOS(p.OS),
				IP:        ips[0],
				IPs:       ips,
				UserLogin: s.userLabel(p.UserID),
				SameUser:  same,
				Tagged:    tagged,
				Tags:      slices.Clone(p.Tags),
				Online:    true,
			},
		})
	}
	slices.SortFunc(list, func(a, b ranked) int {
		if c := cmp.Compare(a.tier, b.tier); c != 0 {
			return c
		}
		if c := strings.Compare(strings.ToLower(a.peer.Name), strings.ToLower(b.peer.Name)); c != 0 {
			return c
		}
		return strings.Compare(a.peer.IP, b.peer.IP)
	})
	if len(list) > maxAutoProbePeers {
		truncated = true
		list = list[:maxAutoProbePeers]
	}
	candidates = make([]api.TailPeer, len(list))
	for i, item := range list {
		candidates[i] = item.peer
	}
	return candidates, onlineCount, truncated
}

func (s *tailStatusSnapshot) matchTarget(raw string) ([]net.IP, *api.TailPeer) {
	if s == nil {
		return nil, nil
	}
	needle := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(raw), "."))
	if needle == "" {
		return nil, nil
	}
	var matched *tailStatusNode
	for _, p := range s.Peer {
		p := p
		if p.keyExpired() || p.isMullvad() {
			continue
		}
		dns := strings.ToLower(p.cleanDNS())
		short, _, _ := strings.Cut(dns, ".")
		host := strings.ToLower(strings.TrimSpace(p.HostName))
		if needle == dns || needle == short || (host != "" && needle == host) {
			if matched == nil || (p.Online && !matched.Online) {
				matched = &p
			}
		}
	}
	if matched == nil {
		return nil, nil
	}
	ipStrings := sortedTailIPStrings(matched.TailscaleIPs)
	if len(ipStrings) == 0 {
		return nil, nil
	}
	ips := make([]net.IP, 0, len(ipStrings))
	for _, s := range ipStrings {
		if ip := net.ParseIP(s); ip != nil {
			ips = append(ips, ip)
		}
	}
	return ips, &api.TailPeer{
		Name:      matched.displayName(),
		HostName:  clean(matched.HostName),
		DNSName:   matched.cleanDNS(),
		OS:        normalizeTailOS(matched.OS),
		IP:        ipStrings[0],
		IPs:       ipStrings,
		UserLogin: s.userLabel(matched.UserID),
		SameUser:  s.sameUser(*matched),
		Tagged:    len(matched.Tags) > 0,
		Tags:      slices.Clone(matched.Tags),
		Online:    matched.Online,
	}
}

func validTailHostname(raw string) bool {
	host := strings.TrimSuffix(strings.TrimSpace(raw), ".")
	if len(host) == 0 || len(host) > 253 {
		return false
	}
	if strings.ContainsAny(host, " \t\r\n/:@#?\\[]") {
		return false
	}
	labels := strings.Split(host, ".")
	for _, label := range labels {
		if len(label) == 0 || len(label) > 63 {
			return false
		}
		for i, ch := range label {
			isAlphaNum := ch >= 'a' && ch <= 'z' || ch >= 'A' && ch <= 'Z' || ch >= '0' && ch <= '9'
			if !(isAlphaNum || ch == '-' && i > 0 && i < len(label)-1) {
				return false
			}
		}
	}
	return true
}

func resolveTailTarget(ctx context.Context, raw string, st *tailStatusSnapshot, lookupIP func(context.Context, string) ([]net.IPAddr, error)) ([]net.IP, *api.TailPeer, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, nil, errors.New(i18n.Wire("tailpair.invalidTarget"))
	}
	if addr, err := netip.ParseAddr(trimmed); err == nil {
		if addr.Zone() != "" || addr.Is4In6() {
			return nil, nil, errors.New(i18n.Wire("tailpair.invalidTarget"))
		}
		ip := net.IP(addr.AsSlice())
		if !tailAddress(ip) {
			return nil, nil, errors.New(i18n.Wire("tailpair.notTailAddress"))
		}
		var meta *api.TailPeer
		if st != nil {
			node, dns, user, same, tagged := st.peerMeta(ip)
			if node != "" || dns != "" {
				meta = &api.TailPeer{Name: node, DNSName: dns, IP: ip.String(), UserLogin: user, SameUser: same, Tagged: tagged}
			}
		}
		return []net.IP{ip}, meta, nil
	}
	if ips, meta := st.matchTarget(trimmed); len(ips) > 0 {
		return ips, meta, nil
	}
	if !validTailHostname(trimmed) {
		return nil, nil, errors.New(i18n.Wire("tailpair.invalidTarget"))
	}
	if lookupIP == nil {
		lookupIP = net.DefaultResolver.LookupIPAddr
	}
	resolveCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	addrs, err := lookupIP(resolveCtx, strings.TrimSuffix(trimmed, "."))
	if err != nil {
		return nil, nil, errors.New(i18n.Wire("tailpair.resolveFailed"))
	}
	rawIPs := make([]net.IP, 0, len(addrs))
	for _, a := range addrs {
		if a.Zone == "" && tailAddress(a.IP) {
			rawIPs = append(rawIPs, a.IP)
		}
	}
	sorted := sortedTailIPStrings(rawIPs)
	if len(sorted) == 0 {
		return nil, nil, errors.New(i18n.Wire("tailpair.notTailAddress"))
	}
	ips := make([]net.IP, 0, len(sorted))
	for _, s := range sorted {
		ips = append(ips, net.ParseIP(s))
	}
	var meta *api.TailPeer
	if st != nil {
		node, dns, user, same, tagged := st.peerMeta(ips[0])
		if node != "" || dns != "" {
			meta = &api.TailPeer{Name: node, DNSName: dns, IP: ips[0].String(), UserLogin: user, SameUser: same, Tagged: tagged}
		}
	}
	return ips, meta, nil
}

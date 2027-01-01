package core

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strings"
	"time"

	"flitkin/internal/api"
	"flitkin/internal/i18n"
)

func endpoints(c net.Conn, start time.Time) api.Diagnostic {
	now := time.Now()
	sample := api.Diagnostic{At: now, Micros: max(1, now.Sub(start).Microseconds())}
	if a, ok := c.RemoteAddr().(*net.TCPAddr); ok {
		sample.PhoneIP = a.IP.String()
	}
	if a, ok := c.LocalAddr().(*net.TCPAddr); ok {
		sample.DesktopIP = a.IP.String()
	}
	return sample
}

type statusNode struct {
	Expired                   bool
	KeyExpiry                 time.Time
	DNSName                   string
	TailscaleIPs              []net.IP
	Active                    bool
	CurAddr, PeerRelay, Relay string
}

func (n statusNode) matches(s string) bool {
	ip := net.ParseIP(s)
	return tailAddress(ip) && slices.ContainsFunc(n.TailscaleIPs, func(a net.IP) bool { return a.Equal(ip) })
}
func (n statusNode) label() string {
	label, _, _ := strings.Cut(n.DNSName, ".")
	if len(label) > 63 {
		return ""
	}
	for _, ch := range label {
		if !(ch >= 'a' && ch <= 'z' || ch >= 'A' && ch <= 'Z' || ch >= '0' && ch <= '9' || ch == '-') {
			return ""
		}
	}
	return label
}

func matchStatus(data []byte, s *api.Diagnostic) {
	var status struct {
		Self statusNode
		Peer map[string]statusNode
	}
	if json.Unmarshal(data, &status) != nil || !status.Self.matches(s.DesktopIP) {
		return
	}
	s.DesktopNode = status.Self.label()
	for _, p := range status.Peer {
		if !p.matches(s.PhoneIP) {
			continue
		}
		s.PhoneNode = p.label()
		for _, node := range []statusNode{status.Self, p} {
			if node.Expired || !node.KeyExpiry.IsZero() && !node.KeyExpiry.After(time.Now()) {
				s.TailWarning = i18n.Wire("tail.keyExpired")
				break
			}
			if !node.KeyExpiry.IsZero() && time.Until(node.KeyExpiry) <= 7*24*time.Hour {
				s.TailWarning = i18n.Wire("tail.keySoon")
			}
		}
		if p.Active {
			switch {
			case p.CurAddr != "":
				s.Path = "direct"
			case p.PeerRelay != "":
				s.Path = "peer"
			case p.Relay != "":
				s.Path = "derp"
			}
		}
		return
	}
}

func tailscaleCLI() string {
	paths := []string{"/usr/bin/tailscale", "/usr/local/bin/tailscale", "/usr/sbin/tailscale", "/snap/bin/tailscale"}
	switch runtime.GOOS {
	case "darwin":
		paths = []string{"/usr/local/bin/tailscale", "/opt/homebrew/bin/tailscale", "/Applications/Tailscale.app/Contents/MacOS/Tailscale"}
	case "windows":
		paths = []string{"C:\\Program Files\\Tailscale\\tailscale.exe"}
	}
	for _, path := range paths {
		if fi, err := os.Stat(path); err == nil && fi.Mode().IsRegular() {
			return path
		}
	}
	if found, err := exec.LookPath("tailscale"); err == nil {
		if fi, err := os.Stat(found); err == nil && fi.Mode().IsRegular() {
			return found
		}
	}
	return ""
}

var statusQuery = make(chan struct{}, 1)

func enrich(ctx context.Context, s *api.Diagnostic) {
	select {
	case statusQuery <- struct{}{}:
		defer func() { <-statusQuery }()
	default:
		return
	}
	path := tailscaleCLI()
	if path == "" {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, "status", "--json")
	cmd.WaitDelay = 250 * time.Millisecond
	var output bytes.Buffer
	cmd.Stdout = &boundedWriter{dst: &output, remaining: maxStatusOutput}
	if err := cmd.Run(); err == nil {
		matchStatus(output.Bytes(), s)
	}
}

func encodeSample(s api.Diagnostic) []byte {
	b := []byte{1}
	for _, address := range []string{s.PhoneIP, s.DesktopIP} {
		ip := net.ParseIP(address)
		if !tailAddress(ip) {
			return nil
		}
		if v4 := ip.To4(); v4 != nil {
			ip = v4
		}
		b = append(b, byte(len(ip)))
		b = append(b, ip...)
	}
	b = binary.BigEndian.AppendUint32(b, uint32(s.Micros))
	for _, name := range []string{s.PhoneNode, s.DesktopNode} {
		if len(name) > 63 {
			return nil
		}
		b = append(b, byte(len(name)))
		b = append(b, name...)
	}
	return append(b, map[string]byte{"direct": 1, "derp": 2, "peer": 3}[s.Path])
}

func (p *reversePeer) probeDetails(c *channel) {
	start := time.Now()
	c.SetDeadline(start.Add(4 * time.Second))
	if err := c.ready(); err != nil {
		return
	}
	var req [2]byte
	if _, err := io.ReadFull(c, req[:]); err != nil || req[0] != 'D' || req[1] > 2 {
		return
	}
	s := endpoints(c, start)
	if !tailAddress(net.ParseIP(s.PhoneIP)) || !tailAddress(net.ParseIP(s.DesktopIP)) {
		return
	}
	s.Origin = []string{i18n.Wire("diagnostics.auto"), i18n.Wire("diagnostics.manualIP"), "MagicDNS"}[req[1]]
	p.lookup(p.ctx, &s)
	if p.ctx.Err() != nil {
		return
	}
	p.lastTest.Store(&s)
	c.SetWriteDeadline(time.Now().Add(3 * time.Second))
	c.Write(encodeSample(s))
}

func (e *Engine) Diagnose(ctx context.Context, pin string, tail bool) (api.Diagnostic, error) {
	var empty api.Diagnostic
	e.mu.Lock()
	ctrl := e.phones[pin]
	if ctrl == nil {
		e.mu.Unlock()
		return empty, errUnknown
	}
	lan, phone := ctrl.lan, ctrl.phone
	phone.diagnosticPeer()
	if !tail && ctx.Err() == nil {
		e.checkSleepingStandby(ctrl)
	}
	peer := e.d.tail(pin)
	e.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	stop := context.AfterFunc(ctrl.ctx, cancel)
	defer stop()
	if phone.isComputer() {
		sample, err := e.d.testLink(ctx, phone, tail)
		if tail && err == nil {
			enrich(ctx, &sample)
		} else if tail && err != nil && ctx.Err() == nil && phone.Policy != "" {
			if errors.Is(err, errUnknown) {
				return empty, errors.New(i18n.Wire("tail.identityMismatch"))
			}
			e.mu.Lock()
			issue := ctrl.tailIssue
			e.mu.Unlock()
			if issue != "" {
				return empty, errors.New(issue)
			}
		}
		return sample, err
	}
	if !tail {
		if phone.Policy == "tail" {
			return empty, errors.New(i18n.Wire("tail.only"))
		}
		start := time.Now()
		var c *channel
		var err error
		if lan.remote == nil {
			c, err = e.d.connect(ctx, phone, 0)
		} else {
			c, err = e.d.open(ctx, pin, lan, 0)
		}
		if err != nil {
			var handshake *phoneHandshakeError
			if errors.As(err, &handshake) {
				return empty, errors.New(phoneIssue(err))
			}
			var networkErr net.Error
			if errors.Is(ctx.Err(), context.DeadlineExceeded) || (errors.As(err, &networkErr) && networkErr.Timeout()) {
				return empty, errors.New(i18n.Wire("lan.phoneTimeout"))
			}
			if lan.remote == nil {
				return empty, err
			}
			return empty, errors.New(i18n.Wire("lan.phoneVerify"))
		}
		defer c.Close()
		e.mu.Lock()
		e.wakePhone(ctrl)
		e.mu.Unlock()
		s := endpoints(c, start)
		s.Origin = i18n.Wire("route.lan")
		return s, nil
	}
	if peer == nil || peer.ready.Load() == 0 {
		return empty, errors.New(i18n.Wire("tail.enable"))
	}
	s, err := peer.ping(ctx)
	if err == nil {
		peer.lookup(ctx, &s)
		err = ctx.Err()
	}
	return s, err
}

func (peer *reversePeer) ping(ctx context.Context) (api.Diagnostic, error) {
	var empty api.Diagnostic
	response := make(chan api.Diagnostic, 1)
	select {
	case peer.pings <- response:
	case <-ctx.Done():
		return empty, ctx.Err()
	case <-time.After(time.Second):
		return empty, errors.New(i18n.Wire("inbox.busy"))
	}
	select {
	case s, ok := <-response:
		if !ok {
			return empty, errors.New(i18n.Wire("inbox.disconnected"))
		}
		return s, ctx.Err()
	case <-ctx.Done():
		return empty, ctx.Err()
	}
}

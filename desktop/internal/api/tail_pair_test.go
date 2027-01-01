package api

import (
	"context"
	"errors"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"flitkin/internal/i18n"
)

func TestTailPairQR(t *testing.T) {
	pin := strings.Repeat("cd", 32)
	for _, ip := range []string{"100.64.0.12", "fd7a:115c:a1e0::9"} {
		if got := TailPairQR(pin, ip); got != "flitkin-tail:1:"+pin+":"+ip {
			t.Fatal(got)
		}
	}
	for _, ip := range []string{"100.128.0.1", "192.168.0.2", "node.tail.ts.net", "fd7a:115c:a1e0::9%zone", "::ffff:100.64.0.12"} {
		if TailPairQR(pin, ip) != "" {
			t.Fatal(ip)
		}
	}
	if TailPairQR("bad", "100.64.0.1") != "" {
		t.Fatal("accepted bad pin")
	}
}

type pairedTailService struct {
	Service
	diagnosticErr error
	state         Presence
	probes        int
}

func (s *pairedTailService) Diagnose(ctx context.Context, pin string, tail bool) (Diagnostic, error) {
	if !tail || pin != "peer" {
		panic("wrong probe")
	}
	s.probes++
	return Diagnostic{}, s.diagnosticErr
}

func (s *pairedTailService) Snapshot() (Snapshot, error) {
	return Snapshot{States: map[string]Presence{"peer": s.state}}, nil
}

type slowTailSnapshot struct{ pairedTailService }

func (s *slowTailSnapshot) Snapshot() (Snapshot, error) {
	time.Sleep(10 * time.Second)
	return s.pairedTailService.Snapshot()
}

func (*slowTailSnapshot) SnapshotContext(ctx context.Context) (Snapshot, error) {
	<-ctx.Done()
	return Snapshot{}, ctx.Err()
}

func TestTailVerificationBoundsSnapshotRead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := &slowTailSnapshot{}
		s.state.TailPeer = "100.64.0.2"
		start := time.Now()
		result := CheckTailPair(t.Context(), s, Device{Pin: "peer"})
		if result != i18n.Wire("tail.phoneDemand") || time.Since(start) > 5*time.Second {
			t.Fatal("late snapshot escaped the verification deadline", result, time.Since(start))
		}
	})
}

func TestCheckTailPairRequiresAuthenticatedData(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := &pairedTailService{diagnosticErr: errors.New("unreachable"), state: Presence{Online: true, LANPeer: "192.168.1.1"}}
		d := Device{Manual: true, Pin: "peer", Policy: "auto"}
		if CheckTailPair(t.Context(), s, d) != i18n.Wire("tail.dataFailed") || s.probes == 0 {
			t.Fatal("LAN or pairing alone reported as Tailscale ready")
		}
		s.diagnosticErr = nil
		if CheckTailPair(t.Context(), s, d) != i18n.Wire("tail.dataVerified") {
			t.Fatal("missing positive verification")
		}
		d.Inviter = true
		if CheckTailPair(t.Context(), s, d) != i18n.Wire("tail.dataFailed") {
			t.Fatal("inviter accepted LAN as Tailscale")
		}
		s.state.TailPeer = "100.64.0.8"
		if CheckTailPair(t.Context(), s, d) != i18n.Wire("tail.dataVerified") {
			t.Fatal("standby not recognized")
		}
		s.state = Presence{}
		d.Manual = false
		if CheckTailPair(t.Context(), s, d) != i18n.Wire("tail.phoneDemand") {
			t.Fatal("no mobile standby should not imply a failure")
		}
		for _, test := range []Diagnostic{
			{At: time.Now(), PhoneIP: "192.168.0.1", DesktopIP: "192.168.0.2"},
			{At: time.Now().Add(time.Hour), PhoneIP: "100.64.0.1", DesktopIP: "100.64.0.2"},
			{At: time.Now(), Origin: i18n.Wire("route.lan"), PhoneIP: "100.64.0.1", DesktopIP: "100.64.0.2"},
			{At: time.Now().Add(-time.Hour), PhoneIP: "100.64.0.1", DesktopIP: "100.64.0.2"},
		} {
			s.state.LastTest = &test
			if CheckTailPair(t.Context(), s, d) != i18n.Wire("tail.phoneDemand") {
				t.Fatal("old or local phone test counted as a new remote data check")
			}
		}
		s.state.LastTest = &Diagnostic{At: time.Now(), PhoneIP: "100.64.0.1", DesktopIP: "100.64.0.2"}
		if CheckTailPair(t.Context(), s, d) != i18n.Wire("tail.dataVerified") {
			t.Fatal("phone's verified remote probe ignored")
		}
	})
}

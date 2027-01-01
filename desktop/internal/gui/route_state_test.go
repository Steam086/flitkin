package gui

import (
	"testing"

	"flitkin/internal/api"
	"flitkin/internal/i18n"
)

func TestConnectionMap(t *testing.T) {
	auto := device{Policy: "auto"}
	both := presence{online: true, lan: "192.168.1.5", tail: "100.64.0.9"}
	for _, tc := range []struct {
		name            string
		peer            device
		st              presence
		listening       bool
		lan, tail       channelState
		status, summary string
	}{
		{"both", auto, both, true, connected, connected, "在线", "Tailscale 已连接"},
		{"LAN only", device{}, both, true, connected, disallowed, "在线", "Tailscale 已禁用"},
		{"tail only", device{Policy: "tail"}, both, true, disallowed, connected, "在线", "Tailscale 已连接"},
		{"temporary", device{Expires: 1}, both, true, connected, disallowed, "在线", "Tailscale 已禁用"},
		{"not listening", auto, presence{offline: true}, false, unconnected, needsSetup, "离线", "Tailscale 尚未监听"},
		{"no hint", auto, presence{online: true, lan: both.lan}, true, connected, needsSetup, "在线", "Tailscale 地址等待同步"},
		{"hint only", auto, presence{hintSent: true, offline: true, tail: both.tail}, true, unconnected, unconnected, "离线", "地址已同步 · 远程收件未连接"},
		{"idle phone", auto, presence{online: true, lan: both.lan, standby: true, hintSent: true}, true, connected, unconnected, "在线", "地址已同步 · 远程收件未连接"},
		{"no peer evidence", device{Policy: "auto", Manual: true}, presence{online: true, endpoint: "192.168.0.2:1234", lastTest: &api.Diagnostic{PhoneIP: both.tail}}, false, unconnected, unconnected, "在线", "Tailscale 未连接"},
		{"inviter", device{Policy: "auto", Manual: true, Inviter: true}, presence{}, false, unconnected, needsSetup, "未知", "Tailscale 尚未监听"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := connectionMap(tc.peer, tc.st, tc.listening, false)
			if m.lan.state != tc.lan || m.tail.state != tc.tail || m.peer != tc.status || m.summary != tc.summary || m.warning != (tc.tail == needsSetup) {
				t.Fatalf("%+v", m)
			}
		})
	}
}

func TestLiveRouteTransition(t *testing.T) {
	p := device{Policy: "auto", Manual: true}
	st := presence{online: true, lan: "192.168.1.7", tail: "100.64.0.8", sending: "fk:route.lan"}
	m := connectionMap(p, st, false, false)
	if m.lan.flow != 1 || m.lan.state != transferring || m.tail.state != connected {
		t.Fatal(m)
	}
	st.sending, st.receiving = "", "Tailscale"
	m = connectionMap(p, st, false, false)
	if m.lan.state != connected || m.tail.flow != -1 || m.tail.status != "接收中" {
		t.Fatal(m)
	}
	st = presence{offline: true, sending: "Tailscale", receiving: "fk:route.both"}
	m = connectionMap(p, st, false, false)
	if !m.online || m.lan.flow != -1 || m.tail.flow != 0 || m.tail.status != "收发中" {
		t.Fatal(m)
	}
	m = connectionMap(p, st, false, true)
	if m.online || !m.warning || m.lan.state == transferring || m.tail.state == transferring {
		t.Fatal(m)
	}
}

func TestOnDemandNeedsRemoteEvidence(t *testing.T) {
	s := panel{tailAutoCap: true, tailAvailable: true, tailIPs: []string{"100.64.0.9"}}
	st := presence{lastTest: &api.Diagnostic{Origin: i18n.Wire("route.lan")}}
	m := s.routeStatus(device{Policy: "auto"}, st)
	if m.tail.status == i18n.Text("guiTail.onDemand") {
		t.Fatal("LAN test reported as an on-demand Tailscale route")
	}
}

func TestDisabledRouteHidesStaleTransfers(t *testing.T) {
	for _, p := range []device{{Policy: "tail"}, {Expires: 1}, {}} {
		m := connectionMap(p, presence{receiving: i18n.Wire("route.both")}, true, false)
		if p.Policy == "tail" && m.lan.state != disallowed || p.Policy == "" && m.tail.state != disallowed {
			t.Fatalf("a stale transfer overrode the current policy: %+v", m)
		}
	}
}

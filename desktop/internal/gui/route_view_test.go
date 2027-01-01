package gui

import (
	"bytes"
	"context"
	"errors"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"flitkin/internal/api"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

func TestRouteFrames(t *testing.T) {
	for _, tc := range []struct {
		name        string
		w, h        int
		dark, phone bool
	}{
		{"dark", 720, 680, true, false},
		{"light", 720, 680, false, false},
		{"narrow", 420, 560, true, true},
		{"sync", 620, 680, false, true},
		{"temporary", 420, 560, false, true},
		{"details", 540, 640, true, false},
		{"offline", 1080, 680, true, false},
		{"tail-only", 420, 560, false, true},
		{"lan-only", 564, 630, true, false},
		{"idle", 720, 680, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := device{Pin: strings.Repeat("ab12", 16), Name: "demo-laptop", Manual: !tc.phone, Inviter: !tc.phone, Policy: "auto", Clipboard: true}
			st := presence{online: true, lan: "192.168.1.7", tail: "100.64.0.8", sending: "fk:route.lan", endpoint: "[2001:db8:1000:10:230:1111:2222:abcd]:50935"}
			if tc.phone {
				p.Name = "Pixel 9 Pro"
				st.tail, st.sending = "", ""
			}
			switch tc.name {
			case "light":
				st.sending, st.receiving = "", "Tailscale"
			case "narrow":
				p.Name = strings.Repeat("很长的设备名", 8) + "-Android"
				st.hintSent = true
			case "temporary":
				p.Expires, p.Policy, p.Clipboard = 4066800000000, "", false
			case "details":
				st.sending = ""
			case "tail-only":
				p.Policy, st.lan, st.online, st.offline = "tail", "", false, true
			case "lan-only":
				p.Policy, st.sending, st.tail = "", "", ""
			case "idle":
				st.sending = ""
			case "offline":
				st = presence{offline: true}
			}
			s := panel{routePhone: &p, localName: "MacBook Air", states: map[string]presence{p.Pin: st}, computerLAN: true, tailIPs: []string{"100.64.0.2"}}
			if tc.name == "tail-only" {
				s.tailIPs = nil
			}
			s.appearance.mode = mygo.ThemeLight
			if tc.dark {
				s.appearance.mode = mygo.ThemeDark
			}
			v := ui.NewTesterWith(s.view, tc.w, tc.h, ui.TesterOptions{Now: time.Unix(1800000000, 600000000)})
			v.SetScale(2)
			if v.FramePending() {
				t.Fatal("unexpected continuous redraw")
			}
			toggle, _ := v.AccessByRole(ui.RoleButton, "网络详情")
			footer, _ := v.Find("返回设备")
			if toggle.Bounds.H != 44 || toggle.Bounds.Y+toggle.Bounds.H >= footer.Y {
				t.Fatal("summary clipped by footer", toggle.Bounds, footer)
			}
			if tc.name != "temporary" {
				var right float32
				for _, o := range routeOptions() {
					r, ok := v.AccessByRole(ui.RoleRadio, o.label)
					b := r.Bounds
					if !ok || b.H != 30 || b.X < right || b.X+b.W > float32(tc.w) || r.Checked != (o.mode == p.Policy) {
						t.Fatal("invalid segment", o.label, r)
					}
					right = b.X + b.W
				}
			}
			m := connectionMap(p, st, len(s.tailIPs) > 0, false)
			lan, ok := v.Find("局域网 · " + m.lan.status)
			tail, found := v.Find("Tailscale · " + m.tail.status)
			local, haveLocal := v.Find(s.localName)
			peer, havePeer := v.Find(p.Name)
			if !ok || !found || !haveLocal || !havePeer || lan.Y+lan.H >= tail.Y || local.X+local.W >= tail.X ||
				tail.X+tail.W >= peer.X || local.Y != peer.Y || local.H != peer.H {
				t.Fatal("topology overlap", local, lan, tail, peer)
			}
			if tc.name == "details" {
				must(t, v.Click("网络详情"))
			}
			for _, label := range []string{"连接方式", "关闭连接方式", "网络详情", "返回设备", "连接诊断"} {
				r, ok := v.Find(label)
				if !ok || r.X < 0 || r.X+r.W > float32(tc.w) || r.Y < 0 || r.Y+r.H > float32(tc.h) {
					t.Errorf("outside window: %s %v", label, r)
				}
			}
			if dir := os.Getenv("FLITKIN_ROUTE_SHOTS"); dir != "" {
				must(t, os.MkdirAll(dir, 0755))
				f, err := os.Create(filepath.Join(dir, tc.name+".png"))
				must(t, err)
				must(t, png.Encode(f, v.Image()))
				must(t, f.Close())
			}
		})
	}
}

func TestRouteTransferLock(t *testing.T) {
	s, v := dropPanel(t)
	fake := s.d.(*fakeService)
	fake.list = append([]device{}, s.list...)
	must(t, v.Click("连接方式"))
	for _, st := range []presence{{sending: "fk:route.lan"}, {receiving: "fk:route.lan"}, {}} {
		s.states[s.routePhone.Pin] = st
		if st.sending == "" && st.receiving == "" {
			s.sending = func() {}
			s.sendTarget = *s.routePhone
		}
		v.Frame()
		for _, opt := range routeOptions() {
			r, ok := v.AccessByRole(ui.RoleRadio, opt.label)
			if !ok || !r.Disabled {
				t.Fatal("not locked", r)
			}
			v.ClickAt(r.Bounds.X+r.Bounds.W/2, r.Bounds.Y+r.Bounds.H/2)
		}
		if fake.list[0].Policy != "" || s.routePhone.Policy != "" {
			t.Fatal("changed while busy")
		}
	}
	s.sending = nil
	v.Frame()
	must(t, v.Click("自动"))
	if fake.list[0].Policy != "auto" {
		t.Fatal("did not unlock")
	}
}

func TestRouteKeyboardAndSnapshot(t *testing.T) {
	s, v := dropPanel(t)
	fake := s.d.(*fakeService)
	fake.list = append([]device{}, s.list...)
	must(t, v.Click("连接方式"))
	for range 10 {
		v.Key(0, ui.KeyTab)
		if b, _ := v.AccessByRole(ui.RoleRadio, "自动"); b.Focused {
			break
		}
	}
	v.Key(0, ui.KeySpace)
	if s.routePhone == nil || s.routePhone.Policy != "auto" {
		t.Fatal(v.Texts())
	}
	must(t, v.Click("连接诊断"))
	v.Key(0, ui.KeyEscape)
	if s.diagnostics != nil || s.routePhone == nil {
		t.Fatal("escape skipped connection sheet")
	}
	p := *s.routePhone
	p.Expires, p.Policy, p.Name = 4066800000000, "", "临时手机"
	s.applySnapshot(api.Snapshot{Devices: []device{s.list[1], p}})
	v.Frame()
	if !v.HasText("临时手机") || v.HasText("连接偏好") || v.HasText("写入本机剪贴板") {
		t.Fatal(v.Texts())
	}
	v.Key(0, ui.KeyEscape)
	if s.routePhone != nil {
		t.Fatal("escape did not dismiss")
	}
}

func TestRouteAddressFailure(t *testing.T) {
	p := device{Manual: true, Inviter: true, Pin: "pc", Name: "computer"}
	s := panel{computerLAN: true, routePhone: &p, states: map[string]presence{"pc": {endpoint: "192.168.1.2:41000"}}}
	v := ui.NewTester(s.view, 420, 560)
	must(t, v.Click("网络详情"))
	must(t, v.Click("复制局域网地址"))
	if !v.HasText("无法复制地址") {
		t.Fatal(v.Texts())
	}
	must(t, v.Click("网络详情"))
	if !v.HasText("地址操作失败") || v.HasText("复制局域网地址") {
		t.Fatal(v.Texts())
	}
	must(t, v.Click("关闭连接方式"))
	if s.routePhone != nil {
		t.Fatal("close button did not dismiss")
	}
}

func TestRouteMotion(t *testing.T) {
	p := device{Manual: true, Pin: "pc", Name: "pc", Policy: "auto"}
	st := presence{online: true, lan: "192.168.1.8"}
	s := panel{routePhone: &p, states: map[string]presence{p.Pin: st}}
	v := ui.NewTesterWith(s.view, 720, 680, ui.TesterOptions{Now: time.Unix(1800000000, 300000000)})
	check := func(want bool) {
		t.Helper()
		v.Frame()
		before := bytes.Clone(v.Image().Pix)
		v.Advance(300 * time.Millisecond)
		if changed := !bytes.Equal(before, v.Image().Pix); changed != want {
			t.Fatalf("motion %t, want %t", changed, want)
		}
	}
	check(false)
	st.sending = "fk:route.lan"
	s.states[p.Pin] = st
	check(true)
	st.receiving = st.sending
	s.states[p.Pin] = st
	check(true)
	v.SetPreferences(ui.Preferences{ReduceMotion: true, TextScale: 1})
	check(false)
}

type routeBackend struct {
	*fakeService
	lan, tail string
}

func (d *routeBackend) SetComputerLAN(_ context.Context, pin, endpoint string) error {
	d.lan = pin + " " + endpoint
	return nil
}
func (d *routeBackend) SetComputerTailIP(_ context.Context, pin, ip string) error {
	d.tail = pin + " " + ip
	return errors.New("无法验证邀请方")
}

func TestRouteAddressVerification(t *testing.T) {
	d := &routeBackend{fakeService: testBackend(t)}
	p := device{Pin: "pc", Manual: true, Policy: "auto", Name: "computer"}
	s := panel{d: d, ctx: t.Context(), computerLAN: true, routePhone: &p, routeExpanded: true}
	s.computerAddress = computerAddress{endpoint: "192.168.1.3:38000", ip: "100.64.0.3"}
	v := ui.NewTester(s.view, 720, 1100)
	must(t, v.Click("验证并更新局域网地址"))
	if d.lan != "pc 192.168.1.3:38000" || !v.HasText("局域网地址已验证") {
		t.Fatal(d.lan, v.Texts())
	}
	must(t, v.Click("验证并连接"))
	if d.tail != "pc 100.64.0.3" || !v.HasText("无法验证邀请方") {
		t.Fatal(d.tail, v.Texts())
	}
	must(t, v.Click("网络详情"))
	if !v.HasText("地址操作失败") {
		t.Fatal(v.Texts())
	}
}

func TestRoutePreferenceError(t *testing.T) {
	s, v := dropPanel(t)
	must(t, v.Click("连接方式"))
	must(t, v.Click("自动"))
	if s.routePhone == nil || s.routePhone.Policy != "" || !v.HasText("unknown phone") || s.list[0].Policy != "" {
		t.Fatal(s.routeFailure, s.list)
	}
}

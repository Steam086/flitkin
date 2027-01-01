package gui

import (
	"bytes"
	"context"
	"net"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"flitkin/internal/api"
	"github.com/egoist/mygo/ui"
)

func qrTestAddresses() []*net.IPNet {
	return []*net.IPNet{{IP: net.ParseIP("192.168.1.12")}, {IP: net.ParseIP("2001:db8:abcd:1234:1111:2222:3333:4444")}}
}

func invitationTitle(t *testing.T, v *ui.Tester) ui.Rect {
	t.Helper()
	title, ok := v.AccessByRole(ui.RoleText, "添加设备")
	if !ok || title.Offscreen || title.Bounds.W <= 0 {
		t.Fatal("missing invitation title", title)
	}
	return title.Bounds
}

func qrBounds(t *testing.T, v *ui.Tester, label string) ui.Rect {
	t.Helper()
	r, ok := v.Find(label)
	if !ok || r.W <= 0 || r.Y < 0 || r.Y+r.H > 560 {
		t.Fatalf("missing or clipped %q: %v, %v", label, r, v.Texts())
	}
	return r
}

type delayedInvites struct {
	api.Service
	panel    *panel
	replies  []func(api.Invite)
	requests []api.PairRequest
}

func (d *delayedInvites) Pair(_ context.Context, req api.PairRequest, show func(api.Invite), _ api.ConfirmPair) (device, error) {
	d.requests = append(d.requests, req)
	d.replies = append(d.replies, show)
	d.panel.pairing.cancel()
	return device{}, context.Canceled
}

func TestInvitationControlHandoff(t *testing.T) {
	for _, action := range []string{"切换地址", "刷新", "single-address"} {
		for _, w := range []int{420, 759, 760, windowWidth} {
			t.Run(action+"/"+strconv.Itoa(w), func(t *testing.T) {
				testInvitationControls(t, action, w)
			})
		}
	}
}

func testInvitationControls(t *testing.T, action string, w int) {
	q, err := desktopQR("initial", pairQRVersion)
	must(t, err)
	initial := api.Invite{Code: "012345", Port: 54321, Dual: true, Until: time.Now().Add(time.Minute)}
	s := &panel{ctx: t.Context(), pairing: &pairingView{nets: qrTestAddresses(), invite: initial, qr: ui.NewBitmap(q.Image(-1)).Pixelated()}}
	d := &delayedInvites{panel: s}
	s.d = d
	refresh := false
	view := func(c *ui.Context) {
		if refresh {
			refresh = false
			s.inviteDevice(c, qrTestAddresses()[:1], 0, false)
		}
		s.view(c)
	}
	v := ui.NewTesterWith(view, w, 560, ui.TesterOptions{Dark: w == 759 || w == windowWidth})
	before := *v.Image()
	before.Pix = bytes.Clone(before.Pix)
	controls := make(map[string]ui.Rect)
	for _, name := range []string{"点击放大", "复制配对信息", "复制配对码", "复制 IP", "复制端口"} {
		controls[name] = qrBounds(t, v, name)
	}
	if action == "single-address" {
		refresh = true
		v.Frame()
	} else {
		must(t, v.Click(action))
	}
	if action == "刷新" && len(s.pairing.nets) == 0 {
		t.Skip("no LAN interface to refresh")
	}
	if len(d.replies) != 1 {
		t.Fatal("missing replacement request")
	}
	check := func(disabled bool) {
		t.Helper()
		after := v.Image()
		for name, r := range controls {
			if b, ok := v.AccessByRole(ui.RoleButton, name); !ok || b.Disabled != disabled || qrBounds(t, v, name) != r {
				t.Fatalf("%s missing, moved or wrong disabled state (want %v)", name, disabled)
			}
			for y := int(r.Y); y < int(r.Y+r.H); y++ {
				start, end := before.PixOffset(int(r.X), y), before.PixOffset(int(r.X+r.W), y)
				if !bytes.Equal(before.Pix[start:end], after.Pix[start:end]) {
					t.Fatalf("%s flashed on row %d", name, y)
				}
			}
		}
	}
	check(true)
	v.Advance(80 * time.Millisecond)
	check(true)
	d.replies[0](api.Invite{Text: "new", Code: "654321", Port: 54322, Until: v.Now().Add(time.Minute)})
	v.Frame()
	check(false)
}

func TestInvitationHandoff(t *testing.T) {
	for _, w := range []int{420, 759, 760, windowWidth} {
		nets := qrTestAddresses()
		invite := func(index int, code string) api.Invite {
			return api.Invite{Code: code, Port: 54321, Until: time.Now().Add(time.Minute),
				Text: "FK3|dGVzdA|" + nets[index].IP.String() + "|54321|" + strings.Repeat("a", 64) + "|" + strings.Repeat("b", 64) + "|1900000000"}
		}
		initial := invite(0, "012345")
		q, err := desktopQR(initial.Text, pairQRVersion)
		must(t, err)
		ctx, stop := context.WithCancel(t.Context())
		s := &panel{ctx: t.Context(), pairing: &pairingView{cancel: stop, nets: nets, invite: initial, qr: ui.NewBitmap(q.Image(-1)).Pixelated()}}
		d := &delayedInvites{panel: s}
		s.d = d
		v := ui.NewTester(s.view, w, 560)
		bounds := func() [4]ui.Rect {
			return [4]ui.Rect{invitationTitle(t, v), qrBounds(t, v, "切换地址"), qrBounds(t, v, "刷新"), qrBounds(t, v, "返回")}
		}
		want := bounds()
		const label = "两分钟有效的配对二维码"
		first := qrBounds(t, v, label)
		must(t, v.Click("切换地址"))
		if ctx.Err() == nil || s.pairing.index != 1 || bounds() != want || qrBounds(t, v, label) != first || !v.HasText("012 345") || v.HasText(nets[1].IP.String()) {
			t.Fatal("flash, mismatched address or old listener retained", w, v.Texts())
		}
		if b, ok := v.AccessByRole(ui.RoleButton, "复制配对码"); !ok || !b.Disabled || v.HasText("放大二维码") {
			t.Fatal("cancelled invitation still interactive", w)
		}
		d.replies[0](invite(1, "654321"))
		v.Frame()
		second := qrBounds(t, v, label)
		if first != second || bounds() != want || !v.HasText("654 321") || !v.HasText(nets[1].IP.String()) {
			t.Fatal("address switch moved the sheet or lost the new code", w, first, second, bounds(), want)
		}
		must(t, v.Click("切换地址"))
		v.Advance(80 * time.Millisecond)
		must(t, v.Click("切换地址"))
		d.replies[1](invite(0, "999999"))
		v.Advance(60 * time.Millisecond)
		if bounds() != want || !v.HasText("正在生成邀请") || v.HasText("654 321") || v.HasText("999 999") || v.HasText(label) {
			t.Fatal("slow refresh retained a stale invitation or moved controls", w, v.Texts())
		}
		long := invite(1, "123456")
		long.Text = strings.Replace(long.Text, "dGVzdA", strings.Repeat("a", 80), 1)
		d.replies[2](long)
		v.Frame()
		larger := qrBounds(t, v, label)
		if bounds() != want || !v.HasText("123 456") || larger.H == first.H || first.Y+first.H/2 != larger.Y+larger.H/2 {
			t.Fatal("latest invitation missing", w, v.Texts())
		}
		s.pairing.invite.Until = v.Now()
		v.Frame()
		if bounds() != want || !v.HasText("邀请已过期") || v.HasText("123 456") || v.HasText(label) {
			t.Fatal("expired invitation changed geometry or exposed the code", w, v.Texts())
		}
	}
}

type layoutShareService struct{ api.Service }
type layoutShareSession struct {
	api.ShareSession
	state api.ShareState
}

func (s layoutShareSession) Status() (api.ShareState, error) { return s.state, nil }
func (layoutShareSession) Close() error                      { return nil }
func (layoutShareService) Share(_ context.Context, req api.ShareRequest) (api.ShareSession, error) {
	return layoutShareSession{state: api.ShareState{Link: "http://" + net.JoinHostPort(req.IP, "54321") + "/s/" + strings.Repeat("a", 43), Until: time.Now().Add(time.Minute)}}, nil
}

func TestShareAddressKeepsTextInPlace(t *testing.T) {
	for _, w := range []int{420, splitAt, windowWidth} {
		s := panel{ctx: t.Context(), d: layoutShareService{}, page: pageShare}
		s.setShareAddresses(qrTestAddresses())
		s.beginShare(testShareFiles(t, "test.pdf"))
		v := ui.NewTester(s.view, w, 560)
		bounds := func() [5]float32 {
			return [5]float32{
				qrBounds(t, v, "扫码或在浏览器中打开链接下载").Y,
				qrBounds(t, v, s.share.link()).Y,
				qrBounds(t, v, "复制链接").Y,
				qrBounds(t, v, "尚未收到连接，请检查 Wi-Fi 或尝试个人热点").Y,
				qrBounds(t, v, "切换地址").Y,
			}
		}
		want := bounds()
		first := qrBounds(t, v, "一次性下载二维码")
		must(t, v.Click("切换地址"))
		second := qrBounds(t, v, "一次性下载二维码")
		modules, _ := s.qr.Size()
		if first != second || int(second.H)%modules != 0 || bounds() != want {
			t.Fatal("QR version changed share layout", w, first, second, want, bounds())
		}
		var copied string
		s.writeText = func(text string) error { copied = text; return nil }
		must(t, v.Click("复制链接"))
		v.Frame()
		if copied != s.share.link() || !v.HasText("已复制") {
			t.Fatal("copy did not follow IPv6 address change")
		}
		must(t, v.Click("刷新"))
		if bounds() != want || v.HasText("已复制") {
			t.Fatal("refresh moved share text or kept copy feedback", w)
		}
		v.Advance(2 * time.Minute)
		v.Frame()
		if v.HasText(s.share.link()) || v.HasText("复制链接") || v.HasText("一次性下载二维码") {
			t.Fatal("expired share still available")
		}
	}
}

func TestPairZoom(t *testing.T) {
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	q, err := desktopQR("test invitation", pairQRVersion)
	must(t, err)
	p := &pairingView{cancel: stop, nets: qrTestAddresses(), qr: ui.NewBitmap(q.Image(-1)).Pixelated(),
		invite: api.Invite{Code: "123456", Port: 54321, Until: time.Now().Add(time.Minute)}}
	s := &panel{pairing: p}
	v := ui.NewTester(s.view, 420, 560)
	p.invite.Until = v.Now().Add(10 * time.Second)
	original := p.invite
	small := qrBounds(t, v, "两分钟有效的配对二维码")
	for _, key := range []ui.Key{ui.KeyEnter, ui.KeySpace} {
		for i := 0; i < 12 && !v.Focused("放大二维码"); i++ {
			v.Key(0, ui.KeyTab)
		}
		if !v.Focused("放大二维码") {
			t.Fatal("QR not reachable by keyboard")
		}
		v.Key(0, key)
		if !p.zoomed || !v.HasText("收起") {
			t.Fatal("keyboard did not open preview", key)
		}
		v.Key(0, ui.KeyEscape)
	}
	must(t, v.Click("点击放大"))
	if !p.zoomed || !v.HasText("收起") {
		t.Fatal("zoom hint did not open preview")
	}
	v.ClickAt(4, 4)
	if p.zoomed || s.pairing != p || ctx.Err() != nil {
		t.Fatal("backdrop did not dismiss only the preview")
	}
	v.ClickAt(small.X+small.W/2, small.Y+small.H/2)
	modules, _ := p.qr.Size()
	for _, w := range []int{420, windowWidth, 420} {
		v.SetSize(w, 560)
		large := qrBounds(t, v, "放大后的两分钟有效的配对二维码")
		if large.W != large.H || large.W <= small.W || int(large.W)%modules != 0 || large.X < 0 || large.X+large.W > float32(w) {
			t.Fatal("invalid enlarged QR geometry", w, large)
		}
		img, matrix := v.Image(), q.Bitmap()
		scale := int(large.W) / modules
		for y := 0; y < int(large.H); y++ {
			for x := 0; x < int(large.W); x++ {
				pixel := img.RGBAAt(int(large.X+0.5)+x, int(large.Y+0.5)+y)
				black := matrix[y/scale][x/scale]
				if pixel.R != pixel.G || pixel.G != pixel.B || black && pixel.R != 0 || !black && pixel.R != 255 {
					t.Fatalf("QR pixel changed at %d,%d: %v, bounds: %v, w %v", x, y, pixel, large, w)
				}
			}
		}
	}
	v.Advance(time.Second)
	if !v.HasText("配对码 123 456 · 00:09 后失效") {
		t.Fatal("zoom stopped the countdown", v.Texts())
	}
	v.Key(0, ui.KeyEscape)
	if s.pairing != p || p.zoomed || ctx.Err() != nil || !reflect.DeepEqual(p.invite, original) || v.HasText("缩小二维码") {
		t.Fatal("escape did not return to the original invitation", v.Texts())
	}
	for _, label := range []string{"缩小二维码", "收起"} {
		must(t, v.Click("放大二维码"))
		must(t, v.Click(label))
		if p.zoomed || !reflect.DeepEqual(p.invite, original) || ctx.Err() != nil || qrBounds(t, v, "两分钟有效的配对二维码") != small {
			t.Fatal("zoom changed the invitation", label)
		}
	}
	must(t, v.Click("放大二维码"))
	v.Advance(9 * time.Second)
	if v.HasText("缩小二维码") || v.HasText("放大二维码") || !v.HasText("邀请已过期") {
		t.Fatal("expired code remained visible", v.Texts())
	}
}

func TestDualPairingAddressCycle(t *testing.T) {
	for _, width := range []int{420, windowWidth} {
		nets := qrTestAddresses()
		s := &panel{ctx: t.Context()}
		d := &delayedInvites{panel: s}
		s.d = d
		v := ui.NewTester(func(c *ui.Context) {
			if s.pairing == nil {
				s.inviteDevice(c, nets, 0, false)
			}
			s.view(c)
		}, width, 560)
		for step, want := range []api.PairRequest{
			{IP: nets[0].IP.String(), Dual: true}, {IP: nets[0].IP.String()}, {IP: nets[1].IP.String()},
			{IP: nets[0].IP.String(), Dual: true},
		} {
			if step > 0 {
				must(t, v.Click("切换地址"))
			}
			if len(d.requests) != step+1 || d.requests[step] != want {
				t.Fatalf("unexpected pairing mode at step %d: %v", step, d.requests)
			}
			port := 54321 + step
			text := "FK3|dGVzdA|" + want.IP + "|" + strconv.Itoa(port) + "|" + strings.Repeat("a", 64) + "|" + strings.Repeat("b", 64) + "|1900000000"
			if want.Dual {
				text = "FK4|" + strings.TrimPrefix(text, "FK3|") + "|" + nets[1].IP.String() + "|54322"
			}
			d.replies[step](api.Invite{Text: text, Dual: want.Dual, Code: "012345", Port: port, Until: time.Now().Add(time.Minute)})
			v.Frame()
			if v.HasText("IPv4 + IPv6") != want.Dual || !v.HasText(want.IP) || !v.HasText(strconv.Itoa(port)) || s.pairing.invite.Text != text || s.pairing.qr == nil {
				t.Fatal("wrong QR mode or manual address", v.Texts())
			}
			qrBounds(t, v, "切换地址")
			qrBounds(t, v, "刷新")
		}
	}
}

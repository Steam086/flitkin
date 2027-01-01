package gui

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/skip2/go-qrcode"

	"flitkin/internal/api"
	"flitkin/internal/i18n"
)

type joinFixture struct {
	api.Service
	request api.JoinRequest
}

func (f *joinFixture) Join(_ context.Context, q api.JoinRequest, _ api.ConfirmPair) (device, error) {
	f.request = q
	return device{}, errors.New("配对码不正确或邀请已失效")
}

func (*joinFixture) Pair(context.Context, api.PairRequest, func(api.Invite), api.ConfirmPair) (device, error) {
	return device{}, errors.New("无法创建邀请")
}

func TestPairDialogKeepsWorkspaceInert(t *testing.T) {
	s, v := dropPanel(t)
	v.SetSize(windowWidth, windowHeight)
	history, ok := v.Find("传输记录")
	if !ok {
		t.Fatal("missing history tab")
	}
	x, y := cardPoint(t, v, s.list[1])
	file := testShareFiles(t, "demo.txt")[0]
	for _, dark := range []bool{false, true} {
		v.SetDark(dark)
		plain := v.Image().RGBAAt(4, 4)
		must(t, v.Click("设置"))
		dimmed := v.Image().RGBAAt(4, 4)
		v.Key(0, ui.KeyEscape)

		ctx, stop := context.WithCancel(t.Context())
		s.pairing = &pairingView{cancel: stop, nets: qrTestAddresses()}
		v.Frame()
		if r, ok := v.Find("传输记录"); !ok || r != history || plain == dimmed || v.Image().RGBAAt(4, 4) != dimmed {
			t.Fatal("pairing changed the workspace or its backdrop", dark)
		}
		if _, ok := v.AccessByRole(ui.RoleDialog, "添加设备"); !ok {
			t.Fatal("missing pairing dialog")
		}
		if _, ok := v.AccessByRole(ui.RoleButton, "添加设备"); ok {
			t.Fatal("workspace button is still accessible")
		}
		if v.DragFiles(x, y) || v.DropFiles(x, y, file.path) || s.selected != 0 || len(s.selectedDraft().files) != 0 {
			t.Fatal("drop reached the device behind the dialog")
		}
		v.ClickAt(history.X+history.W/2, history.Y+history.H/2)
		if s.page != pageDevices || s.pairing != nil || ctx.Err() == nil || v.Image().RGBAAt(4, 4) != plain {
			t.Fatal("backdrop click must only dismiss and revoke the invitation")
		}
	}
}

func TestAddDevicePlacement(t *testing.T) {
	for _, w := range []int{420, sidebarAt, splitAt, windowWidth} {
		s := panel{ctx: t.Context(), d: &joinFixture{}}
		v := ui.NewTester(s.view, w, 560)
		empty, found := v.Find("尚未配对设备")
		first, ok := v.AccessByRole(ui.RoleButton, "添加设备")
		r := first.Bounds
		if !found || !ok || r.Y < empty.Y+empty.H || r.X > empty.X+empty.W/2 || r.X+r.W < empty.X+empty.W/2 || v.HasText("蓝牙发现") {
			t.Fatal("first pairing should sit below the empty state", w, empty, first)
		}
		must(t, v.Click("添加设备"))
		if s.pairing == nil {
			t.Fatal("first pairing did not open")
		}
		v.Key(0, ui.KeyEscape)

		s.list = []device{{Name: "电脑", Pin: strings.Repeat("a", 64), Manual: true}}
		v.Frame()
		add, ok := v.AccessByRole(ui.RoleButton, "添加设备")
		card, visible := v.Find("当前设备")
		if !ok || !visible || add.Bounds.Y+add.Bounds.H >= card.Y {
			t.Fatal("missing pairing action above the list", w, add, card)
		}
		if w >= splitAt {
			title, _ := v.Find("已配对设备")
			route, _ := v.Find("连接方式")
			if add.Bounds.X <= title.X+title.W || add.Bounds.X+add.Bounds.W >= route.X {
				t.Fatal("pairing action outside device column", w, title, add, route)
			}
		}
		must(t, v.Click("添加设备"))
		if s.pairing == nil {
			t.Fatal("subsequent pairing did not open")
		}
	}
}

func TestNearbyDeviceShortcut(t *testing.T) {
	old := i18n.Language()
	defer i18n.SetLanguage(old)
	for _, language := range []i18n.Locale{i18n.Chinese, i18n.English} {
		i18n.SetLanguage(language)
		for _, paired := range []bool{false, true} {
			s := &panel{ctx: t.Context()}
			d := &delayedInvites{panel: s}
			s.d = d
			if paired {
				s.list = []device{{Name: "Studio", Pin: strings.Repeat("a", 64), Manual: true}}
			}
			v := ui.NewTester(s.view, 420, 560)
			title := i18n.Text("nearby.title")
			for _, scale := range []float32{1, 1.25, 1.5, 2} {
				v.SetScale(scale)
				for _, width := range []int{420, 499, 500, sidebarAt - 1, sidebarAt, splitAt - 1, splitAt, windowWidth} {
					v.SetSize(width, 560)
					near, hasNear := v.AccessByRole(ui.RoleButton, title)
					add, hasAdd := v.AccessByRole(ui.RoleButton, i18n.Text("device.add"))
					n, a := near.Bounds, add.Bounds
					if !hasNear || !hasAdd || near.Offscreen || near.Disabled || n.W < toolHeight || n.H < toolHeight ||
						n.X < 0 || n.X+n.W > float32(width) || n.Y < 0 || n.Y+n.H > 560 {
						t.Fatalf("%s %d @%g unreachable action %v", language, width, scale, near)
					}
					if paired {
						heading, _ := v.Find(i18n.Text("device.paired"))
						if n.X < heading.X+heading.W || n.X+n.W > a.X || n.Y != a.Y {
							t.Fatalf("%s %d @%g crowded header: %v %v %v", language, width, scale, heading, n, a)
						}
					} else if n.Y+n.H > a.Y {
						t.Fatalf("empty state actions overlap: %v %v", n, a)
					}
				}
			}
			s.preparing = true
			v.Frame()
			near, ok := v.AccessByRole(ui.RoleButton, title)
			if !ok || !near.Disabled || len(d.requests) != 0 {
				t.Fatal("rendering or preparing a transfer must not start discovery")
			}
			s.preparing = false
			background, cancel := context.WithCancel(t.Context())
			s.nearby = &nearbyView{cancel: cancel}
			v.Frame()
			must(t, v.Click(title))
			if s.pairing == nil || !s.pairing.discover || s.pairing.qr != nil || background.Err() == nil {
				cancel()
				t.Fatal("direct action must stop recovery and skip the QR invitation")
			}
			cancel()
			if len(s.pairing.nets) != 0 && (len(d.requests) != 1 || !d.requests[0].Discover) {
				t.Fatal("expected one nearby invitation")
			}
			v.Key(0, ui.KeyEscape)
			if s.pairing != nil {
				t.Fatal("closing discovery should return to Devices")
			}
		}
	}
}

func TestUnifiedPairing(t *testing.T) {
	for _, ip := range []string{"192.168.1.12", "2001:db8:abcd:1234:1111:2222:3333:4444"} {
		t.Run(ip, func(t *testing.T) {
			ctx, stop := context.WithCancel(t.Context())
			defer stop()
			qr, err := qrcode.New("FK3|dGVzdA|"+ip+"|54321|"+strings.Repeat("a", 64)+"|"+strings.Repeat("b", 64)+"|1900000000", qrcode.Medium)
			must(t, err)
			backend := &joinFixture{}
			s := panel{ctx: t.Context(), d: backend, pairing: &pairingView{
				cancel: stop, nets: []*net.IPNet{{IP: net.ParseIP(ip)}, {IP: net.ParseIP("192.168.1.22")}},
				invite: api.Invite{Code: "012345", Port: 54321, Until: time.Now().Add(time.Minute)},
				qr:     ui.NewBitmap(qr.Image(-1)).Pixelated(),
			}}
			var copied string
			s.writeText = func(value string) error { copied = value; return nil }
			v := ui.NewTester(s.view, 420, 560)
			for label, want := range map[string]string{"复制配对码": "012345", "复制 IP": ip, "复制端口": "54321", "复制配对信息": net.JoinHostPort(ip, "54321") + "#012345"} {
				must(t, v.Click(label))
				if copied != want {
					t.Fatalf("%s: got %q", label, copied)
				}
				if label != "复制配对信息" {
					if a, ok := v.AccessByRole(ui.RoleButton, label); !ok || a.Description != "已复制" {
						t.Fatal("missing copy feedback", label, a)
					}
				} else {
					if !v.HasText("已复制") {
						t.Fatal("missing invitation copy feedback")
					}
					q, ok := api.ParseJoinText(copied)
					if !ok || q != (api.JoinRequest{IP: ip, Port: "54321", Code: "012345"}) {
						t.Fatal(q)
					}
				}
			}
			for _, label := range []string{"添加设备", "两分钟有效的配对二维码", "点击放大", "012 345", "地址", ip, "端口", "54321", "切换地址", "刷新", "返回", "输入配对码", "附近设备"} {
				if r, ok := v.Find(label); !ok || r.W <= 0 || r.X < 0 || r.X+r.W > 420 || r.Y+r.H > 560 {
					t.Fatalf("%q not visible: %+v", label, r)
				}
			}
			v.Advance(2 * time.Second)
			s.writeText = func(string) error { return errors.New("clipboard unavailable") }
			must(t, v.Click("复制配对码"))
			if a, ok := v.AccessByRole(ui.RoleButton, "复制配对码"); !ok || a.Description != "复制失败" {
				t.Fatal("missing error feedback", a)
			}
			must(t, v.Click("复制配对信息"))
			if !v.HasText("复制失败") {
				t.Fatal("missing invitation copy error")
			}
			v.Advance(2 * time.Second)
			v.Frame()
			if !v.HasText("复制配对信息") || v.HasText("复制失败") {
				t.Fatal("copy feedback did not clear", v.Texts())
			}
			v.SetSize(windowWidth, windowHeight)
			v.SetDark(true)
			image, exists := v.Find("两分钟有效的配对二维码")
			code, found := v.Find("012 345")
			modules, _ := s.pairing.qr.Size()
			if !exists || !found || image.X+image.W >= code.X || image.W != image.H || image.W < 200 || int(image.W)%modules != 0 {
				t.Fatal("invalid wide invitation or QR module scale", image, code)
			}
			v.SetSize(420, 560)
			must(t, v.Click("输入配对码"))
			if ctx.Err() == nil || v.HasText("012 345") || !s.pairing.joining {
				t.Fatal("invitation survived switch to join")
			}
			for _, f := range [][2]string{{"地址", ip}, {"端口", "54321"}, {"配对码", "01234"}} {
				must(t, v.Click(f[0]))
				v.Type(f[1])
			}
			if b, ok := v.AccessByRole(ui.RoleButton, "连接"); !ok || !b.Disabled {
				t.Fatal("accepted incomplete form")
			}
			v.Type("5")
			v.Key(0, ui.KeyEnter)
			if backend.request != (api.JoinRequest{IP: ip, Port: "54321", Code: "012345"}) || !v.HasText("配对码不正确") {
				t.Fatal("lost request or failure", v.Texts())
			}
			v.Key(0, ui.KeyEscape)
			if _, ok := v.AccessByRole(ui.RoleButton, "添加设备"); s.pairing != nil || !ok {
				t.Fatal("did not return to devices")
			}
		})
	}
}

func TestPartialOrFailedCopyStillRevokesInvitation(t *testing.T) {
	qr, err := desktopQR("fixture", pairQRVersion)
	must(t, err)
	for _, label := range []string{"复制配对码", "复制 IP", "复制端口", "复制配对信息"} {
		ctx, cancel := context.WithCancel(t.Context())
		s := &panel{ctx: t.Context(), pairing: &pairingView{nets: qrTestAddresses(), cancel: cancel,
			qr:     ui.NewBitmap(qr.Image(-1)).Pixelated(),
			invite: api.Invite{Code: "123456", Port: 54321, Until: time.Now().Add(time.Minute)}}}
		if label != "复制配对信息" {
			s.writeText = func(string) error { return nil }
		}
		v := ui.NewTester(s.view, 420, 560)
		must(t, v.Click(label))
		v.ClickAt(2, 2)
		if s.pairing != nil || ctx.Err() == nil {
			cancel()
			t.Fatal("backdrop click kept invitation active after", label)
		}
		cancel()
	}
}

func TestCopiedInvitationLifetime(t *testing.T) {
	old := i18n.Language()
	defer i18n.SetLanguage(old)
	qr, err := desktopQR("fixture", pairQRVersion)
	must(t, err)
	for lang, hint := range map[i18n.Locale]string{
		i18n.Chinese: "返回后邀请仍有效",
		i18n.English: "Stays active on return",
	} {
		i18n.SetLanguage(lang)
		for _, width := range []int{420, windowWidth} {
			for _, welcome := range []bool{false, true} {
				ctx, cancel := context.WithCancel(t.Context())
				var tasks queuedAsyncTasks
				s := &panel{ctx: t.Context(), taskRunner: tasks.runner, writeText: func(string) error { return nil }}
				d := &delayedInvites{panel: s}
				s.d = d
				if welcome {
					s.welcome = &welcomeGuide{step: welcomePair, firstRun: true}
				} else {
					s.list = []device{{Name: "Studio", Pin: strings.Repeat("a", 64), Manual: true}}
				}
				p := &pairingView{nets: qrTestAddresses(), cancel: cancel, qr: ui.NewBitmap(qr.Image(-1)).Pixelated()}
				s.pairing = p
				v := ui.NewTesterWith(s.view, width, 560, ui.TesterOptions{Dark: welcome})
				p.invite = api.Invite{Code: "123456", Port: 54321, Until: v.Now().Add(time.Minute)}
				v.Frame()
				v.Advance(time.Second)
				code := qrBounds(t, v, i18n.Text("pair.qr"))
				before := cloneRGBA(v.Image())
				must(t, v.Click(i18n.Text("pair.copy")))
				s.windowBlur()
				for _, step := range []time.Duration{0, 16 * time.Millisecond, 3 * time.Second} {
					v.Advance(step)
					r := qrBounds(t, v, hint)
					if r.X < 0 || r.X+r.W > float32(width) || ctx.Err() != nil || qrBounds(t, v, i18n.Text("pair.qr")) != code {
						t.Fatal("missing hint or changed invitation after copy", lang, width, welcome, v.Texts())
					}
					assertRectPixelsEqual(t, "QR code", before, v.Image(), code)
				}
				v.Key(0, ui.KeyEscape)
				if ctx.Err() != nil || s.pairing != p || s.welcome != nil || v.HasText("123 456") {
					cancel()
					t.Fatal("dismissing a copied invitation must hide it and keep listening")
				}
				stop := i18n.Text("pair.cancelInvite")
				button := qrBounds(t, v, stop)
				timer := qrBounds(t, v, i18n.Text("pair.active", 0, 56))
				if timer.X+timer.W > button.X || button.X+button.W > float32(width) {
					cancel()
					t.Fatal("timer overlaps cancel action", timer, button)
				}
				v.Advance(16 * time.Millisecond)
				must(t, v.Click(i18n.Text("device.add")))
				if s.pairing != p || !v.HasText("123 456") || len(tasks.jobs) != 0 {
					cancel()
					t.Fatal("reopening replaced a live invitation")
				}
				if width == windowWidth {
					must(t, v.Click(i18n.Text("pair.switchAddress")))
					v.Advance(16 * time.Millisecond)
					if ctx.Err() == nil || !tasks.flushOne() || len(d.replies) != 1 {
						cancel()
						t.Fatal("switching addresses must replace the copied invitation")
					}
					d.replies[0](api.Invite{Text: "replacement", Code: "654321", Port: 54322, Until: v.Now().Add(time.Minute)})
					v.Frame()
					if v.HasText(hint) || !v.HasText("654 321") {
						t.Fatal("new invitation inherited copy feedback")
					}
					v.Key(0, ui.KeyEscape)
				} else {
					must(t, v.Click(i18n.Text("action.back")))
					v.Advance(55 * time.Second)
					if ctx.Err() != nil || qrBounds(t, v, stop) != button {
						cancel()
						t.Fatal("invitation did not survive until its original deadline")
					}
					if welcome {
						v.Advance(time.Second)
					} else {
						must(t, v.Click(stop))
					}
				}
				if ctx.Err() == nil || s.pairing != nil {
					cancel()
					t.Fatal("expired, canceled or uncopied invitation survived dismissal")
				}
				cancel()
			}
		}
	}
}

type copiedInviteService struct {
	*firstPairService
	invite  api.Invite
	connect chan struct{}
}

func (d *copiedInviteService) Pair(ctx context.Context, _ api.PairRequest, show func(api.Invite), confirm api.ConfirmPair) (device, error) {
	show(d.invite)
	select {
	case <-ctx.Done():
		return device{}, ctx.Err()
	case <-d.connect:
	}
	if !confirm(ctx, d.list[0].Name, "654321").Allow {
		return device{}, context.Canceled
	}
	return d.list[0], nil
}

func TestCopiedInvitationBackgroundConfirmation(t *testing.T) {
	for _, revoke := range []bool{false, true} {
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		d := &copiedInviteService{firstPairService: &firstPairService{testBackend(t)}, connect: make(chan struct{})}
		d.list = []device{{Name: "Studio", Pin: "test-123456789"}}
		s := newPanel(ctx, d)
		t.Cleanup(func() { cancel(); s.watchers.Wait() })
		s.writeText = func(string) error { return nil }
		s.notifications.status = "allowed"
		s.prefs.ReducedMotion = revoke
		updates := make(chan func(), 4)
		s.taskRunner = func(work func(func(func()))) {
			s.watchers.Go(func() { work(func(f func()) { updates <- f }) })
		}
		next := func() func() {
			t.Helper()
			select {
			case f := <-updates:
				return f
			case <-ctx.Done():
				t.Fatal("missing pairing response")
				return nil
			}
		}
		v := ui.NewTester(s.view, windowWidth, 560)
		d.invite = api.Invite{Text: "fixture", Code: "123456", Port: 54321, Until: v.Now().Add(2 * time.Minute)}
		s.pairing = &pairingView{nets: qrTestAddresses()}
		s.runPair(s.pairing)
		next()()
		v.Frame()
		must(t, v.Click("复制配对信息"))
		must(t, v.Click("返回"))
		if s.pairing == nil || !v.HasText("取消邀请") || v.HasText("123 456") {
			t.Fatal("back canceled the copied invitation or exposed its code", v.Texts())
		}
		v.Advance(time.Second)
		before, add := cloneRGBA(v.Image()), qrBounds(t, v, "添加设备")
		close(d.connect)
		prompt := next()
		s.applyPolledSnapshot(api.Snapshot{}, 0)
		v.Advance(16 * time.Millisecond)
		assertRectPixelsEqual(t, "add device", before, v.Image(), add)
		if revoke {
			must(t, v.Click("取消邀请"))
		}
		prompt()
		v.Frame()
		if revoke {
			if s.pairing != nil || v.HasText("654321") {
				t.Fatal("late confirmation revived a canceled invitation")
			}
			continue
		}
		if !v.HasText("654321") || v.HasText("取消邀请") || len(s.list) != 0 {
			t.Fatal("background pairing skipped verification", v.Texts())
		}
		must(t, v.Click("一致，配对"))
		next()()
		v.Frame()
		if s.pairing != nil || len(s.list) != 1 || s.list[0].Pin != d.list[0].Pin {
			t.Fatal("confirmation did not complete pairing")
		}
	}
}

func TestManualPairBackToQR(t *testing.T) {
	q, err := desktopQR("old invitation", pairQRVersion)
	must(t, err)
	for _, w := range []int{420, windowWidth} {
		old := &pairingView{nets: qrTestAddresses(), index: 1, single: true,
			invite: api.Invite{Code: "012345", Port: 54321, Until: time.Now().Add(time.Minute)},
			qr:     ui.NewBitmap(q.Image(-1)).Pixelated()}
		s := &panel{ctx: t.Context(), pairing: old, d: &joinFixture{}}
		v := ui.NewTester(s.view, w, 560)
		must(t, v.Click("输入配对码"))
		if v.HasText("显示本机邀请") || s.pairing.qr != nil || s.pairing.invite.Code != "" {
			t.Fatal("manual form retained the old invitation")
		}
		if w == windowWidth {
			s.pairing.draft = api.JoinRequest{IP: "192.168.1.4", Port: "54321", Code: "123456"}
			v.Frame()
			must(t, v.Click("连接"))
			if !v.HasText("配对码不正确") {
				t.Fatal("missing join failure")
			}
		}
		if s.pairing.index != old.index || !s.pairing.single {
			t.Fatal("manual form lost address choice")
		}
		d := &delayedInvites{panel: s}
		s.d = d
		must(t, v.Click("返回"))
		if s.pairing == nil || s.pairing.joining || !s.pairing.single || s.pairing.previous != nil || v.HasText("012 345") {
			t.Fatal("back must start a fresh invitation, not exit or revive the old code")
		}
		if len(s.pairing.nets) == 0 {
			if !v.HasText("请连接 Wi-Fi") {
				t.Fatal("missing offline fallback")
			}
		} else {
			if len(d.replies) != 1 || !v.HasText("正在生成邀请") {
				t.Fatal("missing new invitation request")
			}
			d.replies[0](api.Invite{Text: "new invitation", Code: "654321", Port: 54322, Until: v.Now().Add(time.Minute)})
			v.Frame()
			if !v.HasText("放大二维码") || !v.HasText("654 321") {
				t.Fatal("new invitation not displayed")
			}
		}
		must(t, v.Click("返回"))
		if s.pairing != nil {
			t.Fatal("second back did not exit pairing")
		}
	}
}

func TestPairingConfirmationAndCapabilities(t *testing.T) {
	s, v := dropPanel(t)
	s.list[0].Manual = true
	s.states[s.list[0].Pin] = presence{online: true, lan: "192.168.1.10"}
	s.list = s.list[:1]
	v.Frame()
	must(t, v.Click("更多设备操作"))
	if s.needsNearby() || slices.Contains(v.Menu(), "扫码重连") {
		t.Fatal("offered a phone-only operation")
	}
	v.CloseMenu()
	must(t, v.Click("连接方式"))
	must(t, v.Click("网络详情"))
	if !v.HasText("自动") || !v.HasText("仅 Tailscale") || !v.HasText("SSH 连接") {
		t.Fatal("missing computer routes", v.Texts())
	}
	must(t, v.Click("返回设备"))
	answer := make(chan api.PairDecision, 1)
	s.pairing = &pairingView{check: "098765", name: "test", answer: answer}
	v.Frame()
	if !v.HasText("098765") || v.HasText("输入配对码") || len(answer) != 0 {
		t.Fatal("missing independent user confirmation")
	}
	must(t, v.Click("一致，配对"))
	if len(answer) != 1 || <-answer != (api.PairDecision{Allow: true}) || !v.HasText("等待对方确认") {
		t.Fatal("missing approval")
	}
}

type offerFixture struct {
	api.Service
	id    string
	allow bool
	err   error
}

func (f *offerFixture) Decide(id string, allow bool) error { f.id, f.allow = id, allow; return f.err }

func TestOfferDecisionAcrossFrames(t *testing.T) {
	defer i18n.SetLanguage(i18n.Language())
	for _, lang := range []i18n.Locale{i18n.Chinese, i18n.English} {
		i18n.SetLanguage(lang)
		var q queuedAsyncTasks
		d := &offerFixture{}
		s := newPanel(t.Context(), d)
		s.taskRunner = q.runner
		s.prefs.ReducedMotion = true
		v := ui.NewTester(s.view, 420, 560)
		first := api.Offer{ID: "one", Name: "Studio", Pin: strings.Repeat("a", 64), Until: v.Now().Add(time.Minute),
			Files: []api.OfferedFile{{Name: "photo.jpg", Size: 180}}}
		second := first
		second.ID, second.Name = "two", "Kitchen"
		show := func(o *api.Offer) {
			s.applyPolledSnapshot(api.Snapshot{Offer: o}, 0)
			v.Frame()
		}
		show(&first)
		v.Advance(time.Second)
		receive, decline := i18n.Text("action.receive"), i18n.Text("action.decline")
		other, ok := v.AccessByRole(ui.RoleButton, decline)
		if !ok {
			t.Fatal("missing decline action")
		}
		before := cloneRGBA(v.Image())
		must(t, v.Click(receive))
		v.Move(1, 1)
		v.Key(0, ui.KeyEscape)
		v.Advance(16 * time.Millisecond)
		show(&first)
		if b, ok := v.AccessByRole(ui.RoleButton, decline); !ok || !b.Disabled || len(q.jobs) != 1 {
			t.Fatal("decision was lost or repeated")
		}
		assertRectPixelsEqual(t, "decline while accepting", before, v.Image(), other.Bounds)
		q.flushOne()
		show(&first)
		if s.offer != nil || d.id != first.ID || !d.allow || v.HasText(receive) {
			t.Fatal("late poll resurrected an accepted request")
		}
		show(&second)
		show(&first)
		if s.offer != &second {
			t.Fatal("stale offer replaced the next sender")
		}
		must(t, v.Click(decline))
		third := second
		third.ID = "three"
		show(&third)
		q.flushOne()
		v.Frame()
		if s.offer != &third || d.id != second.ID || d.allow {
			t.Fatal("late decline closed the next offer")
		}
		d.err = errors.New("dial unix /private/example.sock: unavailable")
		must(t, v.Click(receive))
		q.flushOne()
		show(&third)
		if s.offer != &third || !v.HasText(i18n.Text("offer.unconfirmed")) || v.HasText("example.sock") || len(q.jobs) != 0 {
			t.Fatal("missing safe feedback or automatic retry after transport error", v.Texts())
		}
		d.err = api.Fail("OFFER_EXPIRED", i18n.Wire("inbox.requestExpired"))
		must(t, v.Click(decline))
		q.flushOne()
		show(&third)
		if s.offer != nil || s.listNote.label == nil || !strings.Contains(s.listNote.label(), i18n.Text("inbox.requestExpired")) {
			t.Fatal("expired decision returned to the screen")
		}
		expired := first
		expired.ID, expired.Until = "four", v.Now().Add(100*time.Millisecond)
		show(&expired)
		v.Advance(time.Second)
		if !v.HasText(i18n.Text("inbox.requestExpired")) || v.HasText(receive) {
			t.Fatal("expired request still actionable", v.Texts())
		}
		v.Key(0, ui.KeyEscape)
		show(&expired)
		if s.offer != nil || len(q.jobs) != 0 {
			t.Fatal("sent a decision for a timed-out offer")
		}
	}
}

func TestOfferDialog(t *testing.T) {
	f := &offerFixture{}
	s := newPanel(t.Context(), f)
	offer := &api.Offer{ID: "one", Name: "朋友", Pin: strings.Repeat("a", 64), Until: time.Now().Add(time.Minute)}
	for _, name := range []string{"1", "2", "3", "4", "5", "6"} {
		offer.Files = append(offer.Files, api.OfferedFile{Name: name + ".txt", Size: 100})
	}
	s.applySnapshot(api.Snapshot{Offer: offer})
	v := ui.NewTester(s.view, 420, 560)
	if !v.HasText("1.txt") || !v.HasText("共 6 个文件") {
		t.Fatal("missing preview")
	}
	v.ClickAt(3, 3)
	if s.offer == nil || f.id != "" {
		t.Fatal("clicking outside decided the request")
	}
	must(t, v.Click("下一页"))
	if !v.HasText("6.txt") {
		t.Fatal("missing next page")
	}
	must(t, v.Click("接收"))
	if f.id != "one" || !f.allow || s.offer != nil {
		t.Fatal("approval failed")
	}
	offer.ID = "two"
	s.applySnapshot(api.Snapshot{Offer: offer})
	v.Frame()
	must(t, v.Click("拒绝"))
	if f.id != "two" || f.allow {
		t.Fatal("decline failed")
	}
}

func TestPasteEndpoint(t *testing.T) {
	if q, ok := api.ParseJoinText("192.168.0.1:1234#012 345"); !ok || q.Code != "012345" {
		t.Fatal("could not paste the displayed code")
	}
	for _, bad := range []string{"01 2345", "012  345", "012-345", "012 34a", "012 3456", "012\n345"} {
		if _, ok := api.ParseJoinText("192.168.0.1:1234#" + bad); ok {
			t.Fatal("accepted invalid code", bad)
		}
	}
	if _, err := (api.JoinRequest{IP: "192.168.0.1", Port: "1234", Code: "012 345"}).Endpoint(); err == nil {
		t.Fatal("accepted formatted code on the wire")
	}
	if q, ok := api.ParseJoinText("  [2001:db8::1]:1234  "); !ok || q.Code != "" || q.IP != "2001:db8::1" || q.Port != "1234" {
		t.Fatal(q)
	}
	for _, bad := range []string{"localhost:1234#012345", "192.168.0.1:1234#", "192.168.0.1:1234#12345", "192.168.0.1:65536#012345", "[::1]:443"} {
		if _, ok := api.ParseJoinText(bad); ok {
			t.Fatal(bad)
		}
	}
}

func TestPairAddressBar(t *testing.T) {
	nets := qrTestAddresses()
	v6 := &net.IPNet{IP: net.ParseIP("2001:db8::8")}
	p := &pairingView{nets: nets, index: 1}
	if p.refreshIndex([]*net.IPNet{v6, nets[0], nets[1]}) != 2 ||
		p.refreshIndex([]*net.IPNet{nets[0], v6}) != 1 || p.refreshIndex(nil) != 0 {
		t.Fatal("refresh lost the selected IP or address family")
	}
	for _, width := range []int{420, 759, 760, windowWidth} {
		p := &pairingView{nets: nets}
		s := &panel{ctx: t.Context(), pairing: p}
		d := &delayedInvites{panel: s}
		s.d = d
		v := ui.NewTester(s.view, width, 560)
		switchAction, ok := v.AccessByRole(ui.RoleButton, "切换地址")
		if !ok || !strings.Contains(switchAction.Description, "IPv4 连不上时切换到 IPv6") || !v.HasText("1/2") {
			t.Fatal("missing alternate address hint", v.Texts())
		}
		p.failure = "fk:pair.reverseVerify"
		v.Frame()
		if v.HasText("dial tcp") || v.HasText("复制配对信息") || !v.HasText("验证未通过") {
			t.Fatal("unhelpful failure state", v.Texts())
		}
		switcher := qrBounds(t, v, "切换地址")
		if switcher.H < toolHeight || switcher.Y != qrBounds(t, v, "刷新").Y {
			t.Fatal("missing address recovery action", switcher)
		}
		must(t, v.Click("切换地址"))
		if !v.HasText("IPv6") || !v.HasText("2/2") || v.HasText("未能添加设备") {
			t.Fatal("did not move to the new invitation", v.Texts())
		}
	}
}

func TestNearbyPairSelection(t *testing.T) {
	for _, w := range []int{420, windowWidth} {
		backend := &joinFixture{}
		s := panel{ctx: t.Context(), d: backend}
		v := ui.NewTester(s.view, w, 560)
		ctx, stop := context.WithCancel(t.Context())
		id := strings.Repeat("ab", 28)
		s.pairing = &pairingView{discover: true, cancel: stop, invite: api.Invite{
			LocalID: strings.Repeat("cd", 28), Code: "123456", Until: v.Now().Add(time.Minute),
			Candidates: []api.PairCandidate{{ID: id, V4: netip.MustParseAddrPort("192.168.1.5:12345"), V6: netip.MustParseAddrPort("[2001:db8::2]:23456")}},
		}}
		v.Frame()
		for _, label := range []string{"IPv4 配对", "IPv6 配对", "停止发现", "电脑 · ABABAB"} {
			qrBounds(t, v, label)
		}
		must(t, v.Click("IPv6 配对"))
		if ctx.Err() == nil || v.HasText("123456") || v.HasText("端口") || !v.HasText("ABABAB") {
			t.Fatal("stale invitation", v.Texts())
		}
		must(t, v.Click("配对码"))
		v.Type("012 34")
		v.Key(0, ui.KeyEnter)
		if backend.request.Code != "" || !v.HasText(i18n.Text("join.code")) {
			t.Fatal("incomplete code lacks a correction", v.Texts())
		}
		v.Type("5")
		v.Key(0, ui.KeyEnter)
		if backend.request != (api.JoinRequest{IP: "2001:db8::2", Port: "23456", Code: "012345", LocalID: id}) {
			t.Fatal(backend.request)
		}
		ctx, stop = context.WithCancel(t.Context())
		s.pairing = &pairingView{discover: true, cancel: stop}
		s.stopLocalPair()
		if ctx.Err() == nil || s.pairing != nil {
			t.Fatal("explicit stop left discovery running")
		}
	}
}

func TestPairWindowBlur(t *testing.T) {
	for _, dark := range []bool{false, true} {
		q := &queuedAsyncTasks{}
		s := &panel{ctx: t.Context(), taskRunner: q.runner}
		s.prefs.ReducedMotion = dark
		d := &delayedInvites{panel: s}
		s.d = d
		v := ui.NewTesterWith(s.view, 420, 560, ui.TesterOptions{Dark: dark})
		p := &pairingView{discover: true, nets: qrTestAddresses()}
		s.pairing = p
		s.runPair(p)
		v.Frame()
		s.windowBlur()
		v.Advance(16 * time.Millisecond)
		if s.pairing != p || !q.flushOne() || len(d.replies) != 1 {
			t.Fatal("switching apps interrupted startup")
		}
		inv := api.Invite{Code: "012345", LocalID: strings.Repeat("12", 28), Until: v.Now().Add(time.Minute)}
		d.replies[0](inv)
		v.Frame()
		v.Advance(time.Second)
		before, code := cloneRGBA(v.Image()), qrBounds(t, v, inv.Code)
		automatic, stop := context.WithCancel(t.Context())
		s.nearby = &nearbyView{cancel: stop}
		s.windowBlur()
		v.Frame()
		for _, step := range []time.Duration{0, 16 * time.Millisecond, 2 * time.Second} {
			v.Advance(step)
			if s.pairing != p || !p.invite.Until.Equal(inv.Until) || !v.HasText(inv.Code) || automatic.Err() == nil {
				t.Fatal("blur changed the active invitation or kept automatic reconnect running", v.Texts())
			}
			assertRectPixelsEqual(t, "pairing code", before, v.Image(), code)
		}
		must(t, v.Click("停止发现"))
		d.replies[0](inv)
		v.Frame()
		if s.pairing != nil || v.HasText(inv.Code) {
			t.Fatal("late update reopened a stopped invitation")
		}
	}
}

func TestPairEndpointText(t *testing.T) {
	for raw, want := range map[string]string{
		"192.168.1.1":                            "192.168.1.1",
		"54321":                                  "54321",
		"2001:db8:abcd:1234:1111:2222:3333:4444": "2001:db8:abcd:1234:\n1111:2222:3333:4444",
		"2001:db8:abcd::1111:2222:3333":          "2001:db8:abcd::\n1111:2222:3333",
	} {
		if got := pairEndpointText(raw); got != want {
			t.Errorf("%s: got %q, want %q", raw, got, want)
		}
	}
}

func TestInvitationEnglishTextFits(t *testing.T) {
	defer i18n.SetLanguage(i18n.Language())
	i18n.SetLanguage(i18n.English)
	q, err := desktopQR("test invitation", pairQRVersion)
	must(t, err)
	p := &pairingView{nets: qrTestAddresses(), qr: ui.NewBitmap(q.Image(-1)).Pixelated()}
	s := &panel{pairing: p}
	clock := i18n.Text("pair.expires", 1, 49)
	widths := make(map[string]float32)
	v := ui.NewTester(func(c *ui.Context) {
		s.view(c)
		widths[clock], _ = c.MeasureText(0, ui.Span{Text: clock, Size: detailSize, Features: "tnum"})
		for _, key := range []string{"pair.code", "pair.address", "pair.port"} {
			label := i18n.Text(key)
			widths[label] = labelWidth(c, label, detailSize, 400)
		}
	}, 420, 560)
	p.invite = api.Invite{Code: "450021", Port: 54321, Dual: true, Until: v.Now().Add(109 * time.Second)}
	for _, w := range []int{420, 759, 760, windowWidth} {
		v.SetSize(w, 560)
		v.Frame()
		for label, want := range widths {
			if r := qrBounds(t, v, label); r.W+0.01 < want {
				t.Errorf("width %d: %q clipped to %g, needs %g", w, label, r.W, want)
			}
		}
		leading := i18n.Text("qr.click")
		if w < 760 {
			leading = i18n.Text("pair.switchAddress")
		}
		button, ok := v.AccessByRole(ui.RoleButton, leading)
		timer := qrBounds(t, v, clock)
		refresh := qrBounds(t, v, i18n.Text("action.refresh"))
		if !ok || button.Offscreen || button.Bounds.W < toolHeight || button.Bounds.X+button.Bounds.W > timer.X ||
			timer.X+timer.W > refresh.X || refresh.X+refresh.W > float32(w) {
			t.Fatalf("width %d: crowded countdown row: %v %v %v", w, button.Bounds, timer, refresh)
		}
	}
}

func TestInvitationGridAndClock(t *testing.T) {
	q, err := desktopQR("test invitation", pairQRVersion)
	must(t, err)
	for _, w := range []int{420, 759, 760, windowWidth} {
		p := &pairingView{nets: qrTestAddresses(), index: 1, qr: ui.NewBitmap(q.Image(-1)).Pixelated()}
		s := &panel{pairing: p}
		v := ui.NewTester(s.view, w, 560)
		v.SetDark(w == 420 || w == 760)
		p.invite = api.Invite{Code: "450021", Port: 54321, Until: v.Now().Add(109 * time.Second)}
		v.Frame()
		bounds := func(label string) ui.Rect { return qrBounds(t, v, label) }
		back, title := bounds("返回"), invitationTitle(t, v)
		action, ok := v.AccessByRole(ui.RoleButton, "附近设备")
		if !ok || action.Offscreen || action.Bounds.W <= 0 {
			t.Fatal("missing discovery action in the pairing dialog", action)
		}
		nearby := action.Bounds
		qr := bounds("放大二维码")
		if 2*title.X+title.W != float32(w) || back.Y != nearby.Y || back.Y+back.H > qr.Y ||
			back.X+back.W >= title.X || title.X+title.W >= nearby.X {
			t.Fatal("navigation must flank the title above the QR", w, back, title, nearby, qr)
		}
		if (w < 760 && 2*qr.X+qr.W != float32(w)) || (w >= 760 && back.X != qr.X) {
			t.Fatal("misaligned QR", w, qr)
		}
		copyCode := bounds("复制配对码")
		for _, label := range []string{"复制配对码", "复制 IP", "复制端口"} {
			r := bounds(label)
			if r.X != copyCode.X || r.W < toolHeight || r.H < toolHeight || r.X+r.W > float32(w) {
				t.Fatal("misaligned copy target", w, label, r)
			}
		}
		ip := bounds(p.nets[p.index].IP.String())
		if ip.X != bounds("450 021").X || ip.X != bounds("54321").X || ip.X+ip.W > copyCode.X || ip.Y+ip.H > bounds("54321").Y {
			t.Fatal("values misaligned or overflowing", w, ip)
		}
		mode, switcher := bounds("IPv6"), bounds("切换地址")
		if switcher.X < mode.X+mode.W || switcher.X-(mode.X+mode.W) > 64 || switcher.Y > mode.Y || switcher.Y+switcher.H < mode.Y+mode.H {
			t.Fatal("address switch detached from network mode", w, mode, switcher)
		}
		refresh, clock := bounds("刷新"), bounds("01:49 后失效")
		if w < 760 && (switcher.Y != refresh.Y || switcher.X+switcher.W > clock.X || clock.X+clock.W > refresh.X) {
			t.Fatal("compact QR toolbar overlaps", w, switcher, clock, refresh)
		}
		for _, tick := range []struct {
			after time.Duration
			want  string
		}{
			{10 * time.Second, "01:39"}, {40 * time.Second, "00:59"}, {50 * time.Second, "00:09"},
		} {
			v.Advance(tick.after)
			if bounds(tick.want+" 后失效") != clock || bounds("刷新") != refresh || bounds("复制配对码") != copyCode {
				t.Fatal("countdown moved controls", w, tick.want)
			}
		}
		v.Advance(9 * time.Second)
		copyAll, ok := v.AccessByRole(ui.RoleButton, "复制配对信息")
		if !ok || !copyAll.Disabled || bounds("刷新") != refresh || v.HasText("450 021") || v.HasText("放大二维码") {
			t.Fatal("expired invitation remained active", w, v.Texts())
		}
		must(t, v.Click("返回"))
		if s.pairing != nil {
			t.Fatal("back did not dismiss the invitation")
		}
	}
}

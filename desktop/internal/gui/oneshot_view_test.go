package gui

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"flitkin/internal/api"
	"flitkin/internal/i18n"
)

type fakeOneShotService struct {
	*fakeService
	mu           sync.Mutex
	sendSession  api.OneShotSendSession
	sendFactory  func(api.OneShotSendRequest) (api.OneShotSendSession, error)
	sendRequests []api.OneShotSendRequest
	recvSession  api.OneShotReceiveSession
	candidates   []api.OneShotCandidate
}

type fakeOneShotSendSession struct {
	mu     sync.Mutex
	state  api.OneShotSendState
	closed bool
}

func (f *fakeOneShotSendSession) Status() (api.OneShotSendState, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed {
		return api.OneShotSendState{}, context.Canceled
	}
	return f.state, nil
}
func (f *fakeOneShotSendSession) Approve(uint64, bool) error { return nil }
func (f *fakeOneShotSendSession) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closed = true
	return nil
}

func (f *fakeOneShotService) OneShotSend(_ context.Context, req api.OneShotSendRequest) (api.OneShotSendSession, error) {
	f.mu.Lock()
	f.sendRequests = append(f.sendRequests, req)
	factory := f.sendFactory
	sess := f.sendSession
	f.mu.Unlock()
	if factory != nil {
		return factory(req)
	}
	return sess, nil
}

func (f *fakeOneShotService) OneShotBrowse(ctx context.Context, show func([]api.OneShotCandidate)) error {
	show(f.candidates)
	<-ctx.Done()
	return nil
}

func (f *fakeOneShotService) OneShotReceive(context.Context, api.OneShotReceiveRequest) (api.OneShotReceiveSession, error) {
	return f.recvSession, nil
}

func TestOneShotShareUIAndHistoryFilter(t *testing.T) {
	base := testBackend(t)
	svc := &fakeOneShotService{
		fakeService: base,
		sendSession: &fakeOneShotSendSession{
			state: api.OneShotSendState{
				QR:        "FKT1|127.0.0.1|45123|" + "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa" + "|" + "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb" + "|2000000000",
				Code:      "654321",
				ShortID:   "a1b2c3d4e5f60718",
				Until:     time.Now().Add(120 * time.Second),
				Total:     10,
				FileCount: 1,
			},
		},
	}
	s := newPanel(t.Context(), svc)
	s.rows = []transfer{
		{ID: "1", Direction: sent, Name: "secret.pdf", Path: "/tmp/secret.pdf", OneShot: true, Status: confirmed, At: time.Now()},
		{ID: "2", Direction: received, Name: "normal.txt", Path: "/tmp/normal.txt", Peer: "Pixel", Pin: "cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc", Status: confirmed, At: time.Now().Add(-time.Minute)},
	}
	v := ui.NewTester(s.view, 1080, 680)

	must(t, v.Click("传输记录"))
	if !v.HasText("临时传输") {
		t.Fatalf("expected 临时传输 category in history filter, got: %v", v.Texts())
	}

	must(t, v.Click("临时分享"))
	if _, ok := v.AccessByRole(ui.RoleRadio, i18n.Text("oneshot.encrypted")); !ok || !v.HasText("加密直传") || !v.HasText("接收临时文件") {
		t.Fatalf("expected encrypted mode controls, got: %v", v.Texts())
	}
	if !v.HasText("已接收的文件仍会保留") || v.HasText("传完即焚") {
		t.Fatal("one-shot access must not imply file deletion", v.Texts())
	}
	zone, ok := v.Find(i18n.Text("share.drop"))
	if !ok || !v.DragFiles(zone.X, zone.Y) || !v.HasText("松开生成二维码和取件码") || v.HasText(i18n.Text("share.release")) {
		t.Fatal("encrypted drop advertised a browser link", v.Texts())
	}
	v.DragFilesOut()
	s.addresses = []*net.IPNet{localTestNet}
	s.beginShare(testShareFiles(t, "secret.pdf"))
	v.Frame()
	if s.oneShotSend == nil || !v.HasText("654321") || !v.HasText("编号 #A1B2C3") {
		t.Fatalf("expected active one-shot send view with pickup code and short ID, got: %v", v.Texts())
	}
}

type queuedTaskRunner struct {
	jobs []func()
}

func (q *queuedTaskRunner) run(work func(func(func()))) {
	q.jobs = append(q.jobs, func() {
		work(func(apply func()) { apply() })
	})
}

func (q *queuedTaskRunner) flush() {
	for len(q.jobs) > 0 {
		job := q.jobs[0]
		q.jobs = q.jobs[1:]
		job()
	}
}

func TestQuickShareAddressSwitchNoFlicker(t *testing.T) {
	for _, mode := range []struct {
		name      string
		encrypted bool
	}{
		{"encrypted", true},
		{"web", false},
	} {
		for _, w := range []int{420, windowWidth} {
			t.Run(mode.name+"/"+strconv.Itoa(w), func(t *testing.T) {
				var queue queuedTaskRunner
				var created []*fakeOneShotSendSession
				var svc api.Service
				if mode.encrypted {
					n := 0
					svc = &fakeOneShotService{
						fakeService: testBackend(t),
						sendFactory: func(req api.OneShotSendRequest) (api.OneShotSendSession, error) {
							n++
							sess := &fakeOneShotSendSession{
								state: api.OneShotSendState{
									QR:        fmt.Sprintf("FKT1|%s|%d|%s|%s|2000000000", req.IP, 45120+n, strings.Repeat("a", 64), strings.Repeat("b", 64)),
									Code:      fmt.Sprintf("%06d", 100000+n),
									ShortID:   fmt.Sprintf("a1b2c%011d", n),
									Until:     time.Now().Add(120 * time.Second),
									Total:     10,
									FileCount: 1,
								},
							}
							created = append(created, sess)
							return sess, nil
						},
					}
				} else {
					svc = layoutShareService{}
				}
				s := newPanel(t.Context(), svc)
				s.page = pageShare
				s.prefs.ReducedMotion = true
				if !mode.encrypted {
					s.shareMode = 1
				}
				s.setShareAddresses(qrTestAddresses())
				s.beginShare(testShareFiles(t, "secret.pdf"))

				v := ui.NewTester(s.view, w, 560)
				v.Frame()
				before := *v.Image()
				before.Pix = bytes.Clone(before.Pix)

				copyLabel := "复制口令"
				if !mode.encrypted {
					copyLabel = "复制链接"
				}
				controls := []string{"停止", "切换地址", "刷新", copyLabel}
				beforeBounds := make(map[string]ui.Rect, len(controls))
				for _, name := range controls {
					beforeBounds[name] = qrBounds(t, v, name)
				}
				qrBefore := qrBounds(t, v, "一次性下载二维码")

				s.taskRunner = queue.run
				if mode.encrypted {
					s.oneShotSend.nextCheck = time.Time{}
				} else {
					s.share.nextCheck = time.Time{}
				}
				v.Frame()
				stalePoll := queue.jobs[0]
				queue.jobs = queue.jobs[1:]

				must(t, v.Click("切换地址"))
				if len(queue.jobs) != 1 {
					t.Fatalf("expected 1 queued replacement job, got %d", len(queue.jobs))
				}

				if v.HasText("拖入文件或文件夹") || v.HasText("正在准备…") || v.HasText("分享服务已中断") {
					t.Fatalf("flashed setup or error view during address switch: %v", v.Texts())
				}
				if qrBounds(t, v, "一次性下载二维码") != qrBefore {
					t.Fatalf("QR moved during address switch")
				}
				after := v.Image()
				for _, name := range controls {
					r := beforeBounds[name]
					if got := qrBounds(t, v, name); got != r {
						t.Fatalf("control %s moved during handoff: %v -> %v", name, r, got)
					}
					b, ok := v.AccessByRole(ui.RoleButton, name)
					wantDisabled := name != "停止"
					if !ok || b.Disabled != wantDisabled {
						t.Fatalf("control %s disabled=%v, want %v", name, b.Disabled, wantDisabled)
					}
					if name == "切换地址" {
						continue
					}
					for y := int(r.Y); y < int(r.Y+r.H); y++ {
						start, end := before.PixOffset(int(r.X), y), before.PixOffset(int(r.X+r.W), y)
						if !bytes.Equal(before.Pix[start:end], after.Pix[start:end]) {
							t.Fatalf("control %s flashed pixels on row %d", name, y)
						}
					}
				}

				queue.flush()
				stalePoll()
				v.Frame()
				if s.shareReplacing || v.HasText("分享服务已中断") {
					t.Fatalf("shareReplacing=%v or stale poll flashed interrupted: %v", s.shareReplacing, v.Texts())
				}
				if mode.encrypted {
					if !v.HasText("100002") || len(created) != 2 || !created[0].closed {
						t.Fatalf("expected new encrypted session and closed old one, texts=%v", v.Texts())
					}
				} else if !strings.Contains(s.share.link(), qrTestAddresses()[1].IP.String()) {
					t.Fatalf("expected IPv6 link after switch, got %q", s.share.link())
				}

				must(t, v.Click("切换地址"))
				if len(queue.jobs) != 1 {
					t.Fatalf("expected queued switch job, got %d", len(queue.jobs))
				}
				must(t, v.Click("停止"))
				queue.flush()
				v.Frame()
				if s.shareActive() || s.shareReplacing {
					t.Fatalf("late replacement revived stopped share")
				}
				if mode.encrypted && (len(created) != 3 || !created[2].closed) {
					t.Fatalf("late encrypted session was not closed")
				}
			})
		}
	}
}

func TestQuickShareNavigationSync(t *testing.T) {
	for _, encrypted := range []bool{true, false} {
		name := "web"
		if encrypted {
			name = "encrypted"
		}
		t.Run(name, func(t *testing.T) {
			var osSess *fakeOneShotSendSession
			var svc api.Service
			if encrypted {
				osSess = &fakeOneShotSendSession{
					state: api.OneShotSendState{
						QR:        "FKT1|127.0.0.1|45123|" + strings.Repeat("a", 64) + "|" + strings.Repeat("b", 64) + "|2000000000",
						Code:      "654321",
						ShortID:   "a1b2c3d4e5f60718",
						Until:     time.Now().Add(120 * time.Second),
						Total:     10,
						FileCount: 1,
					},
				}
				svc = &fakeOneShotService{fakeService: testBackend(t), sendSession: osSess}
			} else {
				svc = testBackend(t)
			}
			s := newPanel(t.Context(), svc)
			s.page = pageShare
			if !encrypted {
				s.shareMode = 1
			}
			s.setShareAddresses([]*net.IPNet{localTestNet})
			s.beginShare(testShareFiles(t, "README.md"))
			if encrypted {
				defer func() {
					if s.oneShotSend != nil {
						s.oneShotSend.stop()
					}
				}()
			} else {
				defer func() {
					if s.share != nil {
						s.share.stop()
					}
				}()
			}

			v := ui.NewTester(s.view, windowWidth, windowHeight)
			v.Frame()

			nav, ok := v.Find("设备")
			if !ok {
				t.Fatal("missing Devices sidebar item")
			}
			v.ClickAt(nav.X+nav.W/2, nav.Y+nav.H/2)
			if s.page != pageShare || !s.shareActive() {
				t.Fatalf("live share allowed sidebar navigation: page=%d active=%v", s.page, s.shareActive())
			}

			if encrypted {
				osSess.mu.Lock()
				osSess.state.Result = i18n.Wire("transfer.declined")
				osSess.mu.Unlock()
			} else {
				s.share.state.Result = i18n.Wire("transfer.declined")
				s.taskRunner = func(work func(func(func()))) {
					work(func(apply func()) { apply() })
				}
			}
			v.Frame()
			if !v.HasText(i18n.Text("transfer.declined")) || !v.HasText("重新生成") || !v.HasText("返回") {
				t.Fatalf("expected declined state with Back and Regenerate, got: %v", v.Texts())
			}

			must(t, v.Click("设备"))
			if s.page != pageDevices || s.shareActive() {
				t.Fatalf("sidebar did not dismiss finished share: page=%d active=%v", s.page, s.shareActive())
			}
			if v.HasText(i18n.Text("transfer.declined")) || v.HasText("重新生成") {
				t.Fatalf("finished share still rendered after switching to Devices: %v", v.Texts())
			}
		})
	}
}

func TestQuickShareModeLayout(t *testing.T) {
	previous := i18n.Language()
	defer i18n.SetLanguage(previous)
	for _, lang := range []i18n.Locale{i18n.English, i18n.Chinese} {
		i18n.SetLanguage(lang)
		for _, scale := range []float32{1, 1.25, 1.5, 2} {
			for _, width := range []int{420, sidebarAt, splitAt, windowWidth} {
				t.Run(fmt.Sprintf("%s/%g/%d", lang, scale, width), func(t *testing.T) {
					svc := &fakeOneShotService{
						fakeService: testBackend(t),
						sendSession: &fakeOneShotSendSession{
							state: api.OneShotSendState{
								QR:        "FKT1|127.0.0.1|45123|" + strings.Repeat("a", 64) + "|" + strings.Repeat("b", 64) + "|2000000000",
								Code:      "654321",
								ShortID:   "a1b2c3d4e5f60718",
								Until:     time.Now().Add(120 * time.Second),
								Total:     10,
								FileCount: 1,
							},
						},
					}
					s := newPanel(t.Context(), svc)
					s.page = pageShare
					s.prefs.ReducedMotion = true
					v := ui.NewTester(s.view, width, 560)
					v.SetScale(scale)
					v.Frame()

					paneLeft, paneRight := float32(0), float32(width)
					if width >= sidebarAt {
						paneLeft = sidebarWidth
					}
					enc, ok1 := v.AccessByRole(ui.RoleRadio, i18n.Text("oneshot.encrypted"))
					web, ok2 := v.AccessByRole(ui.RoleRadio, i18n.Text("oneshot.web"))
					if !ok1 || !ok2 {
						t.Fatalf("missing mode radio buttons: %v", v.Texts())
					}
					for name, r := range map[string]ui.Rect{"encrypted": enc.Bounds, "web": web.Bounds} {
						if r.W <= 0 || r.H < 28 || r.X < paneLeft-.5 || r.X+r.W > paneRight+.5 || r.Y < 0 || r.Y+r.H > 560.5 {
							t.Fatalf("%s mode button clipped outside pane [%g,%g]: %+v", name, paneLeft, paneRight, r)
						}
					}
					if enc.Bounds.X < web.Bounds.X+web.Bounds.W && web.Bounds.X < enc.Bounds.X+enc.Bounds.W &&
						enc.Bounds.Y < web.Bounds.Y+web.Bounds.H && web.Bounds.Y < enc.Bounds.Y+enc.Bounds.H {
						t.Fatalf("mode segments overlap: enc=%+v web=%+v", enc.Bounds, web.Bounds)
					}
					askEnc, hasAsk := v.AccessByRole(ui.RoleSwitch, i18n.Text("share.ask"))
					dropEnc, ok := v.Find(i18n.Text("share.drop"))
					if !ok {
						t.Fatalf("missing drop prompt: %v", v.Texts())
					}
					if !v.HasText(i18n.Text("oneshot.encryptedLead")) {
						t.Fatalf("missing encrypted notice: %v", v.Texts())
					}

					must(t, v.Click(i18n.Text("oneshot.web")))
					if s.shareMode != 1 {
						t.Fatal("failed to switch to web share mode")
					}
					ask, okAsk := v.AccessByRole(ui.RoleSwitch, i18n.Text("share.ask"))
					campus, ok := v.AccessByRole(ui.RoleSwitch, i18n.Text("share.campus"))
					if !ok || !okAsk || campus.Bounds.X < paneLeft-.5 || campus.Bounds.X+campus.Bounds.W > paneRight+.5 ||
						ask.Bounds.X < paneLeft-.5 || ask.Bounds.X+ask.Bounds.W > paneRight+.5 {
						t.Fatalf("share switches clipped outside pane [%g,%g]: ask=%+v campus=%+v", paneLeft, paneRight, ask.Bounds, campus.Bounds)
					}
					if ask.Bounds.X < campus.Bounds.X+campus.Bounds.W && campus.Bounds.X < ask.Bounds.X+ask.Bounds.W &&
						ask.Bounds.Y < campus.Bounds.Y+campus.Bounds.H && campus.Bounds.Y < ask.Bounds.Y+ask.Bounds.H {
						t.Fatalf("share switches overlap: ask=%+v campus=%+v", ask.Bounds, campus.Bounds)
					}
					plain, ok := v.Find(i18n.Text("share.plain"))
					if !ok || plain.X < paneLeft-.5 || plain.X+plain.W > paneRight+.5 {
						t.Fatalf("plain HTTP warning clipped outside pane [%g,%g]: %+v", paneLeft, paneRight, plain)
					}
					dropWeb, ok := v.Find(i18n.Text("share.drop"))
					if !ok || dropWeb.Y+dropWeb.H > 560.5 {
						t.Fatalf("web drop prompt clipped: %+v", dropWeb)
					}
					if width >= windowWidth && (!hasAsk || askEnc.Bounds.Y != ask.Bounds.Y || askEnc.Bounds.H != ask.Bounds.H) {
						t.Fatalf("approval row shifted vertically between modes: enc=%+v web=%+v", askEnc.Bounds, ask.Bounds)
					}
					if width >= windowWidth && dropWeb.Y != dropEnc.Y {
						t.Fatalf("drop zone shifted vertically between modes: enc=%+v web=%+v", dropEnc, dropWeb)
					}

					must(t, v.Click(i18n.Text("share.campus")))
					askLocked, ok := v.AccessByRole(ui.RoleSwitch, i18n.Text("share.ask"))
					if !ok || !askLocked.Checked || !askLocked.Disabled {
						t.Fatalf("campus mode must lock confirmation switch on: %+v", askLocked)
					}
					must(t, v.Click(i18n.Text("share.campus")))

					must(t, v.Click(i18n.Text("oneshot.encrypted")))
					s.setShareAddresses(qrTestAddresses())
					s.beginShare(testShareFiles(t, "secret.pdf"))
					v.Frame()
					stop := qrBounds(t, v, i18n.Text("action.stop"))
					switcher := qrBounds(t, v, i18n.Text("pair.switchAddress"))
					refresh := qrBounds(t, v, i18n.Text("action.refresh"))
					if stop.Y != switcher.Y || switcher.Y != refresh.Y || stop.X+stop.W+spaceM > switcher.X+.5 ||
						switcher.X+switcher.W+spaceM > refresh.X+.5 || refresh.X+refresh.W > float32(width)-gutter+.5 {
						t.Fatal("crowded sharing actions", stop, switcher, refresh)
					}
					copyBtn, ok := v.AccessByRole(ui.RoleButton, i18n.Text("oneshot.copyQR"))
					if !ok || copyBtn.Bounds.X+copyBtn.Bounds.W > float32(width)+.5 {
						t.Fatalf("copy code button clipped: %+v", copyBtn.Bounds)
					}
					if v.HasText(i18n.Text("share.plain")) {
						t.Fatalf("encrypted share showed unencrypted text")
					}
				})
			}
		}
	}
}

func TestQuickSharePreparingNoFlicker(t *testing.T) {
	for _, dark := range []bool{false, true} {
		t.Run(fmt.Sprintf("dark=%v", dark), func(t *testing.T) {
			s := newPanel(t.Context(), &fakeOneShotService{fakeService: testBackend(t)})
			s.page = pageShare
			s.shareMode = 1
			s.prefs.ReducedMotion = true
			v := ui.NewTester(s.view, windowWidth, windowHeight)
			v.SetDark(dark)
			v.Frame()
			before := cloneRGBA(v.Image())
			enc, ok1 := v.AccessByRole(ui.RoleRadio, i18n.Text("oneshot.encrypted"))
			web, ok2 := v.AccessByRole(ui.RoleRadio, i18n.Text("oneshot.web"))
			ask, ok3 := v.AccessByRole(ui.RoleSwitch, i18n.Text("share.ask"))
			campus, ok4 := v.AccessByRole(ui.RoleSwitch, i18n.Text("share.campus"))
			if !ok1 || !ok2 || !ok3 || !ok4 {
				t.Fatalf("missing quick share controls: %v", v.Texts())
			}

			s.preparing = true
			v.Frame()
			after := v.Image()
			for name, r := range map[string]ui.Rect{
				"encrypted": enc.Bounds,
				"web":       web.Bounds,
				"ask":       ask.Bounds,
				"campus":    campus.Bounds,
			} {
				assertRectPixelsEqual(t, name, before, after, r)
			}
		})
	}
}

package gui

import (
	"context"
	"fmt"
	"net/netip"
	"os"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"flitkin/internal/api"
	"flitkin/internal/i18n"
)

func TestWelcomeLayoutAndDefaults(t *testing.T) {
	old := i18n.Language()
	defer i18n.SetLanguage(old)
	for _, lang := range []i18n.Locale{i18n.Chinese, i18n.English} {
		i18n.SetLanguage(lang)
		for _, size := range []struct {
			w, h  int
			scale float32
		}{{420, 560, 1}, {526, 589, 1.5}, {windowWidth, windowHeight, 2}} {
			t.Run(fmt.Sprintf("%s/%d", lang, size.w), func(t *testing.T) {
				var q queuedAsyncTasks
				dir := t.TempDir()
				s := newPanel(t.Context(), &fakeOneShotService{fakeService: testBackend(t)})
				s.taskRunner = q.runner
				s.loadSettings(dir)
				s.notifications.query = func(context.Context, string) string { return "allowed" }
				s.notifications.status = "allowed"
				state := api.Snapshot{Inbox: "/home/example/Downloads/FlitKin"}
				s.startWelcome(state)
				s.applySnapshot(state)
				v := ui.NewTester(s.view, size.w, size.h)
				v.SetTitleBar(ui.TitleBar{Left: 78, Height: 38, Bottom: 38})
				v.SetScale(size.scale)
				v.SetDark(lang == i18n.English)
				v.Advance(time.Second)
				rect := func(role ui.Role, key string) ui.Rect {
					t.Helper()
					a, ok := v.AccessByRole(role, i18n.Text(key))
					r := a.Bounds
					if !ok || a.Offscreen || r.Y < 38 || r.Y+r.H > float32(size.h) || r.X < 0 || r.X+r.W > float32(size.w) || r.W < 24 || r.H < compactHeight {
						t.Fatalf("%s clipped: %+v, %v", key, r, v.Texts())
					}
					return r
				}
				sheet := rect(ui.RoleDialog, "welcome.guide")
				search := rect(ui.RoleButton, "welcome.search")
				once := rect(ui.RoleButton, "welcome.once")
				if search.Y+search.H > once.Y-spaceM || s.pairing != nil || len(q.jobs) != 0 || v.HasText(i18n.Text("welcome.continue")) {
					t.Fatal("pairing should come before settings", v.Texts())
				}
				must(t, v.Click(i18n.Text("welcome.later")))
				s.welcome = &welcomeGuide{}
				v.Frame()
				v.Advance(time.Second)
				footer := rect(ui.RoleButton, "welcome.continue")
				if sheet.W > 568 || sheet.H > 536 || sheet.X < spaceM || sheet.Y+sheet.H > float32(size.h)-spaceS {
					t.Fatal("welcome covers window controls", sheet)
				}
				checkPage := func(step int, role ui.Role, last, action string) {
					t.Helper()
					v.Advance(16 * time.Millisecond)
					r := rect(role, last)
					if !v.HasText(i18n.Text("welcome.progress", step, 3)) || rect(ui.RoleDialog, "welcome.guide") != sheet ||
						rect(ui.RoleButton, action).Y != footer.Y || r.Y+r.H > footer.Y-spaceM || s.pairing != nil || len(q.jobs) != 0 {
						t.Fatalf("step %d moved, clipped or started work: %+v %v", step, r, v.Texts())
					}
				}
				checkPage(1, ui.RoleRadio, "language.chinese", "welcome.continue")
				must(t, v.Click(i18n.Text("welcome.continue")))
				checkPage(2, ui.RoleButton, "welcome.preview", "welcome.continue")
				rect(ui.RoleButton, "welcome.change")
				rect(ui.RoleButton, "notice.permission.open")
				must(t, v.Click(i18n.Text("welcome.preview")))
				if !v.HasText(i18n.Text("welcome.example")) || s.inbox.unread || s.inbox.card != nil || len(s.inbox.queue) != 0 {
					t.Fatal("preview touched the inbox")
				}
				v.Advance(9 * time.Second)
				rect(ui.RoleButton, "welcome.preview")
				must(t, v.Click(i18n.Text("welcome.continue")))
				checkPage(3, ui.RoleButton, "welcome.search", "welcome.finish")
				must(t, v.Click(i18n.Text("welcome.back")))
				checkPage(2, ui.RoleButton, "welcome.preview", "welcome.continue")
				must(t, v.Click(i18n.Text("welcome.continue")))
				must(t, v.Click(i18n.Text("welcome.finish")))
				if s.welcome != nil || !q.flushOne() || len(q.jobs) != 0 {
					t.Fatal("completion did not persist exactly once")
				}
				s.loadSettings(dir)
				s.startWelcome(state)
				if !s.prefs.WelcomeDone || !s.prefs.isDefault() || s.welcome != nil || s.appearance.mode != mygo.ThemeSystem || s.language.choice != "" {
					t.Fatal("guide changed defaults or opened again")
				}
				must(t, v.Click(i18n.Text("settings.title")))
				must(t, v.Click(i18n.Text("settings.inbox")))
				rect(ui.RoleButton, "welcome.change")
				must(t, v.Click(i18n.Text("welcome.guide")))
				if s.welcome == nil || s.appearance.open || s.welcome.step != welcomeGeneral {
					t.Fatal("settings did not reopen the guide")
				}
			})
		}
	}
}

func TestWelcomeStartupAndDismissal(t *testing.T) {
	defer i18n.SetLanguage(i18n.Language())
	var q queuedAsyncTasks
	dir := t.TempDir()
	s := newPanel(t.Context(), testBackend(t))
	s.loadSettings(dir)
	s.taskRunner = q.runner
	s.startWelcome(api.Snapshot{Devices: []device{{Name: "Phone", Pin: "abc"}}})
	s.startWelcome(api.Snapshot{Running: "job"})
	if s.welcome != nil {
		t.Fatal("interrupted a returning user")
	}
	s.startWelcome(api.Snapshot{})
	v := ui.NewTester(s.view, windowWidth, windowHeight)
	must(t, v.Click("稍后设置"))
	if s.welcome != nil || s.prefs.WelcomeDone || len(q.jobs) != 0 {
		t.Fatal("later should dismiss for this launch only")
	}
	s.welcome = &welcomeGuide{}
	v.Frame()
	must(t, v.Click("深色"))
	v.Advance(16 * time.Millisecond)
	must(t, v.Click("English"))
	if s.renderedTheme != darkTheme || !v.HasText("Welcome to FlitKin") {
		t.Fatal(v.Texts())
	}
	must(t, v.Click("简体中文"))
	must(t, v.Click("跳过引导"))
	for q.flushOne() {
	}
	p := loadUIPrefs(dir)
	p.reset()
	if !p.WelcomeDone || s.welcome != nil || loadAppearance(dir).mode != mygo.ThemeDark {
		t.Fatal("skip lost the selected theme or reset restored onboarding")
	}
}

type welcomeService struct {
	*fakeService
	folder string
	fail   bool
}

func (d *welcomeService) SetInbox(path string) error {
	if d.fail {
		return os.ErrPermission
	}
	d.folder = path
	return nil
}

func TestWelcomeInboxAcrossFrames(t *testing.T) {
	for _, dark := range []bool{false, true} {
		var q queuedAsyncTasks
		dir := t.TempDir()
		d := &welcomeService{fakeService: testBackend(t), folder: "/incoming"}
		s := newPanel(t.Context(), d)
		s.loadSettings(dir)
		s.prefs.ReducedMotion = true
		s.taskRunner = q.runner
		s.welcome = &welcomeGuide{step: welcomeInbox}
		s.notifications.status = "pending"
		s.notifications.query = func(_ context.Context, mode string) string {
			if mode != "--authorize" {
				t.Fatal(mode)
			}
			return "allowed"
		}
		path := "/new"
		s.openDialog = func(opts mygo.OpenDialogOptions) ([]string, error) {
			if !opts.Directory || opts.DefaultPath != d.folder || opts.Multiple {
				t.Fatalf("wrong picker: %+v", opts)
			}
			return []string{path}, nil
		}
		stale := api.Snapshot{Inbox: d.folder}
		s.applySnapshot(stale)
		gen := s.deviceGen.Load()
		v := ui.NewTester(s.view, 420, 560)
		v.SetDark(dark)
		v.Advance(time.Second)
		sibling, ok := v.AccessByRole(ui.RoleSwitch, "显示收件悬浮卡片")
		if !ok {
			t.Fatal(v.Texts())
		}
		before := cloneRGBA(v.Image())
		check := func(want string, secs int) {
			t.Helper()
			s.applyPolledSnapshot(stale, gen)
			v.Frame()
			v.Advance(16 * time.Millisecond)
			a, ok := v.AccessByRole(ui.RoleRadio, i18n.Text("settings.seconds", secs))
			if !ok || !a.Checked || a.Disabled || s.inboxFolder.path != want || !v.HasText(want) {
				t.Fatalf("path or duration jumped: %+v %v", a, v.Texts())
			}
			assertRectPixelsEqual(t, "inbox overlay", before, v.Image(), sibling.Bounds)
		}
		must(t, v.Click("更改"))
		check("/incoming", 8)
		q.flushOne()
		s.applySnapshot(stale)
		check("/new", 8)
		must(t, v.Click("允许通知"))
		must(t, v.Click("5 秒"))
		check("/new", 5)
		must(t, v.Click("8 秒"))
		must(t, v.Click("12 秒"))
		if len(q.jobs) != 3 {
			t.Fatal("independent writes or coalescing lost", len(q.jobs))
		}
		check("/new", 12)
		for q.flushOne() {
			check("/new", 12)
		}
		if d.folder != "/new" || !v.HasText("已允许") || loadUIPrefs(dir).InboxSeconds != 12 {
			t.Fatal(v.Texts())
		}

		path, d.fail = "/forbidden", true
		stale.Inbox, gen = d.folder, s.deviceGen.Load()
		must(t, v.Click("更改"))
		q.flushOne()
		check(path, 12)
		must(t, v.Click("5 秒"))
		check(path, 5)
		must(t, os.Remove(s.prefs.path))
		must(t, os.Mkdir(s.prefs.path, 0700))
		q.flushOne()
		check("/new", 5)
		q.flushOne()
		check("/new", 12)
		if !s.prefs.unsaved || !s.inboxFolder.failed || !v.HasText(i18n.Text("welcome.folderFailed")) {
			t.Fatal(v.Texts())
		}
	}
}

func TestWelcomeDiscoveryIsOptIn(t *testing.T) {
	var q queuedAsyncTasks
	s := newPanel(t.Context(), nil)
	d := &delayedInvites{panel: s}
	s.d, s.taskRunner = d, q.runner
	s.prefs.ReducedMotion = true
	s.welcome = &welcomeGuide{step: welcomePair}
	v := ui.NewTester(s.view, 420, 560)
	v.Advance(time.Second)
	if s.pairing != nil || len(q.jobs) != 0 {
		t.Fatal("opened a listener without consent")
	}
	must(t, v.Click("开始查找"))
	v.Advance(16 * time.Millisecond)
	if s.pairing == nil || !s.pairing.discover {
		t.Fatal(v.Texts())
	}
	if len(s.pairing.nets) == 0 {
		if len(q.jobs) != 0 || !v.HasText(i18n.Text("nearby.offline")) {
			t.Fatal("no offline fallback", v.Texts())
		}
	} else {
		if !v.HasText("开始查找") || !q.flushOne() || len(d.requests) != 1 || !d.requests[0].Discover {
			t.Fatal("missing discovery or early loading flash")
		}
		d.replies[0](api.Invite{Code: "123456", LocalID: "abcdef", Until: v.Now().Add(time.Minute)})
		v.Frame()
		if !v.HasText("123 456") || !v.HasText("停止发现") {
			t.Fatal(v.Texts())
		}
	}
	active := s.pairing
	s.windowBlur()
	v.Advance(16 * time.Millisecond)
	if s.pairing != active || len(active.nets) != 0 && !v.HasText("123 456") {
		t.Fatal("blur dismissed nearby discovery", v.Texts())
	}
	if len(active.nets) != 0 {
		must(t, v.Click("停止发现"))
		if !v.HasText("开始查找") || s.pairing != nil {
			t.Fatal("unexpected restart after stop")
		}
	}
	must(t, v.Click("扫码 / 配对码"))
	if s.pairing == nil || s.pairing.discover {
		t.Fatal("QR reused discovery")
	}
	v.Key(0, ui.KeyEscape)
	if s.welcome != nil || s.pairing != nil {
		t.Fatal("Escape left an invitation running")
	}
}

func TestWelcomePairingAcrossFrames(t *testing.T) {
	var q queuedAsyncTasks
	s := newPanel(t.Context(), nil)
	d := &delayedInvites{panel: s}
	s.d, s.taskRunner = d, q.runner
	s.loadSettings(t.TempDir())
	s.prefs.ReducedMotion = true
	s.welcome = &welcomeGuide{step: welcomePair}
	v := ui.NewTester(s.view, 420, 560)
	qr, err := desktopQR("fixture", pairQRVersion)
	must(t, err)
	ctx, cancel := context.WithCancel(t.Context())
	s.pairing = &pairingView{cancel: cancel, nets: qrTestAddresses(), qr: ui.NewBitmap(qr.Image(-1)).Pixelated(),
		invite: api.Invite{Code: "123456", Port: 45678, Until: v.Now().Add(time.Minute)}}
	v.Frame()
	v.Advance(time.Second)
	footer := qrBounds(t, v, "开始使用")
	code := qrBounds(t, v, "两分钟有效的配对二维码")
	actions := qrBounds(t, v, "输入配对码")
	must(t, v.Click("放大二维码"))
	v.Key(0, ui.KeyEscape)
	if s.welcome == nil || s.pairing == nil || s.pairing.zoomed {
		t.Fatal("closing the enlarged QR dismissed the guide")
	}
	v.Move(0, 0)
	v.Advance(time.Second)
	before := cloneRGBA(v.Image())
	must(t, v.Click("切换地址"))
	v.Advance(16 * time.Millisecond)
	copy, ok := v.AccessByRole(ui.RoleButton, "复制配对信息")
	if ctx.Err() == nil || !ok || !copy.Disabled || !v.HasText("123 456") || len(q.jobs) != 1 {
		t.Fatal("cancelled invitation still active or handoff flashed", v.Texts())
	}
	assertRectPixelsEqual(t, "welcome QR", before, v.Image(), code)
	assertRectPixelsEqual(t, "welcome footer", before, v.Image(), footer)
	q.flushOne()
	d.replies[0](api.Invite{Text: "replacement", Code: "654321", Port: 45679, Until: v.Now().Add(time.Minute)})
	v.Frame()
	if !v.HasText("654 321") || v.HasText("123 456") || qrBounds(t, v, "输入配对码") != actions {
		t.Fatal(v.Texts())
	}
	must(t, v.Click("附近设备"))
	v.Advance(16 * time.Millisecond)
	if s.pairing != nil || !v.HasText("开始查找") {
		t.Fatal("discovery started without consent")
	}
	d.replies[0](api.Invite{Text: "stale", Code: "999999", Until: v.Now().Add(time.Minute)})
	v.Frame()
	if v.HasText("999 999") || s.pairing != nil {
		t.Fatal("late reply revived a cancelled invitation")
	}

	ctx, cancel = context.WithCancel(t.Context())
	addr := netip.MustParseAddrPort("192.168.2.3:45678")
	s.pairing = &pairingView{cancel: cancel, discover: true, invite: api.Invite{LocalID: "abcdef", Code: "345678",
		Until: v.Now().Add(time.Minute), Candidates: []api.PairCandidate{{ID: "123abc", V4: addr}}}}
	v.Frame()
	must(t, v.Click("配对"))
	if ctx.Err() == nil || !s.pairing.joining || s.pairing.draft.IP != addr.Addr().String() || s.pairing.draft.LocalID != "123abc" {
		t.Fatal("candidate did not enter the real join flow")
	}
	v.Key(0, ui.KeyEscape)
	if s.pairing != nil || s.welcome == nil || !v.HasText("开始查找") {
		t.Fatal("cancel should return to the guide", v.Texts())
	}
	ctx, cancel = context.WithCancel(t.Context())
	s.pairing = &pairingView{cancel: cancel, discover: true}
	v.Frame()
	must(t, v.Click("上一步"))
	if ctx.Err() == nil || s.pairing != nil || s.welcome.step != welcomeInbox {
		t.Fatal("back left a listener running")
	}
}

func TestFirstRunOneShotSkipsPairingAndPermissions(t *testing.T) {
	var q queuedAsyncTasks
	s := newPanel(t.Context(), &fakeOneShotService{fakeService: testBackend(t)})
	s.loadSettings(t.TempDir())
	s.taskRunner = q.runner
	s.localName = "Studio Mac"
	s.notifications.query = func(context.Context, string) string { t.Fatal("unexpected permission request"); return "pending" }
	s.startWelcome(api.Snapshot{})
	v := ui.NewTester(s.view, 420, 560)
	v.Advance(time.Second)
	if s.pairing != nil || !v.HasText("开始查找") || !v.HasText(s.localName) || !v.HasText("扫码 / 配对码") || len(q.jobs) != 0 {
		t.Fatal(v.Texts())
	}
	must(t, v.Click("只传一次"))
	for q.flushOne() {
	}
	v.Advance(time.Second)
	if s.welcome != nil || s.pairing != nil || s.page != pageShare || !s.encryptedShare() || !v.HasText("接收临时文件") {
		t.Fatal("one-shot should never open a listener or web share", v.Texts())
	}
}

type firstPairService struct{ *fakeService }

func (d *firstPairService) Join(context.Context, api.JoinRequest, api.ConfirmPair) (device, error) {
	return d.list[0], nil
}

func (d *firstPairService) Snapshot() (api.Snapshot, error) {
	return api.Snapshot{Devices: d.list, Inbox: "/home/example/Downloads/FlitKin", States: map[string]api.Presence{d.list[0].Pin: {Online: true}}}, nil
}

func TestWelcomeFirstPairOpensFileArea(t *testing.T) {
	var q queuedAsyncTasks
	d := &firstPairService{testBackend(t)}
	d.list = []device{{Name: "Studio Phone", Pin: "test-123456789"}}
	s := newPanel(t.Context(), d)
	s.localName = "Studio Mac"
	s.loadSettings(t.TempDir())
	s.taskRunner = q.runner
	s.startWelcome(api.Snapshot{})
	s.notifications.status = "pending"
	var prompts int
	s.notifications.query = func(_ context.Context, mode string) string {
		if mode == "--authorize" {
			prompts++
		}
		return "allowed"
	}
	v := ui.NewTester(s.view, windowWidth, windowHeight)
	v.Advance(time.Second)
	s.pairing = &pairingView{joining: true}
	s.runPair(s.pairing)
	if prompts != 0 || len(q.jobs) != 1 {
		t.Fatal("permission prompt before pairing")
	}
	q.flushOne()
	v.Frame()
	v.Advance(time.Second)
	if s.welcome != nil || !s.picked || s.targetPin(s.selected) != d.list[0].Pin || !v.HasText("选择文件") || !v.HasText("/home/example/Downloads/FlitKin") {
		t.Fatal(v.Texts())
	}
	pick, _ := v.Find("选择文件")
	before := cloneRGBA(v.Image())
	for q.flushOne() {
		v.Advance(16 * time.Millisecond)
		assertRectPixelsEqual(t, "first file picker", before, v.Image(), pick)
	}
	if prompts != 0 || !v.HasText(i18n.Text("notice.intro")) {
		t.Fatal("expected a skippable explanation before requesting permission", v.Texts())
	}
	must(t, v.Click(i18n.Text("welcome.allow")))
	v.Advance(16 * time.Millisecond)
	if prompts != 0 || v.HasText(i18n.Text("notice.intro")) {
		t.Fatal("permission request blocked the file area")
	}
	for q.flushOne() {
		v.Advance(16 * time.Millisecond)
	}
	if prompts != 1 || s.notifications.status != "allowed" {
		t.Fatal("missing or repeated permission request")
	}
}

package gui

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"flitkin/internal/api"
	"flitkin/internal/i18n"
	"flitkin/internal/notices"
)

func TestNotificationSettingsAcrossFrames(t *testing.T) {
	for _, dark := range []bool{false, true} {
		var q queuedAsyncTasks
		s := panel{ctx: context.Background(), taskRunner: q.runner}
		result := "allowed"
		s.notifications.query = func(context.Context, string) string { return result }
		s.notifications.status = "denied"
		var overlay bool
		v := ui.NewTester(func(c *ui.Context) {
			settingsCard(c).Children(func() {
				s.notificationRow(c)
				subtleDivider(c)
				settingsToggleRow(c, "inbox-overlay", i18n.Text("settings.overlay"), i18n.Text("settings.overlayHint"), &overlay, func(bool) {})
			})
		}, 400, 220)
		v.SetDark(dark)
		v.Advance(400 * time.Millisecond)
		sibling, ok := v.Access(i18n.Text("settings.overlay"))
		if !ok {
			t.Fatal("missing overlay")
		}
		before := cloneRGBA(v.Image())
		check := func(status string) {
			t.Helper()
			s.applySnapshot(api.Snapshot{})
			v.Frame()
			v.Advance(16 * time.Millisecond)
			if !v.HasText(i18n.Text("notice.permission." + status)) {
				t.Fatal(v.Texts())
			}
			assertRectPixelsEqual(t, "inbox overlay", before, v.Image(), sibling.Bounds)
		}
		s.refreshNotifications("--status")
		s.refreshNotifications("--status")
		check("denied")
		q.jobs[1]()
		check("allowed")
		result = "denied"
		q.jobs[0]()
		check("allowed")
		q.jobs = nil
		result = ""
		s.refreshNotifications("--status")
		q.flushOne()
		check("allowed")
		s.refreshNotifications("--authorize")
		s.refreshNotifications("--status")
		result = "pending"
		q.jobs[1]()
		result = "denied"
		q.jobs[0]()
		if len(q.jobs) != 3 {
			t.Fatal("prompt completion did not refresh status")
		}
		q.jobs[2]()
		check("denied")
	}
}

func TestDesktopBusConsentAcrossFrames(t *testing.T) {
	defer i18n.SetLanguage(i18n.Language())
	for _, lang := range []i18n.Locale{i18n.Chinese, i18n.English} {
		i18n.SetLanguage(lang)
		dir := t.TempDir()
		var q queuedAsyncTasks
		s := panel{ctx: t.Context(), taskRunner: q.runner}
		s.loadSettings(dir)
		s.prefs.ReducedMotion = true
		service := "available"
		s.notifications.query = func(_ context.Context, mode string) string {
			if mode != "--status" {
				t.Fatal("unexpected desktop operation", mode)
			}
			return service
		}
		s.refreshNotifications("--status")
		q.flushOne()
		v := ui.NewTester(s.inboxSettings, 420, 670)
		v.Advance(time.Second)
		overlay, ok := v.Access(i18n.Text("settings.overlay"))
		if !ok {
			t.Fatal("missing overlay")
		}
		before := cloneRGBA(v.Image())
		check := func(allowed bool) {
			t.Helper()
			s.applyPolledSnapshot(api.Snapshot{}, s.deviceGen.Load())
			v.Frame()
			v.Advance(16 * time.Millisecond)
			b, ok := v.AccessByRole(ui.RoleButton, i18n.Text("notice.send"))
			if !ok || b.Disabled == allowed || s.prefs.LinuxNotifications != allowed {
				t.Fatalf("wrong alert permission: %+v, %v", b, v.Texts())
			}
			assertRectPixelsEqual(t, "overlay while granting alerts", before, v.Image(), overlay.Bounds)
		}
		check(false)
		must(t, v.Click(i18n.Text("welcome.allow")))
		check(true)
		if notices.Load(dir).LinuxNotifications || len(q.jobs) != 1 {
			t.Fatal("permission changed before preferences were saved")
		}
		q.flushOne()
		check(true)
		if !notices.Load(dir).LinuxNotifications {
			t.Fatal("daemon did not see opt-in")
		}
		must(t, v.Click(i18n.Text("notice.disable")))
		check(false)
		q.flushOne()
		check(false)
		must(t, os.Remove(s.prefs.path))
		must(t, os.Mkdir(s.prefs.path, 0700))
		must(t, v.Click(i18n.Text("welcome.allow")))
		check(true)
		q.flushOne()
		check(false)
		if !s.prefs.unsaved || notices.Load(dir).LinuxNotifications {
			t.Fatal("failed grant did not roll back")
		}
		service = "unavailable"
		s.refreshNotifications("--status")
		q.flushOne()
		check(false)
		if !v.HasText(i18n.Text("notice.noService")) {
			t.Fatal("missing desktop service went unexplained", v.Texts())
		}
	}
}

func TestNoticeOnboardingOnce(t *testing.T) {
	for _, state := range []string{"pending", "allowed", "denied", "restricted", "unknown", "available", "unavailable"} {
		dir := t.TempDir()
		var q queuedAsyncTasks
		s := panel{ctx: t.Context(), taskRunner: q.runner}
		s.loadSettings(dir)
		s.notifications.query = func(_ context.Context, mode string) string {
			if mode != "--status" {
				t.Fatal("implicit authorization", mode)
			}
			return state
		}
		s.offerNotifications()
		v := ui.NewTester(s.view, 420, 560)
		v.Advance(time.Second)
		if v.HasText(i18n.Text("notice.intro")) {
			t.Fatal("displayed before status was known")
		}
		for q.flushOne() {
			v.Frame()
			v.Advance(16 * time.Millisecond)
		}
		v.Advance(time.Second)
		if v.HasText(i18n.Text("notice.intro")) != (state == "pending" || state == "available") {
			t.Fatal(state, v.Texts())
		}
		if state == "pending" {
			must(t, v.Click(i18n.Text("welcome.later")))
		} else if state == "available" {
			must(t, v.Click(i18n.Text("welcome.allow")))
			v.Advance(16 * time.Millisecond)
			if s.noticeIntro || s.notificationStatus() != "allowed" || len(q.jobs) != 1 || !q.flushOne() {
				t.Fatal("desktop consent did not take effect")
			}
		}
		s.loadSettings(dir)
		s.prefs.reset()
		if s.prefs.LinuxNotifications != (state == "available") {
			t.Fatal("reset changed desktop notification consent")
		}
		s.offerNotifications()
		if s.noticeIntro || len(q.jobs) != 0 {
			t.Fatal("repeated onboarding after dismissal")
		}
	}
}

func TestPermissionActionsAcrossFrames(t *testing.T) {
	for _, dark := range []bool{false, true} {
		var q queuedAsyncTasks
		s := panel{ctx: t.Context(), taskRunner: q.runner}
		dir := t.TempDir()
		s.loadSettings(dir)
		s.prefs.ReducedMotion = dark
		requested, tests := 0, 0
		s.notifications.status = "allowed"
		s.notifications.query = func(_ context.Context, mode string) string {
			if mode == "--test" {
				tests++
				return "sent"
			}
			if mode != "--status" {
				t.Fatal(mode)
			}
			return "allowed"
		}
		s.bluetooth.status = "pending"
		s.bluetooth.query = func(_ context.Context, mode string) string {
			switch mode {
			case "--authorize":
				requested++
				return "off"
			case "--status":
				return "denied"
			case "--power", "--open":
				return "opened"
			default:
				t.Fatal(mode)
				return ""
			}
		}
		v := ui.NewTester(func(c *ui.Context) { s.inboxSettings(c) }, 420, 670)
		v.SetDark(dark)
		v.Advance(time.Second)
		sibling, ok := v.Access(i18n.Text("settings.overlay"))
		if !ok {
			t.Fatal(v.Texts())
		}
		before := cloneRGBA(v.Image())
		check := func(arrivals, offers bool) {
			t.Helper()
			s.applyPolledSnapshot(api.Snapshot{}, s.deviceGen.Load())
			v.Frame()
			for _, step := range []time.Duration{0, 16 * time.Millisecond} {
				v.Advance(step)
				for key, want := range map[string]bool{"notice.arrivals": arrivals, "notice.offers": offers} {
					a, ok := v.AccessByRole(ui.RoleSwitch, i18n.Text(key))
					if !ok || a.Disabled || a.Checked != want {
						t.Fatalf("%s: %+v", key, a)
					}
				}
				assertRectPixelsEqual(t, "overlay", before, v.Image(), sibling.Bounds)
			}
		}
		must(t, v.Click(i18n.Text("bluetooth.allow")))
		check(true, true)
		if requested != 0 || !s.bluetooth.authorizing {
			t.Fatal("authorization not pending")
		}
		s.refreshPermission(&s.bluetooth, "--authorize")
		must(t, v.Click(i18n.Text("notice.send")))
		check(true, true)
		if len(q.jobs) != 2 || !s.testingNotice {
			t.Fatal("duplicate request or blocked sibling")
		}
		q.flushOne()
		check(true, true)
		if requested != 1 || !v.HasText(i18n.Text("bluetooth.off")) {
			t.Fatal(v.Texts())
		}
		q.flushOne()
		check(true, true)
		if tests != 1 || !v.HasText(i18n.Text("notice.sent")) {
			t.Fatal(v.Texts())
		}
		s.refreshPermission(&s.bluetooth, "--status")
		must(t, v.Click(i18n.Text("notice.arrivals")))
		check(false, true)
		must(t, v.Click(i18n.Text("notice.offers")))
		check(false, false)
		must(t, v.Click(i18n.Text("notice.arrivals")))
		check(true, false)
		q.flushOne()
		check(true, false)
		if s.bluetooth.status != "denied" || len(q.jobs) != 1 {
			t.Fatal("missing refresh or writes not coalesced")
		}
		q.flushOne()
		check(true, false)
		if p := notices.Load(dir); p.MuteArrivals || !p.MuteOffers {
			t.Fatal(p)
		}
		must(t, os.Remove(s.prefs.path))
		must(t, os.Mkdir(s.prefs.path, 0700))
		must(t, v.Click(i18n.Text("notice.arrivals")))
		check(false, false)
		q.flushOne()
		check(true, false)
		if !s.prefs.unsaved {
			t.Fatal("lost save failure")
		}
	}
}

func TestPermissionSettingsReachable(t *testing.T) {
	defer i18n.SetLanguage(i18n.Language())
	for _, lang := range []i18n.Locale{i18n.English, i18n.Chinese} {
		i18n.SetLanguage(lang)
		for _, width := range []int{420, 740} {
			s := panel{ctx: t.Context(), appearance: loadAppearance("")}
			s.prefs.ReducedMotion = true
			s.inboxFolder.path = "/example/Downloads/FlitKin"
			s.notifications.query = func(_ context.Context, mode string) string {
				if mode == "--test" {
					return "sent"
				}
				return "allowed"
			}
			calls := 0
			s.bluetooth.query = func(_ context.Context, mode string) string {
				if mode == "--authorize" {
					calls++
					return "denied"
				}
				return "pending"
			}
			v := ui.NewTester(s.view, width, 560)
			v.SetScale(1.5)
			v.SetTitleBar(ui.TitleBar{Left: 78, Height: 38, Bottom: 38})
			must(t, v.Click(i18n.Text("settings.title")))
			must(t, v.Click(i18n.Text("settings.inbox")))
			v.Advance(time.Second)
			if calls != 0 {
				t.Fatal("opening settings requested access")
			}
			must(t, v.Click(i18n.Text("bluetooth.allow")))
			if calls != 1 || !v.HasText(i18n.Text("notice.permission.denied")) {
				t.Fatal(v.Texts())
			}
			v.Scroll(float32(width)/2+50, 300, 0, 800)
			v.Advance(time.Second)
			must(t, v.Click(i18n.Text("notice.send")))
			if !v.HasText(i18n.Text("notice.sent")) {
				t.Fatal(lang, width, v.Texts())
			}
		}
	}
}

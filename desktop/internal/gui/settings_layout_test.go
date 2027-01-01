package gui

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"flitkin/internal/api"
	"flitkin/internal/i18n"
)

func TestSettingsLayout(t *testing.T) {
	old := i18n.Language()
	defer i18n.SetLanguage(old)
	for _, lang := range []i18n.Locale{i18n.English, i18n.Chinese} {
		i18n.SetLanguage(lang)
		for _, size := range []struct {
			w, h  int
			scale float32
			wide  bool
		}{
			{420, 560, 1, false}, {526, 589, 2, false}, {663, 560, 1.25, false},
			{664, 560, 1.5, true}, {windowWidth, windowHeight, 2, true},
		} {
			t.Run(fmt.Sprintf("%s/%dx%d", lang, size.w, size.h), func(t *testing.T) {
				s := panel{appearance: loadAppearance(""), ctx: context.Background()}
				s.prefs.ReducedMotion = true
				s.notifications.query = func(context.Context, string) string { return "denied" }
				v := ui.NewTester(s.view, size.w, size.h)
				v.SetTitleBar(ui.TitleBar{Left: 78, Height: 38, Bottom: 38})
				v.SetScale(size.scale)
				must(t, v.Click(i18n.Text("settings.title")))
				bounds := func(role ui.Role, name string, minHeight float32) ui.Rect {
					t.Helper()
					a, ok := v.AccessByRole(role, name)
					r := a.Bounds
					if !ok || a.Offscreen || r.H < minHeight-.5 || r.W < 24 || r.X < 0 || r.X+r.W > float32(size.w)+.5 || r.Y < 38 || r.Y+r.H > float32(size.h) {
						t.Fatalf("clipped %s: %+v", name, r)
					}
					return r
				}
				sheet := bounds(ui.RoleDialog, i18n.Text("settings.title"), 300)
				done := bounds(ui.RoleButton, i18n.Text("action.done"), buttonHeight)
				first := bounds(ui.RoleTab, i18n.Text("settings.general"), buttonHeight)
				last := bounds(ui.RoleTab, i18n.Text("diagnostics.logsTitle"), buttonHeight)
				if size.wide {
					if first.X != last.X || first.Y >= last.Y || sheet.W < 640 || sheet.W > 720 {
						t.Fatalf("sidebar: %+v %+v %+v", sheet, first, last)
					}
				} else if first.Y != last.Y || first.X >= last.X || sheet.W > 580 {
					t.Fatalf("tab strip: %+v %+v %+v", sheet, first, last)
				}
				for _, key := range []string{"appearance.system", "appearance.light", "appearance.dark"} {
					bounds(ui.RoleRadio, i18n.Text(key), 96)
				}
				must(t, v.Click(i18n.Text("settings.inbox")))
				open := bounds(ui.RoleButton, i18n.Text("notice.permission.open"), compactHeight)
				overlay := bounds(ui.RoleSwitch, i18n.Text("settings.overlay"), 50)
				duration := bounds(ui.RoleRadio, i18n.Text("settings.seconds", 12), 26)
				if open.Y+open.H > overlay.Y || overlay.Y+overlay.H > duration.Y || duration.Y+duration.H > done.Y-spaceM || !v.HasText(i18n.Text("notice.permission.denied")) {
					t.Fatalf("overlapping notification rows or footer: %+v %+v %+v %+v", open, overlay, duration, done)
				}
				v.Key(0, ui.KeyDown)
				bounds(ui.RoleSwitch, i18n.Text("settings.focus"), 50)
				must(t, v.Click(i18n.Text("settings.service")))
				restart := bounds(ui.RoleButton, i18n.Text("service.restart"), toolHeight)
				if restart.Y+restart.H > done.Y-spaceM || !v.HasText(i18n.Text("service.status")) || !v.HasText(i18n.Text("service.version")) {
					t.Fatalf("service controls clipped: %+v %v", restart, v.Texts())
				}
				must(t, v.Click(i18n.Text("diagnostics.logsTitle")))
				bounds(ui.RoleButton, i18n.Text("diagnostics.export"), toolHeight)
				if r := bounds(ui.RoleButton, i18n.Text("action.done"), buttonHeight); r != done {
					t.Fatalf("footer moved: %+v -> %+v", done, r)
				}
				must(t, v.Click(i18n.Text("action.done")))
				if s.appearance.open {
					t.Fatal("settings stayed open")
				}
			})
		}
	}
}

func TestSettingsPlayerAboveFooter(t *testing.T) {
	defer i18n.SetLanguage(i18n.Language())
	for _, lang := range []i18n.Locale{i18n.Chinese, i18n.English} {
		i18n.SetLanguage(lang)
		for _, h := range []int{windowHeight, 700, 560} {
			for _, dark := range []bool{false, true} {
				s := panel{ctx: t.Context()}
				s.prefs.ReducedMotion = true
				s.inboxFolder.path = "/example/Downloads/FlitKin"
				s.notifications.query = func(context.Context, string) string { return "allowed" }
				s.bluetooth.query = s.notifications.query
				v := ui.NewTester(s.view, windowWidth, h)
				v.SetDark(dark)
				v.SetTitleBar(ui.TitleBar{Left: 78, Height: 38, Bottom: 38})
				must(t, v.Click(i18n.Text("settings.title")))
				done, _ := v.Find(i18n.Text("action.done"))
				must(t, v.Click(i18n.Text("settings.lists")))
				choose, ok := v.AccessByRole(ui.RoleButton, i18n.Text("player.choose"))
				end, found := v.Find(i18n.Text("action.done"))
				sheet, _ := v.AccessByRole(ui.RoleDialog, i18n.Text("settings.title"))
				if !found || done != end || !ok || choose.Offscreen || choose.Bounds.H < compactHeight-0.5 || choose.Bounds.Y+choose.Bounds.H+spaceM > done.Y-spaceM || sheet.Bounds.W != 720 || sheet.Bounds.H != min(560, float32(h)-38-2*spaceS) {
					t.Errorf("%s/%d dark=%t: player=%+v done=%v -> %v", lang, h, dark, choose, done, end)
				}
				must(t, v.Click(i18n.Text("settings.inbox")))
				key := "notice.arrivals"
				if h >= windowHeight {
					key = "notice.offers"
				}
				last, ok := v.AccessByRole(ui.RoleSwitch, i18n.Text(key))
				if !ok || last.Offscreen || last.Bounds.H < 50 || last.Bounds.Y+last.Bounds.H > done.Y-spaceM {
					t.Errorf("%s/%d dark=%t: %s clipped: %+v, footer %v", lang, h, dark, key, last.Bounds, done)
				}
			}
		}
	}
}

func TestSettingsAcrossFrames(t *testing.T) {
	for _, dark := range []bool{false, true} {
		var q queuedAsyncTasks
		dir := t.TempDir()
		s := panel{ctx: context.Background(), taskRunner: q.runner}
		s.loadSettings(dir)
		s.notifications.query = func(context.Context, string) string { return "allowed" }
		s.notifications.status = "denied"
		v := ui.NewTester(s.view, windowWidth, windowHeight)
		v.SetDark(dark)
		must(t, v.Click("设置"))
		must(t, v.Click("收件提示"))
		v.Advance(time.Second)
		v.SetSize(526, 589)
		v.Move(0, 0)
		v.Advance(time.Second)
		if s.settingsPage != settingsInbox || !v.HasText("已关闭") {
			t.Fatal(v.Texts())
		}
		sibling, ok := v.Access("显示收件悬浮卡片")
		if !ok {
			t.Fatal("missing overlay switch")
		}
		before := cloneRGBA(v.Image())
		stale, gen := api.Snapshot{}, s.deviceGen.Load()
		check := func(seconds int, status string) {
			t.Helper()
			s.applyPolledSnapshot(stale, gen)
			v.Frame()
			v.Advance(16 * time.Millisecond)
			r, ok := v.AccessByRole(ui.RoleRadio, i18n.Text("settings.seconds", seconds))
			if !ok || !r.Checked || r.Disabled || s.prefs.inboxSecondsValue() != seconds || !v.HasText(status) {
				t.Fatalf("duration or permission jumped: %+v %v", r, v.Texts())
			}
			assertRectPixelsEqual(t, "overlay", before, v.Image(), sibling.Bounds)
		}
		must(t, v.Click("5 秒"))
		check(5, "已关闭")
		q.flushOne()
		check(5, "已允许")
		must(t, v.Click("8 秒"))
		must(t, v.Click("12 秒"))
		check(12, "已允许")
		must(t, v.Click("列表与交互"))
		must(t, v.Click("默认展开离线设备"))
		must(t, v.Click("收件提示"))
		v.Advance(time.Second)
		check(12, "已允许")
		if len(q.jobs) != 1 || !q.flushOne() {
			t.Fatal("writes weren't coalesced")
		}
		check(12, "已允许")
		if saved := loadUIPrefs(dir); saved.InboxSeconds != 12 || !saved.ExpandOffline {
			t.Fatalf("lost changes on tab switch: %+v", saved)
		}
		must(t, v.Click("5 秒"))
		check(5, "已允许")
		must(t, os.Remove(s.prefs.path))
		must(t, os.Mkdir(s.prefs.path, 0700))
		q.flushOne()
		check(12, "已允许")
		if !v.HasText(i18n.Text("settings.reverted")) || !s.prefs.ExpandOffline || !s.offlineOpen {
			t.Fatal("missing rollback or changed unrelated preferences", v.Texts())
		}
	}
}

func TestSettingsThemeFailureAfterPageChange(t *testing.T) {
	var q queuedAsyncTasks
	dir := t.TempDir()
	s := panel{ctx: context.Background(), taskRunner: q.runner}
	s.loadSettings(dir)
	v := ui.NewTester(s.view, 420, 560)
	must(t, v.Click("设置"))
	must(t, v.Click("深色"))
	must(t, v.Click("收件提示"))
	v.Advance(16 * time.Millisecond)
	if s.renderedTheme != darkTheme {
		t.Fatal("theme didn't update immediately")
	}
	must(t, os.Mkdir(s.appearance.path, 0700))
	q.flushOne()
	v.Frame()
	if s.renderedTheme != lightTheme || s.settingsPage != settingsInbox || !v.HasText(i18n.Text("settings.reverted")) {
		t.Fatal("failed theme change left settings in an inconsistent state", v.Texts())
	}
	must(t, v.Click("完成"))
	if s.appearance.open {
		t.Fatal("save failure displaced Done")
	}
}

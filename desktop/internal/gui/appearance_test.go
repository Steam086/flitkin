package gui

import (
	"bytes"
	"image/color"
	"image/png"
	"math"
	"os"
	"testing"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

func TestDesktopWindowIcon(t *testing.T) {
	img, err := png.Decode(bytes.NewReader(windowIcon))
	must(t, err)
	if size := img.Bounds().Size(); size.X != 256 || size.Y != 256 {
		t.Fatalf("icon size %v does not match the Linux icon directory", size)
	}
	check := func(x, y int, want ui.Color) {
		t.Helper()
		got := color.NRGBAModel.Convert(img.At(x, y)).(color.NRGBA)
		if got != (color.NRGBA{R: want.R, G: want.G, B: want.B, A: want.A}) {
			t.Errorf("icon at (%d,%d): got %v, want %v", x, y, got, want)
		}
	}
	green, ink := ui.Hex("#D4F26A"), ui.Hex("#1A2000")
	check(0, 0, ui.Color{})
	check(128, 128, green)
	check(128, 88, ink)
	for _, x := range []int{67, 92, 128, 164, 189} {
		check(x, 164, ink)
	}
	for _, x := range []int{80, 104, 152, 176} {
		check(x, 164, green)
	}
}

func TestBrandMarkKeepsGreenBridgeAcrossThemes(t *testing.T) {
	v := ui.NewTester(func(c *ui.Context) { brandMark(c, 64) }, 64, 64)
	green := color.RGBA{0xD4, 0xF2, 0x6A, 0xFF}
	ink := color.RGBA{0x1A, 0x20, 0, 0xFF}
	for _, dark := range []bool{false, true} {
		v.SetDark(dark)
		img := v.Image()
		if img.RGBAAt(32, 20) != ink || img.RGBAAt(32, 32) != green {
			t.Errorf("dark=%v: expected a green opening under the bridge arch", dark)
		}
		for _, x := range []int{14, 21, 32, 42, 50} {
			if got := img.RGBAAt(x, 42); got != ink {
				t.Errorf("dark=%v: bridge at (%d,42) = %v, want %v", dark, x, got, ink)
			}
		}
	}
}

func TestAppearancePicker(t *testing.T) {
	dir := t.TempDir()
	s := panel{appearance: loadAppearance(dir)}
	var rendered *ui.Theme
	v := ui.NewTester(func(c *ui.Context) {
		s.view(c)
		rendered = c.Theme()
	}, 420, 560)
	check := func(label string, mode mygo.ThemeSource, theme *ui.Theme) {
		t.Helper()
		radio, ok := v.AccessByRole(ui.RoleRadio, label)
		if !ok || !radio.Checked || radio.Offscreen || rendered != theme || loadAppearance(dir).mode != mode {
			t.Fatalf("%s: radio=%+v dark=%v saved=%s", label, radio, rendered.Dark, loadAppearance(dir).mode)
		}
	}
	must(t, v.Click("设置"))
	check("跟随系统", mygo.ThemeSystem, lightTheme)
	v.SetDark(true)
	check("跟随系统", mygo.ThemeSystem, darkTheme)
	must(t, v.Click("浅色"))
	check("浅色", mygo.ThemeLight, lightTheme)
	v.SetDark(false)
	v.Key(0, ui.KeyRight)
	check("深色", mygo.ThemeDark, darkTheme)
	v.Key(0, ui.KeyEscape)
	if s.appearance.open || rendered != darkTheme {
		t.Fatal("Escape should dismiss without reverting the theme")
	}

	s.appearance = loadAppearance(dir)
	v.SetSize(windowWidth, windowHeight)
	must(t, v.Click("设置"))
	check("深色", mygo.ThemeDark, darkTheme)
	must(t, v.Click("跟随系统"))
	check("跟随系统", mygo.ThemeSystem, lightTheme)
	v.SetDark(true)
	check("跟随系统", mygo.ThemeSystem, darkTheme)
	must(t, v.Click("完成"))
	if s.appearance.open || !v.HasText("添加设备") {
		t.Fatal("settings did not close")
	}
}

func TestAppearanceStorageFallback(t *testing.T) {
	dir := t.TempDir()
	a := loadAppearance(dir)
	must(t, os.WriteFile(a.path, []byte("unknown"), 0600))
	if loadAppearance(dir).mode != mygo.ThemeSystem {
		t.Fatal("invalid mode overrides system appearance")
	}
	s := panel{appearance: loadAppearance("")}
	v := ui.NewTester(s.view, 420, 560)
	must(t, v.Click("设置"))
	must(t, v.Click("深色"))
	if !v.HasText("未能保存，仅本次生效") || s.appearance.mode != mygo.ThemeDark {
		t.Fatal(v.Texts())
	}
}

func TestAppearanceDuringTransfer(t *testing.T) {
	s, v := dropPanel(t)
	s.appearance = loadAppearance(t.TempDir())
	s.sending = func() { t.Fatal("theme change interrupted the transfer") }
	s.selected, s.picked = 1, true
	v.Frame()
	must(t, v.Click("设置"))
	must(t, v.Click("深色"))
	must(t, v.Click("完成"))
	if s.selected != 1 || s.sending == nil || !v.HasText("停止发送") {
		t.Fatal("lost transfer state")
	}
}

func TestDesktopContrast(t *testing.T) {
	linear := func(channel uint8) float64 {
		x := float64(channel) / 255
		if x <= .04045 {
			return x / 12.92
		}
		return math.Pow((x+.055)/1.055, 2.4)
	}
	luminance := func(c ui.Color) float64 { return .2126*linear(c.R) + .7152*linear(c.G) + .0722*linear(c.B) }
	for _, theme := range []*ui.Theme{lightTheme, darkTheme} {
		a := accents(theme)
		check := func(fg, bg ui.Color, minimum float64) {
			t.Helper()
			x, y := luminance(fg.Over(bg)), luminance(bg)
			if ratio := (max(x, y) + .05) / (min(x, y) + .05); ratio < minimum {
				t.Errorf("dark=%v %v on %v: contrast %.2f < %.1f", theme.Dark, fg, bg, ratio, minimum)
			}
		}
		for _, bg := range []ui.Color{theme.Background, theme.Surface, a.selected} {
			for _, fg := range []ui.Color{theme.Text, theme.TextMuted, theme.TextMuted.Alpha(offlineOpacity), theme.Success, theme.Warning, theme.Danger, a.folder} {
				check(fg, bg, 4.5)
			}
			for _, fg := range []ui.Color{a.standby, a.connecting, a.offline, theme.Focus} {
				check(fg, bg, 3)
			}
		}
		sf := surfaces(theme)
		check(sf.navSelectedFg, sf.navSelectedBg, 4.5)
		check(sf.navBar, sf.navSelectedBg, 3)
		check(theme.TextMuted, sf.canvas, 4.5)
		check(theme.TextMuted, sf.subtle, 4.5)
		check(theme.TextMuted, mapColors(theme.Dark).canvas, 4.5)
		check(a.folder, tint(theme, a.folder), 3)
		for _, palette := range folderPalettes {
			fg := palette.icon(theme.Dark)
			bg := palette.container(theme.Dark)
			check(fg, bg, 4.5)
			check(fg, theme.Background, 4.5)
			check(fg, theme.Surface, 4.5)
			check(fg, a.selected, 4.5)
			check(fg, tint(theme, fg), 3)
			if fg == theme.Success {
				t.Errorf("dark=%v folder %s should differ from success accent", theme.Dark, palette.id)
			}
			if fg == a.standby {
				t.Errorf("dark=%v folder %s should differ from standby indicator", theme.Dark, palette.id)
			}
			if bg == a.selected {
				t.Errorf("dark=%v folder %s container should differ from selected container", theme.Dark, palette.id)
			}
		}
		check(a.onSelected, a.selected, 4.5)
		check(a.onBrand, a.brand, 3)
		check(theme.Success, theme.Border, 3)
		for _, on := range []bool{false, true} {
			v := ui.NewTester(func(c *ui.Context) {
				c.SetTheme(theme)
				switchTrack(c, on)
			}, 34, 20)
			img := v.Image()
			left, right := img.RGBAAt(10, 10), img.RGBAAt(24, 10)
			check(ui.RGB(left.R, left.G, left.B), ui.RGB(right.R, right.G, right.B), 3)
		}
		for _, bg := range []ui.Color{theme.Accent, theme.AccentHover, theme.AccentPressed, theme.Danger} {
			check(theme.AccentText, bg, 4.5)
		}
	}
}

func TestDeviceFolderColorPicker(t *testing.T) {
	dir := t.TempDir()
	s, v := dropPanel(t)
	s.folderColors = loadFolderColors(dir)
	first, second := s.list[0].Pin, s.list[1].Pin
	v.Frame()
	if got0, got1 := s.peerPalette(first).id, s.peerPalette(second).id; got0 != "slate" || got1 != "amber" {
		t.Fatalf("expected distinct defaults slate/amber, got %s/%s", got0, got1)
	}
	if reloaded := loadFolderColors(dir); reloaded.palette(first).id != "slate" || reloaded.palette(second).id != "amber" {
		t.Fatalf("auto-assigned defaults were not persisted: %+v", reloaded.peers)
	}

	// Color-only edit saves locally without calling daemon display IPC.
	chooseDeviceAction(t, v, "修改名称和外观")
	if s.rename == nil || !v.HasText("设备配色") {
		t.Fatalf("appearance dialog did not open: %v", v.Texts())
	}
	must(t, v.Click("暮紫"))
	if got := s.peerPalette(first).id; got != "slate" {
		t.Fatalf("draft color leaked before save: %s", got)
	}
	must(t, v.Click("保存"))
	if s.rename != nil {
		t.Fatal("appearance dialog did not close after color save")
	}
	if got := loadFolderColors(dir).palette(first).id; got != "plum" {
		t.Fatalf("expected persisted plum, got %s", got)
	}

	// Explicit slate selection on a peer with a non-slate auto default persists across reload.
	s.selected = 1
	s.list[1].Expires = 9_999_999_999
	v.Frame()
	chooseDeviceAction(t, v, "修改名称和外观")
	must(t, v.Click("海蓝"))
	must(t, v.Click("保存"))
	reloaded := loadFolderColors(dir)
	if reloaded.peers[second] != "slate" || reloaded.palette(second).id != "slate" {
		t.Fatalf("explicit slate on temporary peer did not persist: %+v", reloaded.peers)
	}

	// New chromatic palettes persist cleanly as well.
	chooseDeviceAction(t, v, "修改名称和外观")
	must(t, v.Click("蔷薇粉"))
	must(t, v.Click("保存"))
	if got := loadFolderColors(dir).palette(second).id; got != "rose" {
		t.Fatalf("expected persisted rose, got %s", got)
	}

	// Adding more peers fills unused chromatic palettes and skips graphite.
	pins := []string{first, second, "pin-3", "pin-4", "pin-5", "pin-6", "pin-7", "pin-8"}
	store := loadFolderColors(t.TempDir())
	if !store.ensure(pins) {
		t.Fatal("expected initial assignment to report change")
	}
	want := []string{"slate", "amber", "teal", "plum", "clay", "indigo", "rose", "slate"}
	for i, pin := range pins {
		if got := store.palette(pin).id; got != want[i] {
			t.Fatalf("peer %d (%s): got %s, want %s", i, pin, got, want[i])
		}
	}
	// Removing one peer and adding a new one reuses the freed color without shifting existing peers.
	delete(store.peers, "pin-3")
	store.ensure([]string{first, second, "pin-4", "pin-5", "pin-6", "pin-7", "pin-8", "pin-9"})
	if store.palette("pin-4").id != "plum" || store.palette("pin-5").id != "clay" ||
		store.palette("pin-6").id != "indigo" || store.palette("pin-7").id != "rose" || store.palette("pin-9").id != "teal" {
		t.Fatalf("unexpected reassignment after removal: %+v", store.peers)
	}

	must(t, os.WriteFile(s.folderColors.path, []byte(`{"`+first+`":"bogus","other":"teal"}`), 0600))
	reloaded = loadFolderColors(dir)
	if reloaded.palette(first).id != "slate" || reloaded.palette("other").id != "teal" {
		t.Fatalf("unexpected reload state: %+v", reloaded.peers)
	}
	s.folderColors = reloaded
	s.forgetFolderColor("other")
	if loadFolderColors(dir).palette("other").id != "slate" {
		t.Fatal("forget did not clear persisted palette")
	}
}

func containsColor(v *ui.Tester, r ui.Rect, want ui.Color) bool {
	img := v.Image()
	x0, y0 := max(0, int(r.X)), max(0, int(r.Y))
	x1, y1 := min(img.Bounds().Max.X, int(r.X+r.W)), min(img.Bounds().Max.Y, int(r.Y+r.H))
	for y := y0; y < y1; y++ {
		for x := x0; x < x1; x++ {
			px := img.RGBAAt(x, y)
			if px.R == want.R && px.G == want.G && px.B == want.B {
				return true
			}
		}
	}
	return false
}

func TestDeviceBadgeUsesPaletteWhenOnlineAndGrayWhenOffline(t *testing.T) {
	s, v := dropPanel(t)
	s.folderColors = loadFolderColors(t.TempDir())
	s.prefs.ReducedMotion = true
	v.SetSize(windowWidth, windowHeight)
	v.Frame()
	amber := folderPaletteByID("amber")
	if s.peerPalette(s.list[1].Pin).id != amber.id {
		t.Fatalf("expected second device to default to amber, got %s", s.peerPalette(s.list[1].Pin).id)
	}
	rowRect, ok := v.Access("选择")
	if !ok {
		t.Fatal("missing second device row")
	}
	if !containsColor(v, rowRect.Bounds, amber.container(false)) {
		t.Fatal("online second device badge did not render amber container")
	}
	s.states[s.list[1].Pin] = presence{offline: true, text: "离线"}
	s.offlineOpen = true
	v.Frame()
	rowRect, ok = v.Access("选择")
	if !ok {
		t.Fatal("missing offline second device row")
	}
	if containsColor(v, rowRect.Bounds, amber.container(false)) {
		t.Fatal("offline device badge should stay muted gray instead of colored")
	}
}

func TestUIPrefsDialogAndPersistence(t *testing.T) {
	dir := t.TempDir()
	s, v := dropPanel(t)
	s.appearance = loadAppearance(dir)
	s.prefs = loadUIPrefs(dir)
	v.SetSize(windowWidth, windowHeight)
	v.Frame()

	must(t, v.Click("设置"))
	must(t, v.Click("界面与动效"))
	must(t, v.Click("紧凑"))
	must(t, v.Click("减弱"))
	v.Frame()
	if !appReduceMotion || activeTransition(dialogTransition).Duration >= 0 ||
		activeAnim(motionSmooth).Duration != 1 || numericRoll(false).Numeric {
		t.Fatal("reduced motion was not applied on the next frame")
	}
	must(t, v.Click("流畅"))
	v.Frame()
	if appReduceMotion || !numericRoll(false).Numeric || activeAnim(motionQuick).Duration != motionQuick.Duration {
		t.Fatal("full motion was not restored on the next frame")
	}
	must(t, v.Click("减弱"))
	must(t, v.Click("收件提示"))
	must(t, v.Click("12 秒"))
	must(t, v.Click("列表与交互"))
	must(t, v.Click("默认展开离线设备"))
	must(t, v.Click("记录显示连接方式与速率"))
	must(t, v.Click("收件提示"))
	must(t, v.Click("显示收件悬浮卡片"))
	if v.HasText("自动收起时长") {
		t.Fatal("duration picker should hide when inbox overlay is disabled")
	}
	must(t, v.Click("完成"))

	saved := loadUIPrefs(dir)
	if !saved.compact() || !saved.ReducedMotion || !saved.ExpandOffline || !saved.HideHistoryMeta || !saved.HideInboxOverlay || saved.inboxSecondsValue() != 12 {
		t.Fatalf("preferences not persisted: %+v", saved)
	}
	if !s.offlineOpen {
		t.Fatal("expand-offline toggle did not sync live state")
	}

	cardCompact, ok := v.Find("当前设备")
	if !ok || cardCompact.H != deviceHeight-10 {
		t.Fatalf("expected compact device row height %v, got %+v", deviceHeight-10, cardCompact)
	}
	must(t, v.Click("设置"))
	must(t, v.Click("恢复默认"))
	must(t, v.Click("完成"))
	v.Frame()
	if appReduceMotion {
		t.Fatal("reset left reduced motion enabled")
	}
	if restored := loadUIPrefs(dir); !restored.isDefault() {
		t.Fatalf("reset did not restore defaults: %+v", restored)
	}
	cardDefault, ok := v.Find("当前设备")
	if !ok || cardDefault.H != deviceHeight {
		t.Fatalf("expected default device row height %v, got %+v", deviceHeight, cardDefault)
	}
}

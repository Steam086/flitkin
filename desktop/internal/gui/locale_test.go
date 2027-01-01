package gui

import (
	"os"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"flitkin/internal/i18n"
)

func TestMain(m *testing.M) {
	i18n.SetLanguage(i18n.Chinese)
	os.Exit(m.Run())
}

func TestLanguagePickerDuringTransfer(t *testing.T) {
	old := i18n.Language()
	t.Cleanup(func() { i18n.SetLanguage(old) })
	t.Setenv("LC_ALL", "fr")
	s, v := dropPanel(t)
	v.SetSize(windowWidth, windowHeight)
	const input = "设置 %s\nTransfer history 😀"
	s.appearance = loadAppearance(t.TempDir())
	s.selected, s.picked = 1, true
	s.composer(s.list[1].Pin).text = input
	s.sending = func() { t.Fatal("changing languages stopped the transfer") }
	s.copyStatus = &fileCopy{id: "pending", path: input}
	s.listNote = problem(i18n.Wire("daemon.reconnecting"))
	v.Frame()
	must(t, v.Click("设置"))
	must(t, v.Click("English"))
	v.Frame()
	if !v.HasText("Settings") || !v.HasText("Language") || !v.HasText("Appearance") || v.HasText("设置") {
		t.Fatal("settings did not refresh in English")
	}
	if radio, ok := v.AccessByRole(ui.RoleRadio, "English"); !ok || !radio.Checked {
		t.Fatal("English is not selected")
	}
	if s.listNote.label() != i18n.English.Text("daemon.reconnecting") || !v.HasText(i18n.English.Text("daemon.reconnecting")) {
		t.Fatal("retained an old banner")
	}
	must(t, v.Click("Done"))
	if !v.HasText("Stop sending") || v.HasText("停止发送") || s.selected != 1 || s.sending == nil || s.composer(s.list[1].Pin).text != input || s.copyStatus == nil || s.copyStatus.path != input {
		t.Fatal("lost the transfer, pending copy, or draft")
	}
	must(t, v.Click("Settings"))
	must(t, v.Click("简体中文"))
	v.Frame()
	if !v.HasText("设置") || !v.HasText("语言") || v.HasText("Language") || s.language.choice != "zh-CN" {
		t.Fatal("settings did not switch back to Simplified Chinese")
	}
	must(t, v.Click("跟随系统语言"))
	v.Frame()
	if i18n.Language() != i18n.English || s.language.choice != "" || !v.HasText("Settings") {
		t.Fatal("unknown system language must fall back to English")
	}
}

func TestLanguageChangeKeepsUntrustedLabels(t *testing.T) {
	old := i18n.Language()
	t.Cleanup(func() { i18n.SetLanguage(old) })
	original := "局域网"
	s := &panel{list: []device{{Name: original, Pin: "A"}}}
	s.browser = &remoteBrowser{
		stack:  []folderLocation{{title: i18n.Text("folder.title")}, {title: original}},
		status: i18n.Wire("browser.openFailed"), newName: original,
	}
	s.shownBrowser = s.browser
	s.useLanguage(i18n.English)
	if s.browser.stack[0].title != "Shared folders" || s.browser.stack[1].title != original || s.browser.newName != original || s.peerName(&transfer{Pin: "A"}) != original {
		t.Fatal("a user-provided label was translated")
	}
	if i18n.Display(s.browser.status) != i18n.Text("browser.openFailed") {
		t.Fatal("a folder error was lost during relabeling")
	}
	shot := &transfer{OneShot: true, Peer: "fk:route.lan"}
	if label := s.peerName(shot); !strings.Contains(label, shot.Peer) || !strings.Contains(label, i18n.Text("oneshot.title")) {
		t.Errorf("one-shot peer or category lost: %q", label)
	}
	status := presence{sending: i18n.Wire("route.both"), text: i18n.Wire("status.retryIn", "3s")}
	m := connectionMap(device{Policy: "auto"}, status, true, false)
	if m.lan.state != transferring || m.tail.state != transferring || m.lan.status != "Sending" || !strings.Contains(status.label(), "Retrying in 3s") {
		t.Fatal("presence or route recognition depends on the UI language")
	}
	r := &transfer{Name: original, Route: i18n.Wire("route.lan")}
	p := sendProgress{index: 0, count: 2, pending: true}
	if got := p.detail(r); !strings.Contains(got, original+" · LAN · Waiting") {
		t.Errorf("filename or route mistranslated: %q", got)
	}
	s.useLanguage(i18n.Chinese)
	if !strings.Contains(p.detail(r), "等待对方接收") || i18n.Display(s.browser.status) != i18n.Text("browser.openFailed") {
		t.Fatal("stale wording after switching back")
	}
}

func TestCompactHeaderKeepsRouteAndIDVisible(t *testing.T) {
	defer i18n.SetLanguage(i18n.Language())
	for _, lang := range []i18n.Locale{i18n.Chinese, i18n.English} {
		i18n.SetLanguage(lang)
		s, v := dropPanel(t)
		s.prefs.ReducedMotion = true
		pin := s.list[0].Pin
		status := i18n.Wire("status.onlineVia", "IPv4")
		s.states[pin] = presence{online: true, text: status}
		for _, label := range []string{i18n.Text("status.onlineVia", "IPv4"), pin[:12]} {
			v.SetSize(windowWidth, windowHeight)
			full, found := v.Find(label)
			v.SetSize(splitAt, 560)
			compact, ok := v.Find(label)
			if !found || !ok || full.W <= 0 || compact.W < full.W-0.5 {
				t.Errorf("%s: %q shrank from %v to %v", lang, label, full, compact)
			}
		}
		must(t, v.Click(i18n.Text("device.connection")))
		if s.routePhone == nil || s.routePhone.Pin != pin {
			t.Fatal("connection details unavailable at split width")
		}
	}
}

func TestOfflineRetryInHeader(t *testing.T) {
	defer i18n.SetLanguage(i18n.Language())
	status := presence{offline: true, text: i18n.Wire("status.retryIn", "1m0s")}
	for lang, want := range map[i18n.Locale]string{i18n.Chinese: "离线 · 1 分钟后重试", i18n.English: "Offline · Retrying in 1 minute"} {
		i18n.SetLanguage(lang)
		if got := deviceHeaderStatus(status, ""); got != want {
			t.Errorf("%s: %q", lang, got)
		}
	}
}

func TestHistoryErrorsFollowLanguageSwitch(t *testing.T) {
	defer i18n.SetLanguage(i18n.Language())
	i18n.SetLanguage(i18n.Chinese)
	s := panel{page: pageHistory, sendTarget: device{Pin: "1234", Name: "局域网"}}
	s.finishSend(problem(i18n.Wire("clipboard.temp")))
	v := ui.NewTester(s.view, 620, 620)
	for _, lang := range []i18n.Locale{i18n.Chinese, i18n.English} {
		s.useLanguage(lang)
		v.Frame()
		if !v.HasText("局域网 · 1234  ·  " + lang.Text("clipboard.temp")) {
			t.Errorf("%s: wrong history warning: %v", lang, v.Texts())
		}
	}
}

func TestInterruptedSharesFollowLanguageSwitch(t *testing.T) {
	defer i18n.SetLanguage(i18n.Language())
	i18n.SetLanguage(i18n.Chinese)
	web := (&webShare{closed: true}).snapshot()
	send := (&oneShotSendUI{closed: true}).snapshot()
	receive := (&oneShotRecvAttempt{closed: true}).snapshot()
	i18n.SetLanguage(i18n.English)
	for _, message := range []string{web.Result, send.Result, receive.Error} {
		if i18n.Display(message) != i18n.Text("share.interrupted") {
			t.Errorf("stale share error: %q", message)
		}
	}
}

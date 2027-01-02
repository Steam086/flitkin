package gui

import (
	"errors"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"flitkin/internal/api"
	"flitkin/internal/i18n"
)

type syncRecorder struct {
	*fakeService
	calls     []int
	actions   []string
	fail      bool
	actionErr error
}

func TestClipboardPermissionColumnsAlign(t *testing.T) {
	previous := i18n.Language()
	defer i18n.SetLanguage(previous)
	for _, lang := range []i18n.Locale{i18n.English, i18n.Chinese} {
		i18n.SetLanguage(lang)
		for _, width := range []int{420, 820} {
			s, v := dropPanel(t)
			s.prefs.ReducedMotion = true
			s.clipEnabled = true
			s.d.(*fakeService).list = append([]device{}, s.list...)
			s.openConnection(s.list[0])
			v.SetSize(width, 940)
			v.Frame()
			title := i18n.Text("sync.title")
			if row, ok := v.AccessByRole(ui.RoleButton, title); !ok || row.Expanded || row.Description != i18n.Text("sync.disabled") || v.HasText(i18n.Text("sync.share")) {
				t.Fatalf("%s/%d: not collapsed by default: %+v", lang, width, row)
			}
			must(t, v.Click(title))
			if row, _ := v.AccessByRole(ui.RoleButton, title); !row.Expanded || v.HasText(i18n.Text("sync.auto")) || v.HasText(i18n.Text("sync.warning")) {
				t.Fatalf("%s/%d: unexpected expanded state: %v", lang, width, v.Texts())
			}
			for _, column := range [][]string{
				{"clipboard.allowPhone", "sync.outText", "sync.inText"},
				{"clipboard.allowImage", "sync.outImage", "sync.inImage"},
			} {
				var edge float32
				for i, key := range column {
					control, ok := v.Access(i18n.Text(key))
					r := control.Bounds
					if !ok || control.Offscreen || r.W <= 0 || r.X+r.W > float32(width) {
						t.Fatalf("%s/%d: missing or clipped %s: %+v", lang, width, key, r)
					}
					if i > 0 && control.Role != ui.RoleCheckBox {
						t.Fatalf("%s: expected checkbox for %s", lang, key)
					}
					if i > 0 && r.X+r.W != edge {
						t.Errorf("%s/%d: %s ends at %g, expected %g", lang, width, key, r.X+r.W, edge)
					}
					edge = r.X + r.W
				}
			}
			must(t, v.Click(i18n.Text("sync.direct")))
			must(t, v.Click(title))
			if row, _ := v.AccessByRole(ui.RoleButton, title); row.Expanded || row.Description != i18n.Text("sync.directOnly") || v.HasText(i18n.Text("sync.receive")) {
				t.Fatalf("%s/%d: wrong direct-only summary: %+v", lang, width, row)
			}
		}
	}
}

func TestClipSyncSummaryAndCompactDisclosure(t *testing.T) {
	defer i18n.SetLanguage(i18n.Language())
	for _, tc := range []struct {
		bits   uint8
		en, zh string
	}{
		{16, "Off", "未启用"},
		{16 | 32, "Direct sending only", "仅定向发送"},
		{3, "Share text and images", "共享文本和图片"},
		{1 | 8 | 16, "Share text · Receive images", "共享文本 · 接收图片"},
		{1 | 4 | 8 | 16 | 32, "Two-way text · Receive images · Auto-copy · Direct sending", "双向文本 · 接收图片 · 自动复制 · 定向发送"},
	} {
		for lang, want := range map[i18n.Locale]string{i18n.English: tc.en, i18n.Chinese: tc.zh} {
			i18n.SetLanguage(lang)
			s, v := dropPanel(t)
			s.clipEnabled = true
			s.list[0].ClipSync = tc.bits
			s.openConnection(s.list[0])
			v.Frame()
			v.Advance(time.Second)
			title := i18n.Text("sync.title")
			if row, ok := v.AccessByRole(ui.RoleButton, title); !ok || row.Description != want || !v.HasText(want) {
				t.Fatalf("%s/%d: expected %q, got %q", lang, tc.bits, want, row.Description)
			}
			must(t, v.Click(title))
			v.Advance(time.Second)
			for _, key := range []string{"sync.direct", "sync.inImage"} {
				if control, ok := v.Access(i18n.Text(key)); !ok || control.Offscreen || control.Bounds.H < 32 {
					t.Fatalf("%s/%d: clipped %s: %+v", lang, tc.bits, key, control)
				}
			}
			s.openConnection(s.list[1])
			v.Frame()
			if row, _ := v.AccessByRole(ui.RoleButton, title); row.Expanded || row.Description != i18n.Text("sync.disabled") {
				t.Fatalf("%s: disclosure leaked between devices: %+v", lang, row)
			}
		}
	}
}

func (d *syncRecorder) SetClipSync(pin string, field int, allow bool) error {
	d.calls = append(d.calls, field)
	if d.fail {
		return errors.New("ipc")
	}
	return d.fakeService.SetClipSync(pin, field, allow)
}

func TestClipSyncOptimisticFrames(t *testing.T) {
	for _, mode := range []struct{ dark, reduced bool }{{}, {dark: true}, {reduced: true}} {
		s, v := dropPanel(t)
		s.prefs.ReducedMotion = mode.reduced
		v.SetDark(mode.dark)
		v.SetSize(820, 940)
		s.list[0].ClipSync = 4
		base := s.d.(*fakeService)
		base.list = append([]device{}, s.list...)
		svc := &syncRecorder{fakeService: base}
		s.d = svc
		s.clipEnabled = true
		v.Frame()
		must(t, v.Click(i18n.Text("device.connection")))
		v.Advance(time.Second)
		must(t, v.Click(i18n.Text("sync.title")))
		v.Advance(time.Second)
		var q queuedAsyncTasks
		s.taskRunner = q.runner
		generation := s.deviceGen.Load()
		stale := api.Snapshot{Devices: append([]device{}, s.list...), Capabilities: []string{"clip-sync"}}
		sibling := i18n.Text("clipboard.allowPhone")
		node, ok := v.Access(sibling)
		if !ok {
			t.Fatal("sibling missing")
		}
		pixels := cloneRGBA(v.Image())
		check := func(want byte) {
			t.Helper()
			auto, ok := v.AccessByRole(ui.RoleSwitch, i18n.Text("sync.auto"))
			if ok != (want&4 != 0) || ok && (auto.Disabled || auto.Checked != (want&16 != 0)) || v.HasText(i18n.Text("sync.warning")) != ok {
				t.Fatalf("auto copy out of sync with %d: %+v", want, auto)
			}
			for i, key := range []string{"sync.outText", "sync.outImage", "sync.inText", "sync.inImage"} {
				box, ok := v.AccessByRole(ui.RoleCheckBox, i18n.Text(key))
				if !ok || box.Disabled || box.Checked != (want&(1<<i) != 0) {
					t.Fatalf("%s out of sync with %d: %+v", key, want, box)
				}
			}
			if row, _ := v.AccessByRole(ui.RoleButton, i18n.Text("sync.title")); !row.Expanded || row.Description != clipSyncSummary(want) {
				t.Fatalf("clipboard summary out of sync with %d: %+v", want, row)
			}
			if s.routePhone == nil || s.routePhone.ClipSync != want || s.list[0].ClipSync != want {
				t.Fatalf("sync setting bounced, expected %d", want)
			}
			if v.HasText(i18n.Text("route.locked")) {
				t.Fatal("unrelated controls locked")
			}
			if after, _ := v.Access(sibling); after.Bounds != node.Bounds {
				t.Fatalf("manual clipboard control moved from %v to %v", node.Bounds, after.Bounds)
			}
			assertRectPixelsEqual(t, sibling, pixels, v.Image(), node.Bounds)
		}
		toggle := func(key string) { t.Helper(); must(t, v.Click(i18n.Text(key))) }
		auto, _ := v.Access(i18n.Text("sync.auto"))
		toggle("sync.inText")
		check(0)
		v.Advance(16 * time.Millisecond)
		s.applyPolledSnapshot(stale, generation)
		v.Frame()
		check(0)
		v.ClickAt(auto.Bounds.X+6, auto.Bounds.Y+8)
		if len(q.jobs) != 1 {
			t.Fatal("hidden auto copy submitted a write")
		}
		toggle("sync.inText")
		check(4)
		for q.flushOne() {
			v.Frame()
			check(4)
		}
		s.applyPolledSnapshot(stale, generation)
		v.Frame()
		check(4)
		if len(svc.calls) != 2 || svc.calls[0] != 2 || svc.calls[1] != 2 {
			t.Fatal(svc.calls)
		}
		svc.calls = nil
		toggle("sync.outText")
		check(5)
		v.Advance(16 * time.Millisecond)
		check(5)
		s.applyPolledSnapshot(stale, generation)
		v.Frame()
		check(5)
		toggle("sync.inImage")
		toggle("sync.outText")
		toggle("sync.outText")
		check(13)
		if len(q.jobs) != 2 {
			t.Fatal("writes not coalesced by field")
		}
		for q.flushOne() {
			v.Frame()
			check(13)
		}
		s.applyPolledSnapshot(stale, generation)
		v.Frame()
		check(13)
		if len(svc.calls) != 3 || svc.list[0].ClipSync != 13 {
			t.Fatal("wrong committed state")
		}
		toggle("sync.direct")
		v.Advance(16 * time.Millisecond)
		check(45)
		s.applyPolledSnapshot(stale, generation)
		v.Frame()
		check(45)
		if !q.flushOne() {
			t.Fatal("direct grant missing")
		}
		svc.fail = true
		toggle("sync.auto")
		v.Advance(16 * time.Millisecond)
		check(61)
		if !q.flushOne() {
			t.Fatal("missing rollback")
		}
		v.Frame()
		check(45)
		v.Advance(16 * time.Millisecond)
		check(45)
		toggle("sync.inText")
		check(41)
		if !q.flushOne() {
			t.Fatal("missing text rollback")
		}
		s.applyPolledSnapshot(stale, generation)
		v.Frame()
		v.Advance(16 * time.Millisecond)
		check(45)
		if !v.HasText(i18n.Text("clipboard.saveFailed")) {
			t.Fatal("missing feedback")
		}
	}
}

func TestAutoCopyKeepsSavedGrantWhenReceivingIsDisabled(t *testing.T) {
	s, v := dropPanel(t)
	s.clipEnabled = true
	s.list[0].ClipSync = 4 | 16
	svc := &syncRecorder{fakeService: s.d.(*fakeService)}
	svc.list = append([]device{}, s.list...)
	s.d = svc
	v.SetSize(820, 940)
	v.Frame()
	must(t, v.Click(i18n.Text("device.connection")))
	must(t, v.Click(i18n.Text("sync.title")))
	v.Advance(400 * time.Millisecond)
	for _, disabled := range []bool{true, false} {
		must(t, v.Click(i18n.Text("sync.inText")))
		v.Frame()
		auto, ok := v.AccessByRole(ui.RoleSwitch, i18n.Text("sync.auto"))
		if ok == disabled || ok && !auto.Checked || v.HasText(i18n.Text("sync.warning")) != ok ||
			v.HasText(i18n.Text("sync.resume")) != disabled || svc.list[0].ClipSync&16 == 0 {
			t.Fatal("saved automatic copy preference lost", auto)
		}
	}
	if len(svc.calls) != 2 || svc.calls[0] != 2 || svc.calls[1] != 2 {
		t.Fatal("unexpected permission writes", svc.calls)
	}
}

func TestSyncHeaderPreservesCountAndActions(t *testing.T) {
	defer i18n.SetLanguage(i18n.Language())
	for _, lang := range []i18n.Locale{i18n.English, i18n.Chinese} {
		i18n.SetLanguage(lang)
		for _, width := range []int{420, splitAt, windowWidth} {
			s, v := dropPanel(t)
			s.clipEnabled = true
			s.list[0].ClipSync = 4 | 32
			s.selectedComposer().text = "abc🌉"
			v.SetSize(width, 560)
			var previous ui.Rect
			for _, key := range []string{"sync.pull", "sync.copy"} {
				if key == "sync.copy" {
					s.list[0].ClipNotice = "sample"
				}
				v.Frame()
				count, found := v.Find(i18n.Text("clipboard.count", 4))
				pull, ok := v.Access(i18n.Text(key))
				push, right := v.Access(i18n.Text("sync.push"))
				if !found || !ok || !right || count.W < 12 || count.X+count.W > pull.Bounds.X+0.5 || pull.Bounds.X+pull.Bounds.W > push.Bounds.X || push.Bounds.X+push.Bounds.W > float32(width)-gutter+0.5 || pull.Bounds.H != compactHeight || pull.Bounds.H != push.Bounds.H || pull.Disabled || !push.Disabled {
					t.Fatalf("%s/%d: count %v, pull %+v, push %+v", lang, width, count, pull, push)
				}
				if key == "sync.copy" && previous != push.Bounds {
					t.Fatal("new copy moved Send copy")
				}
				previous = push.Bounds
			}
		}
	}
}

func (d *syncRecorder) ClipAction(pin, action, token string) error {
	d.actions = append(d.actions, pin+action+token)
	return d.actionErr
}

func TestSyncHeaderCountdown(t *testing.T) {
	defer i18n.SetLanguage(i18n.Language())
	for _, lang := range []i18n.Locale{i18n.English, i18n.Chinese} {
		i18n.SetLanguage(lang)
		for _, width := range []int{420, splitAt, windowWidth} {
			s, v := dropPanel(t)
			s.prefs.ReducedMotion = width == splitAt
			v.SetDark(width == 420)
			v.SetSize(width, 560)
			s.clipEnabled = true
			p := &s.list[0]
			p.ClipSync, p.ClipReady, p.ClipNotice = 4|32, true, "sample"
			p.ClipNoticeExpires = v.Now().Add(10 * time.Minute).UnixMilli()
			s.selectedComposer().text = "abc🌉"
			v.Frame()
			count, found := v.Find(i18n.Text("clipboard.count", 4))
			copyBtn, ok := v.Access(i18n.Text("sync.copy"))
			push, right := v.Access(i18n.Text("sync.push"))
			if !found || !ok || !right || copyBtn.Disabled || push.Disabled || copyBtn.Bounds.X+copyBtn.Bounds.W > push.Bounds.X || push.Bounds.X+push.Bounds.W > float32(width)-gutter+0.5 {
				t.Fatalf("%s/%d: count %v, copy %+v, push %+v", lang, width, count, copyBtn, push)
			}
			check := func(clock string) ui.Rect {
				t.Helper()
				label, accessible := v.Access(i18n.Text("sync.expires", clock))
				timer := label.Bounds
				if !accessible || label.Offscreen || timer.W < 30 || timer.X < count.X+count.W || timer.X+timer.W > copyBtn.Bounds.X {
					t.Fatalf("%s/%d: timer %s %v, count %v, copy %v, push %v, labels %v", lang, width, clock, timer, count, copyBtn.Bounds, push.Bounds, v.Texts())
				}
				return timer
			}
			initial := check("10:00")
			v.Advance(time.Second)
			if check("9:59") != initial {
				t.Fatal("timer changed width across the minute boundary")
			}
			p.ClipNotice, p.ClipNoticeExpires = "restored", v.Now().Add(1001*time.Millisecond).UnixMilli()
			v.Frame()
			check("0:02")
			v.Advance(time.Millisecond)
			check("0:01")
			v.Advance(time.Second)
			if v.HasText("0:01") || v.HasText("0:00") || !v.HasText(i18n.Text("sync.copy")) {
				t.Fatal("expired timer or changed action before the next snapshot", v.Texts())
			}
		}
	}
}

func TestSyncOfferDetailsAndActionsFit(t *testing.T) {
	defer i18n.SetLanguage(i18n.Language())
	for _, lang := range []i18n.Locale{i18n.English, i18n.Chinese} {
		i18n.SetLanguage(lang)
		for _, width := range []int{420, splitAt, windowWidth} {
			s, _ := dropPanel(t)
			s.clipEnabled = true
			s.prefs.ReducedMotion = width == splitAt
			p := &s.list[0]
			p.ClipSync, p.ClipReady, p.ClipNotice = 12|32, true, "pending"
			s.selectedComposer().text = "abc🌉"
			var summary string
			var needed float32
			v := ui.NewTester(func(c *ui.Context) {
				s.view(c)
				needed = labelWidth(c, summary, captionSize, 400)
			}, width, 560)
			v.SetDark(width == 420)
			p.ClipNoticeExpires = v.Now().Add(2 * time.Minute).UnixMilli()
			v.Frame()
			if v.HasText(i18n.Text("sync.dismiss")) || !v.HasText(i18n.Text("sync.copy")) {
				t.Fatal("legacy notification changed", v.Texts())
			}
			copyBtn, _ := v.Access(i18n.Text("sync.copy"))
			push, _ := v.Access(i18n.Text("sync.push"))
			for _, offer := range []struct{ mode, kind string }{
				{"sync.directCopy", "kind.text"}, {"sync.directCopy", "kind.image"}, {"sync.sharedCopy", "kind.image"},
			} {
				p.ClipNoticeDirect, p.ClipNoticeImage = offer.mode == "sync.directCopy", offer.kind == "kind.image"
				p.ClipNoticeSize = 999900
				summary = i18n.Text(offer.mode, i18n.Text(offer.kind), "999.9 KB")
				v.Frame()
				detail, ok := v.Find(summary)
				count, found := v.Find(i18n.Text("clipboard.count", 4))
				timer, timed := v.Access(i18n.Text("sync.expires", "2:00"))
				ignore, offered := v.Access(i18n.Text("sync.dismiss"))
				copyNow, copies := v.Access(i18n.Text("sync.copy"))
				sendNow, sends := v.Access(i18n.Text("sync.push"))
				if !ok || !found || !timed || !offered || !copies || !sends || ignore.Disabled || ignore.Offscreen ||
					detail.W+1 < needed || detail.X+detail.W > ignore.Bounds.X || count.X+count.W > timer.Bounds.X ||
					timer.Bounds.X+timer.Bounds.W > ignore.Bounds.X || ignore.Bounds.X+ignore.Bounds.W > copyNow.Bounds.X ||
					sendActionPixels(copyNow.Bounds) != sendActionPixels(copyBtn.Bounds) || sendActionPixels(sendNow.Bounds) != sendActionPixels(push.Bounds) {
					t.Fatalf("%s/%d: %q needs %v, got %v, count %v, ignore %v, timer %v, copy %v, send %v",
						lang, width, summary, needed, detail, count, ignore.Bounds, timer.Bounds, copyNow.Bounds, sendNow.Bounds)
				}
			}
		}
	}
}

func TestSyncDismissPreservesNewOffersAndDraft(t *testing.T) {
	for _, outcome := range []string{"success", "failure", "replacement"} {
		t.Run(outcome, func(t *testing.T) {
			s, v := dropPanel(t)
			v.SetDark(outcome == "failure")
			s.prefs.ReducedMotion = outcome == "replacement"
			svc := &syncRecorder{fakeService: s.d.(*fakeService)}
			if outcome == "failure" {
				svc.actionErr = i18n.Error("sync.expired")
			}
			s.d, s.clipEnabled = svc, true
			p := &s.list[0]
			p.ClipSync, p.ClipNotice, p.ClipNoticeSize, p.ClipNoticeDirect = 12, "first", 200, true
			p.ClipNoticeExpires = v.Now().Add(time.Minute).UnixMilli()
			draft := s.selectedComposer()
			draft.text = "sample"
			draft.setResult(info("sync.sent"))
			prev := draft.revision
			stale := api.Snapshot{Devices: append([]device{}, s.list...), Capabilities: []string{"clip-sync"}}
			gen := s.deviceGen.Load()
			v.Frame()
			v.Advance(400 * time.Millisecond)
			var q queuedAsyncTasks
			s.taskRunner = q.runner
			paste, ok := v.Access(i18n.Text("action.paste"))
			if !ok {
				t.Fatal("paste action missing")
			}
			before := cloneRGBA(v.Image())
			check := func(want bool) {
				t.Helper()
				_, shown := v.Access(i18n.Text("sync.dismiss"))
				if shown != want || v.HasText(i18n.Text("sync.done")) || v.HasText(i18n.Text("route.locked")) || draft.text != "sample" {
					t.Fatal("unexpected dismissal state", v.Texts())
				}
				assertRectPixelsEqual(t, "paste", before, v.Image(), paste.Bounds)
			}
			must(t, v.Click(i18n.Text("sync.dismiss")))
			check(true)
			v.Advance(16 * time.Millisecond)
			s.applyPolledSnapshot(stale, gen)
			v.Frame()
			check(true)
			button, _ := v.Access(i18n.Text("sync.dismiss"))
			v.ClickAt(button.Bounds.X+8, button.Bounds.Y+8)
			if outcome == "replacement" {
				replacement := api.Snapshot{Devices: append([]device{}, stale.Devices...), Capabilities: stale.Capabilities}
				replacement.Devices[0].ClipNotice = "second"
				replacement.Devices[0].ClipNoticeImage = true
				s.applySnapshot(replacement)
			}
			if len(q.jobs) != 1 || !q.flushOne() || len(svc.actions) != 1 || svc.actions[0] != p.Pin+"dismissfirst" {
				t.Fatal("dismissal did not use exactly the original token", svc.actions)
			}
			s.applyPolledSnapshot(stale, gen)
			v.Frame()
			check(outcome != "success")
			switch outcome {
			case "failure":
				if !v.HasText(i18n.Text("sync.expired")) || s.list[0].ClipNotice != "first" {
					t.Fatal("failure discarded the pending offer or error")
				}
			case "replacement":
				if s.list[0].ClipNotice != "second" || !v.HasText(i18n.Text("sync.directCopy", i18n.Text("kind.image"), "200 B")) {
					t.Fatal("a stale reply displaced the replacement")
				}
			default:
				if !v.HasText(i18n.Text("sync.pull")) || draft.revision != prev || !v.HasText(i18n.Text("sync.sent")) {
					t.Fatal("dismissal changed unrelated feedback", v.Texts())
				}
			}
		})
	}
}

func TestDelayedPullDoesNotOverwriteNewerComposerFeedback(t *testing.T) {
	s, v := dropPanel(t)
	s.d = &syncRecorder{fakeService: s.d.(*fakeService)}
	s.clipEnabled = true
	s.list[0].ClipSync = 4
	v.Frame()
	var q queuedAsyncTasks
	s.taskRunner = q.runner
	must(t, v.Click(i18n.Text("sync.pull")))
	must(t, v.Click(i18n.Text("screenshot.paste")))
	if !q.flushOne() {
		t.Fatal("no pull")
	}
	v.Frame()
	if !v.HasText(i18n.Text("screenshot.pasteEmpty")) {
		t.Fatal(v.Texts())
	}
	must(t, v.Click(i18n.Text("action.select")))
	must(t, v.Click(i18n.Text("action.paste")))
	must(t, v.Click(i18n.Text("action.select")))
	if !v.HasText(i18n.Text("screenshot.pasteEmpty")) {
		t.Fatal("other device overwrote hint", v.Texts())
	}
}

func TestSyncCountdownDuringDelayedCopy(t *testing.T) {
	s, v := dropPanel(t)
	svc := &syncRecorder{fakeService: s.d.(*fakeService), actionErr: i18n.Error("sync.expired")}
	s.d = svc
	s.clipEnabled = true
	s.list[0].ClipSync, s.list[0].ClipNotice = 4, "original"
	s.list[0].ClipNoticeExpires = v.Now().Add(8*time.Millisecond + 61*time.Second).UnixMilli()
	snapshot := api.Snapshot{Devices: append([]device{}, s.list...), Capabilities: []string{"clip-sync"}}
	v.Frame()
	v.Advance(time.Second)
	var q queuedAsyncTasks
	s.taskRunner = q.runner
	paste, ok := v.Access(i18n.Text("action.paste"))
	if !ok {
		t.Fatal("missing paste action")
	}
	before := cloneRGBA(v.Image())
	check := func(clock string) {
		t.Helper()
		if !v.HasText(i18n.Text("sync.expires", clock)) || v.HasText(i18n.Text("route.locked")) {
			t.Fatal("incorrect copy state", v.Texts())
		}
		assertRectPixelsEqual(t, "paste", before, v.Image(), paste.Bounds)
	}
	must(t, v.Click(i18n.Text("sync.copy")))
	check("1:01")
	v.Advance(16 * time.Millisecond)
	check("1:00")
	s.applySnapshot(snapshot)
	v.Frame()
	check("1:00")
	if len(q.jobs) != 1 || !q.flushOne() || len(svc.actions) != 1 || svc.actions[0] != s.list[0].Pin+"pulloriginal" {
		t.Fatal("copy target changed during countdown", svc.actions)
	}
	s.applySnapshot(snapshot)
	v.Frame()
	check("1:00")
	if !v.HasText(i18n.Text("sync.expired")) {
		t.Fatal("missing service error")
	}
}

func TestClipSyncShortcutAndNotice(t *testing.T) {
	s, v := dropPanel(t)
	svc := &syncRecorder{fakeService: s.d.(*fakeService)}
	s.d = svc
	s.clipEnabled = true
	s.list[0].ClipSync = 4 | 32
	s.list[0].ClipReady = true
	s.list[0].ClipNotice = "token"
	pin := s.list[0].Pin
	v.Frame()
	v.Advance(400 * time.Millisecond)
	var q queuedAsyncTasks
	s.taskRunner = q.runner
	r, ok := v.Access(i18n.Text("action.paste"))
	if !ok {
		t.Fatal("paste missing")
	}
	before := cloneRGBA(v.Image())
	v.Key(ui.Cmd|ui.Shift, ui.KeyJ)
	assertRectPixelsEqual(t, "paste", before, v.Image(), r.Bounds)
	v.Advance(16 * time.Millisecond)
	assertRectPixelsEqual(t, "paste", before, v.Image(), r.Bounds)
	v.Key(ui.Cmd|ui.Shift, ui.KeyJ)
	if len(q.jobs) != 1 || !q.flushOne() || len(svc.actions) != 1 || svc.actions[0] != pin+"pushtoken" {
		t.Fatal("shortcut", svc.actions, v.Texts())
	}
	v.Frame()
	if !v.HasText(i18n.Text("sync.sent")) || v.HasText(i18n.Text("sync.done")) {
		t.Fatal("delivery and copy must be distinct", v.Texts())
	}
	svc.actionErr = i18n.Error("sync.expired")
	must(t, v.Click(i18n.Text("sync.copy")))
	assertRectPixelsEqual(t, "paste", before, v.Image(), r.Bounds)
	v.Advance(16 * time.Millisecond)
	assertRectPixelsEqual(t, "paste", before, v.Image(), r.Bounds)
	if !q.flushOne() || svc.actions[1] != pin+"pulltoken" {
		t.Fatal("notice not pinned")
	}
	v.Frame()
	if !v.HasText(i18n.Text("sync.expired")) || !s.selectedComposer().result.failed {
		t.Error("lost specific error", v.Texts())
	}
	for _, err := range []error{errors.New("private helper detail"), i18n.Error("sync.unknownFromNewerService"), nil} {
		svc.actionErr = err
		must(t, v.Click(i18n.Text("sync.copy")))
		if !q.flushOne() {
			t.Fatal("retry blocked")
		}
		v.Frame()
		want := "sync.missing"
		if err == nil {
			want = "sync.done"
		}
		if !v.HasText(i18n.Text(want)) {
			t.Fatalf("expected %s, got %v", want, v.Texts())
		}
	}
}

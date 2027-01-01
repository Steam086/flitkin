package gui

import (
	"errors"
	"image"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"flitkin/internal/api"
	"flitkin/internal/i18n"
)

func TestDeviceFeedbackDoesNotDisplaceFiles(t *testing.T) {
	defer i18n.SetLanguage(i18n.Language())
	for _, lang := range []i18n.Locale{i18n.English, i18n.Chinese} {
		i18n.SetLanguage(lang)
		for _, width := range []int{420, splitAt, windowWidth} {
			s, v := dropPanel(t)
			v.SetSize(width, 560)
			v.SetDark(lang == i18n.English)
			s.prefs.ReducedMotion = lang == i18n.English
			s.picked, s.offlineOpen = true, true
			p := s.list[0]
			s.states[p.Pin] = presence{offline: true}
			v.Frame()
			v.Advance(time.Second)
			before := cloneRGBA(v.Image())
			rect := func(key string) ui.Rect {
				r, ok := v.Find(i18n.Text(key))
				if !ok || r.H <= 0 || r.Y+r.H > 560 {
					t.Fatalf("%d: %s clipped %v", width, key, r)
				}
				return r
			}
			keys := []string{"picker.files", "picker.folder", "clipboard.send", "action.paste"}
			if width >= splitAt {
				keys = append(keys, "queue.filesTitle")
			}
			positions := map[string]ui.Rect{}
			for _, k := range keys {
				positions[k] = rect(k)
			}
			var q queuedAsyncTasks
			s.taskRunner = q.runner
			s.fileTask(func(update func(func())) {
				update(func() {
					s.addRecord(transfer{Unsaved: true})
					s.states[p.Pin] = presence{offline: true, lost: v.Now().Add(-20 * time.Second), issue: i18n.Wire("phone.certificate")}
				})
			})
			v.Advance(16 * time.Millisecond)
			q.flushOne()
			v.Move(1, 1)
			for _, d := range []time.Duration{0, 16 * time.Millisecond, time.Second} {
				v.Frame()
				v.Advance(d)
				for _, k := range keys {
					r := rect(k)
					if r != positions[k] {
						t.Fatalf("%s/%d: %s moved %v -> %v", lang, width, k, positions[k], r)
					}
					assertRectPixelsEqual(t, k, before, v.Image(), r)
				}
			}
			if v.HasText(i18n.Text("phone.certificate")) || !v.HasText(i18n.Text("history.unsaved")) {
				t.Fatalf("wrong feedback surface %v", v.Texts())
			}
			must(t, v.Click(i18n.Text("device.connection")))
			if !v.HasText(i18n.Text("phone.certificate")) {
				t.Fatal("missing recovery details", v.Texts())
			}
			must(t, v.Click(i18n.Text("nav.backDevices")))
			must(t, v.Click(i18n.Text("history.title")))
			if !v.HasText(i18n.Text("history.unsaved")) {
				t.Fatal("lost unsaved warning")
			}
		}
	}
}

func TestFileErrorSurvivesUnrelatedReceiptAndSelection(t *testing.T) {
	s, v := dropPanel(t)
	v.SetSize(windowWidth, windowHeight)
	a, b := s.list[0], s.list[1]
	s.d = &fileFlowService{fakeService: s.d.(*fakeService), err: errors.New("Submission failed")}
	path := testShareFiles(t, "draft.txt")[0].path
	s.stageDrop([]string{path}, 0, false)
	v.Frame()
	v.Advance(time.Second)
	btn, _ := v.Find(i18n.Text("queue.send", 1))
	var q queuedAsyncTasks
	s.taskRunner = q.runner
	must(t, v.Click(i18n.Text("queue.send", 1)))
	for q.flushOne() {
		v.Frame()
		v.Advance(16 * time.Millisecond)
	}
	s.applySnapshot(api.Snapshot{
		Devices: s.list, States: map[string]api.Presence{a.Pin: {Online: true}, b.Pin: {Online: true}},
		Received: &api.Transfer{At: v.Now(), ID: "other", Name: "Receipt.pdf", Pin: b.Pin, Peer: b.Name, Direction: received},
	})
	v.Frame()
	v.Advance(time.Second)
	if !v.HasText("Submission failed") || !v.HasText("Receipt.pdf") {
		t.Fatal("receipt hid failure", v.Texts())
	}
	if r, _ := v.Find(i18n.Text("queue.send", 1)); r != btn {
		t.Fatal("send moved after failure", r, btn)
	}
	must(t, v.Click(i18n.Text("action.select")))
	if v.HasText("Submission failed") {
		t.Fatal("another device inherited error")
	}
	must(t, v.Click(i18n.Text("action.select")))
	if !v.HasText("Submission failed") {
		t.Fatal("lost draft failure on return")
	}
	s.stageDrop([]string{path}, 0, false)
	for q.flushOne() {
		v.Frame()
	}
	v.Advance(6 * time.Second)
	if !v.HasText("Submission failed") {
		t.Fatal("duplicate drop erased the failure")
	}
}

func TestDeviceStatusHaloTracksRowBackground(t *testing.T) {
	for _, dark := range []bool{false, true} {
		s, v := dropPanel(t)
		v.SetDark(dark)
		v.Frame()
		row, ok := v.Find(i18n.Text("action.select"))
		if !ok {
			t.Fatal("missing second device")
		}
		x, y := cardPoint(t, v, s.list[1])
		check := func() {
			t.Helper()
			v.Advance(300 * time.Millisecond)
			cx, cy := int(row.X)+spaceM+34, int(row.Y+row.H/2)+16
			img := v.Image()
			if halo, bg := img.RGBAAt(cx+4, cy), img.RGBAAt(cx+7, cy); halo != bg {
				t.Fatalf("halo %v vs background %v", halo, bg)
			}
		}
		v.Move(x, y)
		check()
		if !v.DragFiles(x, y) {
			t.Fatal("drop missed device")
		}
		check()
	}
}

func TestNarrowQueueFeedbackKeepsActionsStill(t *testing.T) {
	s, v := dropPanel(t)
	path := testShareFiles(t, "draft.txt")[0].path
	s.stageDrop([]string{path}, 0, false)
	v.Frame()
	clear, ok := v.Find(i18n.Text("action.clear"))
	send, found := v.Find(i18n.Text("queue.send", 1))
	if !ok || !found || clear.H < compactHeight || send.H < buttonHeight {
		t.Fatal("missing queue actions")
	}
	s.stageDrop([]string{path}, 0, false)
	v.Frame()
	for _, d := range []time.Duration{0, 16 * time.Millisecond, 6 * time.Second} {
		v.Advance(d)
		c, _ := v.Find(i18n.Text("action.clear"))
		b, _ := v.Find(i18n.Text("queue.send", 1))
		if c != clear || b != send {
			t.Fatalf("queue feedback moved actions: %v %v -> %v %v", clear, send, c, b)
		}
	}
}

func TestTemporaryFeedbackRestoresHint(t *testing.T) {
	s, v := dropPanel(t)
	v.SetSize(windowWidth, windowHeight)
	path := testShareFiles(t, "report.txt")[0].path
	s.stageDrop([]string{path}, 0, false)
	v.Frame()
	r, _ := v.Find(i18n.Text("queue.send", 1))
	s.stageDrop([]string{path}, 0, false)
	s.listNote = info("service.delivered", "report.txt")
	s.addRecord(transfer{Unsaved: true})
	v.Frame()
	if !v.HasText(i18n.Text("queue.duplicate")) || !v.HasText(i18n.Text("service.delivered", "report.txt")) {
		t.Fatal(v.Texts())
	}
	v.Advance(6 * time.Second)
	if got, _ := v.Find(i18n.Text("queue.send", 1)); got != r || v.HasText(i18n.Text("queue.duplicate")) || !v.HasText(i18n.Text("history.unsaved")) {
		t.Fatal("missing warning or moved send", r, got, v.Texts())
	}
}

func TestUnsavedWarningAndUnreadHaveIndependentLifetimes(t *testing.T) {
	s, v := dropPanel(t)
	s.inbox.unread = true
	s.addRecord(transfer{Unsaved: true})
	v.Frame()
	if !v.HasText(i18n.Text("history.unsaved")) || v.HasText(i18n.Text("nav.unread")) || !s.inbox.unread {
		t.Fatal(v.Texts())
	}
	s.finishDelete(map[string]bool{s.rows[0].ID: true}, 1)
	v.Frame()
	if v.HasText(i18n.Text("history.unsaved")) || !v.HasText(i18n.Text("nav.unread")) {
		t.Fatal(v.Texts())
	}
	s.addRecord(transfer{Unsaved: true})
	v.Frame()
	must(t, v.Click(i18n.Text("feedback.dismiss")))
	if !s.writeWarning || !s.inbox.unread || v.HasText(i18n.Text("history.unsaved")) {
		t.Fatal(v.Texts())
	}
	must(t, v.Click(i18n.Text("history.title")))
	if !s.writeWarning || s.inbox.unread || !v.HasText(i18n.Text("history.unsaved")) {
		t.Fatal(v.Texts())
	}
}

func TestShortWindowWithPlaybackAndImage(t *testing.T) {
	defer i18n.SetLanguage(i18n.Language())
	for _, lang := range []i18n.Locale{i18n.English, i18n.Chinese} {
		i18n.SetLanguage(lang)
		for _, width := range []int{420, splitAt, windowWidth} {
			s, v := dropPanel(t)
			v.SetSize(width, 560)
			v.SetScale(1.25)
			s.prefs.ReducedMotion = true
			s.clipEnabled, s.list[0].ClipSync = true, 4|32
			p := s.list[0]
			s.playback = &api.Playback{ID: "play", Pin: p.Pin, Name: "Video.mp4"}
			s.selectedComposer().screenshot = &imageDraft{name: "Image.png", preview: ui.NewBitmap(image.NewRGBA(image.Rect(0, 0, 8, 8)))}
			files := testShareFiles(t, "draft.txt", "held.txt")
			s.stageDrop([]string{files[0].path}, 0, false)
			s.prepareSelection([]string{files[1].path}, selectionRequest{target: -1})
			s.selectedDraft().result = problem("Failed to send")
			v.Frame()
			v.Advance(time.Second)
			check := func(label string, above float32) ui.Rect {
				t.Helper()
				r, ok := v.Find(label)
				if !ok || r.H < 12 || r.Y < 0 || r.Y+r.H > above+0.5 {
					t.Fatalf("%s/%d: %q clipped %+v, limit %g", lang, width, label, r, above)
				}
				return r
			}
			for _, queued := range []bool{true, false} {
				if !queued {
					delete(s.drafts, p.Pin)
					v.Frame()
				}
				bottom := check(i18n.Text("playback.stop"), 560).Y - spaceS
				if queued {
					send := check(i18n.Text("queue.send", 1), bottom)
					failure := check("Failed to send", send.Y)
					check("draft.txt", failure.Y)
				}
				if width < splitAt {
					v.Scroll(12, 370, 0, 500)
					v.Advance(time.Second)
				}
				btn := check(i18n.Text("screenshot.send"), bottom)
				check(i18n.Text("screenshot.remove"), btn.Y)
				if width < splitAt {
					v.Scroll(12, 370, 0, -500)
					v.Advance(time.Second)
				}
			}
		}
	}
}

func TestInboxAvoidsQueueTools(t *testing.T) {
	for _, width := range []int{420, splitAt, windowWidth} {
		s, v := dropPanel(t)
		v.SetSize(width, 560)
		s.stageDrop([]string{testShareFiles(t, "draft.txt")[0].path}, 0, false)
		s.selectedComposer().screenshot = &imageDraft{name: "Image.png"}
		s.playback = &api.Playback{ID: "play", Pin: s.list[0].Pin, Name: "Video.mp4"}
		s.inbox.queue = []api.InboxNotice{{ID: "incoming", Peer: "Other", Count: 1, Saved: 1, Samples: []api.Transfer{{Name: "Arrival.pdf"}}}}
		v.Frame()
		v.Advance(time.Second)
		must(t, v.Click(i18n.Text("action.clear")))
		if s.hasPending(0) || s.inbox.card == nil {
			t.Fatalf("%d: arrival covered queue actions", width)
		}
	}
}

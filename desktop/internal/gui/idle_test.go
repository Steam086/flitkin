package gui

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"flitkin/internal/api"
	"flitkin/internal/i18n"
)

type blockedPoll struct {
	api.Service
	started chan struct{}
}

func (d blockedPoll) Snapshot() (api.Snapshot, error) {
	return d.SnapshotContext(context.Background())
}

func (d blockedPoll) SnapshotContext(ctx context.Context) (api.Snapshot, error) {
	close(d.started)
	select {
	case <-ctx.Done():
		return api.Snapshot{}, ctx.Err()
	case <-time.After(10 * time.Second):
		return api.Snapshot{}, errors.New("read timed out")
	}
}

func TestCloseWindowInterruptsSnapshot(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		d := blockedPoll{started: make(chan struct{})}
		s := newPanel(ctx, d)
		s.watchers.Go(s.poll)
		<-d.started
		start := time.Now()
		cancel()
		s.watchers.Wait()
		if time.Since(start) != 0 {
			t.Fatal("closing window waited for IPC timeout")
		}
	})
}

func TestEmptyComposerRestsWithKeyboardFocus(t *testing.T) {
	for _, dark := range []bool{false, true} {
		s := newPanel(t.Context(), testBackend(t))
		s.list = []device{{Pin: "0123456789abcdef", Name: "Phone"}}
		s.states[s.list[0].Pin] = presence{online: true}
		s.prefs.ReducedMotion = dark
		builds := 0
		v := ui.NewTesterWith(func(c *ui.Context) {
			builds++
			s.view(c)
		}, 1280, 758, ui.TesterOptions{Dark: dark})
		if v.FramePending() {
			t.Fatal("auto-focus started an animation on the initial frame")
		}
		rest := func() {
			t.Helper()
			v.Advance(400 * time.Millisecond)
			if _, ok := v.TextCaret(); !ok || !v.Focused(i18n.Text("clipboard.send")) {
				t.Fatal("empty composer lost keyboard or IME focus")
			}
			if field, ok := v.AccessByRole(ui.RoleTextField, i18n.Text("clipboard.send")); !ok || field.ReadOnly || !field.Multiline {
				t.Fatal("empty composer is no longer an editable text area")
			}
			start := builds
			v.Advance(5 * time.Second)
			if builds != start {
				t.Fatalf("idle composer rebuilt %d times", builds-start)
			}
		}
		rest()
		empty := cloneRGBA(v.Image())
		caret, _ := v.TextCaret()
		box, ok := v.Find(i18n.Text("clipboard.send"))
		if !ok {
			t.Fatal("missing composer")
		}
		v.SetFocused(false)
		box.W -= caret.X + caret.W - box.X
		box.X = caret.X + caret.W
		assertRectPixelsEqual(t, "placeholder", empty, v.Image(), box)
		v.SetFocused(true)
		v.Compose("ni", 2)
		if bytes.Equal(empty.Pix, v.Image().Pix) || s.selectedComposer().text != "" {
			t.Fatal("preedit hidden or committed early")
		}
		v.Type("你")
		if s.selectedComposer().text != "你" {
			t.Fatal("first character lost")
		}
		v.Key(ui.Cmd, ui.KeyA)
		v.Key(0, ui.KeyBackspace)
		rest()
		v.SetClipboard("Pasted")
		v.Key(ui.Cmd, ui.KeyV)
		if s.selectedComposer().text != "Pasted" {
			t.Fatal("paste lost after idle")
		}
	}
}

func TestEmptyComposerManualFocus(t *testing.T) {
	s := newPanel(t.Context(), testBackend(t))
	s.list = []device{{Pin: "0123456789abcdef", Name: "Phone"}}
	s.prefs.NoAutoFocus = true
	v := ui.NewTester(s.view, 420, 560)
	label := i18n.Text("clipboard.send")
	if v.Focused(label) {
		t.Fatal("composer ignored disabled auto-focus")
	}
	must(t, v.Click(label))
	v.Advance(5 * time.Second)
	must(t, v.Click(label))
	v.Type("A")
	if s.selectedComposer().text != "A" {
		t.Fatal("clicking the idle composer lost keyboard focus")
	}
}

func TestIdleViewDeadlines(t *testing.T) {
	t.Run("recovery hint", func(t *testing.T) {
		s, v := dropPanel(t)
		s.prefs.NoAutoFocus = true
		s.list = s.list[:1]
		s.states[s.list[0].Pin] = presence{offline: true, lost: v.Now().Add(-10 * time.Second), issue: "Network unavailable"}
		v.Frame()
		must(t, v.Click(i18n.Text("device.connection")))
		if !v.HasText(i18n.Text("service.openPhone")) {
			t.Fatal(v.Texts())
		}
		v.Advance(6 * time.Second)
		if !v.HasText("Network unavailable") {
			t.Fatal("recovery hint did not expire", v.Texts())
		}
	})
	t.Run("folder grants", func(t *testing.T) {
		s, v, d := workspacePanel(t)
		pin := s.list[0].Pin
		d.byPin[pin][0].Until = v.Now().Add(3 * time.Second).UnixMilli()
		s.page = pageFolders
		s.pageChanged()
		v.Frame()
		v.Advance(2 * time.Second)
		if len(s.grants[pin].items) != 1 {
			t.Fatal("grant removed early")
		}
		v.Advance(2 * time.Second)
		if len(s.grants[pin].items) != 0 {
			t.Fatal("expired grant retained without input")
		}
	})
	t.Run("grant remaining time", func(t *testing.T) {
		s, v, d := workspacePanel(t)
		p := s.list[0]
		g := d.byPin[p.Pin][0]
		end := v.Now().Add(2*time.Minute + 3*time.Second)
		g.Until = end.UnixMilli()
		s.folders = &folderDialog{phone: p, grant: g, draft: g}
		v.Frame()
		for _, minutes := range []int{2, 1} {
			if !v.HasText(i18n.Text("grant.remaining", end.Local().Format(i18n.Text("date.expiry")), i18n.Text("duration.minutes", minutes))) {
				t.Fatal("stale grant countdown", v.Texts())
			}
			v.Advance(4 * time.Second)
		}
	})
	t.Run("inbox countdown", func(t *testing.T) {
		s, v := dropPanel(t)
		s.prefs.ReducedMotion = true
		s.inbox.queue = []api.InboxNotice{{ID: "batch", Count: 1, Saved: 1}}
		v.Frame()
		v.Advance(3 * time.Second)
		if s.inbox.card == nil || s.inbox.card.left > s.prefs.inboxDuration()-2*time.Second {
			t.Fatal("inbox countdown bar stalled between polls")
		}
		v.Advance(s.prefs.inboxDuration())
		if s.inbox.card != nil {
			t.Fatal("inbox countdown did not expire")
		}
	})
	t.Run("background pairing", func(t *testing.T) {
		s, v := dropPanel(t)
		s.page = pageHistory
		s.pairing = &pairingView{background: true, invite: api.Invite{Until: v.Now().Add(3 * time.Second)}}
		v.Frame()
		v.Advance(4 * time.Second)
		if s.pairing != nil {
			t.Fatal("background pairing did not expire on another page")
		}
	})
}

func TestIdlePollInvalidation(t *testing.T) {
	s, v := dropPanel(t)
	s.focus = make(chan string, 1)
	s.prefs.NoAutoFocus = true
	s.prefs.ReducedMotion = true
	var q queuedAsyncTasks
	s.taskRunner = q.runner
	now := time.Now()
	other, pin := s.list[0].Pin, s.list[1].Pin
	state := func(online bool) api.Snapshot {
		return api.Snapshot{Devices: slices.Clone(s.list), States: map[string]api.Presence{
			pin:   {Online: online, Offline: !online, LANEvent: &api.LANEvent{At: now}, LastTest: &api.Diagnostic{Micros: 123}},
			other: {Online: true},
		}}
	}
	s.applySnapshot(state(false))
	v.Frame()
	v.Advance(500 * time.Millisecond)
	r, ok := v.Find(other[:12])
	if !ok {
		t.Fatal(v.Texts())
	}
	before := cloneRGBA(v.Image())
	deliver := func(offset int, online, wantFrame bool) {
		st := state(online)
		s.fileTask(func(update func(func())) {
			update(func() {
				changed := s.finishPoll(now.Add(time.Duration(offset)*time.Second), 0, st, nil, true)
				if changed != wantFrame {
					t.Fatalf("poll %d requested frame = %v, want %v", offset, changed, wantFrame)
				}
				if changed {
					v.Frame()
				}
			})
		})
	}
	check := func(online bool) {
		t.Helper()
		v.Advance(16 * time.Millisecond)
		if s.states[pin].online != online {
			t.Fatal("out-of-order connection state")
		}
		assertRectPixelsEqual(t, "other phone", before, v.Image(), r)
	}
	deliver(1, false, false)
	check(false)
	q.flushOne()
	if len(s.focus) != 1 || <-s.focus != "" {
		t.Fatal("skipping a frame skipped the LAN check")
	}
	deliver(3, true, true)
	check(false)
	q.flushOne()
	check(true)
	deliver(2, false, false)
	q.flushOne()
	check(true)
	deliver(4, true, false)
	q.flushOne()
	check(true)
	if !s.finishPoll(now.Add(5*time.Second), 0, api.Snapshot{}, errors.New("offline"), false) ||
		!s.finishPoll(now.Add(6*time.Second), 0, state(true), nil, false) {
		t.Fatal("disconnect or restoration was not drawn")
	}
}

func TestIdleHistoryKeepsFrameAndRows(t *testing.T) {
	d := testBackend(t)
	d.rows = []api.Transfer{{ID: "record", Name: "notes.txt", Direction: received, At: time.Now()}}
	s := newPanel(t.Context(), d)
	var q queuedAsyncTasks
	s.page, s.win, s.taskRunner = pageHistory, &mygo.Window{}, q.runner
	builds := 0
	v := ui.NewTester(func(c *ui.Context) {
		builds++
		s.view(c)
	}, windowWidth, windowHeight)
	if !q.flushOne() {
		t.Fatal("missing initial refresh")
	}
	v.Frame()
	v.Advance(time.Second)
	before := cloneRGBA(v.Image())
	start := builds
	v.Advance(10 * time.Second)
	if builds != start {
		t.Fatalf("idle history rebuilt %d times", builds-start)
	}
	first := &s.rows[0]
	s.refreshAt = time.Now().Add(-time.Second)
	s.refreshHistory()
	v.Advance(16 * time.Millisecond)
	if len(q.jobs) != 1 || !bytes.Equal(before.Pix, v.Image().Pix) {
		t.Fatal("missing refresh or changed frame while pending")
	}
	q.flushOne()
	if &s.rows[0] != first || s.loading || !s.refreshAt.After(time.Now()) {
		t.Fatal("unchanged refresh discarded the rendered rows or missed its next deadline")
	}
	v.Frame()
	if !bytes.Equal(before.Pix, v.Image().Pix) {
		t.Fatal("unchanged history flashed")
	}

	v.SetWindowHidden(true)
	s.refreshAt = time.Time{}
	s.refreshHistory()
	if len(q.jobs) != 0 {
		t.Fatal("hidden history continued polling")
	}
	d.rows[0].Name = "edited.txt"
	v.SetWindowHidden(false)
	v.Advance(16 * time.Millisecond)
	if !v.HasText("notes.txt") || !q.flushOne() {
		t.Fatal("showing history lost the old frame or missed the due refresh")
	}
	v.Frame()
	if !v.HasText("edited.txt") || v.HasText("notes.txt") {
		t.Fatal("history failed to publish the change")
	}
	assertRectPixelsEqual(t, "navigation after history refresh", before, v.Image(), ui.Rect{W: sidebarWidth, H: windowHeight})
}

func TestHistoryRefreshInvalidation(t *testing.T) {
	s := navigationPanel(1)
	now := time.Date(2026, 1, 1, 23, 59, 58, 0, time.Local)
	h := s.historyPanel
	h.rows = slices.Clone(s.rows)
	if !s.finishHistoryRefresh(&h, now) || s.finishHistoryRefresh(&h, now.Add(time.Second)) {
		t.Fatal("first load must draw, unchanged refresh must not")
	}
	if !s.finishHistoryRefresh(&h, now.Add(6*time.Second)) {
		t.Fatal("missed the change of day")
	}
	h.rows[0].Missing = true
	if !s.finishHistoryRefresh(&h, now.Add(10*time.Second)) || !s.rows[0].Missing {
		t.Fatal("file availability change did not invalidate the view")
	}
	h.rows = nil
	s.addRecord(transfer{ID: "new arrival", Direction: received})
	if !s.finishHistoryRefresh(&h, now.Add(14*time.Second)) || !s.refreshAt.IsZero() || len(s.rows) != 2 {
		t.Fatal("late refresh discarded a new record or failed to reschedule")
	}
}

func TestIdlePollReceiveProgress(t *testing.T) {
	s := newPanel(t.Context(), testBackend(t))
	poll := func(done int64, wantFrame bool) {
		t.Helper()
		st := api.Snapshot{Receiving: &api.InboxNotice{ID: "batch", Name: "image.jpg", Total: 4096, Done: done}}
		if changed := s.applyPolledSnapshot(st, 0); changed != wantFrame {
			t.Fatalf("received %d bytes: requested frame = %v, want %v", done, changed, wantFrame)
		}
	}
	poll(0, true)
	poll(0, false)
	poll(1024, true)
	s.inbox.meter.sampled = time.Now().Add(-2 * time.Second)
	poll(1024, true)
	if s.inbox.meter.speed <= 0 {
		t.Fatal("missed receive speed")
	}
	s.inbox.meter.sampled = time.Now().Add(-2 * time.Second)
	poll(1024, true)
	if s.inbox.meter.speed != 0 {
		t.Fatal("stalled transfer still shows the old speed")
	}
	poll(1024, false)
	if !s.applyPolledSnapshot(api.Snapshot{}, 0) {
		t.Fatal("receive overlay was not removed")
	}
	st := api.Snapshot{Arrivals: []api.InboxNotice{{ID: "batch", Saved: 1, Finished: time.Now()}}}
	if !s.applyPolledSnapshot(st, 0) || s.applyPolledSnapshot(st, 0) || !s.inbox.unread || len(s.inbox.queue) != 1 {
		t.Fatal("arrival must be shown exactly once")
	}
}

package gui

import (
	"bytes"
	"errors"
	"image"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"flitkin/internal/api"
	"flitkin/internal/i18n"
)

type queuedAsyncTasks struct {
	jobs []func()
}

func (q *queuedAsyncTasks) runner(work func(func(func()))) {
	q.jobs = append(q.jobs, func() {
		work(func(apply func()) { apply() })
	})
}

func (q *queuedAsyncTasks) flushOne() bool {
	if len(q.jobs) == 0 {
		return false
	}
	job := q.jobs[0]
	q.jobs = q.jobs[1:]
	job()
	return true
}

func assertRectPixelsEqual(t *testing.T, label string, before, after *image.RGBA, r ui.Rect) {
	t.Helper()
	x0 := max(0, int(r.X))
	y0 := max(0, int(r.Y))
	x1 := min(before.Bounds().Dx(), int(r.X+r.W))
	y1 := min(before.Bounds().Dy(), int(r.Y+r.H))
	if x1 <= x0 || y1 <= y0 {
		t.Fatalf("%s has empty rect %+v", label, r)
	}
	for y := y0; y < y1; y++ {
		start, end := before.PixOffset(x0, y), before.PixOffset(x1, y)
		if !bytes.Equal(before.Pix[start:end], after.Pix[start:end]) {
			t.Fatalf("%s flashed on row %d (rect %+v)", label, y, r)
		}
	}
}

func cloneRGBA(src *image.RGBA) *image.RGBA {
	cp := *src
	cp.Pix = bytes.Clone(src.Pix)
	return &cp
}

type recordingClipboardService struct {
	*fakeService
	textCalls  []bool
	imageCalls []bool
	routeCalls []string
	failNext   error
}

func (d *recordingClipboardService) SetClipboard(pin string, allow bool) error {
	d.textCalls = append(d.textCalls, allow)
	if d.failNext != nil {
		err := d.failNext
		d.failNext = nil
		return err
	}
	return d.fakeService.SetClipboard(pin, allow)
}

func (d *recordingClipboardService) SetImageClipboard(pin string, allow bool) error {
	d.imageCalls = append(d.imageCalls, allow)
	if d.failNext != nil {
		err := d.failNext
		d.failNext = nil
		return err
	}
	return d.fakeService.SetImageClipboard(pin, allow)
}

func (d *recordingClipboardService) SetRoute(pin, mode string) error {
	d.routeCalls = append(d.routeCalls, mode)
	if d.failNext != nil {
		err := d.failNext
		d.failNext = nil
		return err
	}
	return d.fakeService.SetRoute(pin, mode)
}

func (d *recordingClipboardService) UpdateFolder(string, api.FolderGrant, api.FolderGrant) error {
	return nil
}

func (d *recordingClipboardService) Folders(string) ([]api.FolderGrant, error) {
	return nil, nil
}

func TestClipboardSwitchNoFlickerDuringAsyncIPC(t *testing.T) {
	for _, dark := range []bool{false, true} {
		for _, targetKey := range []string{"clipboard.allowPhone", "clipboard.allowImage"} {
			name := "light/" + targetKey
			if dark {
				name = "dark/" + targetKey
			}
			t.Run(name, func(t *testing.T) {
				s, v := dropPanel(t)
				base := s.d.(*fakeService)
				base.list = append([]device{}, s.list...)
				svc := &recordingClipboardService{fakeService: base}
				s.d = svc
				s.appearance.mode = mygo.ThemeLight
				if dark {
					s.appearance.mode = mygo.ThemeDark
				}
				v.SetDark(dark)
				must(t, v.Click(i18n.Text("device.connection")))
				v.Advance(400 * time.Millisecond)

				var q queuedAsyncTasks
				s.taskRunner = q.runner

				beforeGen := s.deviceGen.Load()
				staleSnap := api.Snapshot{Devices: append([]device{}, s.list...)}

				siblingKey := "clipboard.allowImage"
				if targetKey == "clipboard.allowImage" {
					siblingKey = "clipboard.allowPhone"
				}
				siblingLabel := i18n.Text(siblingKey)
				trustLabelText := i18n.Text("trust.makeTemporary")

				sibling, ok := v.Access(siblingLabel)
				if !ok {
					t.Fatalf("missing sibling switch %q", siblingLabel)
				}
				trustBtn, ok := v.AccessByRole(ui.RoleButton, trustLabelText)
				if !ok {
					t.Fatalf("missing trust button %q", trustLabelText)
				}
				routeBounds := make(map[string]ui.Rect)
				for _, opt := range routeOptions() {
					r, ok := v.AccessByRole(ui.RoleRadio, opt.label)
					if !ok {
						t.Fatalf("missing route radio %q", opt.label)
					}
					routeBounds[opt.label] = r.Bounds
				}

				before := cloneRGBA(v.Image())
				must(t, v.Click(i18n.Text(targetKey)))

				if len(q.jobs) != 1 {
					t.Fatalf("expected 1 in-flight IPC job, got %d", len(q.jobs))
				}
				checkOptimistic := func() {
					t.Helper()
					if targetKey == "clipboard.allowPhone" {
						if !s.routePhone.Clipboard || !s.list[0].Clipboard {
							t.Fatalf("text clipboard did not apply optimistically: %+v", *s.routePhone)
						}
					} else if !s.routePhone.ImageClipboard || !s.list[0].ImageClipboard {
						t.Fatalf("image clipboard did not apply optimistically: %+v", *s.routePhone)
					}
				}
				checkUnrelatedUnchanged := func() {
					t.Helper()
					after := v.Image()
					if v.HasText(i18n.Text("route.locked")) {
						t.Fatal("unexpected route.locked banner while toggling clipboard")
					}
					if a, ok := v.Access(siblingLabel); !ok || a.Disabled {
						t.Fatalf("sibling switch disabled during clipboard toggle: %+v", a)
					}
					if a, ok := v.AccessByRole(ui.RoleButton, trustLabelText); !ok || a.Disabled {
						t.Fatalf("trust button disabled during clipboard toggle: %+v", a)
					}
					assertRectPixelsEqual(t, siblingLabel, before, after, sibling.Bounds)
					assertRectPixelsEqual(t, trustLabelText, before, after, trustBtn.Bounds)
					for label, bounds := range routeBounds {
						if r, ok := v.AccessByRole(ui.RoleRadio, label); !ok || r.Disabled {
							t.Fatalf("route option %q disabled during clipboard toggle: %+v", label, r)
						}
						assertRectPixelsEqual(t, label, before, after, bounds)
					}
				}

				checkOptimistic()
				checkUnrelatedUnchanged()
				v.Advance(16 * time.Millisecond)
				checkOptimistic()
				checkUnrelatedUnchanged()
				v.Advance(160 * time.Millisecond)
				checkOptimistic()
				checkUnrelatedUnchanged()

				s.applySnapshot(staleSnap)
				v.Frame()
				checkOptimistic()
				checkUnrelatedUnchanged()

				if !q.flushOne() {
					t.Fatal("missing queued job")
				}
				v.Frame()
				checkOptimistic()
				checkUnrelatedUnchanged()

				s.applyPolledSnapshot(staleSnap, beforeGen)
				v.Frame()
				checkOptimistic()
				checkUnrelatedUnchanged()
			})
		}
	}
}

func TestClipboardSwitchCoalescingAndRollback(t *testing.T) {
	s, v := dropPanel(t)
	base := s.d.(*fakeService)
	base.list = append([]device{}, s.list...)
	svc := &recordingClipboardService{fakeService: base}
	s.d = svc
	must(t, v.Click(i18n.Text("device.connection")))
	v.Advance(300 * time.Millisecond)

	var q queuedAsyncTasks
	s.taskRunner = q.runner

	must(t, v.Click(i18n.Text("clipboard.allowPhone")))
	must(t, v.Click(i18n.Text("clipboard.allowImage")))
	if len(q.jobs) != 2 || !s.routePhone.Clipboard || !s.routePhone.ImageClipboard {
		t.Fatalf("expected both switches optimistic and queued independently: jobs=%d device=%+v", len(q.jobs), *s.routePhone)
	}
	must(t, v.Click(i18n.Text("clipboard.allowPhone")))
	must(t, v.Click(i18n.Text("clipboard.allowPhone")))
	if len(q.jobs) != 2 || !s.routePhone.Clipboard {
		t.Fatalf("expected coalesced pending write, jobs=%d clipboard=%v", len(q.jobs), s.routePhone.Clipboard)
	}
	for q.flushOne() {
		v.Frame()
	}
	if len(svc.textCalls) != 2 || !svc.textCalls[0] || !svc.textCalls[1] {
		t.Fatalf("unexpected text calls: %v", svc.textCalls)
	}
	if len(svc.imageCalls) != 1 || !svc.imageCalls[0] {
		t.Fatalf("unexpected image calls: %v", svc.imageCalls)
	}
	if !s.routePhone.Clipboard || !s.routePhone.ImageClipboard || !s.list[0].Clipboard || !s.list[0].ImageClipboard {
		t.Fatalf("final state mismatch: route=%+v list=%+v", *s.routePhone, s.list[0])
	}

	svc.failNext = errors.New("ipc failed")
	must(t, v.Click(i18n.Text("clipboard.allowPhone")))
	if s.routePhone.Clipboard || s.list[0].Clipboard {
		t.Fatal("expected optimistic false before IPC completes")
	}
	if !q.flushOne() {
		t.Fatal("missing failed write job")
	}
	v.Frame()
	if !s.list[0].Clipboard || s.routePhone == nil || !s.routePhone.Clipboard || !v.HasText(i18n.Text("clipboard.saveFailed")) {
		t.Fatalf("failed toggle did not roll back cleanly: list=%+v route=%v msg=%q", s.list[0], s.routePhone, s.routeFailure)
	}
}

func TestRoutePreferenceNoFlickerDuringAsyncIPC(t *testing.T) {
	s, v := dropPanel(t)
	base := s.d.(*fakeService)
	base.list = append([]device{}, s.list...)
	svc := &recordingClipboardService{fakeService: base}
	s.d = svc
	must(t, v.Click(i18n.Text("device.connection")))
	v.Advance(400 * time.Millisecond)

	var q queuedAsyncTasks
	s.taskRunner = q.runner

	textLabel := i18n.Text("clipboard.allowPhone")
	imageLabel := i18n.Text("clipboard.allowImage")
	trustLabelText := i18n.Text("trust.makeTemporary")
	textSw, ok := v.Access(textLabel)
	if !ok {
		t.Fatal("missing text switch")
	}
	imageSw, ok := v.Access(imageLabel)
	if !ok {
		t.Fatal("missing image switch")
	}
	trustBtn, ok := v.AccessByRole(ui.RoleButton, trustLabelText)
	if !ok {
		t.Fatal("missing trust button")
	}

	before := cloneRGBA(v.Image())
	staleSnap := api.Snapshot{Devices: append([]device{}, s.list...)}
	beforeGen := s.deviceGen.Load()

	check := func(policy string) {
		t.Helper()
		if s.routePhone == nil || s.routePhone.Policy != policy || len(s.list) == 0 || s.list[0].Policy != policy || v.HasText(i18n.Text("route.locked")) {
			t.Fatalf("expected unlocked policy %q, route=%+v list=%+v", policy, s.routePhone, s.list)
		}
		for _, opt := range routeOptions() {
			r, ok := v.AccessByRole(ui.RoleRadio, opt.label)
			if !ok || r.Disabled || r.Checked != (opt.mode == policy) {
				t.Fatalf("wrong route radio for %q: %+v", policy, r)
			}
		}
		for _, label := range []string{textLabel, imageLabel, trustLabelText} {
			if a, ok := v.Access(label); !ok || a.Disabled {
				t.Fatalf("route write blocked %q: %+v", label, a)
			}
		}
		after := v.Image()
		assertRectPixelsEqual(t, textLabel, before, after, textSw.Bounds)
		assertRectPixelsEqual(t, imageLabel, before, after, imageSw.Bounds)
		assertRectPixelsEqual(t, trustLabelText, before, after, trustBtn.Bounds)
	}
	pending := func(policy string) {
		t.Helper()
		if len(q.jobs) != 1 {
			t.Fatalf("expected one serialized route write, got %d", len(q.jobs))
		}
		check(policy)
		v.Advance(16 * time.Millisecond)
		v.Frame()
		check(policy)
		s.applySnapshot(staleSnap)
		v.Frame()
		check(policy)
	}
	must(t, v.Click(i18n.Text("route.auto")))
	pending("auto")
	must(t, v.Click(i18n.Text("route.lanOnly")))
	check("")
	must(t, v.Click(i18n.Text("route.tailOnly")))
	pending("tail")
	q.flushOne()
	v.Frame()
	pending("tail")
	q.flushOne()
	v.Frame()
	check("tail")
	s.applyPolledSnapshot(staleSnap, beforeGen)
	v.Frame()
	check("tail")
	if len(q.jobs) != 0 || !slices.Equal(svc.routeCalls, []string{"auto", "tail"}) || svc.list[0].Policy != "tail" {
		t.Fatal("route writes not coalesced", svc.routeCalls, svc.list)
	}

	failure := i18n.Text("route.failed")
	svc.failNext = errors.New(failure)
	must(t, v.Click(i18n.Text("route.auto")))
	pending("auto")
	q.flushOne()
	s.applyPolledSnapshot(staleSnap, beforeGen)
	v.Frame()
	if s.routePhone == nil || s.routePhone.Policy != "tail" || !v.HasText(failure) || s.list[0].Policy != "tail" || svc.list[0].Policy != "tail" {
		t.Fatalf("failed route write lost last confirmation: list=%+v msg=%q", s.list, s.routeFailure)
	}
	must(t, v.Click(i18n.Text("nav.backDevices")))
	v.Advance(400 * time.Millisecond)
	must(t, v.Click(i18n.Text("device.connection")))
	v.Advance(400 * time.Millisecond)
	check("tail")
}

func TestHistoryCopyButtonNoDimFlickerWhileReading(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "note.txt")
	must(t, os.WriteFile(path, []byte("hello"), 0600))
	row := transfer{ID: "1", Name: "note.txt", Path: path, Direction: received, Status: confirmed, Peer: "Phone", Size: 5, At: time.Now()}
	s := panel{
		page:      pageHistory,
		rows:      []transfer{row},
		writeText: func(string) error { return nil },
	}
	v := ui.NewTester(s.view, 920, 560)
	v.Advance(300 * time.Millisecond)

	var q queuedAsyncTasks
	s.taskRunner = q.runner

	label := i18n.Text("action.named", i18n.Text("copy.kind", i18n.Text(row.copyKind())), row.Name)
	btn, ok := v.AccessByRole(ui.RoleButton, label)
	if !ok {
		t.Fatalf("missing copy button %q", label)
	}
	sibling, ok := v.Find(i18n.Text("action.named", revealLabel(), row.Name))
	if !ok {
		t.Fatal("missing reveal button")
	}
	park := func() { v.Move(btn.Bounds.X-20, btn.Bounds.Y+10) }
	park()
	v.Advance(400 * time.Millisecond)
	before := cloneRGBA(v.Image())
	must(t, v.Click(label))
	if len(q.jobs) != 1 {
		t.Fatalf("expected 1 async copy job, got %d", len(q.jobs))
	}
	if a, ok := v.AccessByRole(ui.RoleButton, label); !ok || !a.Disabled {
		t.Fatalf("expected copy button inert while reading: %+v", a)
	}
	park()
	pending := s.copyStatus
	s.applySnapshot(api.Snapshot{})
	v.Advance(16 * time.Millisecond)
	assertRectPixelsEqual(t, label, before, v.Image(), btn.Bounds)
	assertRectPixelsEqual(t, "reveal", before, v.Image(), sibling)
	if s.copyStatus != pending || !pending.until.IsZero() {
		t.Fatal("snapshot dropped pending copy")
	}
	q.flushOne()
	s.applySnapshot(api.Snapshot{})
	v.Frame()
	if s.copyStatus != pending || pending.until.IsZero() || pending.failure != "" {
		t.Fatal("missing success feedback")
	}
	assertRectPixelsEqual(t, "reveal", before, v.Image(), sibling)
	s.writeText = func(string) error { return os.ErrPermission }
	must(t, v.Click(label))
	park()
	v.Advance(16 * time.Millisecond)
	assertRectPixelsEqual(t, "reveal", before, v.Image(), sibling)
	q.flushOne()
	s.applySnapshot(api.Snapshot{})
	v.Frame()
	if a, ok := v.AccessByRole(ui.RoleButton, label); !ok || a.Disabled || a.Description != i18n.Text("copy.clipboard") {
		t.Fatalf("failed copy not retryable: %+v", a)
	}
	assertRectPixelsEqual(t, "reveal", before, v.Image(), sibling)
}

func TestFolderGrantPauseNoDimFlickerWhileSaving(t *testing.T) {
	previous := i18n.Language()
	defer i18n.SetLanguage(previous)
	for _, locale := range []i18n.Locale{i18n.Chinese, i18n.English} {
		i18n.SetLanguage(locale)
		t.Run(string(locale), testFolderGrantPause)
	}
}

func testFolderGrantPause(t *testing.T) {
	s, v := dropPanel(t)
	s.list = s.list[:1]
	s.list[0].Policy = "auto"
	pin := s.list[0].Pin
	grant := api.FolderGrant{ID: "g1", Name: "Docs", Path: "/example/docs", Tail: true}
	svc := &folderService{fakeService: s.d.(*fakeService), target: pin, grants: []api.FolderGrant{grant}}
	s.d, s.page = svc, pageFolders
	s.grants = map[string]*grantList{pin: {items: []api.FolderGrant{grant}}}
	s.prefs.ReducedMotion = i18n.Language() == i18n.English
	v.SetDark(s.prefs.ReducedMotion)
	v.SetSize(420, 800)
	v.Frame()

	var staleGrants func()
	s.taskRunner = func(work func(func(func()))) {
		work(func(apply func()) { staleGrants = apply })
	}
	s.loadGrants(s.list)
	svc.grants = slices.Clone(svc.grants)
	staleSnap := api.Snapshot{Devices: slices.Clone(s.list)}
	beforeGen := s.deviceGen.Load()
	var q queuedAsyncTasks
	s.taskRunner = q.runner
	must(t, v.Click(i18n.Text("action.manage")))
	v.Advance(400 * time.Millisecond)
	dialog := s.folders
	checkShort := func(message string) {
		t.Helper()
		v.SetSize(420, 560)
		r, ok := v.Find(message)
		cancel, found := v.AccessByRole(ui.RoleButton, i18n.Text("action.cancel"))
		if !ok || !found || r.Y < 0 || r.H <= 0 || r.Y+r.H > cancel.Bounds.Y || r.X+r.W > 420 || cancel.Bounds.Y+cancel.Bounds.H > 560 {
			t.Fatalf("grant feedback clipped in short window: message=%+v cancel=%+v", r, cancel)
		}
		v.SetSize(420, 800)
		v.Advance(400 * time.Millisecond)
	}
	hint := i18n.Text("grant.pauseHint")
	checkShort(hint)
	siblings := map[string]ui.Rect{}
	for _, key := range []string{"grant.allowTail", "grant.revoke", "action.cancel"} {
		label := i18n.Text(key)
		a, ok := v.Access(label)
		if !ok || a.Disabled || a.Offscreen {
			t.Fatalf("missing grant control %q: %+v", label, a)
		}
		siblings[label] = a.Bounds
	}
	before := cloneRGBA(v.Image())
	check := func(busy bool, message string) {
		t.Helper()
		if s.folders != dialog || dialog.busy != busy || dialog.grant != grant || dialog.draft != grant || !v.HasText(message) {
			t.Fatalf("pause changed the grant or lost feedback: busy=%t dialog=%+v", busy, s.folders)
		}
		after := v.Image()
		for label, bounds := range siblings {
			if a, ok := v.Access(label); !ok || a.Disabled != busy {
				t.Fatalf("grant control %q busy=%t: %+v", label, busy, a)
			}
			assertRectPixelsEqual(t, label, before, after, bounds)
		}
	}
	pause := func(message string) {
		t.Helper()
		label := i18n.Text("grant.pause")
		must(t, v.Click(label))
		check(true, message)
		b, ok := v.AccessByRole(ui.RoleButton, label)
		if !ok || !b.Disabled {
			t.Fatal("pause button accepts duplicate clicks")
		}
		v.ClickAt(b.Bounds.X+8, b.Bounds.Y+8)
		v.Advance(16 * time.Millisecond)
		v.Frame()
		check(true, message)
		s.applySnapshot(staleSnap)
		v.Frame()
		check(true, message)
		if len(q.jobs) != 1 || !q.flushOne() {
			t.Fatal("expected one pause request")
		}
		v.Frame()
	}

	svc.target = "other"
	pause(hint)
	failure := dialog.failure
	if failure == "" || svc.grants[0] != grant {
		t.Fatal("failed pause did not preserve the grant and report an error")
	}
	check(false, failure)
	s.applyPolledSnapshot(staleSnap, beforeGen)
	v.Frame()
	check(false, failure)
	checkShort(failure)
	svc.target = pin
	pause(failure)
	v.Advance(16 * time.Millisecond)
	v.Frame()
	if s.folders != nil || !svc.grants[0].Frozen || len(q.jobs) != 1 || len(s.grants[pin].items) != 1 || !v.HasText(grant.Name) {
		t.Fatal("successful pause lost the list during refresh", v.Texts())
	}
	q.flushOne()
	v.Frame()
	staleGrants()
	s.applyPolledSnapshot(staleSnap, beforeGen)
	v.Frame()
	if !slices.Equal(s.grants[pin].items, svc.grants) || !v.HasText(i18n.Text("grant.paused")) {
		t.Fatal("late refresh undid the confirmed pause", v.Texts())
	}
}

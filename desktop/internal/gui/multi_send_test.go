package gui

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"flitkin/internal/api"
	fileops "flitkin/internal/files"
	"flitkin/internal/i18n"
)

type multiService struct {
	api.Service
	pins     []string
	batches  [][]api.File
	stops    []string
	submit   error
	onSubmit func()
	read     func(string, int) (api.Job, error)
}

func (d *multiService) Submit(pin string, files []api.File, wait bool) (string, error) {
	d.pins = append(d.pins, pin)
	d.batches = append(d.batches, slices.Clone(files))
	if d.onSubmit != nil {
		d.onSubmit()
	}
	return fmt.Sprintf("job-%d", len(d.pins)), d.submit
}

func (d *multiService) Job(id string, offset int) (api.Job, error) {
	if d.read != nil {
		return d.read(id, offset)
	}
	i := len(d.pins) - 1
	job := api.Job{ID: id, Kind: api.Send, Target: device{Pin: d.pins[i]}, Done: true, Count: len(d.batches[i])}
	for j, f := range d.batches[i][offset:] {
		job.Results = append(job.Results, api.Transfer{ID: fmt.Sprintf("%s-%d", id, j+offset), Pin: d.pins[i], Path: f.Path,
			Name: filepath.Base(f.Path), Temporary: f.Temporary, Direction: sent, Status: confirmed})
	}
	return job, nil
}

func (d *multiService) Cancel(id string) error {
	d.stops = append(d.stops, id)
	return nil
}

func TestMultiSendDraftFlow(t *testing.T) {
	defer i18n.SetLanguage(i18n.Language())
	for _, lang := range []i18n.Locale{i18n.Chinese, i18n.English} {
		t.Run(string(lang), func(t *testing.T) {
			i18n.SetLanguage(lang)
			s, v := dropPanel(t)
			width, height := 420, 560
			if lang == i18n.Chinese {
				width, height = windowWidth, windowHeight
			}
			s.prefs.ReducedMotion = lang == i18n.English
			v.SetDark(s.prefs.ReducedMotion)
			v.SetSize(width, height)
			p, q := s.list[0], s.list[1]
			p.Name, q.Name = "Studio", "Studio"
			offline := device{Name: "Personal", Pin: strings.Repeat("c", 64)}
			snap := api.Snapshot{Devices: []device{p, q, offline}, States: map[string]api.Presence{
				p.Pin: {Online: true}, q.Pin: {Online: true}, offline.Pin: {Offline: true},
			}}
			s.applySnapshot(snap)
			files := testShareFiles(t, "first.txt", "last.txt", "private.txt")
			s.stageDrop([]string{files[2].path}, 1, false)
			s.selectedComposer().text = "private message"
			s.stageDrop([]string{files[0].path, files[1].path}, 0, false)
			original, other := slices.Clone(s.staged(p.Pin)), slices.Clone(s.staged(q.Pin))
			d := &multiService{Service: s.d}
			var tasks queuedAsyncTasks
			s.d, s.taskRunner = d, tasks.runner
			v.Frame()
			v.Advance(time.Second)
			button := func(label string, disabled bool) ui.Rect {
				t.Helper()
				b, ok := v.AccessByRole(ui.RoleButton, label)
				r := b.Bounds
				if !ok || b.Offscreen || b.Disabled != disabled || r.W < 24 || r.H < 24 || r.X < 0 || r.Y < 0 || r.X+r.W > float32(width) || r.Y+r.H > float32(height) {
					t.Fatalf("unreachable button %q: %+v %v", label, b, v.Texts())
				}
				return r
			}
			open := button(i18n.Text("multi.open"), false)
			if move, ok := v.Find(i18n.Text("queue.move")); !ok || open.X+open.W > move.X {
				t.Fatal("multi action overlaps move", open, move)
			}
			must(t, v.Click(i18n.Text("multi.open")))
			v.Advance(time.Second)
			button(i18n.Text("multi.send", 0), true)
			checkbox := func(peer device, checked, disabled bool) ui.Rect {
				t.Helper()
				label := i18n.Text("action.selectName", i18n.Text("format.deviceID", peer.Name, peer.Pin))
				box, ok := v.AccessByRole(ui.RoleCheckBox, label)
				if !ok || box.Checked != checked || box.Disabled != disabled || box.Offscreen || !v.HasText(i18n.Text("format.peerFingerprint", peer.Pin)) {
					t.Fatalf("lost recipient or ID: %+v %v", box, v.Texts())
				}
				return box.Bounds
			}
			offBounds := checkbox(offline, false, true)
			before := cloneRGBA(v.Image())
			checkSibling := func() {
				t.Helper()
				if checkbox(offline, false, true) != offBounds {
					t.Fatal("unselected device moved")
				}
				assertRectPixelsEqual(t, "unselected recipient", before, v.Image(), offBounds)
			}
			for i, peer := range []device{q, p} {
				r := checkbox(peer, false, false)
				v.ClickAt(r.X+10, r.Y+10)
				checkbox(peer, true, false)
				button(i18n.Text("multi.send", i+1), false)
				v.Advance(16 * time.Millisecond)
				checkSibling()
			}
			if len(tasks.jobs) != 0 || len(d.pins) != 0 {
				t.Fatal("selecting submitted a job")
			}
			gen := s.deviceGen.Load()
			snap.Devices = []device{q, p, offline}
			s.applyPolledSnapshot(snap, gen)
			v.Frame()
			send := button(i18n.Text("multi.send", 2), false)
			must(t, v.Click(i18n.Text("multi.send", 2)))
			checkSibling()
			v.Advance(16 * time.Millisecond)
			if button(i18n.Text("multi.send", 2), true) != send || v.HasText(i18n.Text("multi.stop")) {
				t.Fatal("a short submission moved the controls", v.Texts())
			}
			v.ClickAt(send.X+5, send.Y+5)
			if len(tasks.jobs) != 1 || s.multi.active.to.peer != p || v.HasText(i18n.Text("progress.preparing")) {
				t.Fatal("repeated, flashed or misdirected launch", v.Texts())
			}
			checkSibling()
			tasks.flushOne()
			started := time.Now()
			snap.Running = "job-1"
			s.applyPolledSnapshot(snap, gen)
			v.Advance(150 * time.Millisecond)
			button(i18n.Text("multi.skip"), false)
			if s.sending != nil || len(tasks.jobs) != 1 {
				t.Fatal("snapshot attached a second observer")
			}
			reads := 0
			d.read = func(id string, offset int) (api.Job, error) {
				reads++
				if id != "job-1" || offset != reads-1 {
					t.Fatalf("unexpected job %q at %d", id, offset)
				}
				job := api.Job{ID: id, Count: 2, Target: p, Kind: api.Send}
				if reads == 1 {
					job.Results = []api.Transfer{{ID: "first", Pin: p.Pin, Path: files[0].path, Status: confirmed}}
					job.Index, job.Started, job.Sent, job.Total = 1, true, 4, 10
					return job, nil
				}
				v.Frame()
				v.Advance(16 * time.Millisecond)
				checkSibling()
				if !v.HasText(i18n.Text("queue.partial", 1, 2, "40%")) {
					t.Fatal("missing per-device progress", v.Texts())
				}
				job.Results = []api.Transfer{{ID: "last", Pin: p.Pin, Path: files[1].path, Status: uncertain}}
				job.Done, job.ErrorCode, job.Error = true, "RECEIPT_UNCERTAIN", "lost receipt"
				return job, nil
			}
			tasks.flushOne()
			d.read = nil
			for tasks.flushOne() {
				v.Frame()
				v.Advance(16 * time.Millisecond)
				checkSibling()
			}
			s.applyPolledSnapshot(snap, gen)
			v.Frame()
			if !slices.Equal(d.pins, []string{p.Pin, q.Pin}) || !slices.Equal(d.batches[0], d.batches[1]) || len(tasks.jobs) != 0 || len(s.rows) != 4 ||
				!v.HasText(i18n.Text("queue.partial", 1, 2, i18n.Text("status.unconfirmed"))) || !v.HasText(i18n.Text("queue.partial", 2, 2, i18n.Text("status.delivered"))) {
				t.Fatal("lost per-device outcomes or replayed a job", d.pins, v.Texts())
			}
			must(t, os.Remove(files[0].path))
			retry := i18n.Text("multi.retry", 1)
			button(retry, false)
			must(t, v.Click(retry))
			if s.prompt == nil || !v.HasText(i18n.Text("queue.check", p.Name, p.Pin)) || !v.HasText("last.txt") || len(tasks.jobs) != 0 {
				t.Fatal("missing uncertain receipt warning", v.Texts())
			}
			must(t, v.Click(i18n.Text("action.cancel")))
			// A dismissed button may leave the pointer over a recipient tooltip.
			v.Move(0, 0)
			v.Advance(time.Second)
			checkSibling()
			must(t, v.Click(retry))
			must(t, v.Click(i18n.Text("queue.continue")))
			v.Move(0, 0)
			for tasks.flushOne() {
				v.Frame()
			}
			v.Advance(time.Second)
			checkSibling()
			if !slices.Equal(d.pins, []string{p.Pin, q.Pin, p.Pin}) || !slices.Equal(d.batches[2], []api.File{{Path: files[1].path}}) || v.HasText(retry) {
				t.Fatal("retry included a confirmed file or another peer", d.pins, d.batches, v.Texts())
			}
			must(t, v.Click(i18n.Text("action.done")))
			s.finishPoll(started, gen, snap, nil, false)
			if s.multi != nil || s.sending != nil || len(tasks.jobs) != 0 || !slices.Equal(s.staged(p.Pin), original) || !slices.Equal(s.staged(q.Pin), other) || s.composer(q.Pin).text != "private message" {
				t.Fatal("multi-send mutated a device draft")
			}
		})
	}
}

func TestMultiSendZipOwnership(t *testing.T) {
	s, _ := dropPanel(t)
	p, q := s.list[0], s.list[1]
	dir := sampleFolder(t)
	s.stageDrop([]string{dir}, 1, false)
	s.stageDrop([]string{dir}, 0, false)
	zip, other := s.staged(p.Pin)[0].Path, s.staged(q.Pin)[0].Path
	var tasks queuedAsyncTasks
	d := &multiService{Service: s.d}
	s.d, s.taskRunner = d, tasks.runner
	s.openMulti(s.selectedDraft())
	m := s.multi
	m.recipients[0].checked, m.recipients[1].checked = true, true
	s.startMulti(m)
	tasks.flushOne()
	s.applySnapshot(api.Snapshot{Devices: []device{q}, States: map[string]api.Presence{q.Pin: {Online: true}}})
	for tasks.flushOne() {
		if !fileops.Regular(zip) || !fileops.Regular(other) {
			t.Fatal("unpair or receipt retired a live archive")
		}
	}
	if !slices.Equal(d.pins, []string{p.Pin, q.Pin}) || !slices.Equal(d.batches[0], []api.File{{Path: zip, Temporary: true}}) || !slices.Equal(d.batches[0], d.batches[1]) {
		t.Fatal("ZIP not borrowed from the original draft", d.pins, d.batches)
	}
	s.closeMulti()
	for tasks.flushOne() {
	}
	if fileops.Regular(zip) || !fileops.Regular(other) || len(s.staged(p.Pin)) != 0 || s.staged(q.Pin)[0].Path != other {
		t.Fatal("draft cleanup crossed device ownership")
	}
}

func TestMultiSendSkipAndStop(t *testing.T) {
	for _, phase := range []string{"skip before submit", "skip during submit", "skip running", "stop all"} {
		t.Run(phase, func(t *testing.T) {
			s, v := dropPanel(t)
			p, q := s.list[0], s.list[1]
			files := testShareFiles(t, "one.txt", "two.txt")
			s.stageDrop([]string{files[0].path, files[1].path}, 0, false)
			s.openMulti(s.selectedDraft())
			m := s.multi
			m.recipients[0].checked, m.recipients[1].checked = true, true
			var tasks queuedAsyncTasks
			d := &multiService{Service: s.d}
			s.d, s.taskRunner = d, tasks.runner
			v.Frame()
			v.Advance(time.Second)
			must(t, v.Click(i18n.Text("multi.send", 2)))
			v.Advance(150 * time.Millisecond)
			v.Key(0, ui.KeyEscape)
			v.Frame()
			if s.multi != m || !v.HasText(i18n.Text("multi.skip")) {
				t.Fatal("lost control of an active send", v.Texts())
			}
			skip := func() { must(t, v.Click(i18n.Text("multi.skip"))) }
			switch phase {
			case "skip before submit":
				skip()
			case "skip during submit":
				d.onSubmit = func() { d.onSubmit = nil; skip() }
			default:
				tasks.flushOne()
				watch := tasks.jobs[0]
				tasks.jobs = nil
				if phase == "stop all" {
					must(t, v.Click(i18n.Text("multi.stop")))
				} else {
					skip()
				}
				skip()
				tasks.flushOne()
				if len(d.pins) != 1 || len(tasks.jobs) != 0 || !slices.Equal(d.stops, []string{"job-1"}) {
					t.Fatal("advanced before a terminal result or duplicated cancel", d.pins, d.stops)
				}
				tasks.jobs = append(tasks.jobs, watch)
			}
			d.read = func(id string, offset int) (api.Job, error) {
				if d.pins[len(d.pins)-1] == q.Pin {
					d.read = nil
					return d.Job(id, offset)
				}
				if !slices.Equal(d.stops, []string{"job-1"}) {
					t.Fatal("lost cancellation for an in-flight submission", d.stops)
				}
				return api.Job{ID: id, Done: true, Target: p, Count: 2, Error: "stopped", ErrorCode: "CANCELLED", Results: []api.Transfer{{Status: confirmed, Path: files[0].path}, {Status: stopped}}}, nil
			}
			for tasks.flushOne() {
				v.Frame()
			}
			want, delivered := []string{p.Pin, q.Pin}, 1
			switch phase {
			case "skip before submit":
				want, delivered = []string{q.Pin}, 0
			case "stop all":
				want = []string{p.Pin}
			}
			if !slices.Equal(d.pins, want) || m.recipients[0].confirmed != delivered || m.active != nil || len(s.staged(p.Pin)) != 2 {
				t.Fatal("skip or stop sent the wrong items", d.pins, v.Texts())
			}
		})
	}
}

func TestMultiSendRechecksSelection(t *testing.T) {
	for _, change := range []string{"file", "peer", "offline", "draft", "expired"} {
		t.Run(change, func(t *testing.T) {
			s, _ := dropPanel(t)
			p, q := s.list[0], s.list[1]
			file := testShareFiles(t, "attachment.txt")[0].path
			s.stageDrop([]string{file}, 0, false)
			s.openMulti(s.selectedDraft())
			m := s.multi
			m.recipients[0].checked, m.recipients[1].checked = true, true
			var tasks queuedAsyncTasks
			d := &multiService{Service: s.d}
			s.d, s.taskRunner = d, tasks.runner
			s.startMulti(m)
			for m.active.to.peer.Pin == p.Pin {
				if !tasks.flushOne() {
					t.Fatal("first device stalled")
				}
			}
			snap := api.Snapshot{Devices: []device{p, q}, States: map[string]api.Presence{p.Pin: {Online: true}, q.Pin: {Online: true}}}
			switch change {
			case "file":
				must(t, os.WriteFile(file, []byte("different version"), 0600))
			case "peer":
				snap.Devices[1].Pin = strings.Repeat("c", 64)
				snap.States[snap.Devices[1].Pin] = api.Presence{Online: true}
			case "offline":
				snap.States[q.Pin] = api.Presence{Offline: true}
			case "draft":
				m.owner.files[0].Path = testShareFiles(t, "replacement.txt")[0].path
			case "expired":
				snap.Devices[1].Expires = time.Now().Add(-time.Second).UnixMilli()
			}
			s.applySnapshot(snap)
			for tasks.flushOne() {
			}
			s.applySnapshot(api.Snapshot{Devices: []device{p, q}, States: map[string]api.Presence{p.Pin: {Online: true}, q.Pin: {Online: true}}})
			if !slices.Equal(d.pins, []string{p.Pin}) || len(tasks.jobs) != 0 || m.active != nil || !m.recipients[1].result.failed {
				t.Fatal("changed recipient or file was sent or replayed", d.pins)
			}
		})
	}
}

func TestMultiSendUnknownDelivery(t *testing.T) {
	for _, cause := range []string{"submission", "lost job", "missing", "wrong target", "wrong file", "refused"} {
		t.Run(cause, func(t *testing.T) {
			s, v := dropPanel(t)
			files := testShareFiles(t, "first.txt", "second.txt")
			s.stageDrop([]string{files[0].path, files[1].path}, 0, false)
			s.selectedDraft().files[0].Unconfirmed = true
			v.Frame()
			if open, ok := v.AccessByRole(ui.RoleButton, i18n.Text("multi.open")); !ok || !open.Disabled {
				t.Fatal("multi-send bypasses the existing receipt warning")
			}
			s.selectedDraft().files[0].Unconfirmed = false
			s.openMulti(s.selectedDraft())
			m := s.multi
			r := &m.recipients[1]
			r.checked = true
			d := &multiService{Service: s.d}
			s.d = d
			switch cause {
			case "submission":
				d.submit = api.Fail("SUBMISSION_UNKNOWN", "unknown")
			case "refused":
				d.submit = api.Fail("TRANSFER_BUSY", "busy")
			default:
				d.read = func(id string, offset int) (api.Job, error) {
					job := api.Job{ID: id, Target: r.peer, Done: true, Count: 2, Results: []api.Transfer{{Status: confirmed, Path: files[0].path}}}
					switch cause {
					case "lost job":
						return api.Job{}, api.Fail("JOB_NOT_FOUND", "lost")
					case "wrong target":
						job.Target = s.list[0]
					case "wrong file":
						job.Results[0].Path = files[1].path
					}
					return job, nil
				}
			}
			s.startMulti(m)
			if !slices.Equal(d.pins, []string{r.peer.Pin}) || !r.result.failed || cause != "missing" && len(s.rows) != 0 {
				t.Fatal("unselected recipient or false confirmation", d.pins)
			}
			if cause == "refused" {
				if r.uncertain != 0 {
					t.Fatal("definite refusal marked uncertain")
				}
				return
			}
			want := 2
			if cause == "missing" {
				want = 1
			}
			s.retryMulti(m, 1)
			if r.uncertain != want || s.prompt == nil || len(d.pins) != 1 {
				t.Fatal("unknown outcome not protected by a prompt", r.uncertain, d.pins)
			}
			d.submit = api.Fail("TRANSFER_BUSY", "busy")
			s.prompt.confirm()
			s.prompt = nil
			s.retryMulti(m, 1)
			if s.prompt == nil || len(d.pins) != 2 || len(d.batches[1]) != want || r.uncertain != want {
				t.Fatal("rejected retry lost duplicate protection", d.pins)
			}
		})
	}
}

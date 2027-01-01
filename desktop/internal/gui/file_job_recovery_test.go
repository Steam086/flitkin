package gui

import (
	"context"
	"io"
	"testing"
	"testing/synctest"
	"time"

	"flitkin/internal/api"
	"flitkin/internal/i18n"
)

type fileJobService struct {
	*fileFlowService
	read func(string, int) (api.Job, error)
}

func (d *fileJobService) Job(id string, offset int) (api.Job, error) {
	return d.read(id, offset)
}

func TestJobObserverRetryLimit(t *testing.T) {
	for _, closeWindow := range []bool{false, true} {
		synctest.Test(t, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			reads, updates := 0, 0
			d := &fileJobService{read: func(id string, offset int) (api.Job, error) {
				reads++
				if reads > 5 || id != "batch" || offset != 0 {
					t.Fatalf("unexpected read #%d: %q at %d", reads, id, offset)
				}
				return api.Job{}, io.ErrUnexpectedEOF
			}}
			s := newPanel(ctx, d)
			var tasks queuedAsyncTasks
			s.taskRunner = tasks.runner
			s.track("batch", nil, func(job api.Job) {
				updates++
				if job.ID != "batch" || !job.Done || job.Error == "" {
					t.Fatal("wrong terminal update", job)
				}
			})
			if closeWindow {
				time.AfterFunc(16*time.Millisecond, cancel)
			}
			start := time.Now()
			tasks.flushOne()
			if closeWindow {
				if reads != 1 || updates != 0 {
					t.Fatal("window close did not detach the observer", reads, updates)
				}
			} else if reads != 5 || updates != 1 || time.Since(start) != 3*time.Second || s.sending != nil || s.finished != "batch" {
				t.Fatal("observer did not retire after bounded retries", reads, updates, time.Since(start))
			}
		})
	}
}

func TestFileJobRecovery(t *testing.T) {
	for _, mode := range []string{"resume", "lost", "missing receipts", "wrong job", "unknown submission", "rejected", "interrupted"} {
		t.Run(mode, func(t *testing.T) { testFileJobRecovery(t, mode) })
	}
}

func testFileJobRecovery(t *testing.T, mode string) {
	s, v := dropPanel(t)
	v.SetSize(windowWidth, windowHeight)
	s.prefs.ReducedMotion = mode != "resume"
	v.SetDark(s.prefs.ReducedMotion)
	p, other := s.list[0], s.list[1]
	files := testShareFiles(t, "first.txt", "second.txt", "last.txt")
	s.stageDrop([]string{files[1].path}, 1, false)
	s.stageDrop([]string{files[0].path, files[1].path, files[2].path}, 0, false)
	q := s.selectedDraft()
	v.Frame()
	v.Advance(400 * time.Millisecond)

	var tasks queuedAsyncTasks
	d := &fileJobService{fileFlowService: &fileFlowService{fakeService: s.d.(*fakeService)}}
	s.d, s.taskRunner = d, tasks.runner
	gen := s.deviceGen.Load()
	snap := api.Snapshot{Devices: s.list, States: map[string]api.Presence{
		p.Pin: {Online: true}, other.Pin: {Online: true},
	}}
	before := cloneRGBA(v.Image())
	paste, ok := v.Find("粘贴")
	if !ok {
		t.Fatal(v.Texts())
	}
	frame := func() {
		t.Helper()
		s.applyPolledSnapshot(snap, gen)
		v.Frame()
		v.Advance(16 * time.Millisecond)
		if r, ok := v.Find("粘贴"); !ok || r != paste {
			t.Fatal("unrelated action moved", v.Texts())
		}
		assertRectPixelsEqual(t, "paste", before, v.Image(), paste)
	}
	send := i18n.Text("queue.send", 3)
	must(t, v.Click(send))
	frame()
	must(t, v.Click(send))
	if len(tasks.jobs) != 1 || s.sending == nil || v.HasText("停止发送") {
		t.Fatal("send was not silently reserved", v.Texts())
	}
	tasks.flushOne()
	frame()
	switch mode {
	case "unknown submission":
		d.err = api.Fail("SUBMISSION_UNKNOWN", i18n.Text("daemon.jobID"))
	case "rejected":
		d.err = api.Fail("TRANSFER_BUSY", i18n.Text("job.busy"))
	}
	tasks.flushOne()
	reads := 0
	if d.err == nil {
		snap.Running = "batch"
		frame()
		v.Advance(150 * time.Millisecond)
		receipts := []api.Transfer{
			{ID: "one", Pin: p.Pin, Status: confirmed, Name: "first.txt"},
			{ID: "two", Pin: p.Pin, Status: confirmed, Name: "second.txt"},
			{ID: "three", Pin: p.Pin, Status: confirmed, Name: "last.txt"},
		}
		d.read = func(id string, offset int) (api.Job, error) {
			reads++
			if id != "batch" || reads > 12 || offset != min(reads-1, 1) {
				t.Fatalf("unexpected job read #%d: %q at %d", reads, id, offset)
			}
			job := api.Job{ID: id, Kind: api.Send, Target: p, Count: len(files)}
			if reads == 1 {
				job.Results, job.Active, job.Index = receipts[:1], &receipts[1], 1
				job.Started, job.Sent, job.Total = true, 1, 2
				return job, nil
			}
			frame()
			if s.sending == nil || s.fileBatch == nil || s.active == nil || s.upload.sent != 1 ||
				len(q.files) != 2 || q.files[0].Path != files[1].path || q.files[0].Unconfirmed ||
				len(tasks.jobs) != 0 || !v.HasText("停止发送") || !v.HasText("first.txt") {
				t.Fatal("lost the original draft, progress or observer", v.Texts())
			}
			job.Done, job.Results = true, receipts[1:]
			switch mode {
			case "interrupted":
				job.ErrorCode, job.Error, job.Results = "NETWORK_INTERRUPTED", "unexpected EOF", nil
			case "lost":
				return api.Job{}, api.Fail("JOB_NOT_FOUND", i18n.Text("job.notFound"))
			case "wrong job":
				job.ID = "unrelated"
			case "missing receipts":
				job.Results = nil
			case "resume":
				if reads == 2 {
					return api.Job{}, io.ErrUnexpectedEOF
				}
			}
			return job, nil
		}
		tasks.flushOne()
	}

	frame()
	if s.sending != nil || len(tasks.jobs) != 0 || d.submits != 1 || s.selectedDraft() != q ||
		len(s.staged(other.Pin)) != 1 || s.staged(other.Pin)[0].Unconfirmed {
		t.Fatal("stale observer, second submission or wrong draft", v.Texts())
	}
	if mode == "resume" {
		if reads != 3 || len(s.rows) != 3 || s.revision != 3 || len(q.files) != 0 || !v.HasText("对方已接收") {
			t.Fatal("did not consume exactly the missing receipts", reads, s.rows, v.Texts())
		}
		return
	}
	if mode == "rejected" {
		if len(q.files) != 3 || q.files[0].Unconfirmed || !v.HasText(i18n.Text("job.busy")) {
			t.Fatal("a definite refusal was treated as an uncertain delivery", v.Texts())
		}
		return
	}
	if mode == "interrupted" {
		if len(q.files) != 2 || len(s.rows) != 1 || q.files[0].Unconfirmed || !v.HasText("已确认 1/3") ||
			!v.HasText("重连后可发送剩余文件") || v.HasText("unexpected EOF") {
			t.Fatal("interruption lost the actionable partial result", v.Texts())
		}
		return
	}
	want, hint := 2, i18n.Text("service.noProgress")
	if mode == "unknown submission" {
		want, hint = 3, i18n.Text("daemon.jobID")
	}
	if mode == "lost" && reads != 2 {
		t.Fatal("incorrect retry policy", reads)
	}
	if len(q.files) != want || len(s.rows) != 3-want || s.fileBatch != nil || !v.HasText(hint) {
		t.Fatal("incorrect rollback", v.Texts())
	}
	if want == 2 && !v.HasText("已确认 1/3") {
		t.Fatal("unknown outcome obscured confirmed receipts", v.Texts())
	}
	for _, f := range q.files {
		if !f.Unconfirmed {
			t.Fatal("unverified file is directly retryable", f.Path)
		}
	}
	must(t, v.Click("移除"))
	must(t, v.Click(i18n.Text("queue.send", want-1)))
	if s.prompt == nil || !v.HasText(i18n.Text("queue.resend")) || len(tasks.jobs) != 0 {
		t.Fatal("missing duplicate warning", v.Texts())
	}
	if want > 2 && !v.HasText(i18n.Text("share.count", want-1)) {
		t.Fatal("warning omits the number of unconfirmed files", v.Texts())
	}
	must(t, v.Click("取消"))
	if len(q.files) != want-1 || d.submits != 1 {
		t.Fatal("dismissal sent or dropped files")
	}
}

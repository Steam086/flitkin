package gui

import (
	"bytes"
	"context"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"flitkin/internal/api"
	"flitkin/internal/i18n"
)

type inboxThumbnailsService struct {
	api.Service
	ids  []string
	data []byte
}

func (d *inboxThumbnailsService) InboxThumbnails(_ context.Context, id string) ([][]byte, error) {
	d.ids = append(d.ids, id)
	return [][]byte{d.data}, nil
}

func TestInboxThumbnailsAcrossFrames(t *testing.T) {
	var img bytes.Buffer
	must(t, png.Encode(&img, image.NewRGBA(image.Rect(0, 0, 12, 8))))
	for _, enabled := range []bool{false, true} {
		var q queuedAsyncTasks
		d := &inboxThumbnailsService{data: img.Bytes()}
		s := panel{ctx: t.Context(), d: d, taskRunner: q.runner}
		s.prefs.ReducedMotion = true
		st := inboxFileSnapshot(t)
		if enabled {
			st.Capabilities = []string{api.InboxThumbnails}
		}
		s.applySnapshot(st)
		v := ui.NewTester(s.view, 420, 560)
		v.Advance(time.Second)
		first := s.inbox.card
		if first == nil || first.ID != st.Arrivals[0].ID {
			t.Fatal("missing first arrival")
		}
		if !enabled {
			if len(q.jobs) != 0 || !v.HasText(first.Samples[0].Name) {
				t.Fatal("older service did not keep file details")
			}
			continue
		}
		if len(q.jobs) != 1 {
			t.Fatal("missing thumbnail request")
		}
		must(t, v.Click(i18n.Text("inbox.dismiss")))
		v.Move(1, 1)
		v.Advance(16 * time.Millisecond)
		second := s.inbox.card
		if second == nil || second.ID != st.Arrivals[1].ID || len(q.jobs) != 2 {
			t.Fatal("second arrival blocked by first")
		}
		reveal, ok := v.AccessByRole(ui.RoleButton, revealLabel())
		if !ok {
			t.Fatal("missing file action")
		}
		before := cloneRGBA(v.Image())
		for _, count := range []int{0, 1} {
			q.flushOne()
			s.applySnapshot(st)
			v.Advance(16 * time.Millisecond)
			v.Frame()
			if s.inbox.card != second || len(first.previews) != 0 || len(second.previews) != count {
				t.Fatal("late thumbnail applied to a different arrival")
			}
			assertRectPixelsEqual(t, "inbox reveal", before, v.Image(), reveal.Bounds)
		}
		if second.previews[0] == nil || !slices.Equal(d.ids, []string{second.ID}) || len(q.jobs) != 0 {
			t.Fatal("missing or repeated thumbnail", d.ids)
		}
	}
}

type inboxFileShell struct {
	recordingShell
	err error
}

func (s *inboxFileShell) OpenPath(path string) error {
	s.opened = append(s.opened, path)
	return s.err
}

func inboxFileSnapshot(t *testing.T) api.Snapshot {
	t.Helper()
	dir := t.TempDir()
	var st api.Snapshot
	for i, name := range []string{"first.png", "second.png"} {
		file := api.Transfer{ID: name, BatchID: "batch-" + name, Direction: received, Name: name,
			Path: filepath.Join(dir, name), At: time.Unix(100+int64(i), 0)}
		must(t, os.WriteFile(file.Path, nil, 0600))
		st.Arrivals = append(st.Arrivals, api.InboxNotice{ID: file.BatchID, Peer: "Phone", Count: 1, Saved: 1,
			Samples: []api.Transfer{file}, Finished: file.At})
		st.Received = &file
	}
	return st
}

func TestInboxFileWaitsForOwnSample(t *testing.T) {
	for _, locale := range []i18n.Locale{i18n.Chinese, i18n.English} {
		t.Run(string(locale), func(t *testing.T) {
			old := i18n.Language()
			t.Cleanup(func() { i18n.SetLanguage(old) })
			i18n.SetLanguage(locale)
			var q queuedAsyncTasks
			shell := &inboxFileShell{}
			s := panel{ctx: t.Context(), taskRunner: q.runner, historyPanel: historyPanel{shell: shell, notice: problem("history")}}
			s.prefs.ReducedMotion = locale == i18n.English
			st := inboxFileSnapshot(t)
			first := st.Arrivals[0].Samples[0]
			s.applySnapshot(st)
			v := ui.NewTester(s.view, 420, 560)
			v.SetDark(s.prefs.ReducedMotion)
			v.Advance(time.Second)
			card := s.inbox.card
			if card == nil || card.ID != first.BatchID || len(s.rows) != 1 || s.rows[0].ID != st.Received.ID {
				t.Fatal("expected the first arrival outside the history list")
			}
			open := i18n.Text("action.openFile")
			dismiss, ok := v.AccessByRole(ui.RoleButton, i18n.Text("inbox.dismiss"))
			if !ok {
				t.Fatal("missing dismiss button")
			}
			reveal, ok := v.AccessByRole(ui.RoleButton, revealLabel())
			if !ok {
				t.Fatal("missing reveal button")
			}
			before := cloneRGBA(v.Image())
			check := func(pending bool, message string) {
				t.Helper()
				if s.inbox.card != card || !s.inbox.unread || s.notice.label == nil || s.notice.label() != "history" || i18n.Display(card.actionError) != message || message != "" && !v.HasText(message) {
					t.Fatalf("wrong inbox feedback: card=%+v history=%+v texts=%v", s.inbox.card, s.notice, v.Texts())
				}
				for _, label := range []string{open, revealLabel()} {
					if b, ok := v.AccessByRole(ui.RoleButton, label); !ok || b.Disabled != pending {
						t.Fatalf("%s pending=%t: %+v", label, pending, b)
					}
				}
				after := v.Image()
				assertRectPixelsEqual(t, "inbox dismiss", before, after, dismiss.Bounds)
				assertRectPixelsEqual(t, "inbox reveal", before, after, reveal.Bounds)
			}
			must(t, v.Click(open))
			check(true, "")
			b, _ := v.AccessByRole(ui.RoleButton, open)
			v.ClickAt(b.Bounds.X+8, b.Bounds.Y+8)
			v.Move(1, 1)
			v.Advance(16 * time.Millisecond)
			v.Frame()
			check(true, "")
			s.applySnapshot(st)
			v.Advance(s.prefs.inboxDuration() + time.Second)
			v.Frame()
			check(true, "")
			must(t, os.Remove(first.Path))
			if len(q.jobs) != 1 || !q.flushOne() || len(shell.opened) != 0 {
				t.Fatal("duplicate click queued or moved file opened")
			}
			s.applySnapshot(st)
			v.Frame()
			check(false, i18n.Text("history.moved"))

			must(t, os.WriteFile(first.Path, nil, 0600))
			shell.err = os.ErrPermission
			must(t, v.Click(open))
			v.Advance(16 * time.Millisecond)
			v.Frame()
			check(true, i18n.Text("history.moved"))
			if !q.flushOne() || !slices.Equal(shell.opened, []string{first.Path}) {
				t.Fatalf("wrong open target: %v", shell.opened)
			}
			s.applySnapshot(st)
			v.Frame()
			check(false, i18n.Text("history.openFailed"))

			shell.err = nil
			must(t, v.Click(open))
			check(true, i18n.Text("history.openFailed"))
			q.flushOne()
			s.applySnapshot(st)
			v.Frame()
			v.Advance(time.Second)
			if !slices.Equal(shell.opened, []string{first.Path, first.Path}) || s.inbox.card == nil || s.inbox.card.ID != st.Received.BatchID || !s.inbox.unread {
				t.Fatal("success did not advance exactly one card", shell.opened, v.Texts())
			}
			must(t, v.Click(revealLabel()))
			v.Advance(16 * time.Millisecond)
			v.Frame()
			if s.inbox.card == nil || !s.inbox.unread || len(shell.shown) != 0 || !q.flushOne() {
				t.Fatal("reveal did not wait for the file check")
			}
			s.applySnapshot(st)
			v.Frame()
			if !slices.Equal(shell.shown, []string{st.Received.Path}) || s.inbox.card != nil || s.inbox.unread || s.notice.label == nil || s.notice.label() != "history" {
				t.Fatal("last card was not acknowledged on reveal", shell.shown, v.Texts())
			}
		})
	}
}

func TestInboxDismissCancelsLateFileAction(t *testing.T) {
	var q queuedAsyncTasks
	shell := new(recordingShell)
	s := panel{ctx: t.Context(), taskRunner: q.runner, historyPanel: historyPanel{shell: shell}}
	st := inboxFileSnapshot(t)
	s.applySnapshot(st)
	v := ui.NewTester(s.view, 420, 560)
	v.Advance(time.Second)
	must(t, v.Click(i18n.Text("action.openFile")))
	v.Advance(16 * time.Millisecond)
	v.Frame()
	must(t, v.Click(i18n.Text("inbox.dismiss")))
	v.Advance(time.Second)
	card := s.inbox.card
	must(t, os.Remove(st.Received.Path))
	must(t, v.Click(revealLabel()))
	if len(q.jobs) != 2 {
		t.Fatal("dismissed action blocked the next card")
	}
	q.jobs[0], q.jobs[1] = q.jobs[1], q.jobs[0]
	q.flushOne()
	v.Frame()
	before := cloneRGBA(v.Image())
	r, ok := v.Find(i18n.Text("history.moved"))
	if !ok || card == nil || card.ID != st.Received.BatchID {
		t.Fatal("second card did not report its own failure", v.Texts())
	}
	q.flushOne()
	s.applySnapshot(st)
	v.Frame()
	if len(shell.opened)+len(shell.shown) != 0 || s.inbox.card != card || !s.inbox.unread || s.notice.label != nil {
		t.Fatal("dismissed card acted on a late reply", shell, v.Texts())
	}
	assertRectPixelsEqual(t, "new card feedback", before, v.Image(), r)
}

func TestInboxHistoryActionStillRequiresLiveRecord(t *testing.T) {
	var q queuedAsyncTasks
	shell := new(recordingShell)
	row := *inboxFileSnapshot(t).Received
	s := panel{ctx: t.Context(), page: pageHistory, taskRunner: q.runner, historyPanel: historyPanel{shell: shell, rows: []transfer{transfer(row)}}}
	v := ui.NewTester(s.view, 920, 560)
	must(t, v.Click(i18n.Text("action.named", revealLabel(), row.Name)))
	v.Advance(16 * time.Millisecond)
	v.Frame()
	s.finishDelete(map[string]bool{row.ID: true}, 1)
	if !q.flushOne() || len(shell.shown) != 0 {
		t.Fatal("history reveal ignored deletion", shell.shown)
	}
}

package gui

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"flitkin/internal/api"
	"flitkin/internal/files"
	"flitkin/internal/i18n"
)

func historySendFixture(t *testing.T) (*panel, api.Snapshot, string) {
	t.Helper()
	d := testBackend(t)
	st := api.Snapshot{Devices: []device{{Name: "Phone", Pin: "phone"}, {Name: "Tablet", Pin: "tablet"}, {Name: "Tablet", Pin: "second"}},
		States: map[string]api.Presence{"phone": {Online: true}, "tablet": {Online: true}, "second": {Offline: true}}}
	for i, name := range []string{"report.txt", "budget.pdf"} {
		path := filepath.Join(d.dir, name)
		must(t, os.WriteFile(path, []byte("data"), 0600))
		r := transfer{Path: path, Name: name, At: time.Now(), Pin: "phone", Size: 4, Direction: received, Status: confirmed}
		if i == 1 {
			r.Direction, r.Status, r.Name = sent, uncertain, "budget (1).pdf"
		}
		must(t, d.saveTransfer(&r))
	}
	s := newPanel(t.Context(), d)
	s.page, s.limit = pageHistory, pageSize
	s.applySnapshot(st)
	s.refresh(t.Context(), d)
	return s, st, i18n.Text("format.deviceID", "Tablet", "tablet")
}

func TestHistorySendToStagesAfterValidation(t *testing.T) {
	defer i18n.SetLanguage(i18n.Language())
	for _, lang := range []i18n.Locale{i18n.English, i18n.Chinese} {
		i18n.SetLanguage(lang)
		for _, width := range []int{420, splitAt} {
			t.Run(fmt.Sprintf("%s-%d", lang, width), func(t *testing.T) {
				s, st, label := historySendFixture(t)
				s.prefs.ReducedMotion = width == splitAt
				var q queuedAsyncTasks
				s.taskRunner = q.runner
				v := ui.NewTester(s.view, width, 560)
				v.SetDark(lang == i18n.English)
				v.Advance(time.Second)
				r := s.rows[1]
				more := i18n.Text("action.named", i18n.Text("action.moreActions"), r.Name)
				sendTo := i18n.Text("history.sendTo")
				sibling, ok := v.Find(i18n.Text("history.select"))
				if !ok {
					t.Fatal("missing selection toolbar")
				}
				before := cloneRGBA(v.Image())
				must(t, v.Click(more))
				must(t, v.ChooseMenuItem(sendTo, label))
				check := func() {
					t.Helper()
					if s.page != pageHistory || len(q.jobs) != 1 || s.hasPending(1) || s.sending != nil || s.preparing {
						t.Fatal("navigated or sent during source validation", len(q.jobs))
					}
					assertRectPixelsEqual(t, "selection toolbar", before, v.Image(), sibling)
				}
				check()
				s.applySnapshot(st)
				v.Advance(16 * time.Millisecond)
				check()
				must(t, v.Click(more))
				if v.ChooseMenuItem(sendTo, label) == nil {
					t.Fatal("duplicate forward accepted")
				}
				v.CloseMenu()
				q.flushOne()
				v.Frame()
				staged := s.staged("tablet")
				if s.page != pageDevices || !s.picked || s.selected != 1 || s.sending != nil || len(staged) != 1 || staged[0].Path != r.Path || staged[0].Unconfirmed || !v.HasText(i18n.Text("queue.send", 1)) {
					t.Fatal("did not leave one file ready for review", s.selected, staged, v.Texts())
				}
				must(t, os.WriteFile(r.Path, []byte("edited later"), 0600))
				if _, err := files.PendingPaths(staged); err == nil {
					t.Fatal("staged draft lost the source version")
				}
			})
		}
	}
}

func TestHistoryMultiSendToDoesNotRetryOrReplaceDraft(t *testing.T) {
	defer i18n.SetLanguage(i18n.Language())
	i18n.SetLanguage(i18n.English)
	s, _, label := historySendFixture(t)
	s.draft("tablet").files = []files.PendingFile{{Path: "keep.txt"}}
	v := ui.NewTester(s.view, 420, 560)
	more := i18n.Text("action.named", i18n.Text("action.moreActions"), s.rows[0].Name)
	must(t, v.Click(more))
	if !slices.Contains(v.Menu(), i18n.Text("history.retryAnyway")) || !slices.Contains(v.Menu(), i18n.Text("history.sendTo")) {
		t.Fatal("mixed forwarding and retry", v.Menu())
	}
	v.CloseMenu()
	v.Key(ui.Cmd, ui.KeyA)
	var edge float32
	for _, key := range []string{"history.sendTo", "history.delete", "action.done"} {
		r, ok := v.Find(i18n.Text(key))
		if !ok || r.X < edge || r.X+r.W > 420 || r.W < 30 {
			t.Fatal("unreachable selection action", key, r)
		}
		edge = r.X + r.W
	}
	must(t, v.Click(i18n.Text("history.sendTo")))
	if slices.Contains(v.Menu(), i18n.Text("format.deviceID", "Phone", "phone")) || v.ChooseMenuItem(label) == nil {
		t.Fatal("offered original or occupied recipient", v.Menu())
	}
	must(t, v.ChooseMenuItem(i18n.Text("format.deviceID", "Tablet", "second")))
	v.Frame()
	if s.page != pageDevices || s.selected != 2 || !s.offlineOpen || s.sending != nil || s.staged("tablet")[0].Path != "keep.txt" {
		t.Fatal("offline handoff replaced a draft or auto-sent")
	}
	batch := s.staged("second")
	if len(batch) != 2 || batch[0].Path != s.rows[0].Path || batch[1].Path != s.rows[1].Path || batch[0].Unconfirmed {
		t.Fatal("lost source order or inherited uncertainty", batch)
	}
}

func TestHistorySendToRejectsStaleSelection(t *testing.T) {
	for _, cause := range []string{"removed", "replaced", "unpaired", "occupied", "leave", "selection", "deleted"} {
		t.Run(cause, func(t *testing.T) {
			s, st, label := historySendFixture(t)
			var q queuedAsyncTasks
			s.taskRunner = q.runner
			v := ui.NewTester(s.view, 420, 560)
			v.Key(ui.Cmd, ui.KeyA)
			must(t, v.Click(i18n.Text("history.sendTo")))
			must(t, v.ChooseMenuItem(label))
			v.Advance(16 * time.Millisecond)
			r := s.rows[1]
			switch cause {
			case "removed":
				must(t, os.Remove(r.Path))
			case "replaced":
				old, err := os.Stat(r.Path)
				must(t, err)
				must(t, os.Rename(r.Path, r.Path+".old"))
				must(t, os.WriteFile(r.Path, []byte("more"), 0600))
				must(t, os.Chtimes(r.Path, old.ModTime(), old.ModTime()))
			case "unpaired":
				st.Devices = []device{st.Devices[0], st.Devices[2]}
				s.applySnapshot(st)
			case "occupied":
				s.draft("tablet").files = []files.PendingFile{{Path: "keep"}}
			case "leave":
				must(t, v.Click(i18n.Text("share.title")))
			case "selection":
				must(t, v.Click(s.rows[0].Name))
			case "deleted":
				s.setHistoryRows(s.rows[:1])
				s.reconcileSelection()
			}
			if !q.flushOne() {
				t.Fatal("missing validation")
			}
			v.Frame()
			if s.page == pageDevices || s.sending != nil || len(s.staged("")) != 0 || len(s.staged("second")) != 0 {
				t.Fatal("forward continued after source, target or selection change")
			}
			if q := s.staged("tablet"); cause == "occupied" && (len(q) != 1 || q[0].Path != "keep") || cause != "occupied" && len(q) != 0 {
				t.Fatal("partially staged a selection", q)
			}
			if cause == "removed" || cause == "replaced" {
				if len(s.selection) != 2 || !v.HasText(i18n.Text("history.sourceUnavailable", r.Name)) {
					t.Fatal("no validation feedback or lost selection", v.Texts())
				}
			}
		})
	}
}

func TestHistorySendToSkipsInvalidSourcesWithoutPartialDraft(t *testing.T) {
	for _, kind := range []string{"temporary", "missing", "changed", "unconfirmed receipt", "unsaved"} {
		t.Run(kind, func(t *testing.T) {
			s, _, label := historySendFixture(t)
			r := &s.rows[1]
			switch kind {
			case "temporary":
				r.Temporary = true
			case "missing":
				r.Missing = true
			case "changed":
				s.changedFiles = map[string]bool{r.ID: true}
			case "unconfirmed receipt":
				r.Status = uncertain
			case "unsaved":
				r.Unsaved = true
			}
			v := ui.NewTester(s.view, windowWidth, windowHeight)
			v.Key(ui.Cmd, ui.KeyA)
			must(t, v.Click(i18n.Text("history.sendTo")))
			if v.ChooseMenuItem(label) == nil || !slices.Contains(v.Menu(), i18n.Text("history.sourceUnavailable", r.Name)) || len(s.staged("tablet")) > 0 {
				t.Fatal("offered a partial or unavailable selection", v.Menu())
			}
		})
	}
}

package gui

import (
	"fmt"
	"os"
	"testing"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"flitkin/internal/api"
	fileops "flitkin/internal/files"
	"flitkin/internal/i18n"
)

func (s *panel) selectedDraft() *fileDraft {
	return s.draft(s.targetPin(s.selected))
}

func (s *panel) selectedComposer() *composerDraft {
	return s.composer(s.targetPin(s.selected))
}

func TestPickerBindsOriginalRecipient(t *testing.T) {
	for _, test := range []string{"removed", "moved", "all removed", "invalid index"} {
		t.Run(test, func(t *testing.T) {
			s, _ := dropPanel(t)
			original, other := s.list[0], s.list[1]
			file := testShareFiles(t, "example.txt")[0]
			s.openDialog = func(mygo.OpenDialogOptions) ([]string, error) {
				switch test {
				case "removed":
					s.list = []device{other}
				case "all removed":
					s.list = nil
				case "moved":
					s.list = []device{other, original}
				}
				return []string{file.path}, nil
			}
			target := 0
			if test == "invalid index" {
				target = 99
			}
			s.prepareSelection(nil, selectionRequest{target: target, direct: true})
			pin := ""
			if test == "moved" {
				pin = original.Pin
			}
			if files := s.staged(pin); len(files) != 1 || files[0].Path != file.path {
				t.Fatal("lost the selection")
			}
			if test == "moved" {
				if len(s.rows) != 1 || s.rows[0].Pin != original.Pin || s.selected != 1 {
					t.Fatal("did not follow the original recipient")
				}
			} else if len(s.rows) != 0 || s.picked {
				t.Fatal("silently redirected the selection")
			}
		})
	}
}

func TestUnpairDuringDragKeepsOriginalCards(t *testing.T) {
	s, v := dropPanel(t)
	a, b := s.list[0], s.list[1]
	x, y := cardPoint(t, v, b)
	if !v.DragFiles(x, y) {
		t.Fatal("missing drag")
	}
	s.confirmForget(a)
	s.prompt.confirm()
	s.prompt = nil
	v.Frame()
	if len(s.list) != 2 || s.states[a.Pin].online {
		t.Fatal("moved or left stale drop target online")
	}
	file := testShareFiles(t, "original-target.txt")[0]
	if !v.DropFiles(x, y, file.path) {
		t.Fatal("lost drop target")
	}
	v.Frame()
	if len(s.rows) != 1 || s.rows[0].Pin != b.Pin {
		t.Fatal("drop went to a different device")
	}
	s.applySnapshot(api.Snapshot{Devices: []device{b}})
	if len(s.list) != 1 || s.list[0].Pin != b.Pin {
		t.Fatal("deleted card survived the next snapshot")
	}
}

func TestNarrowQueueKeepsCountVisible(t *testing.T) {
	previous := i18n.Language()
	defer i18n.SetLanguage(previous)
	i18n.SetLanguage(i18n.English)
	s, v := dropPanel(t)
	s.prefs.ReducedMotion = true
	path := testShareFiles(t, "sample.mov")[0].path
	must(t, os.Truncate(path, 114_075_000))
	info, err := os.Stat(path)
	must(t, err)
	for i := range 4 {
		s.selectedDraft().files = append(s.selectedDraft().files, fileops.PendingFile{Path: fmt.Sprintf("clip-%d.mov", i), Info: info})
	}
	v.SetSize(windowWidth, windowHeight)
	full, ok := v.Find("4")
	if !ok || full.W <= 0 {
		t.Fatal("missing file count", v.Texts())
	}
	v.SetSize(420, 560)
	count, ok := v.Find("4")
	if !ok || count.W < full.W {
		t.Fatalf("count shrank from %v to %v", full, count)
	}
}

func TestPendingListIsVirtualAndRejectsExcessAtomically(t *testing.T) {
	s, v := dropPanel(t)
	example := testShareFiles(t, "template.txt")[0]
	info, err := os.Stat(example.path)
	must(t, err)
	files := make([]fileops.PendingFile, api.MaxBatchFiles)
	for i := range files {
		files[i] = fileops.PendingFile{Path: fmt.Sprintf("selection-%05d.txt", i), Info: info}
	}
	req := selectionRequest{target: 0, recipient: s.list[0].Pin}
	s.stageFiles(files[:len(files)-1], req)
	s.stageFiles([]fileops.PendingFile{files[len(files)-1], {Path: "extra", Info: info}}, req)
	if len(s.selectedDraft().files) != len(files)-1 || !s.selectedDraft().result.failed || s.selectedDraft().result.label() != i18n.Text("queue.limit", api.MaxBatchFiles) {
		t.Fatal("partial append at batch limit")
	}
	s.stageFiles(files[len(files)-1:], req)
	v.Frame()
	if s.selectedDraft().pendingBytes() != info.Size()*int64(len(files)) {
		t.Fatal("bad queue byte count")
	}
	first, last := s.selectedDraft().list.scroll.Visible()
	if first != 0 || last > 30 || !v.HasText(files[0].Path) || v.HasText(files[9999].Path) {
		t.Fatal("non-virtual queue", first, last)
	}
	s.selectedDraft().list.scroll.ScrollToEnd()
	v.Frame()
	if !v.HasText(files[9999].Path) {
		t.Fatal("last row unreachable")
	}
	s.pendingResult(s.selectedDraft(), transfer{Status: confirmed})
	if s.selectedDraft().pendingBytes() != info.Size()*int64(len(files)-1) {
		t.Fatal("receipt did not update total")
	}
	v.Frame()
	if !v.HasText(files[9999].Path) {
		t.Fatal("lost scroll anchor")
	}
}

type draftService struct {
	api.Service
	submit func(string, []api.File, bool)
}

func (d draftService) Submit(pin string, files []api.File, wait bool) (string, error) {
	d.submit(pin, files, wait)
	return "batch", nil
}

func (d draftService) Job(string, int) (api.Job, error) {
	return api.Job{Done: true, Count: 1, Results: []api.Transfer{{Status: api.Confirmed}}}, nil
}

func TestIndependentDeviceDrafts(t *testing.T) {
	for _, width := range []int{420, windowWidth} {
		t.Run(fmt.Sprint(width), func(t *testing.T) {
			s, v := dropPanel(t)
			phone, computer := s.list[0], s.list[1]
			s.states[phone.Pin] = presence{offline: true}
			s.offlineOpen, s.picked = true, true
			v.SetSize(width, 680)
			v.Frame()
			files := testShareFiles(t, "private.txt", "both.txt")
			paths := []string{files[0].path, files[1].path}
			s.openDialog = func(mygo.OpenDialogOptions) ([]string, error) { return paths, nil }
			must(t, v.Click("选择文件"))
			if send, ok := v.AccessByRole(ui.RoleButton, "发送 2 个文件"); !ok || !send.Disabled || !v.HasText("暂存 2") || s.sending != nil {
				t.Fatal("offline staged files should disable send", send, v.Texts())
			}
			must(t, v.Click("选择"))
			if v.HasText("private.txt") || !v.HasText("选择文件") {
				t.Fatal(v.Texts())
			}
			paths = paths[1:]
			must(t, v.Click("选择文件"))
			sent := false
			s.d = draftService{Service: s.d, submit: func(pin string, batch []api.File, wait bool) {
				if pin != computer.Pin || wait || len(batch) != 1 || batch[0].Path != files[1].path {
					t.Fatal("wrong submission", pin, batch)
				}
				sent = true
				s.selected = 0
			}}
			must(t, v.Click("发送 1 个文件"))
			if !sent || len(s.staged(computer.Pin)) != 0 || len(s.staged(phone.Pin)) != 2 || !v.HasText("private.txt") {
				t.Fatal("receipt crossed drafts", v.Texts())
			}
			s.states[phone.Pin] = presence{online: true}
			v.Frame()
			if !v.HasText("发送 2 个文件") {
				t.Fatal("reconnect lost the draft", v.Texts())
			}
		})
	}
}

func TestMoveDraftRequiresEmptyDestination(t *testing.T) {
	s, v := dropPanel(t)
	a, b := s.list[0], s.list[1]
	files := testShareFiles(t, "first.txt", "other.txt")
	s.stageDrop([]string{files[0].path}, 0, false)
	v.Frame()
	must(t, v.Click("移至…"))
	must(t, v.ChooseMenuItem(i18n.Text("format.deviceID", b.Name, b.Pin)))
	v.Frame()
	if len(s.staged(a.Pin)) != 0 || len(s.staged(b.Pin)) != 1 || s.selected != 1 || !v.HasText("first.txt") || len(s.rows) != 0 {
		t.Fatal("move lost or sent files", v.Texts())
	}
	s.stageDrop([]string{files[1].path}, 0, false)
	s.moveDraft(a.Pin, b.Pin)
	v.Frame()
	if !v.HasText("other.txt") || v.HasText("first.txt") {
		t.Fatal("overwrote an occupied draft", v.Texts())
	}
	must(t, v.Click("清空"))
	must(t, v.Click("选择"))
	if !v.HasText("first.txt") || len(s.staged(a.Pin)) != 0 {
		t.Fatal("clear crossed drafts", v.Texts())
	}
}

func TestFolderDraftsFollowFingerprints(t *testing.T) {
	s, v := dropPanel(t)
	a, b := s.list[0], s.list[1]
	dir := sampleFolder(t)
	s.stageDrop([]string{dir}, 0, false)
	s.stageDrop([]string{dir}, 1, false)
	if len(s.staged(a.Pin)) != 1 || len(s.staged(b.Pin)) != 1 {
		t.Fatal("deduplicated across recipients")
	}
	first, second := s.staged(a.Pin)[0].Path, s.staged(b.Pin)[0].Path
	s.applySnapshot(api.Snapshot{Devices: []device{b, a}})
	v.Frame()
	if first == second || s.selected != 0 || !s.queuedPath(first) || !s.queuedPath(second) {
		t.Fatal("unstable archive ownership")
	}
	s.applySnapshot(api.Snapshot{Devices: []device{b}})
	if fileops.Regular(first) || !fileops.Regular(second) || s.queuedPath(first) || !s.queuedPath(second) {
		t.Fatal("retired the wrong archive")
	}
	v.Frame()
	must(t, v.Click("清空"))
	assertEmpty(t, s.session)
}

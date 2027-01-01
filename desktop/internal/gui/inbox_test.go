package gui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"flitkin/internal/api"
	"flitkin/internal/i18n"
)

func TestInboxKeepsDistinctReceiptsWithEqualTimestamps(t *testing.T) {
	s, v := dropPanel(t)
	at := v.Now()
	arrivals := []api.InboxNotice{
		{ID: "zero", Finished: at, Count: 1, Saved: 1},
		{ID: "one", Finished: at, Count: 1, Saved: 1},
		{ID: "two", Finished: at, Count: 1, Saved: 1},
	}
	s.inbox.seed(arrivals[:1])
	st := api.Snapshot{Devices: s.list, Arrivals: arrivals}
	s.applySnapshot(st)
	s.applySnapshot(st)
	if q := s.inbox.queue; len(q) != 2 || q[0].ID != "one" || q[1].ID != "two" {
		t.Fatal("missed or repeated a batch", q)
	}
	for _, id := range []string{"first", "second", "first"} {
		st.Received = &api.Transfer{ID: id, Name: id + ".pdf", At: at, Direction: received, Status: confirmed}
		s.applySnapshot(st)
	}
	if q := s.inbox.queue; len(q) != 4 || q[2].ID != "single:first" || q[3].ID != "single:second" {
		t.Fatal("missed or repeated a single file", q)
	}
}

func TestInboxOverlay(t *testing.T) {
	for _, width := range []int{420, 1080} {
		shell := new(recordingShell)
		s := panel{listNote: problem("正在发送"), sending: func() {}, historyPanel: historyPanel{shell: shell}}
		name := strings.Repeat("长文件名", 9) + ".pdf"
		path := filepath.Join(t.TempDir(), name)
		must(t, os.WriteFile(path, []byte("x"), 0600))
		row := api.Transfer{ID: "file", Name: name, Path: path, Size: 1, Direction: received, BatchID: "batch", At: time.Now()}
		n := api.InboxNotice{ID: "batch", Peer: strings.Repeat("手机", 20), Count: 1, Saved: 1, Bytes: 1, Samples: []api.Transfer{row}, Finished: time.Now()}
		state := api.Snapshot{Arrivals: []api.InboxNotice{n}, Received: &row}
		s.applySnapshot(state)
		v := ui.NewTester(s.view, width, 560)
		v.Advance(time.Second)
		for _, label := range []string{"已收到 1 个文件", revealLabel(), "打开文件", name} {
			r, ok := v.Find(label)
			if !ok || r.X < 0 || r.W < 10 || r.X+r.W > float32(width) || r.Y < navHeight || r.Y+r.H > 320 {
				t.Fatalf("bad bounds %s %v %v", label, r, v.Texts())
			}
		}
		if s.listNote.label == nil || s.listNote.label() != "正在发送" || !s.inbox.unread {
			t.Fatal("receive replaced sender or missed badge")
		}
		r, _ := v.Find("打开文件")
		v.Move(r.X+8, r.Y+8)
		v.Advance(10 * time.Second)
		must(t, v.Click("打开文件"))
		s.applySnapshot(state)
		v.Frame()
		if len(shell.opened) != 1 || shell.opened[0] != path || s.inbox.card != nil || s.inbox.unread {
			t.Fatal(shell.opened, v.Texts())
		}
	}
}

func TestLegacyReceiptRespectsHiddenOverlay(t *testing.T) {
	s, v := dropPanel(t)
	s.prefs.HideInboxOverlay = true
	st := api.Snapshot{Devices: s.list, Received: &api.Transfer{ID: "legacy", At: v.Now(), Name: "Receipt.pdf", Direction: received, Status: confirmed}}
	s.applySnapshot(st)
	s.applySnapshot(st)
	v.Frame()
	if v.HasText("Receipt.pdf") || !v.HasText(i18n.Text("nav.unread")) || len(s.rows) != 1 || len(s.inbox.queue) > 1 {
		t.Fatal("hidden or duplicated receipt", v.Texts())
	}
}

func TestInterruptedInboxGuidesPartialRetry(t *testing.T) {
	defer i18n.SetLanguage(i18n.Language())
	for lang, advice := range map[i18n.Locale]string{
		i18n.English: "Connection lost. Check which files arrived before resending.",
		i18n.Chinese: "连接中断，请核对已收到的文件后再补发。",
	} {
		i18n.SetLanguage(lang)
		s := panel{}
		n := api.InboxNotice{ID: "trip", Peer: "Tablet", Count: 3, Saved: 2, Problem: i18n.Wire("inbox.network"),
			Samples: []api.Transfer{{Name: "sun.pdf"}, {Name: "snow.pdf"}}, Finished: time.Now()}
		s.inbox.update(api.Snapshot{Arrivals: []api.InboxNotice{n}}, false)
		v := ui.NewTester(s.view, 420, 560)
		v.Advance(time.Second)
		if !v.HasText(i18n.Text("inbox.interrupted", 2, 3)) || !v.HasText(advice) {
			t.Fatal("check saved files before retrying", v.Texts())
		}
		must(t, v.Click(i18n.Text("inbox.viewBatch")))
		if s.page != pageHistory || !s.matches(transfer{Direction: received, BatchID: n.ID}) {
			t.Fatal("could not check the partial batch")
		}
	}
}

func TestInboxBatchAndTimeout(t *testing.T) {
	s := panel{}
	n := api.InboxNotice{ID: "batch", Peer: "手机", Count: 4, Saved: 2, Problem: "连接中断", Samples: []api.Transfer{{Name: "a"}, {Name: "b"}}, Finished: time.Now()}
	s.inbox.update(api.Snapshot{Arrivals: []api.InboxNotice{n}}, false)
	v := ui.NewTester(s.view, 420, 560)
	must(t, v.Click("查看本批文件"))
	if s.page != pageHistory || s.inbox.unread || !s.matches(transfer{BatchID: "batch", Direction: received}) || s.matches(transfer{Direction: received}) {
		t.Fatal(v.Texts())
	}
	must(t, v.Click("查看全部记录"))
	if !s.matches(transfer{Direction: received}) {
		t.Fatal("stale filter")
	}
	n.Finished = n.Finished.Add(time.Second)
	s.inbox.update(api.Snapshot{Arrivals: []api.InboxNotice{n}}, false)
	v.Frame()
	v.Advance(9 * time.Second)
	v.Frame()
	if s.inbox.card != nil || !s.inbox.unread {
		t.Fatal("timeout must retain badge")
	}
}

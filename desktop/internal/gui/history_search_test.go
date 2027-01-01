package gui

import (
	"fmt"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"flitkin/internal/i18n"
)

func TestHistoryFilenameSearchScopeAndSelection(t *testing.T) {
	defer i18n.SetLanguage(i18n.Language())
	for _, locale := range []i18n.Locale{i18n.Chinese, i18n.English} {
		i18n.SetLanguage(locale)
		for _, w := range []int{420, splitAt, windowWidth} {
			t.Run(fmt.Sprintf("%s-%d", locale, w), func(t *testing.T) {
				s := navigationPanel(pageSize + 5)
				s.page, s.limit = pageHistory, pageSize
				s.rows[0].Peer = "Café.JPG"
				for i := 1; i < len(s.rows); i++ {
					s.rows[i].Name = fmt.Sprintf("%03d-CAFE\u0301.jpg", i)
				}
				s.rows[1].Pin, s.rows[2].Direction = "other", received
				s.chooseDevice(historyDevice{key: "phone", label: "Phone"})
				v := ui.NewTester(s.view, w, 560)
				v.Key(ui.Cmd, ui.KeyF)
				label := i18n.Text("history.search")
				if !v.Focused(label) {
					t.Fatal("could not focus filename search", v.Texts())
				}
				input, ok := v.Find(label)
				selectBtn, _ := v.Find(i18n.Text("history.select"))
				if !ok || input.W < 100 || input.X+input.W > selectBtn.X || selectBtn.X+selectBtn.W > float32(w) {
					t.Fatal("search clipped", input, selectBtn)
				}
				v.Type(" café.JPG ")
				if s.views.counts != [3]int{pageSize + 3, pageSize + 2, 1} || v.HasText(s.rows[0].Name) || v.HasText(s.rows[1].Name) {
					t.Fatal("not scoped to device and filename", s.views.counts, v.Texts())
				}
				v.Key(ui.Cmd, ui.KeyA)
				if s.selection != nil {
					t.Fatal("selecting query text selected history rows")
				}
				v.Type("absent")
				if !v.HasText(i18n.Text("history.noMatches")) || !v.Focused(label) {
					t.Fatal("no way to edit an empty result", v.Texts())
				}
				v.Key(0, ui.KeyEscape)
				if !v.HasText(s.rows[0].Name) {
					t.Fatal("clear did not restore results")
				}
				v.Type("café")
				must(t, v.Click(i18n.Text("history.sent")))
				v.Key(ui.Cmd, ui.KeyA)
				if len(s.selection) != pageSize+2 || s.selection[s.rows[0].ID] || s.selection[s.rows[1].ID] || s.selection[s.rows[2].ID] {
					t.Fatal("selected unrelated rows or lost matches beyond the first page", len(s.selection))
				}
				v.Key(0, ui.KeyEscape)
				before := s.historyPanel
				before.rows = nil
				v.Key(ui.Cmd, ui.KeyF)
				v.Type("new")
				if !s.finishHistoryRefresh(&before, time.Now()) || len(s.rows) != pageSize+5 || !s.refreshAt.IsZero() {
					t.Fatal("stale refresh replaced current search")
				}
			})
		}
	}
}

func TestHistorySearchStaysInBatch(t *testing.T) {
	defer i18n.SetLanguage(i18n.Language())
	i18n.SetLanguage(i18n.English)
	s := navigationPanel(3)
	s.page, s.batchFilter = pageHistory, "batch"
	s.rows[1].BatchID = s.batchFilter
	v := ui.NewTester(s.view, splitAt, 560)
	search := i18n.Text("history.search")
	must(t, v.Click(search))
	v.Type("txt")
	if s.views.total != 1 || s.views.visible[0].ID != s.rows[1].ID {
		t.Fatal("search left the current batch")
	}
	must(t, v.Click(i18n.Text("history.viewAll")))
	if s.historyQuery != "" || s.views.total != len(s.rows) {
		t.Fatal("view all retained a stale query", s.historyQuery, s.views.total)
	}
}

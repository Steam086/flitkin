package gui

import (
	"bytes"
	"fmt"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"flitkin/internal/i18n"
)

func navigationPanel(n int) *panel {
	s := &panel{
		list:   []device{{Pin: "phone", Name: "测试手机"}},
		states: map[string]presence{"phone": {online: true, lan: "test"}},
	}
	s.limit = n
	now := time.Now()
	for i := range n {
		name := fmt.Sprintf("项目资料-%04d.txt", i)
		s.rows = append(s.rows, transfer{
			ID: name, Name: name, Path: name, At: now.AddDate(0, 0, -i/4),
			Direction: sent, Status: confirmed, Pin: "phone", Size: 4096, Route: "fk:route.lan",
		})
	}
	return s
}

func BenchmarkHistoryNavigation(b *testing.B) {
	for _, n := range []int{pageSize, 5 * pageSize} {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			b.Run("RoundTrip", func(b *testing.B) {
				s := navigationPanel(n)
				v := ui.NewTester(s.view, windowWidth, windowHeight)
				history, _ := v.Find("传输记录")
				devices, _ := v.Find("设备")
				for b.Loop() {
					v.ClickAt(history.X+4, history.Y+4)
					if s.page != pageHistory {
						b.Fatal("history not shown")
					}
					v.ClickAt(devices.X+4, devices.Y+4)
					if s.page != pageDevices {
						b.Fatal("devices not shown")
					}
				}
			})
			b.Run("Scroll", func(b *testing.B) {
				s := navigationPanel(n)
				s.page = pageHistory
				v := ui.NewTester(s.view, windowWidth, windowHeight)
				delta := float32(120)
				for b.Loop() {
					v.Scroll(windowWidth-150, windowHeight/2, 0, delta)
					delta = -delta
				}
			})
		})
	}
}

func BenchmarkHistoryAnimatedNavigation(b *testing.B) {
	s := navigationPanel(pageSize)
	v := ui.NewTester(s.view, 1280, 758)
	v.SetScale(2)
	v.SetVibrancy(true)
	history, _ := v.Find(i18n.Text("history.title"))
	devices, _ := v.Find(i18n.Text("nav.devices"))
	b.ReportAllocs()
	for b.Loop() {
		v.ClickAt(history.X+4, history.Y+4)
		v.Advance(400 * time.Millisecond)
		if s.page != pageHistory {
			b.Fatal("history not shown")
		}
		v.ClickAt(devices.X+4, devices.Y+4)
		v.Advance(400 * time.Millisecond)
		if s.page != pageDevices {
			b.Fatal("devices not shown")
		}
	}
}

func TestHistoryRowTextFollowsChanges(t *testing.T) {
	old := i18n.Language()
	t.Cleanup(func() { i18n.SetLanguage(old) })
	s := navigationPanel(1)
	s.page = pageHistory
	v := ui.NewTester(s.view, windowWidth, windowHeight)
	s.list[0].Name = "Office"
	v.Frame()
	if !v.HasText("发给 Office") {
		t.Fatal("stale peer label", v.Texts())
	}
	s.rows[0].Name, s.rows[0].Size = "notes.txt", 8000
	v.Frame()
	if !v.HasText("8 KB") || !v.HasText("更多操作：notes.txt") {
		t.Fatal("stale size or action label", v.Texts())
	}
	i18n.SetLanguage(i18n.English)
	v.Frame()
	if !v.HasText("To Office") || !v.HasText(i18n.Text("action.named", i18n.Text("action.moreActions"), "notes.txt")) {
		t.Fatal("stale locale", v.Texts())
	}
}

func TestRepeatedPageNavigation(t *testing.T) {
	s := navigationPanel(pageSize)
	s.ctx = t.Context()
	s.d = &browserService{folderService: &folderService{fakeService: testBackend(t)}}
	v := ui.NewTester(s.view, windowWidth, windowHeight)
	must(t, v.Click(i18n.Text("share.title")))
	for _, step := range []struct {
		key  ui.Key
		page int
	}{
		{ui.KeyUp, pageHistory}, {ui.KeyUp, pageFolders}, {ui.KeyUp, pageDevices},
		{ui.KeyDown, pageFolders}, {ui.KeyDown, pageHistory}, {ui.KeyDown, pageShare},
	} {
		v.Key(0, step.key)
		if s.page != step.page {
			t.Fatalf("got page %d, want %d, text focus %t", s.page, step.page, v.Focused("发送文本"))
		}
	}
}

func TestSidebarNavigationKeepsPageOpaque(t *testing.T) {
	const left = sidebarWidth + 1
	body := ui.Rect{X: left, W: windowWidth - left, H: windowHeight}
	for _, dark := range []bool{false, true} {
		for _, reduced := range []bool{false, true} {
			t.Run(fmt.Sprintf("dark=%t/reduced=%t", dark, reduced), func(t *testing.T) {
				s, v, _ := workspacePanel(t)
				s.prefs.ReducedMotion = reduced
				v.SetSize(windowWidth, windowHeight)
				v.SetDark(dark)
				v.SetVibrancy(true)
				must(t, v.Click(i18n.Text("nav.devices")))
				v.Advance(400 * time.Millisecond)
				devices := cloneRGBA(v.Image())

				var q queuedTaskRunner
				s.taskRunner = q.run
				poll := folderPoll(s)
				must(t, v.Click(i18n.Text("nav.folders")))
				if s.page != pageFolders || s.shownPage != pageDevices || len(q.jobs) == 0 {
					t.Fatal("expected to hold devices while folders load")
				}
				assertRectPixelsEqual(t, "devices on click", devices, v.Image(), body)
				v.Advance(16 * time.Millisecond)
				poll()
				v.Frame()
				assertRectPixelsEqual(t, "devices during load", devices, v.Image(), body)

				q.flush()
				v.Frame()
				if s.shownPage != pageFolders || !v.HasText("共享资料") {
					t.Fatal("missing folder overview", v.Texts())
				}
				folders := cloneRGBA(v.Image())
				v.Advance(64 * time.Millisecond)
				mid := v.Image()
				assertRectPixelsEqual(t, "folders during navigation", folders, mid, body)
				if !reduced && bytes.Equal(folders.Pix, mid.Pix) {
					t.Fatal("sidebar stopped animating")
				}
				v.Advance(400 * time.Millisecond)
				assertRectPixelsEqual(t, "settled folders", folders, v.Image(), body)

				v.Key(0, ui.KeyUp)
				assertRectPixelsEqual(t, "return to devices", devices, v.Image(), body)
			})
		}
	}
}

func TestHistoryScrollAcrossPages(t *testing.T) {
	for _, width := range []int{420, windowWidth} {
		t.Run(fmt.Sprint(width), func(t *testing.T) {
			s := navigationPanel(pageSize + 2)
			s.page, s.limit = pageHistory, pageSize
			s.refreshAt = time.Now().Add(4 * time.Second)
			v := ui.NewTester(s.view, width, 560)
			older := "更早"
			if width >= splitAt {
				older = "昨天"
			}
			if !v.HasText("今天") || !v.HasText(older) || v.HasText(s.rows[pageSize-1].Name) {
				t.Fatal("expected only nearby rows and their day headings")
			}
			row, ok := v.Find(s.rows[0].Name)
			if !ok {
				t.Fatal("missing first row")
			}
			v.Scroll(row.X+2, row.Y+2, 0, 1300)
			first, _ := s.historyScroll.Visible()
			if first == 0 {
				t.Fatal("did not scroll")
			}
			must(t, v.Click(i18n.Text("share.title")))
			must(t, v.Click("传输记录"))
			if got, _ := s.historyScroll.Visible(); got != first || s.refreshAt.IsZero() {
				t.Fatalf("return to history lost position or forced a reload: %d -> %d", first, got)
			}
			v.Scroll(row.X+2, row.Y+2, 0, 10000)
			must(t, v.Click("显示更多"))
			v.Scroll(row.X+2, row.Y+2, 0, 10000)
			last := s.rows[pageSize+1]
			if !v.HasText(last.Name) || v.HasText("显示更多") || !s.refreshAt.IsZero() {
				t.Fatal("next page was not loaded", v.Texts())
			}
			must(t, v.ClickWith(ui.Cmd, last.Name))
			if !s.selection[last.ID] {
				t.Fatal("wrong selection after paging")
			}
			must(t, v.Click("已发送"))
			if !v.HasText(s.rows[0].Name) || s.selection != nil || s.limit != pageSize {
				t.Fatal("filter did not reset the list")
			}
		})
	}
}

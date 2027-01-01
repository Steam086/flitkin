package gui

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/jpeg"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"flitkin/internal/api"
	"flitkin/internal/i18n"
)

type historyCoverService struct {
	*fakeService
	data     []byte
	requests [][]string
	ctx      context.Context
}

func (d *historyCoverService) HistoryThumbnails(ctx context.Context, ids []string) ([][]byte, error) {
	d.ctx = ctx
	d.requests = append(d.requests, slices.Clone(ids))
	result := make([][]byte, len(ids))
	for i, id := range ids {
		if id != "unsupported" {
			result[i] = d.data
		}
	}
	return result, nil
}

func historyCoverFixture(t *testing.T) (*panel, *historyCoverService, api.Snapshot) {
	t.Helper()
	var data bytes.Buffer
	must(t, jpeg.Encode(&data, image.NewRGBA(image.Rect(0, 0, 160, 90)), nil))
	d := &historyCoverService{fakeService: testBackend(t), data: data.Bytes()}
	s := newPanel(t.Context(), d)
	s.page, s.limit = pageHistory, pageSize
	for i, name := range []string{"photo.jpg", "movie.mp4", "unsupported.heic", "text.txt", "temporary.png", "missing.jpg"} {
		r := api.Transfer{ID: name, Name: name, Direction: received, Status: confirmed, At: time.Now(), Size: int64(data.Len()), Path: filepath.Join(d.dir, name)}
		switch i {
		case 1:
			r.Direction, r.Pin = sent, "tablet"
		case 2:
			r.ID = "unsupported"
		case 4:
			r.Temporary = true
		case 5:
			r.Missing = true
		}
		d.rows = append(d.rows, r)
		s.rows = append(s.rows, transfer(r))
	}
	return s, d, api.Snapshot{Capabilities: []string{api.HistoryThumbnails}}
}

func TestHistoryThumbnailsAcrossFrames(t *testing.T) {
	for _, width := range []int{420, windowWidth} {
		t.Run(fmt.Sprint(width), func(t *testing.T) {
			s, d, state := historyCoverFixture(t)
			var q queuedAsyncTasks
			s.taskRunner, s.prefs.ReducedMotion = q.runner, width == 420
			v := ui.NewTester(s.view, width, 560)
			v.SetDark(width == 420)
			v.Advance(time.Second)
			name, ok := v.Find(s.rows[0].Name)
			glyph := ui.Rect{X: name.X - 44, Y: name.Y, W: 44, H: compactHeight}
			if !ok || len(q.jobs) != 0 || !containsColor(v, glyph, folderPaletteByID("teal").icon(width == 420)) {
				t.Fatal("older daemon did not retain image icon fallback")
			}
			s.applySnapshot(state)
			v.Frame()
			v.Advance(16 * time.Millisecond)
			if len(q.jobs) != 0 {
				t.Fatal("decoded before the visible range settled")
			}
			if pending, ok := v.Find(s.rows[0].Name); !ok || pending != name {
				t.Fatal("enabling thumbnails moved the filename", name, pending)
			}
			v.Advance(200 * time.Millisecond)
			if len(q.jobs) != 1 {
				t.Fatal("expected one visible batch", len(q.jobs))
			}
			r := s.rows[0]
			action, ok := v.Find(i18n.Text("action.named", revealLabel(), r.Name))
			if !ok {
				t.Fatal("missing reveal action")
			}
			before := cloneRGBA(v.Image())
			s.applySnapshot(state)
			v.Advance(16 * time.Millisecond)
			assertRectPixelsEqual(t, "pending reveal", before, v.Image(), action)
			q.flushOne()
			v.Frame()
			if len(d.requests) != 1 || !slices.Equal(d.requests[0], []string{r.ID, s.rows[1].ID, "unsupported"}) || s.covers.images[r.historyKey()] == nil || s.covers.images[s.rows[1].historyKey()] == nil || s.covers.images[s.rows[2].historyKey()] != nil || bytes.Equal(before.Pix, v.Image().Pix) {
				t.Fatal("wrong records or media fallback", d.requests)
			}
			assertRectPixelsEqual(t, "loaded reveal", before, v.Image(), action)
			s.applySnapshot(state)
			v.Frame()
			v.Advance(time.Second)
			if len(q.jobs) != 0 {
				t.Fatal("repeated media or unsupported format request")
			}
			s.prefs.HideArtwork = true
			v.Frame()
			v.Advance(time.Second)
			if len(s.covers.images) != 0 || len(q.jobs) != 0 {
				t.Fatal("preference retained history images or started IPC")
			}
		})
	}
}

func TestHistoryThumbnailScrollBack(t *testing.T) {
	for _, width := range []int{420, windowWidth} {
		t.Run(fmt.Sprint(width), func(t *testing.T) {
			s, d, state := historyCoverFixture(t)
			photo, movie := s.rows[0], s.rows[1]
			s.rows = []transfer{photo}
			for i := range 10 {
				name := fmt.Sprintf("note-%d.txt", i)
				s.rows = append(s.rows, transfer{ID: name, Name: name, At: photo.At})
			}
			s.rows = append(s.rows, movie)
			s.applySnapshot(state)
			var q queuedAsyncTasks
			s.taskRunner, s.prefs.ReducedMotion = q.runner, width == 420
			v := ui.NewTester(s.view, width, 560)
			v.SetDark(width == 420)
			v.Advance(time.Second)
			if !q.flushOne() || s.covers.images[photo.historyKey()] == nil {
				t.Fatal("first thumbnail did not load")
			}
			v.Frame()
			name, ok := v.Find(photo.Name)
			if !ok {
				t.Fatal("missing photo row")
			}
			before := cloneRGBA(v.Image())
			s.historyScroll.ScrollToEnd()
			v.Frame()
			v.Advance(time.Second)
			if first, _ := s.historyScroll.Visible(); first == 0 || !q.flushOne() || s.covers.images[movie.historyKey()] == nil {
				t.Fatal("did not load the next visible thumbnail", first, d.requests)
			}
			v.Frame()
			s.historyScroll.ScrollTo(0, ui.Start)
			v.Frame()
			thumb := ui.Rect{X: name.X - 44, Y: name.Y, W: 44, H: 28}
			assertRectPixelsEqual(t, "returning thumbnail", before, v.Image(), thumb)
			v.Advance(16 * time.Millisecond)
			assertRectPixelsEqual(t, "pending thumbnail", before, v.Image(), thumb)
			assertRectPixelsEqual(t, "photo name", before, v.Image(), name)
			v.Advance(time.Second)
			if len(q.jobs) != 0 || len(d.requests) != 2 {
				t.Fatal("requested a previously loaded thumbnail again", d.requests)
			}
		})
	}
}

func TestHistoryThumbnailsDiscardLateWork(t *testing.T) {
	for _, change := range []string{"filter", "navigate", "hidden", "disabled", "capability", "deleted", "version"} {
		t.Run(change, func(t *testing.T) {
			s, d, state := historyCoverFixture(t)
			s.applySnapshot(state)
			var apply func()
			s.taskRunner = func(work func(func(func()))) { work(func(done func()) { apply = done }) }
			v := ui.NewTester(s.view, windowWidth, windowHeight)
			v.Advance(time.Second)
			if apply == nil || d.ctx == nil {
				t.Fatal("missing in-flight batch")
			}
			old := s.rows[0].historyKey()
			switch change {
			case "filter":
				must(t, v.Click(i18n.Text("history.sent")))
			case "navigate":
				must(t, v.Click(i18n.Text("share.title")))
			case "hidden":
				v.SetWindowHidden(true)
			case "disabled":
				s.prefs.HideArtwork = true
			case "capability":
				s.applySnapshot(api.Snapshot{})
			case "deleted":
				s.finishDelete(map[string]bool{s.rows[0].ID: true}, 1)
			case "version":
				s.rows[0].FileVersion = "replacement"
			}
			v.Frame()
			v.Advance(16 * time.Millisecond)
			if d.ctx.Err() == nil {
				t.Fatal("did not cancel old request")
			}
			apply()
			v.Frame()
			if _, ok := s.covers.images[old]; ok || len(s.covers.images) != 0 {
				t.Fatal("late image was published")
			}
		})
	}
}

func TestHistoryThumbnailsVisibleRowsOnly(t *testing.T) {
	s, d, state := historyCoverFixture(t)
	s.rows = nil
	for i := range pageSize {
		name := fmt.Sprintf("%03d.jpg", i)
		s.rows = append(s.rows, transfer{ID: name, Name: name, Direction: received, Status: confirmed, At: time.Now(), Path: filepath.Join(d.dir, name), Size: 64})
	}
	s.applySnapshot(state)
	v := ui.NewTester(s.view, 420, 1050)
	v.Advance(time.Second)
	v.Frame()
	v.Advance(time.Second)
	first, last := s.historyScroll.Visible()
	if len(d.requests) < 2 || last >= len(s.rows)-1 {
		t.Fatal("expected multiple visible batches", first, last, d.requests)
	}
	for _, ids := range d.requests {
		if len(ids) > api.HistoryThumbnailLimit {
			t.Fatal("unbounded request", ids)
		}
		for _, id := range ids {
			if !slices.ContainsFunc(s.rows[first:last+1], func(r transfer) bool { return r.ID == id }) {
				t.Fatal("offscreen request", id)
			}
		}
	}
	firstKey := s.rows[0].historyKey()
	if s.covers.images[firstKey] == nil {
		t.Fatal("first image missing")
	}
	s.historyScroll.ScrollTo(pageSize-1, ui.End)
	v.Frame()
	v.Advance(time.Second)
	if _, ok := s.covers.images[firstKey]; ok || len(s.covers.images) > pageSize {
		t.Fatal("offscreen cache retained stale images")
	}
}

func TestHistoryRefreshInvalidatesReplacedFile(t *testing.T) {
	s, d, state := historyCoverFixture(t)
	r := &d.rows[0]
	must(t, os.WriteFile(r.Path, d.data, 0600))
	r.At = time.Now()
	s.refresh(t.Context(), d)
	r.FileVersion = s.rows[0].FileVersion
	s.applySnapshot(state)
	v := ui.NewTester(s.view, windowWidth, windowHeight)
	v.Advance(time.Second)
	v.Frame()
	old := s.rows[0].historyKey()
	if old.version == "" || s.covers.images[old] == nil {
		t.Fatal("missing baseline preview")
	}
	must(t, os.Rename(r.Path, r.Path+".old"))
	must(t, os.WriteFile(r.Path, d.data, 0600))
	h := s.historyPanel
	h.refresh(t.Context(), d)
	if !s.finishHistoryRefresh(&h, time.Now()) || !s.changedFiles[r.ID] {
		t.Fatal("missed version-only change")
	}
	v.Frame()
	v.Advance(time.Second)
	if _, ok := s.covers.images[old]; ok || len(d.requests) != 1 {
		t.Fatal("reused or requested a changed file", d.requests)
	}
}

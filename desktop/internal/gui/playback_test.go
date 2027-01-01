package gui

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"flitkin/internal/api"
	"flitkin/internal/i18n"
	"flitkin/internal/player"
	"github.com/egoist/mygo/ui"
)

type playbackService struct {
	*browserService
	trail             []api.FolderItem
	started           []api.FolderItem
	stopped           []string
	startErr, stopErr error
}

func (f *playbackService) Remote(_ context.Context, _ string, q api.RemoteRequest) (api.FolderPage, error) {
	return api.FolderPage{Trail: f.trail, Route: "Tailscale", Media: true}, nil
}
func (f *playbackService) StartPlayback(pin string, item api.FolderItem) (api.PlaybackStart, error) {
	f.started = append(f.started, item)
	if f.startErr != nil {
		return api.PlaybackStart{}, f.startErr
	}
	return api.PlaybackStart{Playback: api.Playback{ID: "active", Pin: pin, Name: item.Name, State: api.PlayerWaiting}, URL: "http://127.0.0.1:5555/test/video.mp4"}, nil
}
func (f *playbackService) StopPlayback(id string) error {
	f.stopped = append(f.stopped, id)
	return f.stopErr
}

func TestLibraryPlaybackNeverSubmitsDownload(t *testing.T) {
	video := api.FolderItem{ID: "fresh", Name: "film.mp4", Size: 1 << 30, Modified: 42}
	f := &playbackService{browserService: &browserService{folderService: &folderService{fakeService: &fakeService{}}}, trail: []api.FolderItem{{ID: "grant", Size: -1}, video}}
	s := newPanel(t.Context(), f)
	v := &remoteBrowser{peer: device{Pin: "peer"}, library: &libraryView{mode: "action.search"}}
	s.browser = v
	s.openResult(v, "/Movies/film.mp4", "grant", false, &api.RemoteMatch{Size: video.Size, Modified: 42}, "action.play")
	if f.batch.Kind != "" {
		t.Fatalf("play submitted a %s batch", f.batch.Kind)
	}
}

func TestLibraryVideoNameRechecksBeforePlaying(t *testing.T) {
	for _, favorite := range []bool{true, false} {
		s, v, d := mediaPanelTest(t, 1080, 680)
		s.prefs.ReducedMotion = true
		video := d.page.Items[1]
		video.ID = "fresh"
		d.trail = []api.FolderItem{{ID: "root", Name: "Movies", Size: -1}, video}
		path := "/Movies/" + video.Name
		view := &libraryView{mode: "action.search", query: "walk", last: "walk"}
		name := video.Name
		if favorite {
			view.mode, name = "favorite.title", path
			view.favorites = []api.Favorite{{ID: "fav", Path: path, GrantID: "root"}}
		} else {
			view.page.Matches = []api.RemoteMatch{{Path: path, GrantID: "root", Size: video.Size, Modified: video.Modified}}
		}
		s.browser.library = view
		v.Frame()
		v.Advance(250 * time.Millisecond)
		title, ok := v.Find(name)
		if !ok {
			t.Fatalf("missing title %q: %v", name, v.Texts())
		}
		var tasks queuedAsyncTasks
		s.taskRunner = tasks.runner
		peer, ok := v.Find("Studio")
		if !ok {
			t.Fatal("missing peer label", v.Texts())
		}
		before := cloneRGBA(v.Image())
		stable := func() {
			t.Helper()
			v.Frame()
			v.Advance(16 * time.Millisecond)
			assertRectPixelsEqual(t, "peer during video lookup", before, v.Image(), peer)
		}
		click := func() { v.ClickAt(title.X+6, title.Y+title.H/2) }
		click()
		stable()
		click()
		if len(tasks.jobs) != 1 || len(d.started) != 0 {
			t.Fatal("expected one pending lookup", len(tasks.jobs))
		}
		for tasks.flushOne() {
			stable()
		}
		if len(d.started) != 1 || d.started[0] != video || s.viewer != nil || s.browser.library != view || d.batch.Kind != "" {
			t.Fatalf("favorite=%v: play did not revalidate the selected video", favorite)
		}
		if !favorite {
			must(t, v.Click(i18n.Text("action.locateName", path)))
			v.Advance(16 * time.Millisecond)
			for tasks.flushOne() {
				v.Frame()
			}
			if len(d.started) != 1 || s.browser.library != nil || s.browser.highlight != video.Name {
				t.Fatal("locating a video also played it or lost its folder", v.Texts())
			}
		}
	}
}

func TestMediaLibraryChecksFreshHandleAndFile(t *testing.T) {
	for _, favorite := range []bool{true, false} {
		for _, change := range []string{"", "size", "time", "root", "drop", "type"} {
			s, _, d := mediaPanelTest(t, 1080, 680)
			video := d.page.Items[1]
			v := s.browser
			v.library = &libraryView{mode: "action.search"}
			match := &api.RemoteMatch{Path: "/Movies/" + video.Name, GrantID: "root", Size: video.Size, Modified: video.Modified}
			path := match.Path
			if favorite {
				match = nil
				v.library.mode = "favorite.title"
			}
			video.ID = "new"
			root := api.FolderItem{ID: "root", Name: "Movies", Size: -1, RootAccess: 1, Resume: true}
			switch change {
			case "size":
				video.Size++
			case "time":
				video.Modified++
			case "root":
				root.ID = "other"
			case "drop":
				root.RootAccess = api.RootAccessCode(api.DropOnly)
			case "type":
				video.Name = "photo.png"
			}
			d.trail = []api.FolderItem{root, video}
			s.openResult(v, path, "root", false, match, "action.play")
			play := change == "" || favorite && (change == "size" || change == "time")
			if d.batch.Kind != "" || v.library == nil || play != (len(d.started) == 1) || play && d.started[0] != video {
				t.Fatal(favorite, change, d.batch, d.started)
			}
		}
	}
}

func TestPlaybackAcrossFramesAndStalePolls(t *testing.T) {
	s, v, d := mediaPanelTest(t, 1080, 680)
	s.prefs.ReducedMotion = true
	v.Advance(300 * time.Millisecond)
	v.Move(1, 1)
	v.Frame()
	task := new(queuedAsyncTasks)
	s.taskRunner = task.runner
	item := d.page.Items[1]
	st := api.Snapshot{Devices: s.list, Capabilities: []string{api.FolderMedia, api.VideoPlayback, api.RemoteTree}, States: map[string]api.Presence{}}
	for _, peer := range s.list {
		st.States[peer.Pin] = api.Presence{Online: true}
	}
	oldGen := s.deviceGen.Load()
	before := cloneRGBA(v.Image())
	sibling, ok := v.Find(d.page.Items[0].Name)
	if !ok {
		t.Fatal("missing sibling")
	}
	stable := func() {
		t.Helper()
		v.Frame()
		v.Advance(16 * time.Millisecond)
		r, ok := v.Find(d.page.Items[0].Name)
		if !ok || r != sibling {
			t.Fatal("unrelated file moved", r, sibling)
		}
		assertRectPixelsEqual(t, "sibling filename", before, v.Image(), sibling)
	}
	play := i18n.Text("media.playCover", item.Name)
	must(t, v.Click(play))
	s.choosePlayer(mediaOrigin{browser: s.browser}, item, false)
	stable()
	if s.picker == nil || !s.picker.loading || len(task.jobs) != 1 {
		t.Fatal("duplicate player discovery")
	}
	task.flushOne()
	stable()
	if !s.playbackPending || len(task.jobs) != 1 || len(d.started) != 0 {
		t.Fatal("launch did not queue")
	}
	s.applyPolledSnapshot(st, s.deviceGen.Load())
	if s.playback != nil {
		t.Fatal("spurious player")
	}
	task.flushOne()
	stable()
	if s.playback == nil || len(d.started) != 1 || s.picker != nil {
		t.Fatal("player not launched")
	}
	s.applyPolledSnapshot(st, oldGen)
	stable()
	if s.playback == nil {
		t.Fatal("late snapshot hid a new session")
	}
	st.Playback = s.playback
	d.stopErr = errors.New("offline")
	stop := i18n.Text("playback.stop")
	must(t, v.Click(stop))
	s.stopPlayback()
	stable()
	if !s.playbackPending || len(task.jobs) != 1 || s.playback == nil {
		t.Fatal("stop must retain the bar while pending")
	}
	task.flushOne()
	stable()
	if s.playback == nil || !v.HasText(i18n.Text("playback.stopFailed")) || s.playbackPending {
		t.Fatal("lost retry after failed stop", v.Texts())
	}
	d.stopErr = nil
	must(t, v.Click(stop))
	oldGen = s.deviceGen.Load()
	task.flushOne()
	s.applyPolledSnapshot(st, oldGen)
	stable()
	if s.playback != nil || len(d.stopped) != 2 {
		t.Fatal("late poll restored a stopped session")
	}
	s.applySnapshot(st)
	if s.playback == nil {
		t.Fatal("reopened window could not recover playback")
	}
	s.page = pageDevices
	v.Frame()
	if _, ok := v.Access(stop); !ok {
		t.Fatal("devices have no stop control")
	}
}

func TestFailedPlayerAndPreference(t *testing.T) {
	s, v, d := mediaPanelTest(t, 420, 560)
	origin, item := s.mediaOrigin(s.browser), d.page.Items[1]
	s.prefs.Player = "ask"
	s.prefs.ReducedMotion = true
	var selected string
	s.launchPlayer = func(a player.App, link string) error {
		selected = a.ID
		if !strings.HasPrefix(link, "http://127.0.0.1:") {
			t.Fatal("not a local player link")
		}
		if a.ID == "mpv" {
			return errors.New("cannot access " + link)
		}
		return nil
	}
	s.choosePlayer(origin, item, false)
	v.Frame()
	if s.picker == nil || s.picker.opening || len(d.started) != 0 {
		t.Fatal("did not ask")
	}
	must(t, v.Click(i18n.Text("player.save")))
	must(t, v.Click("mpv"))
	if selected != "mpv" || len(d.stopped) != 1 || s.playback != nil || d.batch.Kind != "" || s.prefs.Player != "ask" || !v.HasText(i18n.Text("player.failed")) || v.HasText("127.0.0.1") {
		t.Fatal("unsafe failure state", v.Texts())
	}
	must(t, v.Click("VLC"))
	if selected != "vlc" || s.playback == nil || s.prefs.Player != "vlc" || loadUIPrefs(filepath.Dir(s.prefs.path)).Player != "vlc" {
		t.Fatal("missing player preference")
	}
	s.choosePlayer(origin, d.page.Items[3], false)
	v.Frame()
	if s.picker == nil || s.picker.replace == nil || len(d.started) != 2 {
		t.Fatal("silently switched streams")
	}
	must(t, v.Click(i18n.Text("action.cancel")))
	if s.picker != nil || len(d.stopped) != 1 || s.playback.Name != item.Name {
		t.Fatal("cancel stopped active video")
	}
	s.choosePlayer(origin, d.page.Items[3], false)
	v.Frame()
	must(t, v.Click(i18n.Text("player.confirm")))
	if s.playback.Name != d.page.Items[3].Name || len(d.stopped) != 2 || len(d.started) != 3 {
		t.Fatal("switch did not replace session")
	}
}

func TestPlaybackOldServiceAndMissingPlayer(t *testing.T) {
	s, v, d := mediaPanelTest(t, 420, 560)
	item := d.page.Items[1]
	s.prefs.ReducedMotion = true
	s.playbackCap = false
	v.Advance(300 * time.Millisecond)
	if v.HasText(i18n.Text("media.hintShort")) || v.HasText(i18n.Text("media.hint")) {
		t.Fatal("a legacy daemon promises video playback", v.Texts())
	}
	must(t, v.Click(i18n.Text("media.playCover", item.Name)))
	v.Frame()
	if !v.HasText(i18n.Text("player.old")) || len(d.started) > 0 || d.batch.Kind != "" {
		t.Fatal(v.Texts())
	}
	v.Key(0, ui.KeyEscape)
	s.playbackCap = true
	s.prefs.Player = "removed-player"
	s.choosePlayer(s.mediaOrigin(s.browser), item, false)
	v.Frame()
	if !v.HasText(i18n.Text("player.missing")) || len(d.started) > 0 || d.batch.Kind != "" {
		t.Fatal("missing preference was ignored", v.Texts())
	}
	must(t, v.Click(i18n.Text("action.download")))
	if d.batch.Kind != api.Download || len(d.batch.Items) != 1 || d.batch.Items[0] != item || len(d.started) > 0 {
		t.Fatal("explicit download failed", d.batch)
	}
}

func TestPendingDiscoveryRetiresWithFolder(t *testing.T) {
	s, _, d := mediaPanelTest(t, 1080, 680)
	q := new(queuedAsyncTasks)
	s.taskRunner = q.runner
	s.choosePlayer(s.mediaOrigin(s.browser), d.page.Items[1], false)
	s.browser.stack = s.browser.stack[:1]
	s.browser.page = api.FolderPage{}
	s.readRemote(s.browser)
	for q.flushOne() {
	}
	if s.picker != nil || len(d.started) > 0 || s.playback != nil {
		t.Fatal("started a film after navigating away")
	}
}

func TestPendingLaunchCancelledByEscape(t *testing.T) {
	s, v, d := mediaPanelTest(t, 1080, 680)
	mockVideo(s)
	s.previewMedia(s.mediaOrigin(s.browser), d.page.Items[1])
	v.Frame()
	q := new(queuedAsyncTasks)
	s.taskRunner = q.runner
	s.playHere(s.mediaOrigin(s.browser), d.page.Items[1])
	v.Frame()
	v.Key(0, ui.KeyEscape)
	for q.flushOne() {
	}
	if s.viewer != nil || s.picker != nil || s.playback != nil || len(d.started) > 0 {
		t.Fatal("closing preview reopened a movie that was still starting")
	}
}

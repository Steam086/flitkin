package gui

import (
	"context"
	"errors"
	"image"
	"image/color"
	"image/draw"
	"testing"
	"time"

	"flitkin/internal/api"
	"flitkin/internal/i18n"
	"flitkin/internal/player"
	"github.com/egoist/mygo/ui"
)

type testMovie struct {
	frame image.Image
	seeks chan time.Duration
}

func (*testMovie) Duration() time.Duration { return 2 * time.Minute }
func (*testMovie) Rewind() error           { return nil }
func (m *testMovie) Next() (ui.VideoFrame, error) {
	return ui.VideoFrame{Image: m.frame, Duration: time.Second}, nil
}
func (m *testMovie) Seek(d time.Duration) (time.Duration, error) { m.seeks <- d; return d, nil }

func mockVideo(s *panel) *testMovie {
	frame := image.NewRGBA(image.Rect(0, 0, 320, 180))
	draw.Draw(frame, frame.Bounds(), image.NewUniform(color.RGBA{29, 66, 102, 255}), image.Point{}, draw.Src)
	d := &testMovie{frame: frame, seeks: make(chan time.Duration, 16)}
	s.openVideo = func(string) (*ui.VideoPlayer, error) { return ui.NewVideoPlayer(d) }
	return d
}

func TestMovieControlsAndExit(t *testing.T) {
	for _, width := range []int{420, 1080} {
		s, v, d := mediaPanelTest(t, width, 560)
		data := mockVideo(s)
		s.prefs.ReducedMotion = true
		item := d.page.Items[1]
		s.previewMedia(s.mediaOrigin(s.browser), item)
		v.Frame()
		must(t, v.Click(i18n.Text("player.here")))
		if s.viewer == nil || s.viewer.movie == nil || s.playback == nil {
			t.Fatal("no in-window player", v.Texts())
		}
		m := s.viewer.movie
		p := m.player
		if !p.Playing() || d.batch.Kind != "" || len(d.started) != 1 {
			t.Fatal("unexpected startup")
		}
		v.Key(0, ui.KeySpace)
		if s.viewer == nil || s.picker != nil || p.Playing() {
			t.Fatal("first space did not pause the movie")
		}
		v.Key(0, ui.KeySpace)
		must(t, v.Click(i18n.Text("player.pause")))
		if p.Playing() {
			t.Fatal("pause button failed")
		}
		v.Key(0, ui.KeySpace)
		if !p.Playing() {
			t.Fatal("space did not resume")
		}
		must(t, v.Click(i18n.Text("player.mute")))
		if !p.Muted() {
			t.Fatal("mute failed")
		}
		v.Key(0, ui.KeyM)
		if p.Muted() {
			t.Fatal("shortcut did not unmute")
		}
		seek, ok := v.Access(i18n.Text("player.seek"))
		r := seek.Bounds
		if !ok || r.W < 80 || r.X+r.W > float32(width) || r.Y+r.H > 560 {
			t.Fatal("unusable scrubber", r)
		}
		v.ClickAt(r.X+r.W*.5, r.Y+r.H*.5)
		select {
		case at := <-data.seeks:
			if at < 58*time.Second || at > 62*time.Second {
				t.Fatal("wrong scrub target", at)
			}
		case <-time.After(time.Second):
			t.Fatal("click did not seek")
		}
		must(t, v.Click(i18n.Text("player.full")))
		if !m.full {
			t.Fatal("no full screen")
		}
		v.Key(0, ui.KeyEscape)
		if s.viewer == nil || m.full || len(d.stopped) != 0 {
			t.Fatal("escape should restore window")
		}
		v.Key(0, ui.KeyEscape)
		if s.viewer != nil || s.playback != nil || len(d.stopped) != 1 || len(s.browser.stack) != 2 {
			t.Fatal("closing movie left the stream or navigated away")
		}
	}
}

func TestMovieAutomaticFallbackAndSwitch(t *testing.T) {
	s, v, d := mediaPanelTest(t, 1080, 680)
	mockVideo(s)
	s.prefs.ReducedMotion = true
	discover := s.discoverPlayers
	s.discoverPlayers = func(context.Context, string) []player.App { return nil }
	s.choosePlayer(s.mediaOrigin(s.browser), d.page.Items[1], false)
	v.Frame()
	if s.viewer == nil || s.viewer.movie == nil {
		t.Fatal("no native fallback", v.Texts())
	}
	s.discoverPlayers = discover
	must(t, v.Click(i18n.Text("player.other")))
	if s.viewer.movie.player.Playing() {
		t.Fatal("playing behind app chooser")
	}
	v.Key(0, ui.KeyEscape)
	if s.picker != nil || s.viewer == nil || !s.viewer.movie.player.Playing() {
		t.Fatal("cancel did not resume")
	}
	must(t, v.Click(i18n.Text("player.other")))
	must(t, v.Click("VLC"))
	if s.viewer != nil || s.playback == nil || len(d.stopped) != 1 || len(d.started) != 2 {
		t.Fatal("switch left two players", v.Texts())
	}
}

func TestMovieSessionFailure(t *testing.T) {
	s, v, d := mediaPanelTest(t, 1080, 680)
	mockVideo(s)
	s.prefs.Player = builtInPlayer
	s.choosePlayer(s.mediaOrigin(s.browser), d.page.Items[1], false)
	v.Frame()
	s.playback.Problem = "ACCESS_LOST"
	v.Frame()
	if s.viewer == nil || s.viewer.movie != nil || len(d.stopped) != 1 || !v.HasText(i18n.Text("playback.access")) {
		t.Fatal("lost access did not close the decoder", v.Texts())
	}
	s.closeViewer()
	s.openVideo = func(string) (*ui.VideoPlayer, error) { return nil, errors.New("system player unsupported") }
	s.playHere(s.mediaOrigin(s.browser), d.page.Items[1])
	v.Frame()
	if len(d.stopped) != 2 || s.playback != nil || d.batch.Kind != "" || !v.HasText(i18n.Text("player.decode")) {
		t.Fatal("did not clean up failed decoder", v.Texts())
	}
}

func TestWindowExitsDuringMovieLaunch(t *testing.T) {
	s, _, d := mediaPanelTest(t, 1080, 680)
	mockVideo(s)
	s.taskRunner = func(work func(func(func()))) { work(func(func()) {}) }
	s.playHere(s.mediaOrigin(s.browser), d.page.Items[1])
	s.closeWindowMovie()
	if len(d.started) != 1 || len(d.stopped) != 1 || d.stopped[0] != "active" {
		t.Fatal("orphaned local video session")
	}
}

func TestMovieTimes(t *testing.T) {
	if videoTime(5*time.Second, false) != "00:05" || videoTime(time.Hour+time.Minute*2+time.Second*7, true) != "1:02:07" || videoTime(-time.Minute, false) != "00:00" {
		t.Fatal("incorrect video clock")
	}
	if playerName(builtInPlayer) != i18n.Text("player.builtin") {
		t.Fatal("unlabeled built-in player")
	}
	if playbackLabel(&api.Playback{Problem: "PLAYER_TIMEOUT"}) != "playback.timeout" {
		t.Fatal("timeout not explained")
	}
}

func TestMoviePictureClickAndSkip(t *testing.T) {
	s, v, d := mediaPanelTest(t, 1080, 680)
	data := mockVideo(s)
	s.playHere(s.mediaOrigin(s.browser), d.page.Items[1])
	v.Frame()
	p := s.viewer.movie.player
	v.ClickAt(540, 340)
	if p.Playing() {
		t.Fatal("clicking picture did not pause")
	}
	v.ClickAt(540, 340)
	if !p.Playing() {
		t.Fatal("clicking play overlay did not resume")
	}
	v.Key(0, ui.KeyRight)
	select {
	case at := <-data.seeks:
		if at < 10*time.Second || at > 11*time.Second {
			t.Error(at)
		}
	case <-time.After(time.Second):
		t.Error("no keyboard seek")
	}
	s.closeViewer()
}

func TestMovieLaunchFailureOffersAnotherPlayer(t *testing.T) {
	s, v, d := mediaPanelTest(t, 1080, 680)
	s.openVideo = func(string) (*ui.VideoPlayer, error) { return nil, errors.New("no codec") }
	s.prefs.ReducedMotion = true
	s.playHere(s.mediaOrigin(s.browser), d.page.Items[1])
	v.Frame()
	if _, ok := v.Access("VLC"); !ok {
		must(t, v.Click(i18n.Text("player.other")))
	}
	must(t, v.Click("VLC"))
	if len(d.started) != 2 || len(d.stopped) != 1 || d.batch.Kind != "" || s.playback == nil {
		t.Fatal("could not switch to VLC after decoder failure")
	}
}
func TestMovieFullscreenControlsOverlayAndIdle(t *testing.T) {
	s, v, d := mediaPanelTest(t, 1080, 680)
	s.prefs.ReducedMotion = true
	mockVideo(s)
	s.playHere(s.mediaOrigin(s.browser), d.page.Items[1])
	defer s.closeViewer()
	v.Frame()
	v.Move(300, 180)
	v.Key(0, ui.KeyF)
	v.Frame()
	m := s.viewer.movie
	if !m.full {
		t.Fatal("F did not enter full screen")
	}
	for deadline := time.Now().Add(time.Second); !m.player.Ready(); {
		if time.Now().After(deadline) {
			t.Fatal("missing video frame")
		}
		v.Advance(16 * time.Millisecond)
	}
	seek := i18n.Text("player.seek")
	if _, ok := v.Access(seek); !ok {
		t.Fatal("missing seek control in full screen")
	}
	before := cloneRGBA(v.Image())
	v.Advance(3 * time.Second)
	v.Frame()
	if _, ok := v.Access(seek); ok {
		t.Fatal("playback controls stayed on screen")
	}
	assertRectPixelsEqual(t, "hiding controls moved the movie", before, v.Image(), ui.Rect{X: 280, Y: 14, W: 180, H: 100})
	v.Move(420, 260)
	v.Frame()
	if _, ok := v.Access(seek); !ok {
		t.Fatal("moving pointer did not reveal controls")
	}
	v.Key(0, ui.KeySpace)
	v.Advance(3 * time.Second)
	if _, ok := v.Access(seek); !ok || m.player.Playing() {
		t.Fatal("paused controls hidden")
	}
	v.Key(0, ui.KeyEscape)
	v.Key(0, ui.KeySpace)
	v.Advance(3 * time.Second)
	if _, ok := v.Access(seek); !ok || m.full || !m.player.Playing() {
		t.Fatal("window controls hidden")
	}
}

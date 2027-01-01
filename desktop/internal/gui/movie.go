package gui

import (
	"fmt"
	"time"

	"flitkin/internal/api"
	"flitkin/internal/i18n"
	"flitkin/internal/player"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/video"
)

const builtInPlayer = "flitkin"

func localPlayer() player.App {
	return player.App{ID: builtInPlayer, Name: playerName(builtInPlayer)}
}

type inlineMovie struct {
	id                  string
	player              *ui.VideoPlayer
	full, enteredFull   bool
	waitAt, hideAt      time.Time
	pointer             ui.Point
	scrubbing, remember bool
	target              float64
}

func (s *panel) beginMovie(p *playerPicker, start api.PlaybackStart) bool {
	if !player.ValidURL(start.URL) {
		return false
	}
	open := s.openVideo
	if open == nil {
		open = video.OpenURL
	}
	videoPlayer, err := open(start.URL)
	if err != nil || videoPlayer == nil {
		return false
	}
	if s.viewer == nil {
		s.viewer = newMediaViewer(p.origin, p.item)
	}
	m := s.viewer
	m.stopRead()
	m.loading, m.message = false, ""
	m.movie = &inlineMovie{id: start.Playback.ID, player: videoPlayer, remember: p.remember}
	return true
}

func (s *panel) endMovie(m *mediaViewer, stop bool) {
	movie := m.movie
	if movie == nil {
		return
	}
	if movie.full {
		movie.toggleFull(s)
	}
	movie.player.Close()
	m.movie = nil
	if stop && s.playback != nil && s.playback.ID == movie.id {
		s.stopPlayback()
	}
}

// Called after worker shutdown, including when the window closed during launch.
func (s *panel) closeWindowMovie() {
	if m := s.viewer; m != nil && m.movie != nil {
		m.movie.player.Close()
	}
	if service, ok := s.d.(api.PlaybackService); ok && s.windowStreamID != "" {
		service.StopPlayback(s.windowStreamID)
	}
}

func (movie *inlineMovie) toggleFull(s *panel) {
	movie.full = !movie.full
	movie.hideAt = time.Time{}
	if s.win == nil {
		return
	}
	if movie.full {
		movie.enteredFull = !s.win.IsFullScreen()
		if movie.enteredFull {
			s.win.SetFullScreen(true)
		}
	} else if movie.enteredFull {
		s.win.SetFullScreen(false)
		movie.enteredFull = false
	}
}

func (movie *inlineMovie) toggle() {
	if movie.player.Playing() {
		movie.player.Pause()
	} else {
		movie.player.Play()
	}
}

func (movie *inlineMovie) jump(delta time.Duration) {
	p := movie.player
	if length := p.Duration(); length > 0 {
		p.Seek(max(0, min(length, p.Position()+delta)))
	}
}

func (s *panel) movieDialog(c *ui.Context, m *mediaViewer) {
	movie := m.movie
	p := movie.player
	item := m.items[m.index]
	switch {
	case s.playback == nil || s.playback.ID != movie.id:
		m.message = "playback.network"
	case s.playback.Problem != "":
		m.message = playbackLabel(s.playback)
	case p.Err() != nil:
		m.message = "player.decode"
	}
	if m.message != "" {
		s.endMovie(m, true)
		c.Invalidate()
		s.mediaDialog(c)
		return
	}
	open := true
	ui.DialogBase(c.Key("movie"), &open, func(back, dialog ui.Element) {
		w, h := c.Size()
		bar := c.TitleBar()
		top := max(bar.Height, bar.Bottom) + spaceS
		back.Background(ui.Hex("#090A0C").Alpha(.9))
		dialog.Label(item.Name).Column().Clip().Background(c.Theme().Surface)
		if movie.full {
			dialog.Size(w, h)
		} else {
			back.PaddingTop(top - spaceS)
			dialog.Size(w-2*spaceM, h-top-spaceS).Radius(16)
			ui.Row(c).FillWidth().Height(50).Shrink(0).AlignItems(ui.Center).Gap(spaceS).PaddingX(spaceM).Children(func() {
				titleText(c, item.Name, detailSize).SingleLine().TruncateMiddle().Grow(1).MinWidth(0).Tooltip(item.Name)
				if w >= 620 {
					metadata(c, i18n.Display(s.playback.Route)).SingleLine()
				}
				other := i18n.Text("player.other")
				label := other
				if w < 560 {
					label = ""
				}
				if ghost.tool(c, sendIcon, label, false).Label(other).Tooltip(other).Clicked() {
					s.choosePlayer(m.origin, item, true)
				}
				if ghost.tool(c, closeRouteIcon, "", false).Label(i18n.Text("action.closeEsc")).Tooltip(i18n.Text("action.closeEsc")).Clicked() {
					open = false
				}
			})
		}
		if s.picker == nil {
			switch {
			case dialog.OverlayShortcut(0, ui.KeySpace):
				movie.toggle()
			case dialog.OverlayShortcut(0, ui.KeyLeft):
				movie.jump(-10 * time.Second)
			case dialog.OverlayShortcut(0, ui.KeyRight):
				movie.jump(10 * time.Second)
			case dialog.OverlayShortcut(0, ui.KeyM):
				p.SetMuted(!p.Muted())
			case dialog.OverlayShortcut(0, ui.KeyF):
				movie.toggleFull(s)
			}
		}
		controls := !movie.full || movie.showControls(c, dialog)
		movie.picture(c, item.Name, controls)
		if movie.remember && p.Ready() && p.Err() == nil {
			movie.remember = false
			s.prefs.Player = builtInPlayer
			s.saveUIPrefs()
		}
		if !movie.full {
			movie.controls(c, s, w)
		} else if controls {
			inset := max(spaceM, (w-920)/2)
			bar := ui.Themed(c.Key("movie-controls"), darkTheme).Absolute().Left(inset).Right(inset).Bottom(spaceL).Radius(14).
				Background(darkTheme.Surface.Alpha(.95)).Border(1, darkTheme.Text.Alpha(.12))
			if bar.Hovered() {
				movie.hideAt = time.Time{}
			}
			bar.Children(func() { movie.controls(c, s, w-2*inset) })
		}
	})
	if !open {
		if movie.full {
			movie.toggleFull(s)
		} else {
			s.closeViewer()
		}
		c.Invalidate()
	}
}

func (movie *inlineMovie) showControls(c *ui.Context, dialog ui.Element) bool {
	x, y, over := dialog.PointerPosition()
	pointer := ui.Point{X: x, Y: y}
	if movie.hideAt.IsZero() || over && pointer != movie.pointer || len(c.KeysDown()) > 0 || movie.scrubbing || !movie.player.Playing() || !movie.player.Ready() {
		movie.pointer = pointer
		movie.hideAt = c.Now().Add(2500 * time.Millisecond)
	}
	if delay := movie.hideAt.Sub(c.Now()); delay > 0 {
		c.After(delay)
		return true
	}
	return false
}

func (movie *inlineMovie) picture(c *ui.Context, name string, controls bool) {
	p := movie.player
	stage := ui.Box(c.Key("movie-picture")).Focusable().AutoFocus().FillWidth().Grow(1).MinHeight(0).Clip().Center().Background(ui.Hex("#08090A"))
	if !controls {
		stage.Cursor(ui.CursorNone)
	}
	stage.Children(func() {
		ui.Video(c, p).Fill().Fit(ui.Contain).Label(name)
		if !p.Ready() || p.Buffering() {
			if !holdFolderFrame(c, &movie.waitAt) {
				message := "player.ready"
				if p.Ready() {
					message = "player.buffer"
				}
				ui.Box(c).Absolute().Fill().Center().Children(func() {
					ui.Box(c).Padding(spaceS, spaceM).Radius(8).Background(ui.Hex("#10131B").Alpha(.8)).Children(func() {
						ui.Text(c, i18n.Text(message)).TextColor(ui.Hex("#FFFFFF"))
					})
				})
			}
			c.After(120 * time.Millisecond)
		} else {
			movie.waitAt = time.Time{}
			if !p.Playing() {
				ui.Box(c).Absolute().Fill().Center().PassThrough().Children(func() {
					ui.Box(c).Size(60, 60).Center().Radius(30).Background(ui.Hex("#10131B").Alpha(.8)).Children(func() {
						icon(c, playIcon, 24, ui.Hex("#FFFFFF"))
					})
				})
			}
		}
	})
	if stage.Clicked() {
		movie.toggle()
	}
}

func videoTime(d time.Duration, hours bool) string {
	s := int64(max(0, d) / time.Second)
	if hours {
		return fmt.Sprintf("%d:%02d:%02d", s/3600, s/60%60, s%60)
	}
	return fmt.Sprintf("%02d:%02d", s/60, s%60)
}

func (movie *inlineMovie) controls(c *ui.Context, s *panel, w float32) {
	p := movie.player
	d := p.Duration()
	hours := d >= time.Hour
	ui.Row(c).FillWidth().Height(54).Shrink(0).Gap(spaceXS).PaddingX(spaceS).AlignItems(ui.Center).Children(func() {
		shape, action := pauseIcon, "player.pause"
		if p.Ended() {
			shape, action = retryIcon, "player.replay"
		} else if !p.Playing() {
			shape, action = playIcon, "player.resume"
		}
		if ghost.tool(c, shape, "", false).Label(i18n.Text(action)).Tooltip(i18n.Text("player.help")).Clicked() {
			movie.toggle()
		}
		pos := p.Position()
		if movie.scrubbing {
			pos = time.Duration(movie.target * float64(time.Second))
		}
		tip := videoTime(pos, hours) + " / " + videoTime(d, hours)
		metadata(c, videoTime(pos, hours)).Shrink(0).Tooltip(tip)
		value := pos.Seconds()
		bar := ui.Slider(c, &value, 0, max(.001, d.Seconds())).MinWidth(40).Grow(1).Label(i18n.Text("player.seek")).Disabled(d <= 0).Tooltip(tip)
		if bar.Changed() {
			movie.target = value
			movie.scrubbing = true
		}
		if movie.scrubbing && !bar.Pressed() && !bar.Dragging() {
			p.Seek(time.Duration(movie.target * float64(time.Second)))
			movie.scrubbing = false
		}
		if w >= 510 || !hours {
			total := videoTime(d, hours)
			if d <= 0 {
				total = "--:--"
			}
			metadata(c, total).Shrink(0).Tooltip(tip)
		}
		shape, action = speakerIcon, "player.mute"
		if p.Muted() || p.Volume() == 0 {
			shape, action = muteIcon, "player.sound"
		}
		if ghost.tool(c, shape, "", false).Label(i18n.Text(action)).Tooltip(i18n.Text(action)).Clicked() {
			if p.Volume() == 0 {
				p.SetVolume(.5).SetMuted(false)
			} else {
				p.SetMuted(!p.Muted())
			}
		}
		if w >= 700 {
			volume := p.Volume()
			if p.Muted() {
				volume = 0
			}
			if ui.Slider(c, &volume, 0, 1).Width(82).MinWidth(0).Label(i18n.Text("player.volume")).Changed() {
				p.SetVolume(volume).SetMuted(false)
			}
		}
		shape, action = fullIcon, "player.full"
		if movie.full {
			shape, action = exitFullIcon, "player.window"
		}
		if ghost.tool(c, shape, "", false).Label(i18n.Text(action)).Tooltip(i18n.Text(action)).Clicked() {
			movie.toggleFull(s)
		}
	})
}

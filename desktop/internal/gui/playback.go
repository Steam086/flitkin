package gui

import (
	"context"
	"path/filepath"
	"slices"
	"time"

	"flitkin/internal/api"
	"flitkin/internal/files"
	"flitkin/internal/i18n"
	"flitkin/internal/player"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

type mediaPanel struct {
	artworkCap, playbackCap bool
	viewer                  *mediaViewer
	picker                  *playerPicker
	playback                *api.Playback
	playbackPending         bool
	stopFailed              string
	discoverPlayers         func(context.Context, string) []player.App
	launchPlayer            func(player.App, string) error
	openVideo               func(string) (*ui.VideoPlayer, error)
	windowStreamID          string
}

type mediaOrigin struct {
	browser            *remoteBrowser
	parent             string
	tail, rich, resume bool
	siblings           []api.FolderItem
	limited            bool
}

func (s *panel) mediaOrigin(v *remoteBrowser) mediaOrigin {
	return mediaOrigin{browser: v, parent: v.stack[len(v.stack)-1].id, tail: v.page.Route == "Tailscale",
		rich: v.page.Media && s.artworkCap, resume: v.resume, limited: v.page.LimitedProvider, siblings: v.page.Items}
}

func (s *panel) downloadMedia(origin mediaOrigin, item api.FolderItem) {
	s.closeViewer()
	if s.browser == origin.browser && origin.browser.cancel == nil {
		s.remoteBatch(origin.browser, api.Batch{Kind: api.Download, Items: []api.FolderItem{item}, Resume: origin.resume})
	}
}

type playerPicker struct {
	origin                            mediaOrigin
	item                              api.FolderItem
	ctx                               context.Context
	cancel                            context.CancelFunc
	apps                              []player.App
	loading, opening, remember, shown bool
	message                           string
	showAt                            time.Time
	replace                           *api.Playback
	app                               player.App
	resumeMovie                       bool
}

func (p *playerPicker) visible(c *ui.Context) bool {
	if !p.shown && (p.loading || p.opening) {
		if p.showAt.IsZero() {
			p.showAt = c.Now().Add(380 * time.Millisecond)
		}
		if delay := p.showAt.Sub(c.Now()); delay > 0 {
			c.After(delay)
			return false
		}
	}
	p.shown = true
	return true
}

func playerName(id string) string {
	switch id {
	case "":
		return i18n.Text("player.auto")
	case "ask":
		return i18n.Text("player.ask")
	case builtInPlayer:
		return i18n.Text("player.builtin")
	case "vlc":
		return "VLC"
	case "iina":
		return "IINA"
	case "potplayer", "potplayer32":
		return "PotPlayer"
	case "flatpak:org.videolan.VLC":
		return "VLC · Flatpak"
	case "flatpak:io.mpv.Mpv":
		return "mpv · Flatpak"
	}
	return filepath.Base(id)
}

func (s *panel) closePicker() {
	if p := s.picker; p != nil {
		p.cancel()
		s.picker = nil
		if p.resumeMovie && s.viewer != nil && s.viewer.movie != nil {
			s.viewer.movie.player.Play()
		}
	}
}

func (s *panel) playerBusy() bool { return s.picker != nil || s.playbackPending }

func (s *panel) playerRequest(origin mediaOrigin, item api.FolderItem) *playerPicker {
	if s.playerBusy() {
		return nil
	}
	if v := origin.browser; v != nil {
		if s.browser != v || v.cancel != nil || v.access == api.DropOnly || !item.Video() {
			return nil
		}
		v.cancelArtwork()
		if m := s.viewer; m != nil {
			m.stopRead()
			m.loading = false
		}
	}
	ctx, cancel := context.WithCancel(s.ctx)
	p := &playerPicker{origin: origin, item: item, ctx: ctx, cancel: cancel}
	s.picker = p
	if _, ok := s.d.(api.PlaybackService); origin.browser != nil && (!s.playbackCap || !ok) {
		p.message = "player.old"
		return nil
	}
	if m := s.viewer; m != nil && m.movie != nil && m.movie.player.Playing() {
		m.movie.player.Pause()
		p.resumeMovie = true
	}
	return p
}

func (s *panel) playHere(origin mediaOrigin, item api.FolderItem) {
	if p := s.playerRequest(origin, item); p != nil {
		s.selectPlayer(p, localPlayer())
	}
}

func (s *panel) choosePlayer(origin mediaOrigin, item api.FolderItem, choose bool) {
	p := s.playerRequest(origin, item)
	if p == nil {
		return
	}
	preference := s.prefs.Player
	if !choose && preference == builtInPlayer {
		s.selectPlayer(p, localPlayer())
		return
	}
	ctx := p.ctx
	discover := s.discoverPlayers
	if discover == nil {
		discover = player.Installed
	}
	p.loading = true
	s.fileTask(func(update func(func())) {
		apps := discover(ctx, preference)
		update(func() {
			if s.picker != p || ctx.Err() != nil {
				return
			}
			p.apps, p.loading = apps, false
			if len(apps) == 0 {
				if !choose && preference == "" && origin.browser != nil {
					s.selectPlayer(p, localPlayer())
					return
				}
				p.message = "player.none"
			}
			if choose || preference == "ask" || origin.browser == nil {
				return
			}
			i := slices.IndexFunc(apps, func(a player.App) bool { return preference == "" || a.ID == preference })
			if i < 0 {
				p.message = "player.missing"
				return
			}
			s.selectPlayer(p, apps[i])
		})
	})
}

func (s *panel) selectPlayer(p *playerPicker, app player.App) {
	if s.picker != p || p.opening || p.loading {
		return
	}
	if p.origin.browser == nil {
		s.prefs.Player = app.ID
		s.saveUIPrefs()
		s.closePicker()
		return
	}
	if current := s.playback; current != nil && current.Problem == "" {
		if m := s.viewer; m != nil && m.movie != nil && m.movie.id == current.ID {
			if app.ID == builtInPlayer {
				s.closePicker()
			} else {
				s.launchVideo(p, app, current.ID)
			}
			return
		}
		p.replace, p.app = current, app
		return
	}
	s.launchVideo(p, app, "")
}

func (s *panel) launchVideo(p *playerPicker, app player.App, replace string) {
	service, ok := s.d.(api.PlaybackService)
	if !ok || s.picker != p || s.playbackPending || p.ctx.Err() != nil {
		return
	}
	if p.origin.browser != s.browser || p.origin.browser.cancel != nil {
		s.closePicker()
		return
	}
	pin := p.origin.browser.peer.Pin
	launch := s.launchPlayer
	if launch == nil {
		launch = player.App.Launch
	}
	p.replace, p.opening, p.message = nil, true, ""
	s.playbackPending = true
	s.deviceGen.Add(1)
	s.fileTask(func(update func(func())) {
		var start api.PlaybackStart
		var err error
		stopped := false
		if replace != "" && p.ctx.Err() == nil {
			err = service.StopPlayback(replace)
			stopped = err == nil
		}
		message := "playback.stopFailed"
		if err == nil && p.ctx.Err() == nil {
			start, err = service.StartPlayback(pin, p.item)
			message = "playback.failed"
			if api.Code(err) == "BUSY" {
				message = "playback.busy"
			}
			if err == nil {
				err = p.ctx.Err()
				if err == nil {
					if app.ID == builtInPlayer {
						// A window can quit before its posted launch callback runs.
						s.windowStreamID = start.Playback.ID
					} else {
						err = launch(app, start.URL)
					}
				}
				if err != nil {
					message = "player.failed"
					if service.StopPlayback(start.Playback.ID) == nil {
						start = api.PlaybackStart{}
					}
				}
			}
		}
		update(func() {
			s.deviceGen.Add(1)
			s.playbackPending = false
			if stopped {
				if m := s.viewer; m != nil && m.movie != nil && m.movie.id == replace {
					s.endMovie(m, false)
				}
				if s.windowStreamID == replace {
					s.windowStreamID = ""
				}
				s.playback = nil
			}
			if start.Playback.ID != "" {
				state := start.Playback
				s.playback = &state
			}
			if s.picker != p || p.ctx.Err() != nil {
				if start.Playback.ID != "" && (app.ID == builtInPlayer || s.ctx.Err() == nil) {
					s.stopPlayback()
				}
				return
			}
			p.opening = false
			if err != nil {
				p.message = message
				return
			}
			if app.ID == builtInPlayer && !s.beginMovie(p, start) {
				s.stopPlayback()
				s.closePicker()
				if s.viewer == nil {
					s.viewer = newMediaViewer(p.origin, p.item)
				}
				s.viewer.message = "player.decode"
				return
			}
			if p.remember && app.ID != builtInPlayer {
				s.prefs.Player = app.ID
				s.saveUIPrefs()
			}
			s.closePicker()
			if app.ID != builtInPlayer {
				s.closeViewer()
			}
		})
	})
}

func (s *panel) stopPlayback() {
	service, ok := s.d.(api.PlaybackService)
	if !ok || s.playbackPending || s.playback == nil {
		return
	}
	id := s.playback.ID
	s.playbackPending = true
	s.deviceGen.Add(1)
	s.fileTask(func(update func(func())) {
		err := service.StopPlayback(id)
		update(func() {
			s.deviceGen.Add(1)
			s.playbackPending = false
			if s.playback == nil || s.playback.ID != id {
				return
			}
			if err != nil {
				s.stopFailed = id
				return
			}
			if s.windowStreamID == id {
				s.windowStreamID = ""
			}
			s.playback, s.stopFailed = nil, ""
		})
	})
}

func playbackLabel(p *api.Playback) string {
	switch p.Problem {
	case "PLAYER_TIMEOUT":
		return "playback.timeout"
	case "PLAYBACK_IDLE":
		return "playback.idleEnd"
	case "FILE_CHANGED":
		return "playback.changed"
	case "ACCESS_LOST", "UNKNOWN_DEVICE", "ACCESS_DENIED":
		return "playback.access"
	case "INVALID_STREAM":
		return "playback.invalid"
	case "":
		switch p.State {
		case api.PlayerConnecting:
			return "playback.connecting"
		case api.PlayerReconnecting:
			return "playback.reconnecting"
		case api.PlayerStreaming:
			return "playback.streaming"
		case api.PlayerIdle:
			return "playback.idle"
		}
		return "playback.waiting"
	}
	return "playback.network"
}

const playbackBarHeight = 60

func (s *panel) playbackBar(c *ui.Context) {
	p, t := s.playback, c.Theme()
	state := i18n.Text(playbackLabel(p))
	stop, action := stopIcon, i18n.Text("playback.stop")
	shape, fg := playIcon, t.Accent
	if p.Problem != "" {
		stop, action = closeRouteIcon, i18n.Text("playback.dismiss")
		shape, fg = warningIcon, t.Warning
	}
	if s.stopFailed == p.ID {
		state = i18n.Text("playback.stopFailed")
		fg = t.Danger
	}
	detail := state
	if p.BytesPerSecond > 0 && p.State == api.PlayerStreaming && p.Problem == "" {
		detail += " · " + files.FileSize(p.BytesPerSecond) + "/s"
	}
	if p.Route != "" {
		detail += " · " + i18n.Display(p.Route)
	}
	peer := ""
	if i := s.deviceIndex(p.Pin); i >= 0 {
		peer = s.list[i].Name
	}
	subtleDivider(c)
	ui.Row(c.Key("playback")).FillWidth().Shrink(0).Height(playbackBarHeight).PaddingX(spaceL).Gap(spaceM).AlignItems(ui.Center).Background(t.Surface).Children(func() {
		medallion(c, shape, 34, fg)
		ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(spaceS).Children(func() {
				titleText(c, p.Name, detailSize).MinWidth(0).SingleLine().TruncateMiddle().Tooltip(p.Name)
				if peer != "" {
					ui.Text(c, peer).SingleLine().MaxWidthPercent(38).TextColor(t.TextMuted).FontSize(captionSize).Tooltip(peer)
				}
			})
			tip := detail
			if p.Problem == "" {
				tip += "\n" + i18n.Text("playback.detail", files.FileSize(p.Delivered))
			}
			ui.Text(c, detail).FontSize(captionSize).TextColor(t.TextMuted).SingleLine().Tooltip(tip)
		})
		if secondary.tool(c, stop, action, false).Disabled(s.playbackPending).DimDisabled(false).Clicked() {
			s.stopPlayback()
		}
	})
}

func (s *panel) playerDialog(c *ui.Context) {
	p := s.picker
	title := i18n.Text("player.choose")
	if p.replace != nil {
		title = i18n.Text("player.switch")
	}
	closeDialog := sheetDialog(c, title, func(c *ui.Context) {
		dialogBody(c).AlignItems(ui.Stretch).Children(func() {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(spaceM).Children(func() {
				medallion(c, playIcon, 38, c.Theme().Accent)
				ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
					titleText(c, title, headingSize)
					if p.item.Name != "" {
						metadata(c, p.item.Name).TruncateMiddle().Tooltip(p.item.Name)
					}
				})
				if ghost.tool(c, closeRouteIcon, "", false).Label(i18n.Text("action.closeEsc")).Disabled(p.opening).DimDisabled(false).Clicked() {
					s.closePicker()
				}
			})
			if p.replace != nil {
				ui.Text(c, i18n.Text("player.replace", p.replace.Name, p.app.Name)).FillWidth().MaxLines(4)
				ui.Row(c).FillWidth().Gap(spaceS).Children(func() {
					ui.Spacer(c)
					if secondary.button(c, i18n.Text("action.cancel"), false).Clicked() {
						s.closePicker()
					}
					if primary.button(c, i18n.Text("player.confirm"), false).Clicked() {
						s.launchVideo(p, p.app, p.replace.ID)
					}
				})
				return
			}
			if p.loading {
				metadata(c, i18n.Text("player.loading"))
				return
			}
			if p.message != "" {
				ui.Text(c, i18n.Text(p.message)).FillWidth().TextColor(c.Theme().TextMuted)
			}
			if p.message != "player.old" {
				s.playerOptions(c, p)
			}
			if p.origin.browser != nil {
				subtleDivider(c)
				ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(spaceS).Disabled(p.opening).DimDisabled(false).Children(func() {
					if p.message != "player.old" {
						ui.Checkbox(c, &p.remember, i18n.Text("player.save"))
					}
					ui.Spacer(c)
					if ghost.tool(c, downloadIcon, i18n.Text("action.download"), false).Clicked() {
						s.closePicker()
						s.downloadMedia(p.origin, p.item)
					}
				})
			}
		})
	})
	if closeDialog && !p.opening {
		s.closePicker()
	}
}

func (s *panel) playerOptions(c *ui.Context, p *playerPicker) {
	t := c.Theme()
	options := append([]player.App{localPlayer()}, p.apps...)
	if p.origin.browser == nil {
		options = append([]player.App{{Name: playerName("")}, {ID: "ask", Name: playerName("ask")}}, options...)
	}
	ui.Column(c).FillWidth().Gap(spaceXS).Disabled(p.opening).DimDisabled(false).Children(func() {
		for _, a := range options {
			selected := s.prefs.Player == a.ID
			b := ui.ButtonBase(c.Key("player-" + a.ID)).Label(a.Name).FillWidth().Height(40).Radius(buttonRadius).PaddingX(spaceM).Gap(spaceS)
			bg := surfaces(t).subtle
			if b.Hovered() || b.FocusVisible() {
				bg = t.SurfaceHover
			}
			if selected {
				bg = accents(t).selected
			}
			b.Background(bg).Children(func() {
				ui.Text(c, a.Name).Grow(1).MinWidth(0).FontWeight(500).SingleLine().TruncateMiddle().Tooltip(a.Name)
				if selected {
					icon(c, checkIcon, iconSize, t.Accent)
				} else {
					icon(c, forwardIcon, iconSize, t.TextMuted)
				}
			})
			if b.Clicked() {
				s.selectPlayer(p, a)
			}
		}
		if secondary.tool(c, folderIcon, i18n.Text("player.browse"), false).FillWidth().Clicked() {
			s.browsePlayer(p)
		}
	})
	hint := "player.trust"
	if p.origin.browser == nil {
		hint = "player.autoHint"
	}
	if p.opening {
		hint = "player.starting"
	}
	ui.Text(c, i18n.Text(hint)).FillWidth().TextColor(t.TextMuted).FontSize(captionSize)
}

func (s *panel) browsePlayer(p *playerPicker) {
	if p.opening || s.openDialog == nil {
		return
	}
	p.opening = true
	opts := mygo.OpenDialogOptions{Parent: s.win, Title: i18n.Text("player.choose")}
	s.fileTask(func(update func(func())) {
		paths, err := s.openDialog(opts)
		var app player.App
		if err == nil && len(paths) == 1 {
			app, err = player.FromPath(paths[0])
		}
		update(func() {
			if s.picker != p || p.ctx.Err() != nil {
				return
			}
			p.opening = false
			if err != nil {
				p.message = "player.path"
				return
			}
			if app.ID != "" {
				s.selectPlayer(p, app)
			}
		})
	})
}

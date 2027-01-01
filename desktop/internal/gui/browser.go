package gui

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"time"

	"flitkin/internal/api"
	"flitkin/internal/diag"
	"flitkin/internal/files"
	"flitkin/internal/i18n"
	"flitkin/internal/privatefile"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

func (s *panel) loadActivity(v *folderDialog, clear bool) {
	v.busy = true
	v.activity = true
	v.failure = ""
	s.fileTask(func(update func(func())) {
		rows, err := s.d.FolderActivity(v.phone.Pin, clear)
		update(func() {
			v.rows = rows
			v.busy = false
			if err != nil {
				diag.Warn(diag.Browse, err)
				v.failure = i18n.Wire("activity.read")
			}
		})
	})
}

type folderLocation struct {
	id, title string
	offset    uint32
	first     int
}
type remoteBrowser struct {
	fileOrigin        *fileCenter
	resultDepth       int
	art               folderArtwork
	rows              *ui.ListState
	rowLocation       folderLocation
	columns           int
	library, previous *libraryView
	highlight         string
	reveal            bool
	peer              device
	stack             []folderLocation
	page              api.FolderPage
	chosen            map[string]bool
	cancel            context.CancelFunc
	status            string
	listing           bool
	readGen           uint64
	showBusyAt        time.Time
	revalidating      bool
	batch             bool
	offline           bool
	access            string
	resume            bool
	paths             []string
	creating          bool
	newName           string
	downloaded        map[string]string
	notice            string
}

func (s *panel) holdFolderView(v *remoteBrowser) {
	prev := *v
	prev.cancel, prev.listing, prev.revalidating = nil, false, false
	s.shownBrowser, s.showPeerAt = &prev, time.Time{}
}

func (v *remoteBrowser) showBusy(c *ui.Context) bool {
	if v.cancel == nil {
		v.showBusyAt = time.Time{}
		return false
	}
	return !holdFolderFrame(c, &v.showBusyAt)
}

func (v *remoteBrowser) savePosition() {
	if v.rows != nil && v.rowLocation.id == v.stack[len(v.stack)-1].id {
		first, _ := v.rows.Visible()
		v.stack[len(v.stack)-1].first = max(0, first*v.columns)
	}
}

func (s *panel) ascend(v *remoteBrowser, depth int) {
	if depth < 2 || depth >= len(v.stack) || v.cancel != nil {
		return
	}
	s.holdFolderView(v)
	v.resultDepth = min(v.resultDepth, depth)
	v.stack = v.stack[:depth]
	v.highlight, v.reveal = "", false
	v.page = api.FolderPage{}
	s.readRemote(v)
}

func (s *panel) enterDirectory(v *remoteBrowser, item api.FolderItem) {
	if len(v.stack) == 1 {
		s.holdFolderView(v)
		v.access = item.Access()
		v.resume = item.Resume
	}
	v.savePosition()
	v.highlight = ""
	v.page = api.FolderPage{}
	v.stack = append(v.stack, folderLocation{id: item.ID, title: item.Name})
	s.readRemote(v)
}

func (s *panel) readRemote(v *remoteBrowser) {
	if s.picker != nil && s.picker.origin.browser == v {
		s.closePicker()
	}
	v.cancelArtwork()
	if len(v.page.Items) == 0 {
		v.art = folderArtwork{}
	}
	if v.listing && v.cancel != nil {
		v.cancel()
		v.cancel = nil
	}
	v.readGen++
	v.listing, v.revalidating, v.showBusyAt = false, false, time.Time{}
	gen, pin, depth := v.readGen, v.peer.Pin, len(v.stack)
	loc := v.stack[depth-1]
	v.chosen = make(map[string]bool)
	v.downloaded = make(map[string]string)
	if loc.id == "" {
		v.access = ""
		v.resume = false
		v.offline = s.states[v.peer.Pin].offline
		if v.offline {
			delete(s.remoteRoots, v.peer.Pin)
			v.page = api.FolderPage{}
			v.status = i18n.Wire("browser.offline")
			return
		}
	}
	if v.access == api.DropOnly {
		v.page = api.FolderPage{}
		v.status = i18n.Wire("browser.dropOnly")
		return
	}
	notice := v.notice
	v.notice = ""
	keepVisible := len(v.page.Items) > 0 || (loc.id == "" && v.page.Route != "")
	if keepVisible {
		v.revalidating = true
		v.status = notice
		if len(v.page.Items) == 0 && notice == "" {
			v.status = i18n.Wire("browser.noShares")
		}
	} else {
		v.page = api.FolderPage{}
		v.status = i18n.Wire("status.loading")
	}
	v.listing = true
	ctx, cancel := context.WithCancel(s.ctx)
	v.cancel = cancel
	s.fileTask(func(update func(func())) {
		page, err := s.d.Browse(ctx, pin, api.BrowseRequest{Parent: loc.id, Offset: loc.offset})
		update(func() {
			defer cancel()
			active := s.browser == v
			if !active && (s.center == nil || s.center.locations[pin] != v) {
				return
			}
			if s.ctx.Err() != nil || v.readGen != gen || v.peer.Pin != pin ||
				len(v.stack) != depth || v.stack[depth-1].id != loc.id || v.stack[depth-1].offset != loc.offset {
				return
			}
			v.cancel = nil
			v.listing = false
			v.revalidating = false
			v.status = notice
			if ctx.Err() != nil {
				return
			}
			if err != nil {
				v.art = folderArtwork{}
				diag.Warn(diag.Browse, err)
				if loc.id == "" {
					delete(s.remoteRoots, v.peer.Pin)
				}
				v.page = api.FolderPage{}
				v.status = i18n.Wire("browser.openFailed")
				return
			}
			v.art.retain(page, loc.id)
			v.page = page
			if loc.id == "" {
				if s.remoteRoots == nil {
					s.remoteRoots = make(map[string]api.FolderPage)
				}
				s.remoteRoots[v.peer.Pin] = page
			}
			if active {
				if s.overFileResults() && depth > 1 {
					s.suspendFileSearch(s.center)
				}
				s.shownBrowser = v
			}
			if len(page.Items) == 0 && notice == "" {
				v.status = i18n.Wire("browser.empty")
				if loc.id == "" {
					v.status = i18n.Wire("browser.noShares")
				}
			}
		})
	})
}

func previewFile(session string, data []byte) (string, error) {
	if session == "" || len(data) == 0 || len(data) > api.PreviewLimit {
		return "", i18n.Error("preview.unavailable")
	}
	ext := map[string]string{"image/png": ".png", "image/jpeg": ".jpg", "image/webp": ".webp", "application/pdf": ".pdf"}[http.DetectContentType(data)]
	if ext == "" {
		return "", i18n.Error("preview.type")
	}
	f, err := privatefile.CreateTemp(session, "preview-*"+ext)
	if err != nil {
		return "", err
	}
	_, err = f.Write(data)
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		removePreview(f.Name())
		return "", err
	}
	return f.Name(), nil
}

func removePreview(path string) {
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		diag.Warn(diag.Cleanup, err)
	}
}

func (s *panel) fetchRemote(v *remoteBrowser, items []api.FolderItem, preview bool) {
	v.cancelArtwork()
	if len(items) == 0 || preview && len(items) != 1 {
		v.status = i18n.Wire("file.reselect")
		if preview {
			v.status = i18n.Wire("preview.failed")
		}
		return
	}
	if !preview {
		s.remoteBatch(v, api.Batch{Kind: api.Download, Items: items, Resume: v.resume})
		return
	}
	ctx, cancel := context.WithCancel(s.ctx)
	v.cancel = cancel
	v.status = i18n.Wire("status.loading")
	s.fileTask(func(update func(func())) {
		page, err := s.d.Browse(ctx, v.peer.Pin, api.BrowseRequest{File: &items[0], Preview: true})
		var path string
		if err == nil && ctx.Err() == nil {
			path, err = previewFile(s.session, page.Preview)
		}
		update(func() {
			defer cancel()
			defer func() {
				if path != "" {
					s.fileTask(func(_ func(func())) { removePreview(path) })
				}
			}()
			if s.browser != v || s.ctx.Err() != nil {
				return
			}
			v.cancel = nil
			if ctx.Err() != nil || err != nil {
				if ctx.Err() == nil {
					diag.Warn(diag.Browse, err)
				}
				v.status = i18n.Wire("preview.failed")
				return
			}
			shell := s.shell
			if shell == nil {
				shell = mygo.Shell
			}
			if err := shell.OpenPath(path); err != nil {
				diag.Warn(diag.FileOpen, err)
				v.status = i18n.Wire("preview.openFailed")
			} else {
				path = ""
				v.status = i18n.Wire("preview.opened")
			}
		})
	})
}

func (s *panel) remoteBatch(v *remoteBrowser, req api.Batch) {
	if s.sending != nil || s.preparing {
		v.status = i18n.Wire("job.busy")
		return
	}
	v.cancelArtwork()
	v.status = i18n.Wire("status.submitting")
	v.batch = true
	s.sendTarget = v.peer
	stop := false
	s.sending = func() { stop = true }
	v.cancel = func() {
		if s.sending != nil {
			s.sending()
		}
	}
	s.fileTask(func(update func(func())) {
		id, err := s.d.SubmitBatch(v.peer.Pin, req)
		update(func() {
			if err != nil {
				diag.Warn(diag.Submit, err)
				v.cancel = nil
				v.batch = false
				v.status = err.Error()
				s.finishSend(feedback{})
				return
			}
			if stop {
				s.cancelJob(id)
			}
			n := 0
			receipt := ""
			s.track(id, func(r transfer) {
				if r.Status != confirmed {
					return
				}
				if req.Kind == api.Download {
					if !req.Recursive && v.library == nil && n < len(req.Items) {
						item := req.Items[n]
						delete(v.chosen, item.ID)
						v.downloaded[item.ID] = r.Path
					}
				} else if len(v.paths) > 0 {
					v.paths = v.paths[1:]
				}
				n++
				receipt = r.Name
			}, func(j api.Job) {
				if !j.Done {
					if req.Recursive && j.Count == 0 {
						v.status = i18n.Wire("browser.rechecking")
						return
					}
					v.status = i18n.Wire("browser.progress", j.Index+1, j.Count, files.FileSize(j.Sent), files.FileSize(j.Total))
					return
				}
				v.cancel = nil
				v.batch = false
				s.refreshAt = time.Time{}
				if j.Error != "" {
					v.status = i18n.Wire("browser.partial", n, i18n.Message(j.Error))
					return
				}
				if req.Kind == api.Download {
					switch {
					case req.Recursive:
						v.status = i18n.Wire("browser.destination", n, j.Destination)
					case v.library != nil:
						v.status = i18n.Wire("browser.downloaded", receipt)
					default:
						v.status = i18n.Wire("browser.dragHint", n)
					}
					return
				}
				v.status = i18n.Wire("browser.uploaded", n, receipt)
				if s.browser == v && v.access != api.DropOnly {
					v.notice = v.status
					s.readRemote(v)
				}
			})
		})
	})
}

func (s *panel) browserView(c *ui.Context, v *remoteBrowser) {
	loc := &v.stack[len(v.stack)-1]
	busy := v.cancel != nil
	back := func() {
		if busy {
			v.cancel()
			return
		}
		if v.creating || len(v.paths) > 0 {
			v.creating = false
			v.paths = nil
			v.status = ""
			return
		}
		if v.previous != nil && len(v.stack) == v.resultDepth {
			view := v.previous
			v.previous, v.resultDepth = view.previous, view.previousDepth
			v.stack, v.access, v.resume = view.origin, view.access, view.resume
			v.library = view
			v.page = api.FolderPage{}
			v.highlight, v.status = "", ""
			s.startSearch(v, view, false)
			return
		}
		if v.previous == nil && v.fileOrigin != nil && len(v.stack) == v.resultDepth {
			s.resumeFileSearch(v.fileOrigin)
			return
		}
		if len(v.stack) == 2 && s.center != nil && s.center.locations != nil {
			v.cancelArtwork()
			s.browser, s.shownBrowser = nil, nil
			if root := s.center.locations[v.peer.Pin]; root != nil {
				s.readRemote(root)
			}
			return
		}
		if len(v.stack) > 2 {
			s.ascend(v, len(v.stack)-1)
			return
		}
		v.stack = v.stack[:len(v.stack)-1]
		if len(v.stack) == 1 && s.remoteRoots != nil {
			if cached, ok := s.remoteRoots[v.peer.Pin]; ok {
				v.page = cached
			} else {
				v.page = api.FolderPage{}
			}
		} else {
			v.page = api.FolderPage{}
		}
		s.readRemote(v)
	}
	zone := ui.Column(c.Key(v.peer.Pin)).FillWidth().Grow(1).MinHeight(0).Padding(spaceM).Gap(spaceS).Background(c.Theme().Surface)
	if s.browser == v && !busy && v.access != "" && !v.creating && len(v.paths) == 0 && len(v.chosen) == 0 {
		if zone.FileDragOver() {
			zone.Background(accents(c.Theme()).selected)
		}
		if paths := zone.DroppedFiles(); len(paths) > 0 {
			v.paths = paths
			v.status = ""
		}
	}
	zone.Children(func() {
		t := c.Theme()
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(spaceS).Children(func() {
			label := i18n.Text("action.back")
			if busy {
				label = i18n.Text("action.stop")
			}
			if secondary.tool(c, backIcon, label, false).Clicked() || s.browser == v && s.viewer == nil && s.picker == nil && c.Shortcut(0, ui.KeyEscape) {
				back()
				return
			}
			upLabel := i18n.Text("action.up")
			root := len(v.stack) <= 2
			if ghost.tool(c, upIcon, "", root).Label(upLabel).Tooltip(upLabel).
				Disabled(root || busy || v.creating || len(v.paths) > 0).DimDisabled(root).Clicked() {
				s.ascend(v, len(v.stack)-1)
				return
			}
			ui.Row(c).Grow(1).MinWidth(0).AlignItems(ui.Center).Gap(2).Children(func() {
				total := len(v.stack)
				start := 0
				if total > 4 {
					start = total - 3
				}
				if ghost.compact(c.Key("crumb-root"), v.peer.Name, busy || v.creating || len(v.paths) > 0).
					PaddingX(6).Tooltip(i18n.Text("browser.back", v.peer.Name)).Clicked() {
					s.closeFileCenter()
					v.stack = v.stack[:1]
					v.previous, v.fileOrigin, v.resultDepth = nil, nil, 0
					if s.remoteRoots != nil {
						if cached, ok := s.remoteRoots[v.peer.Pin]; ok {
							v.page = cached
						} else {
							v.page = api.FolderPage{}
						}
					} else {
						v.page = api.FolderPage{}
					}
					s.readRemote(v)
					return
				}
				if start > 1 {
					ui.Text(c, "›").FontSize(captionSize).TextColor(t.TextMuted).AccessHidden(true)
					ui.Text(c, "…").FontSize(captionSize).TextColor(t.TextMuted)
				}
				for idx := max(1, start); idx < total; idx++ {
					dir := v.stack[idx]
					ui.Text(c, "›").FontSize(captionSize).TextColor(t.TextMuted).AccessHidden(true)
					if idx == total-1 {
						titleText(c, dir.title, detailSize).MinWidth(0).SingleLine().TruncateMiddle().Tooltip(dir.title).PaddingX(4)
					} else if ghost.compact(c.Key(fmt.Sprintf("crumb-%d", idx)), dir.title, busy || v.creating || len(v.paths) > 0).
						PaddingX(6).Tooltip(dir.title).Clicked() {
						s.ascend(v, idx+1)
						return
					}
				}
			})
			if v.access != api.DropOnly && ghost.tool(c, refreshIcon, i18n.Text("action.refresh"), busy || v.creating || len(v.paths) > 0).Clicked() {
				s.readRemote(v)
			}
		})
		route := i18n.Display(v.page.Route)
		if route != "" {
			route += " · "
		}
		permission := accessLabel(v.access)
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(spaceS).Children(func() {
			accessBadge(c, v.access)
			metadata(c, i18n.Text("format.peerRoute", route, v.peer.Pin)).Grow(1).MinWidth(0).TruncateMiddle().Tooltip(i18n.Text("format.peerHint", route, permission, v.peer.Pin))
			if v.access != api.DropOnly && !v.creating && len(v.paths) == 0 {
				s.mediaViewSwitch(c, busy)
			}
		})
		if v.status != "" {
			inlineBanner(c, "browser-status", infoIcon, i18n.Display(v.status), t.TextMuted)
		}
		subtleDivider(c)
		if s.remoteTree && v.access != api.DropOnly && !v.creating && len(v.paths) == 0 && len(v.chosen) == 0 {
			s.libraryTools(c, v)
		}
		if v.access != "" && len(v.chosen) == 0 && s.writeControls(c, v, busy) {
			v.cancelArtwork()
			return
		}
		s.folderEntries(c, v, *loc)
		ui.Row(c).FillWidth().Gap(spaceS).AlignItems(ui.Center).Children(func() {
			if len(v.chosen) > 0 {
				var selected []api.FolderItem
				for _, item := range v.page.Items {
					if v.chosen[item.ID] {
						selected = append(selected, item)
					}
				}
				if secondary.button(c, i18n.Text("action.deselect"), busy).Clicked() {
					clear(v.chosen)
				}
				if primary.button(c, i18n.Text("browser.downloadCount", len(selected)), busy).Clicked() {
					s.fetchRemote(v, selected, false)
				}
			} else if v.page.More || loc.offset != 0 {
				if secondary.button(c, i18n.Text("action.previous"), busy || loc.offset == 0).Clicked() {
					loc.offset -= 128
					s.readRemote(v)
				}
				metadata(c, fmt.Sprintf("%d", loc.offset/128+1))
				if secondary.button(c, i18n.Text("action.next"), busy || !v.page.More).Clicked() {
					loc.offset += 128
					s.readRemote(v)
				}
			} else if v.access != api.DropOnly {
				hint := i18n.Text("browser.hint")
				if s.playbackCap {
					hint = i18n.Text("media.hint")
					if folderPaneWidth(c) < 430 {
						hint = i18n.Text("media.hintShort")
					}
				} else if s.artworkCap {
					hint = i18n.Text("media.photoHint")
				}
				ui.Text(c, hint).SingleLine().TextColor(t.TextMuted).FontSize(captionSize).Tooltip(hint)
			}
		})
	})
}

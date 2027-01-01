package gui

import (
	"path/filepath"
	"slices"
	"strings"

	"flitkin/internal/files"
	"flitkin/internal/i18n"
	"github.com/egoist/mygo/ui"
)

func (s *panel) fileCenterButton(c *ui.Context) {
	style := secondary
	if s.center != nil && s.center.locations == nil && s.browser == nil {
		style = primary
	}
	label := i18n.Text("files.local")
	button := style.tool(c, folderIcon, "", s.folderLocked()).Label(label).Tooltip(label)
	if button.Clicked() {
		s.showFileCenter()
	}
}

func (s *panel) fileCenterView(c *ui.Context, v *fileCenter, peers []device) {
	s.checkFilePeers(c, v)
	all := v.allLocations()
	esc := !v.scopeOpen && !v.busy && s.browser == nil && s.viewer == nil && s.picker == nil && c.Shortcut(0, ui.KeyEscape)
	if esc && v.query != "" {
		v.query = ""
		esc = false
	}
	ui.Column(c.Key("file-center")).Fill().Padding(spaceM).Gap(spaceS).Children(func() {
		ui.Row(c).FillWidth().Gap(spaceS).AlignItems(ui.Center).Children(func() {
			title := i18n.Text("files.local")
			if all {
				title = i18n.Text("files.all")
			}
			if v.current.Root.ID != "" {
				title = filepath.Join(v.current.Root.Path, v.current.Relative)
				back := ghost.tool(c, backIcon, "", false).Label(i18n.Text("action.back")).Tooltip(i18n.Text("action.back")).Disabled(v.busy).DimDisabled(false).Clicked() || esc
				label := i18n.Text("action.up")
				root := v.current.Relative == "." || v.last != ""
				up := ghost.tool(c, upIcon, "", root).Label(label).Tooltip(label).Disabled(root || v.busy).DimDisabled(root).Clicked()
				if back || up {
					if v.last != "" {
						v.query = ""
						return
					}
					if !up && v.previous != nil && v.current.Relative == v.resultPath {
						s.resumeFileSearch(v.previous)
						return
					}
					parent := v.current
					if parent.Relative == "." {
						parent = files.LocalItem{}
					} else {
						parent.Relative = filepath.Dir(parent.Relative)
					}
					s.listLocal(v, parent)
				}
			}
			titleText(c, title, headingSize).Grow(1).MinWidth(0).SingleLine().TruncateMiddle().Tooltip(title)
			if !all && v.current.Root.ID == "" && secondary.tool(c, plusIcon, i18n.Text("files.add"), false).Disabled(v.picking).DimDisabled(false).Clicked() {
				s.pickLocal(v)
			}
			if ghost.tool(c, retryIcon, "", false).Label(i18n.Text("action.refresh")).Tooltip(i18n.Text("action.refresh")).Disabled(v.busy || v.indexCancel != nil).DimDisabled(false).Clicked() {
				if v.last != "" {
					s.searchFiles(v, true)
				} else if v.current.Root.ID != "" {
					s.listLocal(v, v.current)
				} else {
					s.bookmarks.index, v.index = nil, nil
					v.historyLoaded = false
					for _, root := range v.locations {
						if !root.listing {
							s.readRemote(root)
						}
					}
					v.notice = ""
					if len(peers) > 0 {
						s.loadGrants(peers)
					}
				}
			}
		})
		enter, step := false, 0
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(spaceXS).Disabled(v.busy).DimDisabled(false).Children(func() {
			label, scope := s.searchLabels(v)
			input := fileQueryInput(c, &v.query, label, label)
			if input.Focused() && !v.scopeOpen && !v.busy && s.browser == nil && s.viewer == nil && s.picker == nil {
				enter = input.Submitted()
				if c.Shortcut(0, ui.KeyDown) {
					step = 1
				} else if c.Shortcut(0, ui.KeyUp) {
					step = -1
				}
			}
			if v.focus {
				input.Focus()
				v.focus = false
			}
			if all {
				s.scopeMenu(c, v, peers, scope)
			}
			if strings.TrimSpace(v.query) != v.last {
				s.searchFiles(v, false)
			}
		})
		if s.center != v {
			return
		}
		note := s.fileCenterNote(c, v)
		metadata(c, note).FillWidth().Height(detailSize + spaceS).SingleLine().TruncateMiddle().Tooltip(note)
		if len(peers) == 0 && v.last == "" && v.current.Root.ID == "" {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(spaceM).Children(func() {
				metadata(c, i18n.Text("folder.noTrusted")).Tooltip(i18n.Text("folder.trustHint")).Grow(1).MinWidth(0).SingleLine()
				if secondary.compact(c, i18n.Text("folder.devices"), false).Clicked() {
					s.page = pageDevices
					s.pageChanged()
				}
			})
		}
		if all && v.last == "" {
			s.locationRows(c, v, peers)
		} else if v.search != nil {
			s.fileResultRows(c, v, enter, step)
		} else {
			s.fileCenterRows(c, v)
		}
	})
}

func (s *panel) fileCenterNote(c *ui.Context, v *fileCenter) string {
	if s.overFileResults() && s.browser.showBusy(c) {
		return i18n.Display(s.browser.status)
	}
	if s.bookmarks.unsaved {
		return i18n.Text("files.unsaved")
	}
	if v.notice != "" {
		return i18n.Display(v.notice)
	}
	if v.busy && !holdFolderFrame(c, &v.until) {
		return i18n.Text("search.indexing")
	}
	if v.last == "" {
		return i18n.Text("files.private")
	}
	r := v.search
	if r == nil {
		return ""
	}
	if v.allLocations() && !v.local && !v.history && len(v.selected) == 0 {
		return i18n.Text("files.choose")
	}
	labels := []string{i18n.Text("search.results", r.count())}
	pending, more := r.localPending || r.historyPending, r.more
	for _, p := range r.remote {
		pending = pending || p.pending
		more = more || p.more
	}
	if pending && !holdFolderFrame(c, &r.delay) {
		labels = append(labels, i18n.Text("search.running"))
	}
	if more {
		labels = append(labels, i18n.Text("files.partial"))
	}
	return strings.Join(labels, " · ")
}

func (r *fileResults) count() int {
	n := len(r.local) + len(r.history)
	for _, p := range r.remote {
		n += len(p.matches)
	}
	return n
}

func (s *panel) folderOverlaps(path string) bool {
	contains := func(parent, child string) bool {
		rel, err := filepath.Rel(parent, child)
		return err == nil && filepath.IsLocal(rel)
	}
	for _, list := range s.grants {
		for _, g := range list.items {
			if contains(g.Path, path) || contains(path, g.Path) {
				return true
			}
		}
	}
	return false
}

func (s *panel) fileCenterRows(c *ui.Context, v *fileCenter) {
	roots, items := s.bookmarks.roots, v.entries
	home := v.current.Root.ID == "" && v.last == ""
	n := len(items)
	if home {
		n = len(roots)
	} else if v.last != "" {
		return
	}
	if n == 0 {
		if v.last == "" {
			text := i18n.Text("browser.empty")
			if home {
				text = i18n.Text("files.empty")
			}
			ui.Column(c).FillWidth().Grow(1).Center().Gap(spaceM).Children(func() {
				medallion(c, folderIcon, 48, accents(c.Theme()).folder)
				ui.Text(c, text).TextColor(c.Theme().TextMuted)
			})
		}
		return
	}
	ui.List(c.Key("file-rows"), &v.list, n).FillWidth().Grow(1).MinHeight(0).Disabled(v.busy).DimDisabled(false).Rows(func(row ui.ListRow) {
		if home {
			s.localFileRow(row.Context, v, files.LocalItem{Root: roots[row.Index], Relative: ".", Directory: true}, row.Index)
		} else {
			s.localFileRow(row.Context, v, items[row.Index], -1)
		}
	})
}

func (s *panel) activateLocal(v *fileCenter, item files.LocalItem) {
	if item.Directory {
		s.listLocal(v, item)
	} else {
		s.openLocalResult(v, item, v.last == "")
	}
}

func (s *panel) localFileRow(c *ui.Context, v *fileCenter, item files.LocalItem, index int) {
	path := filepath.Join(item.Root.Path, item.Relative)
	source := path
	if index >= 0 && s.folderOverlaps(path) {
		source = i18n.Text("files.overlap", path)
	}
	ui.Row(c).FillWidth().Gap(spaceS).AlignItems(ui.Center).Children(func() {
		var locate func()
		if v.last != "" {
			locate = func() { s.openLocalResult(v, item, true) }
		}
		if fileCenterRow(c, filepath.Base(path), source, item.Directory, locate).PaddingX(spaceM).Width(0).Grow(1).Clicked() {
			s.activateLocal(v, item)
		}
		if v.last != "" && resultLocate(c, path) {
			s.openLocalResult(v, item, true)
		}
		if index >= 0 && ghost.compact(c, i18n.Text("action.remove"), false).Label(i18n.Text("action.removeName", path)).Clicked() {
			s.setBookmarks(slices.Delete(slices.Clone(s.bookmarks.roots), index, index+1))
			s.resetFileCenter()
		}
	})
}

func fileCenterRow(c *ui.Context, name, source string, directory bool, locate func()) ui.Element {
	t := c.Theme()
	row := ui.ButtonBase(c).Label(name).Description(source).Tooltip(source).FillWidth().MinWidth(0).AlignItems(ui.Center).Gap(spaceM).Padding(spaceS).Radius(buttonRadius)
	if row.Hovered() || row.FocusVisible() {
		row.Background(t.SurfaceHover)
	}
	row.Children(func() {
		if directory {
			folderGlyph(c, folderPalettes[0])
		} else {
			ui.Box(c).Size(listCoverSize, listCoverSize).Shrink(0).Center().Children(func() { fileGlyph(c, name) })
		}
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			titleText(c, name, detailSize).SingleLine().TruncateMiddle()
			path := metadata(c, source).SingleLine().TruncateMiddle()
			if locate != nil && path.Cursor(ui.CursorPointer).Clicked() {
				locate()
			}
		})
	})
	return row
}

func (s *panel) showFileRecord(record transfer) {
	origin := s.center
	if origin != nil {
		s.suspendFileSearch(origin)
	}
	s.page = pageHistory
	s.pageChanged()
	s.historyOrigin = origin
	s.resetHistoryList()
	s.historyQuery = record.Name
	s.filter, s.deviceFilter, s.batchFilter = 0, historyDevice{}, record.BatchID
}

func (s *panel) locationRows(c *ui.Context, v *fileCenter, peers []device) {
	t := c.Theme()
	ui.Scroll(c.Key("all-locations")).FillWidth().Grow(1).MinHeight(0).Gap(spaceS).Disabled(v.busy).DimDisabled(false).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(spaceS).Children(func() {
			titleText(c, i18n.Text("diagnostics.local"), detailSize).Grow(1)
			if ghost.tool(c, plusIcon, i18n.Text("files.add"), false).Disabled(v.picking).DimDisabled(false).Clicked() {
				s.pickLocal(v)
			}
		})
		roots := s.bookmarks.roots
		if len(roots) == 0 {
			metadata(c, i18n.Text("files.empty")).MarginLeft(spaceS)
		}
		for i, root := range roots {
			s.localFileRow(c.Key(root.ID), v, files.LocalItem{Root: root, Relative: ".", Directory: true}, i)
		}
		names := make(map[string]int)
		for _, p := range peers {
			names[p.Name]++
		}
		for _, p := range peers {
			root := v.locations[p.Pin]
			if root == nil {
				continue
			}
			ui.Column(c.Key(p.Pin)).FillWidth().Gap(spaceXS).Children(func() {
				subtleDivider(c).MarginY(spaceXS)
				ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(spaceS).Children(func() {
					icon(c, peerShape(p), iconSize, s.peerFolderColor(t, p.Pin))
					label := i18n.Text("format.deviceID", p.Name, p.Pin)
					dot, status := s.states[p.Pin].indicator(t)
					if root.page.Route != "" && !root.offline {
						status = i18n.Display(root.page.Route)
					}
					ui.Column(c).Grow(1).MinWidth(0).Children(func() {
						name := p.Name
						if names[name] > 1 {
							name = label
						}
						titleText(c, name, detailSize).SingleLine().TruncateMiddle().Tooltip(label)
						ui.Row(c).AlignItems(ui.Center).Gap(spaceXS).Children(func() {
							ui.Box(c).Size(statusDot, statusDot).Radius(statusDot / 2).Background(dot)
							metadata(c, status).SingleLine().TruncateMiddle()
						})
					})
					if ghost.tool(c, sendIcon, i18n.Text("files.share"), false).Tooltip(label).Clicked() {
						s.pickFolder(p)
					}
				})
				s.remoteFolderRows(c, root)
			})
		}
	})
}

func (s *panel) remoteFolderRows(c *ui.Context, root *remoteBrowser) {
	if len(root.page.Items) == 0 {
		if root.listing && !root.revalidating {
			folderSkeletonRow(c, i18n.Display(root.status), s.prefs.compact())
		} else if root.status != "" {
			ui.Text(c, i18n.Display(root.status)).TextColor(c.Theme().TextMuted).MaxLines(3).Tooltip(i18n.Display(root.status))
		}
		return
	}
	ui.Column(c).FillWidth().Children(func() {
		for i, item := range root.page.Items {
			if item.Size >= 0 {
				continue
			}
			if i != 0 {
				subtleDivider(c).MarginLeft(56)
			}
			if directoryButton(c, item, root.cancel != nil && !root.revalidating, s.peerPalette(root.peer.Pin), s.prefs.compact()).Clicked() {
				if s.center != nil {
					if root.listing && root.cancel != nil {
						root.cancel()
						root.readGen++
						root.cancel = nil
						root.listing = false
						root.revalidating = false
					}
					s.browser = &remoteBrowser{peer: root.peer, stack: root.stack, page: root.page}
				}
				s.enterDirectory(s.browser, item)
			}
		}
	})
}

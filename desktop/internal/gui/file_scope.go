package gui

import (
	"path"
	"strconv"

	"flitkin/internal/i18n"
	"github.com/egoist/mygo/ui"
)

func (s *panel) sourceName(p device) string {
	for _, other := range s.list {
		if other.Name == p.Name && other.Pin != p.Pin && other.Expires == 0 {
			return i18n.Text("format.deviceID", p.Name, p.Pin)
		}
	}
	return p.Name
}

func (s *panel) searchLabels(v *fileCenter) (string, string) {
	if v.current.Root.ID != "" {
		return i18n.Text("search.hint"), ""
	}
	if !v.allLocations() {
		return i18n.Text("files.searchLocal"), ""
	}
	if v.selected == nil {
		return i18n.Text("files.search"), i18n.Text("files.scope")
	}
	n := len(v.selected)
	if v.local {
		n++
	}
	if v.history {
		n++
	}
	if n == 1 {
		if v.local {
			return i18n.Text("files.searchLocal"), i18n.Text("files.local")
		}
		if v.history {
			return i18n.Text("files.searchHistory"), i18n.Text("history.title")
		}
		for _, p := range v.selected {
			return i18n.Text("files.searchPeer", p.Name), s.sourceName(p)
		}
	}
	return i18n.Text("files.searchSelected"), i18n.Text("files.selected", n)
}

func (s *panel) scopeMenu(c *ui.Context, v *fileCenter, peers []device, label string) {
	t := c.Theme()
	m := ui.MenuBase(c.Key("file-scope"), &v.scopeOpen)
	b := m.Trigger.Label(i18n.Text("files.scope")).Description(label).Tooltip(label).Height(buttonHeight).
		PaddingX(spaceS).MaxWidth(min(170, folderPaneWidth(c)*0.4)).Gap(spaceXS).Radius(buttonRadius).Border(1, t.Border)
	fg := t.Text
	if v.selected != nil {
		b.Background(accents(t).selected)
		fg = accents(t).onSelected
	} else if b.Hovered() || b.FocusVisible() {
		b.Background(t.SurfaceHover)
	}
	b.Children(func() {
		ui.Text(c, label).MinWidth(0).SingleLine().TruncateMiddle().TextColor(fg).FontSize(bodySize)
		icon(c, chevronIcon, toolIconSize, fg)
	})
	m.Popup(func(panel ui.Element) {
		panel.Width(min(310, folderPaneWidth(c))).Padding(spaceXS).Radius(cardRadius).Border(1, t.Border).Background(t.Surface).Shadow(0, 4, 14, 0, surfaces(t).shadowCard)
		item := func(name, status string, checked bool) bool {
			row := m.CheckItem(checked).KeepOpen().Label(name).Disabled(status != "" && !checked).
				FillWidth().Height(buttonHeight).PaddingX(spaceS).Gap(spaceS).Radius(buttonRadius).AlignItems(ui.Center)
			if row.Highlighted() {
				row.Background(t.SurfaceHover)
			}
			row.Children(func() {
				ui.Box(c).Size(toolIconSize, toolIconSize).Shrink(0).Children(func() {
					if checked {
						icon(c, checkIcon, toolIconSize, t.Success)
					}
				})
				ui.Text(c, name).Grow(1).SingleLine().TruncateMiddle().MinWidth(0).FontSize(bodySize).Tooltip(name)
				if status != "" {
					metadata(c, i18n.Text(status)).Shrink(0)
				}
			})
			return row.Clicked()
		}
		custom := func() {
			if v.selected != nil {
				return
			}
			v.selected = make(map[string]device)
			for _, p := range peers {
				if s.sourceStatus(v, p.Pin) == "" {
					v.selected[p.Pin] = p
				}
			}
		}
		changed := false
		if item(i18n.Text("files.all"), "", v.selected == nil) {
			if v.selected == nil {
				v.fileScope = fileScope{selected: make(map[string]device)}
			} else {
				v.fileScope = fileScope{local: true, history: true}
			}
			changed = true
		}
		subtleDivider(c)
		if item(i18n.Text("files.local"), "", v.local) {
			custom()
			v.local = !v.local
			changed = true
		}
		if item(i18n.Text("history.title"), "", v.history) {
			custom()
			v.history = !v.history
			changed = true
		}
		if len(peers) > 0 {
			subtleDivider(c)
		}
		for _, p := range peers {
			status := s.sourceStatus(v, p.Pin)
			checked := v.includes(p.Pin) && (v.selected != nil || status == "")
			if item(s.sourceName(p), status, checked) {
				custom()
				if checked {
					delete(v.selected, p.Pin)
				} else {
					v.selected[p.Pin] = p
				}
				s.syncFilePeers(v, nil)
			}
		}
		if changed {
			s.searchFiles(v, false)
		}
	})
}

type fileGroup struct {
	title   string
	count   int
	pending bool
	peer    *peerResults
	history bool
}

func resultLocate(c *ui.Context, path string) bool {
	return ghost.tool(c, folderIcon, "", false).Label(i18n.Text("action.locateName", path)).Tooltip(i18n.Text("action.locate")).Clicked()
}

func (s *panel) fileResultRows(c *ui.Context, v *fileCenter, enter bool, step int) {
	r := v.search
	var groups []fileGroup
	n := 0
	add := func(g fileGroup) {
		if g.count == 0 && !g.pending && (g.peer == nil || !g.peer.failed && g.peer.unavailable == "") {
			return
		}
		groups = append(groups, g)
		n += 1 + g.count
	}
	add(fileGroup{title: i18n.Text("files.local"), count: len(r.local), pending: r.localPending})
	for _, peer := range s.list {
		if p := r.remote[peer.Pin]; p != nil {
			add(fileGroup{title: s.sourceName(peer), count: len(p.matches), pending: p.pending, peer: p})
		}
	}
	add(fileGroup{title: i18n.Text("history.title"), count: len(r.history), pending: r.historyPending, history: true})
	if n == 0 {
		return
	}
	// Headers and pending rows cannot be opened, even while the old results are visible.
	match := func(index int) (*fileGroup, int) {
		for i := range groups {
			g := &groups[i]
			if index <= g.count {
				if index > 0 && !g.pending {
					return g, index - 1
				}
				break
			}
			index -= g.count + 1
		}
		return nil, -1
	}
	if enter && v.resultRow < 0 {
		step = 1
	}
	if step != 0 {
		for i := v.resultRow + step; i >= 0 && i < n; i += step {
			if g, _ := match(i); g != nil {
				v.resultRow = i
				v.list.ScrollIntoView(i)
				break
			}
		}
	}
	v.list.Selected = &v.resultRow
	list := ui.List(c.Key("file-results"), &v.list, n).FillWidth().Grow(1).MinHeight(0).Disabled(v.busy).DimDisabled(false)
	list.Rows(func(row ui.ListRow) {
		i, c := row.Index, row.Context
		for _, g := range groups {
			if i > g.count {
				i -= 1 + g.count
				continue
			}
			p := g.peer
			if i == 0 {
				ui.Row(c).FillWidth().Height(buttonHeight).Gap(spaceS).AlignItems(ui.Center).Children(func() {
					shape, color := folderIcon, c.Theme().TextMuted
					if p != nil {
						shape, color = peerShape(p.peer), s.peerFolderColor(c.Theme(), p.peer.Pin)
					} else if g.history {
						shape = historyIcon
					}
					icon(c, shape, toolIconSize, color)
					titleText(c, g.title, bodySize).SingleLine().TruncateMiddle().MinWidth(0).Tooltip(g.title)
					if g.count > 0 {
						countBadge(c, strconv.Itoa(g.count))
					}
					ui.Spacer(c)
					switch {
					case p != nil && p.unavailable != "":
						metadata(c, i18n.Text(p.unavailable))
					case p != nil && p.failed && !p.pending:
						metadata(c, i18n.Text("files.failed")).SingleLine().TruncateMiddle()
						if ghost.compact(c, i18n.Text("action.retry"), false).Clicked() {
							v.notice = ""
							s.searchFilePeer(v, r, p)
						}
					case g.pending && !holdFolderFrame(c, &r.delay):
						status := "search.running"
						if p == nil && !g.history && v.indexCancel != nil {
							status = "search.indexing"
						}
						metadata(c, i18n.Text(status))
					}
				})
				return
			}
			i--
			ui.Column(c).FillWidth().Disabled(g.pending).DimDisabled(false).Children(func() {
				switch {
				case p != nil:
					hit := p.matches[i]
					ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
						var locate func()
						if path.Dir(hit.Path) != "/" {
							locate = func() { s.openFileResult(v, p.peer, hit, "action.locate") }
						}
						if fileCenterRow(c, path.Base(hit.Path), hit.Path, hit.Size < 0, locate).Grow(1).Width(0).Clicked() {
							s.openFileResult(v, p.peer, hit, "")
						}
						if locate != nil && resultLocate(c, hit.Path) {
							locate()
						}
					})
				case g.history:
					record := r.history[i]
					if fileCenterRow(c, record.Name, i18n.Text("history.title")+" · "+record.Peer, false, nil).Clicked() {
						s.showFileRecord(record)
					}
				default:
					s.localFileRow(c, v, r.local[i], -1)
				}
			})
			return
		}
	})
	if s.center != v || v.busy || s.browser != nil || !enter && !list.Submitted() {
		return
	}
	if g, i := match(v.resultRow); g != nil {
		switch {
		case g.peer != nil:
			s.openFileResult(v, g.peer.peer, g.peer.matches[i], "")
		case g.history:
			s.showFileRecord(r.history[i])
		default:
			s.activateLocal(v, r.local[i])
		}
	}
}

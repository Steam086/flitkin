package gui

import (
	"fmt"
	"slices"
	"time"

	"flitkin/internal/api"
	"flitkin/internal/diag"
	"flitkin/internal/i18n"
	"github.com/egoist/mygo/ui"
)

type folderWorkspace struct {
	bookmarks              localBookmarks
	center, historyOrigin  *fileCenter
	searchSlots            chan struct{}
	remoteTree, liveSearch bool
	browser                *remoteBrowser
	shownBrowser           *remoteBrowser
	showPeerAt             time.Time
	remoteRoots            map[string]api.FolderPage
	grants                 map[string]*grantList
	showFoldersAt          time.Time
	refreshGrantsAt        time.Time
}

type grantList struct {
	items   []api.FolderGrant
	loading bool
	pending bool
	failure string
}

// Preview and player commands need a browser, but do not navigate away from global search.
func (s *panel) overFileResults() bool {
	return s.browser != nil && s.center != nil && s.browser.fileOrigin == s.center
}

func (s *panel) folderLocked() bool {
	v := s.browser
	return v != nil && !v.batch && (v.creating || len(v.paths) > 0 || v.cancel != nil && !v.listing)
}

func (s *panel) selectFolderPeer(p device) {
	s.closeFileCenter()
	prev := s.browser
	s.showPeerAt = time.Time{}
	if prev != nil {
		prev.library.stopSearch()
		prev.cancelArtwork()
		s.closeViewer()
		if s.picker != nil && s.picker.origin.browser == prev {
			s.closePicker()
		}
	}
	if prev != nil && prev.cancel != nil && !prev.batch {
		prev.cancel()
	}
	s.browser = nil
	if p.Pin == "" || p.Expires != 0 {
		s.shownBrowser = nil
		return
	}
	next := &remoteBrowser{peer: p, stack: []folderLocation{{title: i18n.Text("folder.title")}}}
	hasCache := false
	if !s.states[p.Pin].offline && s.remoteRoots != nil {
		if cached, ok := s.remoteRoots[p.Pin]; ok {
			next.page = cached
			hasCache = true
		}
	}
	s.browser = next
	s.readRemote(next)
	if hasCache || !next.listing || prev == nil || prev.peer.Pin == p.Pin || len(prev.stack) > 1 || prev.library != nil {
		s.shownBrowser = next
		return
	}
	s.shownBrowser = prev
}

func (s *panel) loadGrants(peers []device) {
	slots := make(map[string]*grantList, len(peers))
	for _, p := range peers {
		slot := &grantList{loading: true, pending: true}
		if old := s.grants[p.Pin]; old != nil {
			slot.items, slot.loading, slot.failure = old.items, old.loading, old.failure
		}
		slots[p.Pin] = slot
		s.grants[p.Pin] = slot
	}
	s.fileTask(func(update func(func())) {
		for _, p := range peers {
			if s.ctx.Err() != nil {
				return
			}
			slot := slots[p.Pin]
			list, err := s.d.Folders(p.Pin)
			update(func() {
				if s.grants[p.Pin] != slot {
					return
				}
				slot.pending, slot.loading = false, false
				if err != nil {
					diag.Warn(diag.Permission, err)
					slot.failure = i18n.Wire("grant.load")
					return
				}
				slot.items, slot.failure = list, ""

			})
		}
	})
}

func (s *panel) folderPeers(frameTime time.Time) ([]device, time.Time) {
	if s.grants == nil {
		s.refreshGrantsAt = time.Time{}
		s.showFoldersAt = frameTime.Add(100 * time.Millisecond)
		s.grants = make(map[string]*grantList)
		if s.center == nil && s.selected < len(s.list) {
			s.selectFolderPeer(s.list[s.selected])
		}
	}
	var peers, missing []device
	var expires time.Time
	now := frameTime.UnixMilli()
	for _, p := range s.list {
		if p.Expires != 0 {
			continue
		}
		peers = append(peers, p)
		if g := s.grants[p.Pin]; g == nil {
			missing = append(missing, p)
		} else {
			g.items = slices.DeleteFunc(g.items, func(item api.FolderGrant) bool {
				if item.Until == 0 {
					return false
				}
				if item.Until <= now {
					return true
				}
				if expires.IsZero() || item.Until < expires.UnixMilli() {
					expires = time.UnixMilli(item.Until)
				}
				return false
			})
			v := s.folders
			if v != nil && v.phone.Pin == p.Pin && v.grant.ID != "" && !v.busy && !g.pending && g.failure == "" {
				i := slices.IndexFunc(g.items, func(item api.FolderGrant) bool { return item.ID == v.grant.ID })
				if i < 0 {
					if v.grant.Until == 0 || v.grant.Until > now {
						s.folders = nil
					}
				} else if g.items[i] != v.grant {
					if v.grant != v.draft || v.minutes >= 0 {
						v.failure = i18n.Wire("grant.changed")
					}
					v.grant, v.draft, v.minutes = g.items[i], g.items[i], -1
				}
			}
		}
	}
	if len(missing) > 0 {
		s.loadGrants(missing)
	}
	if len(peers) != len(s.grants) {
		for pin := range s.grants {
			if !slices.ContainsFunc(peers, func(p device) bool { return p.Pin == pin }) {
				if s.folders != nil && s.folders.phone.Pin == pin {
					s.folders = nil
				}
				delete(s.grants, pin)
				delete(s.remoteRoots, pin)
			}
		}
	}
	for _, p := range peers {
		if s.states[p.Pin].offline {
			delete(s.remoteRoots, p.Pin)
		}
	}
	if center := s.center; center != nil && center.locations != nil {
		for pin, root := range center.locations {
			i := s.deviceIndex(pin)
			if i < 0 || s.grants[pin] == nil || s.list[i].Policy != root.peer.Policy {
				if root.cancel != nil {
					root.cancel()
				}
				delete(center.locations, pin)
				delete(s.remoteRoots, pin)
			}
		}
		if s.browser == nil && center.current.Root.ID == "" && center.last == "" {
			for _, p := range peers {
				root := center.locations[p.Pin]
				if root == nil {
					root = &remoteBrowser{peer: p, stack: []folderLocation{{title: i18n.Text("folder.title")}}, page: s.remoteRoots[p.Pin]}
					center.locations[p.Pin] = root
					s.readRemote(root)
				} else {
					root.peer = p
					if root.offline != s.states[p.Pin].offline {
						s.readRemote(root)
					}
				}
			}
		}
	}
	if v := s.browser; s.overFileResults() && v.cancel == nil && s.viewer == nil && s.picker == nil {
		s.center.notice = v.status
		s.browser, s.shownBrowser = nil, nil
	}
	if v := s.browser; v != nil {
		if view := v.library; view != nil && view.mode == "action.search" && s.states[v.peer.Pin].offline {
			view.stopSearch()
			if v.listing && v.cancel != nil {
				v.cancel()
			}
			view.clearResults()
			view.progress = i18n.Wire("folder.deviceOffline")
		}
		if s.grants[v.peer.Pin] == nil {
			s.selectFolderPeer(device{})
		} else if len(v.stack) == 1 && v.library == nil && (v.cancel == nil || v.listing) && v.offline != s.states[v.peer.Pin].offline {
			s.readRemote(v)
		}
	}
	return peers, expires
}

func (s *panel) waitForOverview(c *ui.Context) bool {
	if s.center != nil && s.center.locations == nil {
		return false
	}
	delay := s.showFoldersAt.Sub(c.Now())
	if delay <= 0 {
		return false
	}
	v := s.browser
	pending := v != nil && v.listing
	if s.center != nil {
		for _, root := range s.center.locations {
			pending = pending || root.listing && !root.revalidating
		}
	}
	for pin, g := range s.grants {
		if g.loading && (v == nil || pin == v.peer.Pin) {
			pending = true
			break
		}
	}
	if pending {
		c.After(delay)
	}
	return pending
}

func holdFolderFrame(c *ui.Context, until *time.Time) bool {
	if until.IsZero() {
		*until = c.Now().Add(100 * time.Millisecond)
	}
	if delay := until.Sub(c.Now()); delay > 0 {
		c.After(delay)
		return true
	}
	return false
}

func (s *panel) folderPage(c *ui.Context, wide bool, peers []device) {
	if len(peers) == 0 {
		if s.center == nil {
			s.showFileCenter()
		}
		s.fileCenterView(c, s.center, peers)
		return
	}
	detail := func() {
		active := s.browser
		holdPeer := active != nil && active.listing && !active.revalidating && s.shownBrowser != nil &&
			s.shownBrowser != active && s.grants[s.shownBrowser.peer.Pin] != nil && holdFolderFrame(c, &s.showPeerAt)
		if s.center != nil && (active == nil || s.overFileResults() || holdPeer && len(s.shownBrowser.stack) == 1 && s.shownBrowser.library == nil) {
			if s.overFileResults() && active.cancel != nil && !active.batch && s.viewer == nil && s.picker == nil && c.Shortcut(0, ui.KeyEscape) {
				active.cancel()
			}
			ui.Column(c.Key("locations")).Fill().Disabled(active != nil).DimDisabled(false).Children(func() { s.fileCenterView(c, s.center, peers) })
			return
		}
		if holdPeer {
			active = s.shownBrowser
		} else {
			s.shownBrowser = active
		}
		if active != nil && active.library != nil {
			ui.Column(c.Key("folder-library")).Fill().Disabled(holdPeer).DimDisabled(false).Children(func() {
				s.libraryView(c, active)
			})
			return
		}
		if active != nil && len(active.stack) > 1 {
			ui.Column(c.Key("folder-browser")).Fill().Disabled(holdPeer).DimDisabled(false).Children(func() {
				s.browserView(c, active)
			})
			return
		}
		ui.Column(c.Key("folder-overview")).Fill().Disabled(holdPeer).DimDisabled(false).Children(func() {
			s.folderOverview(c, active, peers, wide)
		})
	}
	if wide {
		splitPanes(c, peerListWidth, func() { s.folderSidebar(c, peers) }, detail)
		return
	}
	ui.Row(c).FillWidth().Padding(spaceS, gutter).AlignItems(ui.Center).Gap(spaceS).Children(func() {
		s.fileCenterButton(c)
		label := i18n.Text("files.all")
		if s.center == nil {
			label = i18n.Text("folder.selectDevice")
		} else if s.center.locations == nil {
			label = i18n.Text("files.local")
		}
		if s.browser != nil && !s.overFileResults() {
			label = s.browser.peer.Name
		}
		b := ui.ButtonBase(c).Label(i18n.Text("folder.switchDevice")).Disabled(s.folderLocked()).Grow(1).MinWidth(0).Height(toolHeight).PaddingX(spaceM).Radius(buttonRadius).Background(c.Theme().Surface).Border(1, c.Theme().Border).Gap(spaceS)
		b.Children(func() {
			icon(c, devicesIcon, iconSize, c.Theme().TextMuted)
			ui.Text(c, label).Grow(1).MinWidth(0).SingleLine().TruncateMiddle()
			icon(c, chevronIcon, toolIconSize, c.Theme().TextMuted)
		})
		b.PopoverMenuButton(func(m *ui.Menu) { s.folderPeerMenu(m, peers, false) })
		local := secondary
		if s.browser == nil && s.center == nil {
			local = primary
		}
		if local.tool(c, folderIcon, i18n.Text("folder.local"), s.folderLocked()).Clicked() {
			s.selectFolderPeer(device{})
		}
	})
	ui.Column(c).FillWidth().Grow(1).MinHeight(0).Background(c.Theme().Surface).Children(detail)
}

func (s *panel) folderPeerMenu(m *ui.Menu, peers []device, add bool) {
	if !add && m.Item(i18n.Text("files.all")).Radio(s.center != nil && s.center.locations != nil && s.browser == nil).Chosen() {
		s.showLocations()
	}
	for _, p := range peers {
		option := m.Item(i18n.Text("format.deviceID", p.Name, p.Pin)).ID(p.Pin)
		if !add {
			option.Radio(s.browser != nil && s.browser.peer.Pin == p.Pin)
		}
		if option.Chosen() {
			if add {
				s.pickFolder(p)
			} else {
				s.selectFolderPeer(p)
			}
		}
	}
}

func (s *panel) folderSidebar(c *ui.Context, peers []device) {
	t := c.Theme()
	sf := surfaces(t)
	online := 0
	names := make(map[string]int)
	for _, p := range peers {
		names[p.Name]++
		if s.states[p.Pin].online {
			online++
		}
	}
	paneHeader(c, sf.pane, func() {
		ui.Column(c).Gap(2).Children(func() {
			titleText(c, i18n.Text("nav.folders"), headingSize)
			ui.Textf(c, i18n.Text("device.onlineCount"), online, len(peers)).FontSize(captionSize).TextColor(t.TextMuted).SingleLine().
				ContentTransition(numericRoll(false))
		})
	})
	ui.Column(c).FillWidth().Grow(1).MinHeight(0).Padding(spaceM).Gap(spaceS).Children(func() {
		for _, key := range []string{"files.all", "files.local"} {
			all := key == "files.all"
			label := i18n.Text(key)
			row := peerRow(c.Key(key), label, s.center != nil && (s.browser == nil || s.overFileResults()) && (s.center.locations != nil) == all).Height(toolHeight + spaceS).Disabled(s.folderLocked()).DimDisabled(false)
			row.Children(func() {
				shape := folderIcon
				if all {
					shape = devicesIcon
				}
				icon(c, shape, iconSize, t.TextMuted)
				titleText(c, label, detailSize).Grow(1).MinWidth(0).SingleLine().TruncateMiddle()
			})
			if row.Clicked() {
				if all {
					s.showLocations()
				} else {
					s.showFileCenter()
				}
			}
		}
		ui.Text(c, i18n.Text("folder.trusted")).FontSize(captionSize).FontWeight(550).TextColor(t.TextMuted).MarginLeft(spaceM)
		sidebarRowH := float32(56)
		if s.prefs.compact() {
			sidebarRowH = 48
		}
		ui.Scroll(c).FillWidth().Grow(1).MinHeight(0).Gap(spaceXS).Children(func() {
			for _, p := range peers {
				selected := s.browser != nil && !s.overFileResults() && s.browser.peer.Pin == p.Pin
				label := i18n.Text("format.deviceID", p.Name, p.Pin)
				row := peerRow(c.Key(p.Pin), label, selected).Height(sidebarRowH).Disabled(s.folderLocked()).Tooltip(label)
				row.Children(func() {
					if s.states[p.Pin].offline {
						medallion(c, peerShape(p), 32, t.TextMuted)
					} else {
						deviceMedallion(c, peerShape(p), 32, s.peerPalette(p.Pin))
					}
					dot, status := s.states[p.Pin].indicator(t)
					if names[p.Name] > 1 {
						status = i18n.Text("format.deviceID", status, p.Pin)
					}
					ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
						titleText(c, p.Name, detailSize).SingleLine().TruncateMiddle()
						ui.Row(c).FillWidth().Gap(5).AlignItems(ui.Center).Children(func() {
							ui.Box(c).Size(statusDot, statusDot).Shrink(0).Radius(statusDot / 2).Background(dot)
							ui.Text(c, status).SingleLine().MinWidth(0).TruncateMiddle().FontSize(captionSize).TextColor(t.TextMuted)
						})
					})
				})
				if row.Clicked() && (!selected || len(s.browser.stack) > 1) {
					s.selectFolderPeer(p)
				}
			}
		})
		subtleDivider(c)
		ui.Text(c, i18n.Text("diagnostics.local")).FontSize(captionSize).FontWeight(550).TextColor(t.TextMuted).MarginLeft(spaceM)
		b := peerRow(c.Key("local"), i18n.Text("folder.local"), s.browser == nil && s.center == nil).Height(sidebarRowH).Disabled(s.folderLocked())
		b.Children(func() {
			medallion(c, folderIcon, 32, accents(t).folder)
			ui.Column(c).Grow(1).MinWidth(0).Gap(spaceXS).Children(func() {
				titleText(c, i18n.Text("folder.local"), detailSize)
				total := 0
				for _, g := range s.grants {
					if g.loading || g.failure != "" {
						metadata(c, i18n.Text("folder.localPermissions"))
						return
					}
					total += len(g.items)
				}
				metadata(c, i18n.Text("folder.grants", total))
			})
		})
		if b.Clicked() {
			s.selectFolderPeer(device{})
		}
	})
}

func (s *panel) folderOverview(c *ui.Context, v *remoteBrowser, peers []device, wide bool) {
	t := c.Theme()
	var peer device
	if v != nil {
		peer = v.peer
	}
	pad := float32(gutter)
	if !wide {
		pad = spaceM
	}
	headerContent := func() {
		if v != nil && v.fileOrigin != nil && v.cancel == nil {
			if ghost.tool(c, backIcon, "", false).Label(i18n.Text("action.back")).Clicked() || s.viewer == nil && s.picker == nil && c.Shortcut(0, ui.KeyEscape) {
				s.resumeFileSearch(v.fileOrigin)
				return
			}
		}
		if v == nil {
			medallion(c, folderIcon, 32, accents(t).folder)
			titleText(c, i18n.Text("folder.local"), headingSize+1).Grow(1)
		} else {
			deviceMedallion(c, peerShape(peer), 36, s.peerPalette(peer.Pin))
			dot, status := s.states[peer.Pin].indicator(t)
			if v.page.Route != "" && !v.offline {
				status = i18n.Display(v.page.Route)
			}
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				titleText(c, peer.Name, headingSize+1).SingleLine().TruncateMiddle().Tooltip(i18n.Text("format.deviceID", peer.Name, peer.Pin))
				ui.Row(c).Gap(5).AlignItems(ui.Center).Children(func() {
					ui.Box(c).Size(statusDot, statusDot).Shrink(0).Radius(statusDot / 2).Background(dot)
					ui.Text(c, status).SingleLine().FontSize(captionSize).TextColor(t.TextMuted)
				})
			})
			if s.remoteTree {
				s.libraryTools(c, v)
			}
		}
		if v != nil && v.cancel != nil && !v.revalidating {
			if ghost.tool(c, nil, i18n.Text("action.stop"), false).Clicked() {
				v.cancel()
			}
		} else if ghost.tool(c, refreshIcon, i18n.Text("action.refresh"), false).
			Disabled(v != nil && v.revalidating).DimDisabled(false).Clicked() {
			if v == nil {
				s.loadGrants(peers)
			} else {
				s.loadGrants([]device{peer})
				s.readRemote(v)
			}
		}
		if v == nil {
			primary.tool(c, plusIcon, i18n.Text("queue.addFolder"), false).PopoverMenuButton(func(m *ui.Menu) { s.folderPeerMenu(m, peers, true) })
		}
	}
	ui.Column(c).FillWidth().Grow(1).MinHeight(0).Children(func() {
		if wide {
			paneHeader(c, t.Surface, headerContent)
		} else {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(spaceS).Padding(spaceM, pad).Children(headerContent)
		}
		if v != nil && v.revalidating && v.showBusy(c) {
			ui.Box(c.Key("reval-bar")).Absolute().Top(headerHeight).Left(0).Right(0).Height(2).PassThrough().Children(func() {
				indeterminateBar(c).Height(2)
			})
		}
		ui.Scroll(c.Key("overview")).FillWidth().Grow(1).MinHeight(0).Padding(pageTop, pad).Gap(spaceS).Children(func() {
			if v != nil {
				folderHeading(c, receiveIcon, i18n.Text("folder.sharedWithMe"), len(v.page.Items))
				s.remoteFolderRows(c, v)
				subtleDivider(c).MarginY(spaceS)
				ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(spaceXS).Children(func() {
					s.folderActivityButton(c, peer)
					ui.Spacer(c)
					if secondary.tool(c, sendIcon, i18n.Text("files.share"), false).Clicked() {
						s.pickFolder(peer)
					}
				})
			} else {
				titleText(c, i18n.Text("folder.permissions"), headingSize)
				s.localGrants(c, peers)
			}
		})
	})
}

func folderSkeletonRow(c *ui.Context, label string, compact bool) {
	t := c.Theme()
	sf := surfaces(t)
	if label == "" {
		label = i18n.Text("status.loading")
	}
	h := float32(52)
	if compact {
		h = 44
	}
	ui.Column(c).FillWidth().Children(func() {
		ui.Row(c).FillWidth().Height(h).PaddingX(spaceM).Gap(spaceM).AlignItems(ui.Center).Children(func() {
			ui.Box(c).Size(32, 32).Shrink(0).Radius(buttonRadius).Background(sf.subtle)
			ui.Column(c).Grow(1).MinWidth(0).Gap(6).Children(func() {
				ui.Text(c, label).FontSize(bodySize).TextColor(t.TextMuted).SingleLine()
				indeterminateBar(c).Width(140).Height(3)
			})
		})
	})
}

func folderActionWidth(c *ui.Context) float32 {
	return max(44, labelWidth(c, i18n.Text("action.manage"), bodySize, 500)+2*spaceS+2)
}

func directoryButton(c *ui.Context, item api.FolderItem, disabled bool, palette folderPalette, compact bool) ui.Element {
	t := c.Theme()
	h := float32(52)
	if compact {
		h = 44
	}
	b := ui.ButtonBase(c.Key("dir" + item.ID)).Label(item.Name).Disabled(disabled).FillWidth().Height(h).Radius(cardRadius).PaddingX(spaceM).Gap(spaceM)
	targetBg := ui.Transparent
	if b.Pressed() {
		targetBg = t.SurfacePressed
	} else if b.Hovered() {
		targetBg = t.SurfaceHover
	}
	b.Background(b.AnimateColor("dir-bg", targetBg, motionQuick))
	b.Children(func() {
		folderGlyph(c, palette)
		titleText(c, item.Name, detailSize).SingleLine().Grow(1).MinWidth(0).TruncateMiddle().Tooltip(item.Name)
		accessBadge(c, item.Access())
		ui.Box(c).Width(folderActionWidth(c)).Shrink(0).Center().Children(func() { icon(c, forwardIcon, toolIconSize, t.TextMuted) })
	})
	return b
}

func (s *panel) folderActivityButton(c *ui.Context, peer device) {
	if ghost.tool(c, nil, i18n.Text("folder.activity"), false).Clicked() {
		s.folders = &folderDialog{phone: peer}
		s.loadActivity(s.folders, false)
	}
}

func (s *panel) localGrants(c *ui.Context, peers []device) {
	if !c.Now().Before(s.refreshGrantsAt) {
		if !s.refreshGrantsAt.IsZero() {
			var due []device
			for _, p := range peers {
				if !s.grants[p.Pin].pending && !(s.folders != nil && s.folders.busy && s.folders.phone.Pin == p.Pin) {
					due = append(due, p)
				}
			}
			if len(due) > 0 {
				s.loadGrants(due)
			}
		}
		s.refreshGrantsAt = c.Now().Add(5 * time.Second)
	}
	c.After(s.refreshGrantsAt.Sub(c.Now()))
	empty := true
	for _, p := range peers {
		list := s.grants[p.Pin]
		if list.failure != "" || (list.loading && len(list.items) == 0) {
			empty = false
			status := i18n.Display(list.failure)
			if list.loading {
				status = i18n.Text("status.loading")
			}
			ui.Text(c, p.Name+" · "+status).SingleLine().TruncateMiddle().TextColor(c.Theme().TextMuted)
		}
		if len(list.items) > 0 {
			empty = false
			ui.Column(c.Key(p.Pin)).FillWidth().Children(func() {
				ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(spaceS).Children(func() {
					label := i18n.Text("format.deviceID", p.Name, p.Pin)
					titleText(c, label, detailSize).Grow(1).MinWidth(0).SingleLine().TruncateMiddle().Tooltip(label)
					s.folderActivityButton(c, p)
				})
				for i, g := range list.items {
					if i != 0 {
						subtleDivider(c).MarginLeft(56)
					}
					s.grantRow(c, p, g)
				}
			})
		}
	}
	if empty {
		label := i18n.Text("folder.noShares")
		ui.Text(c, label).MarginLeft(spaceM).FontSize(bodySize).TextColor(c.Theme().TextMuted)
	}
}

func folderHeading(c *ui.Context, shape *ui.SVG, label string, n int) {
	ui.Row(c).AlignItems(ui.Center).Gap(6).Height(toolHeight).Children(func() {
		icon(c, shape, toolIconSize, c.Theme().Success)
		titleText(c, label, bodySize).TextColor(c.Theme().TextMuted)
		if n > 0 {
			countBadge(c, fmt.Sprint(n))
		}
	})
}

func accessBadge(c *ui.Context, level string) {
	t := c.Theme()
	fg := t.TextMuted
	switch level {
	case api.AddFiles:
		fg = t.Success
	case api.DropOnly:
		fg = t.Warning
	}
	badge(c, accessLabel(level), fg)
}

func grantDetail(g api.FolderGrant) string {
	route, until := i18n.Text("route.lanOnly"), i18n.Text("grant.permanent")
	if g.Tail {
		route = i18n.Text("grant.tail")
	}
	if g.Until != 0 {
		until = time.UnixMilli(g.Until).Local().Format(i18n.Text("date.expiry"))
	}
	if g.Frozen {
		return accessLabel(g.Access) + " · " + route + " · " + until
	}
	return route + " · " + until
}

func folderGlyph(c *ui.Context, palette folderPalette) {
	ui.Box(c).Size(listCoverSize, listCoverSize).Shrink(0).Center().Children(func() {
		icon(c, folderListIcon, listIconSize, palette.icon(c.Theme().Dark))
	})
}

func (s *panel) grantRow(c *ui.Context, p device, g api.FolderGrant) {
	t := c.Theme()
	ui.Row(c.Key(p.Pin+g.ID)).FillWidth().AlignItems(ui.Center).Gap(spaceM).Padding(spaceS, spaceM).Children(func() {
		folderGlyph(c, s.peerPalette(p.Pin))
		ui.Column(c).Grow(1).MinWidth(0).Gap(spaceXS).Children(func() {
			titleText(c, g.Name, detailSize).SingleLine().TruncateMiddle().Tooltip(g.Path)
			metadata(c, grantDetail(g)).TruncateMiddle().Tooltip(grantDetail(g))
		})
		if g.Frozen {
			badge(c, i18n.Text("grant.paused"), t.Warning)
		} else {
			accessBadge(c, g.Access)
		}
		if ghost.compact(c, i18n.Text("action.manage"), false).Width(folderActionWidth(c)).Shrink(0).Clicked() {
			s.folders = &folderDialog{phone: p, grant: g, draft: g, minutes: -1}
		}
	})
}

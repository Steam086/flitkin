package gui

import (
	"context"
	"slices"
	"strings"
	"time"

	"flitkin/internal/api"
	"flitkin/internal/diag"
	"flitkin/internal/files"
	"flitkin/internal/i18n"
	"github.com/egoist/mygo/ui"
)

type libraryView struct {
	mode, query, last, progress string
	stop                        context.CancelFunc
	queries                     chan string
	searchDone                  <-chan struct{}
	restartSearch               bool
	scope                       searchScope
	pending                     bool
	showSearchAt                time.Time
	positions                   [][][2]int
	list                        ui.ListState
	selected                    int
	origin                      []folderLocation
	previous                    *libraryView
	previousDepth               int
	access                      string
	resume                      bool
	page                        api.FolderPage
	favorites                   []api.Favorite
}

func (v *remoteBrowser) currentPath() string {
	names := make([]string, 0, len(v.stack)-1)
	for _, dir := range v.stack[1:] {
		names = append(names, dir.title)
	}
	return "/" + strings.Join(names, "/")
}

func (s *panel) lookup(v *remoteBrowser, message string, work func(context.Context) (func(), error)) {
	if v.cancel != nil || v.library != nil && v.library.pending {
		return
	}
	v.cancelArtwork()
	view := v.library
	var drain <-chan struct{}
	if view != nil && view.mode == "action.search" {
		live := view.queries != nil
		drain = view.stopSearch()
		view.restartSearch = live
	}
	ctx, cancel := context.WithCancel(s.ctx)
	gen := v.readGen
	v.cancel, v.listing, v.status, v.showBusyAt = cancel, true, message, time.Time{}
	s.fileTask(func(update func(func())) {
		if drain != nil {
			select {
			case <-drain:
			case <-ctx.Done():
			}
		}
		var apply func()
		var err error
		if ctx.Err() == nil {
			apply, err = work(ctx)
		}
		update(func() {
			defer cancel()
			if s.browser != v || v.library != view || v.readGen != gen {
				return
			}
			v.cancel, v.listing, v.status = nil, false, ""
			if ctx.Err() != nil {
				return
			}
			if err != nil {
				diag.Warn(diag.Browse, err)
				switch api.Code(err) {
				case "ACCESS_LOST", "ACCESS_DENIED", "UNKNOWN_DEVICE", "ROUTE_CHANGED":
					if view != nil && view.mode == "action.search" {
						view.stopSearch()
						view.clearResults()
					}
					if s.overFileResults() && s.center.search != nil {
						if source := s.center.search.remote[v.peer.Pin]; source != nil {
							source.matches, source.failed = nil, true
						}
					}
				}
				v.status = err.Error()
				return
			}
			apply()
		})
	})
}

func (s *panel) addFavorite(v *remoteBrowser, path, grant string) {
	q := api.FavoriteRequest{Op: "add", Pin: v.peer.Pin, Path: path, GrantID: grant}
	s.lookup(v, i18n.Wire("favorite.checking"), func(ctx context.Context) (func(), error) {
		_, err := s.d.Favorites(ctx, q)
		return func() { v.status = i18n.Wire("favorite.added", path) }, err
	})
}

func (s *panel) libraryTools(c *ui.Context, v *remoteBrowser) {
	busy := v.cancel != nil
	tools := ui.Row(c).AlignItems(ui.Center).Gap(spaceS).Disabled(busy).DimDisabled(false)
	style := secondary
	if len(v.stack) == 1 {
		style = ghost
		tools.Gap(spaceXS).Shrink(0)
	} else {
		tools.FillWidth()
	}
	tools.Children(func() {
		if style.tool(c, searchIcon, i18n.Text("action.search"), v.offline).Clicked() || s.browser == v && !busy && !v.offline && s.viewer == nil && s.picker == nil && !c.FocusTakesText() && c.Shortcut(ui.Cmd, ui.KeyF) {
			v.cancelArtwork()
			v.savePosition()
			v.library = &libraryView{mode: "action.search", previous: v.previous, previousDepth: v.resultDepth, origin: slices.Clone(v.stack), access: v.access, resume: v.resume}
			s.startSearch(v, v.library, false)
			v.status = ""
		}
		if len(v.stack) == 1 {
			if style.tool(c, favoriteIcon, i18n.Text("favorite.title"), false).Clicked() {
				view := &libraryView{mode: "favorite.title"}
				v.library = view
				s.lookup(v, i18n.Wire("favorite.loading"), func(ctx context.Context) (func(), error) {
					list, err := s.d.Favorites(ctx, api.FavoriteRequest{Op: "list", Pin: v.peer.Pin})
					return func() { view.favorites = list }, err
				})
			}
			return
		}
		grant := v.stack[1].id
		favorite := i18n.Text("favorite.folder")
		needed := float32(3*toolLabelPadding + 2*spaceS + 6)
		for _, text := range []string{i18n.Text("action.search"), favorite, i18n.Text("download.folder")} {
			needed += labelWidth(c, text, bodySize, 500)
		}
		if needed > folderPaneWidth(c) {
			favorite = i18n.Text("favorite.short")
		}
		if secondary.tool(c, favoriteIcon, favorite, false).Label(i18n.Text("favorite.folder")).Tooltip(i18n.Text("favorite.folder")).Clicked() {
			s.addFavorite(v, v.currentPath(), grant)
		}
		if secondary.tool(c, downloadIcon, i18n.Text("download.folder"), false).Clicked() {
			view := &libraryView{mode: "download.folder"}
			v.library = view
			q := api.RemoteRequest{Op: api.Download, Paths: []string{v.currentPath()}, GrantID: grant, Recursive: true}
			s.lookup(v, i18n.Wire("download.scanning"), func(ctx context.Context) (func(), error) {
				page, err := s.d.Remote(ctx, v.peer.Pin, q)
				return func() { view.page = page }, err
			})
		}
	})
}

// Decide only after resolving the hit: search names do not establish media support.
func (s *panel) defaultResult(item api.FolderItem, media bool) string {
	switch {
	case item.Video() && s.playbackCap:
		return "action.play"
	case api.Previewable(item.Name, item.Size) || media && s.artworkCap && api.Photo(item.Name) && item.HasArtwork():
		return "action.preview"
	default:
		return "action.locate"
	}
}

func (s *panel) openResult(v *remoteBrowser, path, grant string, dir bool, match *api.RemoteMatch, action string) {
	if action == "action.play" && s.playerBusy() {
		return
	}
	q := api.RemoteRequest{Op: "locate", Paths: []string{path}, GrantID: grant}
	s.lookup(v, i18n.Wire("favorite.checking"), func(ctx context.Context) (func(), error) {
		page, err := s.d.Remote(ctx, v.peer.Pin, q)
		if err != nil {
			return nil, err
		}
		trail := page.Trail
		if len(trail) == 0 || trail[0].ID != grant || !dir && len(trail) < 2 || trail[0].Size != -1 || trail[0].Access() == api.DropOnly {
			return func() { v.status = i18n.Wire("favorite.expired") }, nil
		}
		target := trail[len(trail)-1]
		if (target.Size < 0) != dir || match != nil && !dir && (target.Size != match.Size || target.Modified != match.Modified) {
			return func() { v.status = i18n.Wire("favorite.changedItem") }, nil
		}
		var siblings []api.FolderItem
		if !dir && (action == "" || action == "action.preview" || action == "action.play") && (target.Video() || api.Photo(target.Name)) {
			listing, err := s.d.Browse(ctx, v.peer.Pin, api.BrowseRequest{Parent: trail[len(trail)-2].ID, Offset: page.FoundOffset})
			if err != nil {
				return nil, err
			}
			if listing.Route != page.Route {
				return nil, api.Fail("ROUTE_CHANGED", i18n.Wire("remote.routeChanged"))
			}
			if slices.Contains(listing.Items, target) {
				siblings = listing.Items
			}
		}
		return func() {
			if action == "" && !dir {
				action = s.defaultResult(target, page.Media)
			}
			if !dir && action != "action.locate" {
				origin := mediaOrigin{browser: v, parent: trail[len(trail)-2].ID, tail: page.Route == "Tailscale",
					rich: page.Media && s.artworkCap, resume: trail[0].Resume, siblings: siblings, limited: page.LimitedProvider}
				switch action {
				case "action.play":
					if !target.Video() {
						v.status = i18n.Wire("favorite.changedItem")
						return
					}
					s.choosePlayer(origin, target, false)
				case "action.preview":
					s.previewMedia(origin, target)
				case "action.download":
					s.downloadMedia(origin, target)
				default:
					v.status = i18n.Wire("file.reselect")
				}
				return
			}
			if v.library != nil && v.library.mode == "action.search" {
				s.holdFolderView(v)
				v.previous = v.library
			}
			v.library = nil
			v.page = api.FolderPage{}
			reveal := !dir || action == "action.locate" && len(trail) > 1
			v.highlight, v.reveal = "", false
			if reveal {
				trail = trail[:len(trail)-1]
				v.highlight, v.reveal = target.Name, true
				v.notice = i18n.Wire("search.located", target.Name)
			}
			v.stack = []folderLocation{v.stack[0]}
			for _, item := range trail {
				v.stack = append(v.stack, folderLocation{id: item.ID, title: item.Name})
			}
			if v.previous != nil || v.fileOrigin != nil {
				v.resultDepth = len(v.stack)
			}
			if reveal {
				v.stack[len(v.stack)-1].offset = page.FoundOffset
			}
			v.access, v.resume = trail[0].Access(), trail[0].Resume
			s.readRemote(v)
		}, nil
	})
}

func (s *panel) libraryView(c *ui.Context, v *remoteBrowser) {
	view := v.library
	busy := v.cancel != nil
	showBusy := busy
	if view.mode == "action.search" {
		showBusy = v.showBusy(c)
	}
	ui.Column(c).FillWidth().Grow(1).MinHeight(0).Padding(spaceM).Gap(spaceS).Background(c.Theme().Surface).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(spaceS).Children(func() {
			label, stop := i18n.Text("action.back"), i18n.Text("action.stop")
			width := max(labelWidth(c, label, bodySize, 500), labelWidth(c, stop, bodySize, 500)) + 2*spaceM + 2
			if showBusy {
				label = stop
			}
			back := secondary.button(c, label, false).Width(width).Disabled(busy && !showBusy).DimDisabled(false)
			if back.Clicked() || s.browser == v && s.viewer == nil && s.picker == nil && c.Shortcut(0, ui.KeyEscape) {
				if busy {
					v.cancel()
				} else {
					view.stopSearch()
					v.library = nil
					v.status = ""
					s.readRemote(v)
				}
				return
			}
			titleText(c, i18n.Text(view.mode)+" · "+v.peer.Name, headingSize).Grow(1).MinWidth(0).SingleLine().TruncateMiddle()
		})
		scope := i18n.Text("format.peerPath", v.peer.Pin, v.currentPath())
		metadata(c, scope).SingleLine().TruncateMiddle().Tooltip(scope)
		if view.mode == "action.search" {
			if v.library != nil {
				s.searchView(c, v, view, showBusy)
			}
			return
		}
		if v.status != "" {
			ui.Text(c, i18n.Display(v.status)).FillWidth().MaxLines(2).Tooltip(i18n.Display(v.status))
		}
		if view.mode == "download.folder" {
			if tree := view.page.Tree; tree != nil {
				titleText(c, i18n.Text("download.summary", len(tree.Files), len(tree.Directories), files.FileSize(tree.Bytes)), detailSize)
				ui.Text(c, i18n.Text("download.keepStructure")).FillWidth().MaxLines(3)
				if primary.button(c, i18n.Text("download.confirm"), busy).Clicked() {
					view.page = api.FolderPage{}
					s.remoteBatch(v, api.Batch{Kind: api.Download, Recursive: true, Remote: []string{v.currentPath()}, GrantID: v.stack[1].id, TreeHash: tree.Hash})
				}
				ui.Scroll(c).Grow(1).MinHeight(0).FillWidth().Children(func() {
					for _, name := range tree.Files {
						ui.Text(c, name).SingleLine().TruncateMiddle().Tooltip(name)
					}
				})
			}
			return
		}
		if view.mode == "favorite.title" && !busy && len(view.favorites) == 0 && v.status == "" {
			metadata(c, i18n.Text("favorite.empty"))
		}
		ui.Scroll(c).Grow(1).MinHeight(0).FillWidth().Gap(spaceXS).Children(func() {
			for _, entry := range view.favorites {
				s.libraryRow(c.Key(entry.ID), v, entry.Path, entry.GrantID, entry.Directory, entry.ID, nil, nil)
			}

		})
	})
}

func (s *panel) libraryRow(c *ui.Context, v *remoteBrowser, path, grant string, dir bool, id string, match *api.RemoteMatch, positions [][2]int) {
	t := c.Theme()
	busy := v.cancel != nil
	var size int64 = 1
	if match != nil {
		size = match.Size
	}
	video := !dir && (api.FolderItem{Name: path, Size: size}).Video()
	row := ui.Row(c).FillWidth().Padding(6, spaceS).Radius(buttonRadius).AlignItems(ui.Center).Gap(spaceS).
		Disabled(busy).DimDisabled(false)
	targetBg := ui.Transparent
	if row.Hovered() {
		targetBg = t.SurfaceHover
	}
	row.Background(row.AnimateColor("lrow-bg", targetBg, motionQuick))
	row.Children(func() {
		label := i18n.Text("action.download")
		if dir {
			label = i18n.Text("action.open")
			icon(c, folderListIcon, listIconSize, s.peerFolderColor(t, v.peer.Pin))
		} else {
			fileGlyph(c, path)
		}
		if match == nil {
			ui.Text(c, path).Grow(1).MinWidth(0).SingleLine().TruncateMiddle().Tooltip(path)
		} else {
			at := strings.LastIndexByte(path, '/') + 1
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.RichText(c, searchSpans(c, path[at:], positions)...).SingleLine().TruncateMiddle().Tooltip(path)
				parent := metadata(c, path[:at]).SingleLine().TruncateMiddle().Tooltip(path)
				if at > 1 && parent.Cursor(ui.CursorPointer).Clicked() {
					s.openResult(v, path, grant, dir, match, "action.locate")
				}
			})
			if !dir || strings.Count(path, "/") > 1 {
				var locate ui.Element
				if folderPaneWidth(c) < 500 {
					locate = ghost.tool(c, folderIcon, "", false).Tooltip(i18n.Text("action.locate"))
				} else {
					locate = ghost.compact(c, i18n.Text("action.locate"), false)
				}
				if locate.Label(i18n.Text("action.locateName", path)).Clicked() {
					s.openResult(v, path, grant, dir, match, "action.locate")
				}
			}
		}
		if !dir {
			if video {
				if secondary.tool(c, playIcon, i18n.Text("action.play"), false).Label(i18n.Text("action.playName", path)).
					Disabled(s.playerBusy()).DimDisabled(false).Clicked() {
					s.openResult(v, path, grant, false, match, "action.play")
				}
			} else if (api.Previewable(path, size) || s.artworkCap && size > 0 && api.Photo(path)) && ghost.compact(c, i18n.Text("action.preview"), false).Label(i18n.Text("action.previewName", path)).Clicked() {
				s.openResult(v, path, grant, false, match, "action.preview")
			}
		}
		if id != "" {
			if ghost.compact(c, i18n.Text("action.remove"), false).Label(i18n.Text("action.removeName", path)).Clicked() {
				s.lookup(v, i18n.Wire("favorite.removing"), func(ctx context.Context) (func(), error) {
					_, err := s.d.Favorites(ctx, api.FavoriteRequest{Op: "remove", Pin: v.peer.Pin, ID: id})
					return func() {
						v.library.favorites = slices.DeleteFunc(v.library.favorites, func(f api.Favorite) bool { return f.ID == id })
					}, err
				})
			}
		} else if ghost.tool(c, favoriteIcon, "", false).Label(i18n.Text("action.favoriteName", path)).Tooltip(i18n.Text("favorite.add")).Clicked() {
			s.addFavorite(v, path, grant)
		}
		var action ui.Element
		if !dir && folderPaneWidth(c) < 500 {
			action = secondary.tool(c, downloadIcon, "", false).Tooltip(i18n.Text("browser.download"))
		} else {
			action = secondary.compact(c, label, false)
		}
		if action.Label(label + " " + path).Clicked() {
			s.openResult(v, path, grant, dir, match, "action.download")
		}
	})
	if row.Cursor(ui.CursorPointer).Clicked() {
		s.openResult(v, path, grant, dir, match, "")
	}
}

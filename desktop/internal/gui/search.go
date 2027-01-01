package gui

import (
	"context"
	"strings"
	"time"

	"flitkin/internal/api"
	"flitkin/internal/diag"
	"flitkin/internal/i18n"
	"github.com/egoist/mygo/ui"
)

func (view *libraryView) stopSearch() <-chan struct{} {
	if view == nil {
		return nil
	}
	if view.stop != nil {
		view.stop()
		view.stop = nil
		view.queries = nil
	}
	view.restartSearch = false
	return view.searchDone
}

func searchSpans(c *ui.Context, name string, positions [][2]int) []ui.Span {
	colors := accents(c.Theme())
	start := 0
	spans := make([]ui.Span, 0, len(positions)*2+1)
	for _, p := range positions {
		if p[0] < start || p[1] > len(name) || p[0] >= p[1] {
			continue
		}
		if p[0] > start {
			spans = append(spans, ui.Span{Text: name[start:p[0]]})
		}
		spans = append(spans, ui.Span{Text: name[p[0]:p[1]], Weight: semiBold, Color: colors.onBrand, Background: colors.brand, Radius: 2})
		start = p[1]
	}
	if start < len(name) {
		spans = append(spans, ui.Span{Text: name[start:]})
	}
	return spans
}

type searchScope struct {
	pin, route, access, path, grant string
}

func (v *remoteBrowser) searchScope() searchScope {
	scope := searchScope{pin: v.peer.Pin, route: v.page.Route, access: v.access, path: "/"}
	if len(v.stack) > 1 {
		scope.path, scope.grant = v.currentPath(), v.stack[1].id
	}
	return scope
}

func (scope searchScope) request() api.RemoteRequest {
	return api.RemoteRequest{Op: "search", Paths: []string{scope.path}, GrantID: scope.grant}
}

func (view *libraryView) clearResults() {
	view.page, view.positions, view.selected = api.FolderPage{}, nil, 0
	view.pending, view.progress = false, ""
}

func (view *libraryView) checkScope(v *remoteBrowser) bool {
	scope := v.searchScope()
	if view.scope.path == "" {
		view.scope = scope
	}
	if scope.route == "" {
		scope.route = view.scope.route
	}
	if scope == view.scope && scope.access != api.DropOnly {
		return true
	}
	view.stopSearch()
	view.clearResults()
	view.scope = searchScope{}
	view.progress = i18n.Wire("search.interrupted")
	return false
}

func (view *libraryView) holdResults() {
	view.pending = len(view.page.Matches) > 0
	view.showSearchAt = time.Time{}
}

func (s *panel) startSearch(v *remoteBrowser, view *libraryView, refresh bool) {
	prior := view.stopSearch()
	if !view.checkScope(v) {
		return
	}
	service, ok := s.d.(api.SearchService)
	if !s.liveSearch || !ok {
		view.clearResults()
		view.progress = i18n.Wire("daemon.updateFlitKin")
		return
	}
	view.holdResults()
	if len(view.page.Matches) == 0 && view.query != "" {
		view.progress = i18n.Wire("search.indexing")
	}
	ctx, cancel := context.WithCancel(s.ctx)
	queries := make(chan string, 1)
	done := make(chan struct{})
	view.stop, view.queries, view.searchDone = cancel, queries, done
	if view.query != "" && view.last == view.query && len(view.query) <= api.MaxSearchQueryBytes {
		queries <- view.query
	}
	scope := view.scope
	q := scope.request()
	if refresh {
		q.Op = "refresh-search"
	}
	s.fileTask(func(update func(func())) {
		defer cancel()
		defer close(done)
		if prior != nil {
			select {
			case <-prior:
			case <-s.ctx.Done():
				return
			}
		}
		if ctx.Err() != nil {
			return
		}
		err := service.Search(ctx, scope.pin, q, queries, func(u api.SearchUpdate) error {
			update(func() {
				if s.browser != v || v.library != view || view.queries != queries || !view.checkScope(v) {
					return
				}
				// Permission checks and refreshes apply to the entire session, even after an edit.
				if u.Refreshing {
					view.holdResults()
					return
				}
				if !u.Done && u.Partial != "" && u.Page.Route == "" && len(u.Page.Matches) == 0 {
					view.clearResults()
					view.progress = u.Partial
					return
				}
				if view.query != u.Query {
					return
				}
				if u.Page.Route != "" && u.Page.Route != view.page.Route {
					view.clearResults()
				}
				if !u.Done && u.Partial == "" && len(u.Page.Matches) == 0 && len(view.page.Matches) > 0 {
					return
				}
				if i := view.selected; i > 0 && i < len(view.page.Matches) {
					old := view.page.Matches[i]
					for j, m := range u.Page.Matches {
						if m.Path == old.Path && m.GrantID == old.GrantID {
							view.selected = j
							break
						}
					}
				}
				view.page, view.positions, view.pending = u.Page, u.Spans, false
				prefix := i18n.Wire("search.progress")
				if u.Done {
					prefix = ""
				}
				if u.Partial != "" {
					prefix = i18n.Wire("search.partial", i18n.Message(u.Partial))
				}
				view.progress = i18n.Wire("search.counts", i18n.Message(prefix), u.Scanned, u.Total)
				if u.Page.More {
					view.progress = i18n.Wire("search.limitHint", i18n.Message(view.progress), i18n.Message(i18n.Wire("search.best")))
				}
			})
			return ctx.Err()
		})
		update(func() {
			if s.browser != v || v.library != view || view.queries != queries {
				return
			}
			view.stopSearch()
			view.clearResults()
			view.progress = i18n.Wire("search.stopped")
			if err != nil {
				diag.Warn(diag.Browse, err)
				view.progress = i18n.Wire("search.interrupted")
			}
		})
	})
}

func (s *panel) changeQuery(v *remoteBrowser, view *libraryView) {
	view.last = view.query
	if !view.checkScope(v) || view.queries == nil {
		return
	}
	needle := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(view.query), "?"))
	if needle == "" {
		view.clearResults()
	}
	if len(view.query) > api.MaxSearchQueryBytes {
		view.clearResults()
		view.progress = i18n.Wire("search.limit")
		return
	}
	view.holdResults()
	select {
	case <-view.queries:
	default:
	}
	view.queries <- view.query
}

func fileQueryInput(c *ui.Context, query *string, label, hint string) ui.Element {
	input := ui.TextInput(c.Key("files-search"), query).Label(label).Placeholder(hint).Grow(1).MinWidth(0).Height(buttonHeight)
	if c.Shortcut(ui.Cmd, ui.KeyF) {
		input.Focus()
	}
	if *query != "" && ghost.compact(c, i18n.Text("action.clear"), false).Clicked() {
		*query = ""
		input.Focus()
	}
	return input
}

func (s *panel) searchView(c *ui.Context, v *remoteBrowser, view *libraryView, showBusy bool) {
	busy := v.cancel != nil
	if !busy && view.restartSearch && s.browser == v && s.viewer == nil && s.picker == nil {
		s.startSearch(v, view, false)
	}
	view.checkScope(v)
	enter := false
	ui.Row(c).FillWidth().Gap(spaceS).Disabled(busy).DimDisabled(false).Children(func() {
		input := fileQueryInput(c, &view.query, i18n.Text("search.keyword"), i18n.Text("search.hint")).AutoFocus()
		if secondary.tool(c, retryIcon, i18n.Text("action.refresh"), false).Clicked() {
			v.status = ""
			s.startSearch(v, view, true)
			input.Focus()
		}
		if !busy && view.query != view.last {
			v.status = ""
			s.changeQuery(v, view)
		}
		if !view.pending && input.Focused() && len(view.page.Matches) > 0 {
			shift := 0
			if c.Shortcut(0, ui.KeyDown) {
				shift = 1
			}
			if c.Shortcut(0, ui.KeyUp) {
				shift = -1
			}
			if shift != 0 {
				view.selected = max(0, min(len(view.page.Matches)-1, view.selected+shift))
				view.list.ScrollTo(view.selected, ui.Center)
			}
		}
		enter = input.Submitted()
	})
	ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(spaceS).Children(func() {
		if v.status != "" && (!busy || showBusy) {
			metadata(c, i18n.Display(v.status)).SingleLine().TruncateMiddle().Tooltip(i18n.Display(v.status))
		}
		progress := i18n.Display(view.progress)
		if view.pending && !holdFolderFrame(c, &view.showSearchAt) {
			progress = i18n.Text("search.running")
		}
		metadata(c, progress).SingleLine().TruncateMiddle().Tooltip(progress)
	})
	matches := view.page.Matches
	if len(matches) == 0 {
		return
	}
	if view.selected < 0 || view.selected >= len(matches) {
		view.selected = 0
	}
	view.list.Selected = &view.selected
	list := ui.List(c.Key("searchResults"), &view.list, len(matches)).FillWidth().Grow(1).MinHeight(0).
		Disabled(view.pending).DimDisabled(false)
	list.ItemKey(func(i int) any { return matches[i].Path }).Rows(func(row ui.ListRow) {
		i := row.Index
		m := &matches[i]
		var spans [][2]int
		if i < len(view.positions) {
			spans = view.positions[i]
		}
		s.libraryRow(row.Context, v, m.Path, m.GrantID, m.Size < 0, "", m, spans)
	})
	if s.browser == v && !busy && !view.pending && (enter || list.Submitted()) && view.selected >= 0 && view.selected < len(matches) {
		m := &matches[view.selected]
		s.openResult(v, m.Path, m.GrantID, m.Size < 0, m, "")
	}
}

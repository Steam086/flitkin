package gui

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"flitkin/internal/api"
	"flitkin/internal/diag"
	"flitkin/internal/files"
	"flitkin/internal/i18n"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
)

const (
	localFolderSettings = "local-folders.json"
	remoteSearchDelay   = 300 * time.Millisecond
)

type localBookmarks struct {
	dir     string
	roots   []files.LocalFolder
	index   *files.LocalIndex
	writer  settingsWriter
	unsaved bool
}

func (s *panel) loadBookmarks(dir string) {
	if dir == "" {
		return
	}
	b := &s.bookmarks
	b.dir = dir
	data, err := files.ReadPrivateRecord(filepath.Join(dir, localFolderSettings), smallSettingBytes)
	if err == nil {
		var roots []files.LocalFolder
		if err = json.Unmarshal(data, &roots); err == nil {
			for _, root := range roots {
				if filepath.IsAbs(root.Path) && root.ID != "" && !slices.Contains(b.roots, root) {
					b.roots = append(b.roots, root)
				}
			}
		}
	}
	if err != nil && !os.IsNotExist(err) {
		diag.Warn(diag.Preferences, err)
		b.unsaved = true
	}
	b.writer.restore = s.restoreBookmarks(b.roots)
}

func (s *panel) restoreBookmarks(roots []files.LocalFolder) func() {
	return func() {
		s.bookmarks.roots, s.bookmarks.index = roots, nil
		if s.center != nil && s.browser == nil {
			s.resetFileCenter()
		}
	}
}

func (s *panel) setBookmarks(roots []files.LocalFolder) {
	b := &s.bookmarks
	b.roots, b.index = roots, nil
	if b.dir == "" {
		b.unsaved = true
		return
	}
	path := filepath.Join(b.dir, localFolderSettings)
	s.writeSetting(&b.writer, func() error {
		data, err := json.Marshal(roots)
		if err != nil {
			return err
		}
		return saveSetting(path, data, smallSettingBytes)
	}, &b.unsaved, s.restoreBookmarks(roots))
}

// A nil selection follows all eligible devices, including newly trusted peers.
type fileScope struct {
	selected       map[string]device
	local, history bool
}

// Selection lives only as long as this view. Neither pins nor queries are persisted.
type fileCenter struct {
	locations           map[string]*remoteBrowser
	query, last, notice string
	fileScope
	scopeOpen                               bool
	previous                                *fileCenter
	resultPath                              string
	current                                 files.LocalItem
	entries                                 []files.LocalItem
	busy, picking                           bool
	list, directoryList                     ui.ListState
	resultRow                               int
	browserCancel, indexCancel, queryCancel context.CancelFunc
	index                                   *files.LocalIndex
	records                                 []transfer
	historyLoaded, historyPartial           bool
	search                                  *fileResults
	until                                   time.Time
	focus                                   bool
}

type fileResults struct {
	ctx                          context.Context
	local                        []files.LocalItem
	history                      []transfer
	remote                       map[string]*peerResults
	localPending, historyPending bool
	more                         bool
	delay                        time.Time
}

type peerResults struct {
	route                 string
	checkAt, expires      time.Time
	checking              bool
	peer                  device
	matches               []api.RemoteMatch
	failed, pending, more bool
	unavailable           string
	cancel                context.CancelFunc
}

func (v *fileCenter) stopQuery() {
	if v.queryCancel != nil {
		v.queryCancel()
		v.queryCancel = nil
	}
	v.search = nil
}

func (s *panel) closeFileCenter() {
	if v := s.center; v != nil {
		for _, location := range v.locations {
			if location.cancel != nil {
				location.cancel()
			}
		}
		v.stopQuery()
		if v.browserCancel != nil {
			v.browserCancel()
		}
		if v.indexCancel != nil {
			v.indexCancel()
		}
		s.center = nil
	}
}

func (s *panel) showFileCenter() {
	s.selectFolderPeer(device{})
	s.center = &fileCenter{fileScope: fileScope{local: true}, focus: true}
}

func (s *panel) showLocations() {
	s.showFileCenter()
	s.center.focus = false
	s.center.locations = make(map[string]*remoteBrowser)
	s.center.history = true
}

func (s *panel) resetFileCenter() {
	if s.center != nil && s.center.locations != nil {
		scope := s.center.fileScope
		s.showLocations()
		s.center.fileScope = scope
	} else {
		s.showFileCenter()
	}
}

func (v *fileCenter) allLocations() bool {
	return v.locations != nil && v.current.Root.ID == ""
}

func (v *fileCenter) includes(pin string) bool {
	_, ok := v.selected[pin]
	return v.allLocations() && (v.selected == nil || ok)
}

func (s *panel) pickLocal(v *fileCenter) {
	if v.picking {
		return
	}
	v.picking = true
	dir := s.bookmarks.dir
	s.fileTask(func(update func(func())) {
		paths, err := s.openDialog(mygo.OpenDialogOptions{Parent: s.win, Directory: true, Title: i18n.Text("files.add")})
		var root files.LocalFolder
		if err == nil && len(paths) == 1 {
			root, err = files.SelectLocalFolder(paths[0], dir)
		}
		update(func() {
			if s.center != v {
				return
			}
			v.picking = false
			if err != nil {
				diag.Warn(diag.FilePicker, err)
				v.notice = i18n.Wire("files.invalid")
				return
			}
			if root.ID == "" {
				return
			}
			roots := s.bookmarks.roots
			if slices.ContainsFunc(roots, func(f files.LocalFolder) bool { return f.ID == root.ID }) {
				v.notice = i18n.Wire("files.duplicate")
				return
			}
			s.setBookmarks(append(slices.Clone(roots), root))
			if s.center == v {
				s.resetFileCenter()
			}
		})
	})
}

func (s *panel) listLocal(v *fileCenter, item files.LocalItem) {
	if v.browserCancel != nil {
		v.browserCancel()
	}
	if item.Root.ID == "" {
		s.resetFileCenter()
		return
	}
	ctx, cancel := context.WithCancel(s.ctx)
	v.busy, v.browserCancel, v.notice, v.until = true, cancel, "", time.Time{}
	dir := s.bookmarks.dir
	s.fileTask(func(update func(func())) {
		entries, err := item.Root.List(ctx, dir, item.Relative)
		update(func() {
			defer cancel()
			if ctx.Err() != nil || s.center != v {
				return
			}
			v.busy, v.browserCancel = false, nil
			if err != nil {
				v.notice = i18n.Wire("files.unavailable")
				return
			}
			if v.last != "" {
				s.suspendFileSearch(v)
				s.center = &fileCenter{fileScope: fileScope{local: true}, previous: v, resultPath: item.Relative, current: item, entries: entries}
				return
			}
			if v.indexCancel != nil {
				v.indexCancel()
				v.indexCancel = nil
			}
			v.index = nil
			if v.previous != nil && v.current.Relative == v.resultPath && filepath.Dir(v.current.Relative) == item.Relative {
				v.resultPath = item.Relative
			}
			v.query, v.last, v.current, v.list = "", "", item, ui.ListState{}
			v.entries = entries
		})
	})
}

func (s *panel) openLocalResult(v *fileCenter, item files.LocalItem, reveal bool) {
	dir := s.bookmarks.dir
	search, current := v.search, v.current
	var path string
	var open bool
	s.command(commandKey{"local", filepath.Join(item.Root.Path, item.Relative)}, func() error {
		var err error
		path, err = item.Root.Resolve(dir, item.Relative, item.Directory)
		if err == nil && !reveal && !item.Directory {
			var info os.FileInfo
			info, err = os.Lstat(path)
			if err == nil && info.Mode().IsRegular() {
				file := api.FolderItem{Name: info.Name(), Size: info.Size()}
				open = api.Previewable(file.Name, file.Size) || file.Video()
			}
		}
		return err
	}, func(err error) {
		if s.center != v || v.search != search || v.current != current {
			return
		}
		if err != nil {
			v.notice = i18n.Wire("files.unavailable")
			return
		}
		v.notice = s.openOrReveal(path, open)
	})
}

func (s *panel) suspendFileSearch(v *fileCenter) {
	matches := v.search
	s.closeFileCenter()
	v.search = matches
	v.browserCancel, v.indexCancel = nil, nil
	v.index = nil
	v.records, v.historyLoaded = nil, false
	if v.locations != nil {
		v.locations = make(map[string]*remoteBrowser)
	}
}

func (s *panel) resumeFileSearch(v *fileCenter) {
	s.selectFolderPeer(device{})
	s.center = v
	s.searchFiles(v, false)
}

func (s *panel) indexFiles(v *fileCenter, refresh bool) {
	if v.indexCancel != nil {
		v.indexCancel()
	}
	ctx, cancel := context.WithCancel(s.ctx)
	v.indexCancel, v.until = cancel, time.Time{}
	roots, dir, prior, current := s.bookmarks.roots, s.bookmarks.dir, s.bookmarks.index, v.current
	if refresh {
		prior = nil
	}
	s.fileTask(func(update func(func())) {
		var index *files.LocalIndex
		var err error
		if current.Root.ID != "" {
			index, err = current.Index(ctx, dir, prior)
		} else {
			index, err = files.IndexLocal(ctx, dir, roots, prior)
		}
		update(func() {
			defer cancel()
			if s.center != v || ctx.Err() != nil || err != nil {
				return
			}
			v.indexCancel = nil
			v.index = index
			if current.Root.ID == "" {
				s.bookmarks.index = index
			}
			if v.search != nil && v.search.localPending {
				s.findLocalFiles(v)
			}
		})
	})
}

func (s *panel) findLocalFiles(v *fileCenter) {
	r, q, index := v.search, v.last, v.index
	s.fileTask(func(update func(func())) {
		local, more := index.Find(r.ctx, q, api.MaxSearchResults)
		update(func() {
			if s.center != v || v.search != r {
				return
			}
			r.local, r.localPending, r.more = local, false, r.more || more || index.Partial
		})
	})
}

func (s *panel) findFileHistory(v *fileCenter, refresh bool) {
	r, q := v.search, v.last
	records, partial, load := v.records, v.historyPartial, refresh || !v.historyLoaded
	history := historyPanel{writeWarning: s.writeWarning}
	if load && history.writeWarning {
		history.rows = slices.Clone(s.rows)
	}
	s.fileTask(func(update func(func())) {
		if load {
			history.loadHistoryRows(r.ctx, s.d)
			records, partial = history.rows, history.readWarning != ""
		}
		var hits []transfer
		fold := cases.Fold()
		needle := fold.String(norm.NFC.String(q))
		more := partial
		for _, row := range records {
			if r.ctx.Err() != nil {
				return
			}
			if strings.Contains(fold.String(norm.NFC.String(row.Name)), needle) {
				if len(hits) == api.MaxSearchResults {
					more = true
					break
				}
				hits = append(hits, row)
			}
		}
		update(func() {
			if s.center != v || v.search != r {
				return
			}
			v.records, v.historyLoaded, v.historyPartial = records, true, partial
			r.history, r.historyPending, r.more = hits, false, r.more || more
		})
	})
}

func (s *panel) searchFiles(v *fileCenter, refresh bool) {
	q := strings.TrimSpace(v.query)
	previous, sameQuery := v.search, v.last == q
	v.last, v.notice = q, ""
	v.stopQuery()
	if !sameQuery {
		v.resultRow = -1
		if previous == nil && q != "" {
			v.directoryList = v.list
		}
		v.list = ui.ListState{}
		if q == "" {
			v.list, v.directoryList = v.directoryList, ui.ListState{}
		}
	}
	local := !v.allLocations() || v.local
	valid := q != "" && len(q) <= api.MaxSearchQueryBytes
	if (!valid || !local) && v.indexCancel != nil {
		v.indexCancel()
		v.indexCancel = nil
		v.index = nil
	}
	if !valid {
		if q != "" {
			v.notice = i18n.Wire("search.limit")
		}
		return
	}
	ctx, cancel := context.WithCancel(s.ctx)
	v.queryCancel = cancel
	r := &fileResults{ctx: ctx, localPending: local, historyPending: v.allLocations() && v.history}
	v.search = r
	if local {
		if previous != nil {
			r.local = previous.local
		}
		if refresh || v.index == nil && v.indexCancel == nil {
			s.indexFiles(v, refresh)
		} else if v.indexCancel == nil {
			s.findLocalFiles(v)
		}
	}
	if r.historyPending {
		if previous != nil {
			r.history = previous.history
		}
		s.findFileHistory(v, refresh)
	}
	if !v.allLocations() {
		return
	}
	if refresh {
		for _, root := range v.locations {
			if v.includes(root.peer.Pin) && !root.listing && s.sourceStatus(v, root.peer.Pin) == "files.noShares" {
				s.readRemote(root)
			}
		}
	}
	r.remote = make(map[string]*peerResults)
	s.syncFilePeers(v, previous)
}

func (s *panel) sourceStatus(v *fileCenter, pin string) string {
	if s.states[pin].offline {
		return "status.offline"
	}
	if !s.remoteTree {
		return "files.noSearch"
	}
	root := v.locations[pin]
	if root == nil || root.offline || root.page.More {
		return ""
	}
	if len(root.page.Items) == 0 && root.status != i18n.Wire("browser.noShares") {
		return ""
	}
	for _, item := range root.page.Items {
		if item.Size < 0 && item.Access() != api.DropOnly {
			return ""
		}
	}
	return "files.noShares"
}

func (s *panel) syncFilePeers(v *fileCenter, previous *fileResults) {
	r := v.search
	if r == nil || !v.allLocations() {
		return
	}
	for pin, source := range r.remote {
		i := s.deviceIndex(pin)
		if !v.includes(pin) || i < 0 || s.list[i].Expires != 0 || s.list[i].Policy != source.peer.Policy || s.sourceStatus(v, pin) != source.unavailable {
			if source.cancel != nil {
				source.cancel()
			}
			delete(r.remote, pin)
		}
	}
	for _, p := range s.list {
		if p.Expires != 0 || !v.includes(p.Pin) {
			continue
		}
		if source := r.remote[p.Pin]; source != nil {
			source.peer = p
			continue
		}
		status := s.sourceStatus(v, p.Pin)
		if status != "" && v.selected == nil {
			continue
		}
		source := &peerResults{peer: p, unavailable: status}
		r.remote[p.Pin] = source
		if status != "" {
			continue
		}
		if previous != nil {
			if old := previous.remote[p.Pin]; old != nil && old.peer.Policy == p.Policy {
				// Pending rows are inert and keep the original access deadlines.
				source.route, source.matches = old.route, old.matches
				source.checkAt, source.expires = old.checkAt, old.expires
			}
		}
		s.searchFilePeer(v, r, source)
	}
}

func (s *panel) searchFilePeer(v *fileCenter, r *fileResults, source *peerResults) {
	if s.searchSlots == nil {
		s.searchSlots = make(chan struct{}, 3)
	}
	slots, pin, q := s.searchSlots, source.peer.Pin, v.last
	ctx, cancel := context.WithCancel(r.ctx)
	source.cancel, source.pending, source.failed = cancel, true, false
	s.fileTask(func(update func(func())) {
		select {
		case <-ctx.Done():
			return
		case <-time.After(remoteSearchDelay):
		}
		select {
		case <-ctx.Done():
			return
		case slots <- struct{}{}:
		}
		defer func() { <-slots }()
		req := searchScope{path: "/"}.request()
		req.Query = q
		page, err := s.d.Remote(ctx, pin, req)
		update(func() {
			defer cancel()
			if ctx.Err() != nil || s.center != v || v.search != r {
				return
			}
			if err != nil {
				page.Matches = nil
			}
			*source = peerResults{peer: source.peer, route: page.Route, matches: page.Matches, failed: err != nil, more: page.More}
		})
	})
}

func (s *panel) checkFilePeers(c *ui.Context, v *fileCenter) {
	for pin := range v.selected {
		i := s.deviceIndex(pin)
		if i < 0 || s.list[i].Expires != 0 {
			delete(v.selected, pin)
		} else {
			v.selected[pin] = s.list[i]
		}
	}
	s.syncFilePeers(v, nil)
	if r := v.search; r != nil {
		for _, source := range r.remote {
			if len(source.matches) == 0 {
				continue
			}
			if source.expires.IsZero() {
				source.expires = c.Now().Add(api.SearchIndexLifetime)
				source.checkAt = c.Now().Add(api.SearchAccessInterval)
			}
			if !c.Now().Before(source.expires) {
				source.matches = nil
				source.failed = !source.pending
				v.notice = i18n.Wire("search.stopped")
				continue
			}
			if source.checking {
				c.After(source.expires.Sub(c.Now()))
				continue
			}
			if delay := source.checkAt.Sub(c.Now()); delay > 0 {
				c.After(delay)
				continue
			}
			source.checking = true
			source.checkAt = c.Now().Add(api.SearchAccessInterval)
			checkAt, pin := source.checkAt, source.peer.Pin
			c.After(source.expires.Sub(c.Now()))
			s.fileTask(func(update func(func())) {
				page, err := s.d.Browse(r.ctx, pin, api.BrowseRequest{})
				update(func() {
					if s.center != v || v.search != r || r.remote[pin] != source || !source.checking || source.checkAt != checkAt {
						return
					}
					source.checking = false
					if err != nil || !source.stillReadable(page) {
						if source.cancel != nil {
							source.cancel()
						}
						source.matches = nil
						source.pending, source.failed = false, true
					}
				})
			})
		}
	}
}

func (p *peerResults) stillReadable(page api.FolderPage) bool {
	if page.More || page.Route != p.route {
		return false
	}
	for _, hit := range p.matches {
		if !slices.ContainsFunc(page.Items, func(folder api.FolderItem) bool {
			root := "/" + folder.Name
			return folder.ID == hit.GrantID && folder.Size < 0 && folder.Access() != api.DropOnly && (hit.Path == root || strings.HasPrefix(hit.Path, root+"/"))
		}) {
			return false
		}
	}
	return true
}

func (s *panel) openFileResult(v *fileCenter, p device, m api.RemoteMatch, action string) {
	i := s.deviceIndex(p.Pin)
	if s.browser != nil || s.center != v || !v.includes(p.Pin) || i < 0 || s.list[i].Expires != 0 || s.list[i].Policy != p.Policy || s.sourceStatus(v, p.Pin) != "" {
		return
	}
	b := &remoteBrowser{fileOrigin: v, downloaded: make(map[string]string), peer: s.list[i], stack: []folderLocation{{title: i18n.Text("folder.title")}}}
	s.browser, s.shownBrowser = b, b
	s.openResult(b, m.Path, m.GrantID, m.Size < 0, &m, action)
}

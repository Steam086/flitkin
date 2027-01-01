package gui

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"flitkin/internal/api"
	"flitkin/internal/files"
	"flitkin/internal/i18n"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

func localFixture(t *testing.T) (string, string) {
	t.Helper()
	base := t.TempDir()
	cfg, path := filepath.Join(base, "state"), filepath.Join(base, "Materials")
	for _, dir := range []string{cfg, path, filepath.Join(path, "Reports")} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(path, "Reports", "Summary.txt"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	return cfg, path
}

func TestFileCenterWithoutDevices(t *testing.T) {
	for _, width := range []int{420, windowWidth} {
		t.Run(fmt.Sprint(width), func(t *testing.T) {
			cfg, path := localFixture(t)
			s, v, d := workspacePanel(t)
			s.list = nil
			s.loadBookmarks(cfg)
			shell := &recordingShell{}
			s.shell = shell
			s.openDialog = func(o mygo.OpenDialogOptions) ([]string, error) {
				if !o.Directory || o.Multiple {
					t.Fatal(o)
				}
				return []string{path}, nil
			}
			v.SetSize(width, 560)
			v.Frame()
			must(t, v.Click(i18n.Text("nav.folders")))
			must(t, v.Click(i18n.Text("files.add")))
			if len(s.bookmarks.roots) != 1 || len(d.reads) > 0 || d.target != "" || s.browser != nil {
				t.Fatal("local selection used sharing", v.Texts())
			}
			root := s.bookmarks.roots[0]
			var loaded panel
			loaded.loadBookmarks(cfg)
			if !slices.Equal(loaded.bookmarks.roots, s.bookmarks.roots) {
				t.Fatal("failed to restore private folder")
			}
			must(t, v.Click("Materials"))
			must(t, v.Click("Reports"))
			must(t, v.Click("Summary.txt"))
			if !slices.Equal(shell.shown, []string{filepath.Join(root.Path, "Reports", "Summary.txt")}) {
				t.Fatal(shell.shown, v.Texts())
			}
			must(t, v.Click(i18n.Text("action.back")))
			must(t, v.Click(i18n.Text("action.back")))
			must(t, v.Click(i18n.Text("action.removeName", root.Path)))
			var after panel
			after.loadBookmarks(cfg)
			if len(after.bookmarks.roots) != 0 || !files.Regular(shell.shown[0]) {
				t.Fatal("removal left bookmark or deleted file")
			}
		})
	}
}

type centerService struct {
	*workspaceService
	searched, located []string
	onSearch          func()
	fail              string
}

func (d *centerService) Remote(_ context.Context, pin string, q api.RemoteRequest) (api.FolderPage, error) {
	switch q.Op {
	case "search":
		d.searched = append(d.searched, pin)
		if pin == d.fail {
			return api.FolderPage{}, os.ErrPermission
		}
		if d.onSearch != nil {
			d.onSearch()
		}
		return api.FolderPage{Matches: []api.RemoteMatch{{GrantID: "shared", Path: "/Remote/Summary.pdf", Size: 35, Modified: 12}}}, nil
	case "locate":
		d.located = append(d.located, pin)
		return api.FolderPage{Trail: []api.FolderItem{{ID: q.GrantID, Name: "Remote", Size: -1}, {Name: "Summary.pdf", Size: 35, Modified: 12}}}, nil
	}
	return api.FolderPage{}, os.ErrInvalid
}

func TestFileCenterScopeAndRevalidation(t *testing.T) {
	cfg, path := localFixture(t)
	s, v, base := workspacePanel(t)
	d := &centerService{workspaceService: base}
	s.d = d
	a, b := s.list[0], s.list[1]
	s.remoteTree = true
	s.loadBookmarks(cfg)
	root, err := files.SelectLocalFolder(path, cfg)
	if err != nil {
		t.Fatal(err)
	}
	s.setBookmarks([]files.LocalFolder{root})
	d.byPin[a.Pin][0].Path = filepath.Join(root.Path, "Reports")
	d.rows = []api.Transfer{{Name: "Summary.zip", Peer: a.Name, ID: "row", BatchID: "batch"}}
	v.SetSize(windowWidth, 620)
	v.Frame()
	v.Key(ui.Cmd, ui.KeyK)
	if s.browser != nil || !v.HasText(i18n.Text("files.overlap", root.Path)) {
		t.Fatal(v.Texts())
	}
	must(t, v.Click(i18n.Text("files.search")))
	v.Type("sumMary")
	if len(d.searched) != 2 || !v.HasText("Summary.txt") || !v.HasText("Summary.zip") || !v.HasText("Summary.pdf") {
		t.Fatal(v.Texts(), d.searched)
	}
	must(t, v.Click(i18n.Text("files.scope")))
	clickScopeItem(t, v, i18n.Text("format.deviceID", a.Name, a.Pin))
	if len(d.searched) != 2 || !s.center.scopeOpen || s.center.search.count() != 3 || !s.center.includes(b.Pin) || s.center.includes(a.Pin) {
		t.Fatal(d.searched, v.Texts())
	}
	clickScopeItem(t, v, i18n.Text("format.deviceID", a.Name, a.Pin))
	v.Key(0, ui.KeyEscape)
	if s.center.search == nil || s.center.search.count() != 4 {
		t.Fatal(d.searched, v.Texts())
	}
	s.list[1].Expires = time.Now().Add(time.Hour).UnixMilli()
	v.Frame()
	if _, ok := s.center.selected[b.Pin]; ok || s.center.search.count() != 3 {
		t.Fatal("retired pin retained", v.Texts())
	}
	must(t, v.Click(i18n.Text("action.locateName", "/Remote/Summary.pdf")))
	if !slices.Equal(d.located, []string{a.Pin}) || s.center != nil || s.browser == nil || len(s.browser.stack) != 2 {
		t.Fatal(d.located, v.Texts())
	}
	must(t, v.Click(i18n.Text("action.back")))
	if s.center == nil || s.center.query != "sumMary" || len(s.center.selected) != 1 || !s.center.includes(a.Pin) || !v.HasText("Summary.pdf") {
		t.Fatal("back lost the query or scope", v.Texts())
	}
}

func TestFileCenterRefreshAndStaleQueryFrames(t *testing.T) {
	cfg, path := localFixture(t)
	s, v, base := workspacePanel(t)
	d := &centerService{workspaceService: base}
	s.d = d
	s.loadBookmarks(cfg)
	root, err := files.SelectLocalFolder(path, cfg)
	if err != nil {
		t.Fatal(err)
	}
	s.setBookmarks([]files.LocalFolder{root})
	s.prefs.ReducedMotion = true
	s.remoteTree = true
	v.SetSize(windowWidth, 620)
	v.Frame()
	v.Key(ui.Cmd, ui.KeyK)
	must(t, v.Click(i18n.Text("files.search")))
	v.Type("summary")
	v.Move(0, 0)
	v.Advance(time.Second)
	a := s.list[0]
	sibling, ok := v.Find(i18n.Text("format.deviceID", a.Name, a.Pin))
	if !ok {
		t.Fatal(v.Texts())
	}
	before := cloneRGBA(v.Image())
	var q queuedAsyncTasks
	s.taskRunner = q.runner
	must(t, v.Click(i18n.Text("action.refresh")))
	check := func() {
		t.Helper()
		if !v.HasText("Summary.txt") {
			t.Fatal("lost visible rows", v.Texts())
		}
		assertRectPixelsEqual(t, "peer", before, v.Image(), sibling)
	}
	check()
	v.Advance(16 * time.Millisecond)
	check()
	for q.flushOne() {
		v.Frame()
		check()
	}
	view := s.center
	view.fileScope = fileScope{selected: map[string]device{a.Pin: a}}
	d.searched = nil
	s.searchFiles(view, false)
	d.onSearch = func() { view.query = "nothing"; clear(view.selected); s.searchFiles(view, false) }
	for q.flushOne() {
	}
	v.Frame()
	if view.search.count() != 0 || v.HasText("Summary.pdf") || len(d.searched) != 1 {
		t.Fatal("late results replaced new query", v.Texts())
	}
}

func TestFileCenterRetainsOnlySelectedPeerRowsWhileRefreshing(t *testing.T) {
	s, v, base := workspacePanel(t)
	d := &centerService{workspaceService: base}
	s.d, s.remoteTree, s.prefs.ReducedMotion = d, true, true
	v.SetSize(windowWidth, 620)
	v.Frame()
	v.Key(ui.Cmd, ui.KeyK)
	a := s.list[0]
	s.center.fileScope = fileScope{selected: map[string]device{a.Pin: a}}
	s.center.query = "summary"
	v.Frame()
	v.Move(0, 0)
	v.Advance(time.Second)
	sibling, ok := v.Find(i18n.Text("format.deviceID", a.Name, a.Pin))
	if !ok || !v.HasText("Summary.pdf") {
		t.Fatal(v.Texts())
	}
	before := cloneRGBA(v.Image())
	var q queuedAsyncTasks
	s.taskRunner = q.runner
	must(t, v.Click(i18n.Text("action.refresh")))
	check := func() {
		t.Helper()
		if !v.HasText("Summary.pdf") || s.center.search.count() != 1 {
			t.Fatal("refresh dropped or duplicated a visible result", v.Texts())
		}
		assertRectPixelsEqual(t, "peer", before, v.Image(), sibling)
	}
	check()
	v.Advance(16 * time.Millisecond)
	check()
	for q.flushOne() {
		v.Frame()
		check()
	}
	must(t, v.Click(i18n.Text("action.refresh")))
	s.list[0].Expires = time.Now().Add(time.Hour).UnixMilli()
	v.Frame()
	if v.HasText("Summary.pdf") {
		t.Fatal("refresh retained a retired device")
	}
	for q.flushOne() {
		v.Frame()
		if v.HasText("Summary.pdf") {
			t.Fatal("stale refresh restored a retired device")
		}
	}
}

func TestFileCenterBookmarkWriteRollback(t *testing.T) {
	cfg, path := localFixture(t)
	s, v, _ := workspacePanel(t)
	s.loadBookmarks(cfg)
	root, err := files.SelectLocalFolder(path, cfg)
	if err != nil {
		t.Fatal(err)
	}
	s.setBookmarks([]files.LocalFolder{root})
	v.SetSize(windowWidth, 620)
	v.Frame()
	v.Key(ui.Cmd, ui.KeyK)
	v.Move(0, 0)
	v.Advance(time.Second)
	var q queuedAsyncTasks
	s.taskRunner = q.runner
	s.bookmarks.dir = filepath.Join(cfg, "missing")
	must(t, v.Click(i18n.Text("action.removeName", root.Path)))
	for _, delay := range []time.Duration{0, 16 * time.Millisecond} {
		v.Advance(delay)
		if v.HasText("Materials") || len(s.bookmarks.roots) != 0 {
			t.Fatal("optimistic removal rolled back early")
		}
	}
	if !q.flushOne() {
		t.Fatal("missing settings write")
	}
	v.Frame()
	if !v.HasText("Materials") || !v.HasText(i18n.Text("files.unsaved")) {
		t.Fatal(v.Texts())
	}
}

func TestFileCenterHidesRevokedNamesAcrossFrames(t *testing.T) {
	s, v, base := workspacePanel(t)
	d := &centerService{workspaceService: base}
	s.d = d
	s.remoteTree = true
	v.SetSize(windowWidth, 620)
	v.Frame()
	v.Key(ui.Cmd, ui.KeyK)
	a := s.list[0]
	s.center.fileScope = fileScope{selected: map[string]device{a.Pin: a}}
	s.center.query = "summary"
	v.Frame()
	v.Advance(16 * time.Millisecond)
	if !v.HasText("Summary.pdf") {
		t.Fatal(v.Texts())
	}
	var q queuedAsyncTasks
	s.taskRunner = q.runner
	v.Advance(6 * time.Second)
	if !v.HasText("Summary.pdf") || !q.flushOne() {
		t.Fatal("did not revalidate a visible peer", v.Texts())
	}
	v.Frame()
	if v.HasText("Summary.pdf") || !v.HasText(i18n.Text("files.failed")) {
		t.Fatal("names survived loss of grant", v.Texts())
	}
}

func TestFileCenterValidatesWholeSearchScope(t *testing.T) {
	source := peerResults{route: "LAN", matches: []api.RemoteMatch{{Path: "/Work", GrantID: "g", Size: -1}, {Path: "/Work/notes", GrantID: "g"}}}
	grant := api.FolderItem{ID: "g", Name: "Work", Size: -1}
	if !source.stillReadable(api.FolderPage{Route: "LAN", Items: []api.FolderItem{grant}}) {
		t.Fatal("lost an unchanged share")
	}
	for _, page := range []api.FolderPage{
		{Route: "Tailscale", Items: []api.FolderItem{grant}},
		{Route: "LAN", Items: []api.FolderItem{{ID: "g", Name: "Work", Size: -1, RootAccess: 3, Resume: true}}},
		{Route: "LAN", Items: []api.FolderItem{{ID: "g", Name: "Wor", Size: -1}}},
		{Route: "LAN", Items: []api.FolderItem{{ID: "new", Name: "Work", Size: -1}}},
	} {
		if source.stillReadable(page) {
			t.Fatalf("retained stale scope: %+v", page)
		}
	}
}

func TestFileCenterHistoryHandoffToMultiSend(t *testing.T) {
	s, _, recipient := historySendFixture(t)
	s.d = &workspaceService{browserService: &browserService{folderService: &folderService{fakeService: s.d.(*fakeService)}}}
	s.historyQuery = "budget"
	v := ui.NewTester(s.view, windowWidth, 620)
	v.Key(ui.Cmd, ui.KeyK)
	must(t, v.Click(i18n.Text("files.search")))
	v.Type("report")
	must(t, v.Click("report.txt"))
	if s.page != pageHistory || !v.HasText("report.txt") || v.HasText("budget (1).pdf") {
		t.Fatal("stale history filters concealed the selected file", v.Texts())
	}
	must(t, v.Click(i18n.Text("action.named", i18n.Text("action.moreActions"), "report.txt")))
	must(t, v.ChooseMenuItem(i18n.Text("history.sendTo"), recipient))
	must(t, v.Click(i18n.Text("multi.open")))
	if s.multi == nil || len(s.multi.files) != 1 || s.multi.started || s.multi.active != nil || s.sending != nil {
		t.Fatal("history must not start a transfer", v.Texts())
	}
	v.Key(ui.Cmd, ui.KeyK)
	if s.page != pageDevices || s.center != nil {
		t.Fatal("shortcut navigated behind a recipient dialog")
	}
}

func TestLocationsIndependentReadsAndNavigation(t *testing.T) {
	cfg, path := localFixture(t)
	s, v, d := workspacePanel(t)
	s.loadBookmarks(cfg)
	root, err := files.SelectLocalFolder(path, cfg)
	if err != nil {
		t.Fatal(err)
	}
	s.setBookmarks([]files.LocalFolder{root})
	a, b := s.list[0], s.list[1]
	s.prefs.ReducedMotion = true
	v.SetSize(windowWidth, windowHeight)
	var q queuedAsyncTasks
	s.taskRunner = q.runner
	must(t, v.Click(i18n.Text("nav.folders")))
	if len(q.jobs) != 3 {
		t.Fatalf("expected grants and two independent listings, got %d tasks", len(q.jobs))
	}
	q.flushOne()
	q.flushOne()
	v.Advance(150 * time.Millisecond)
	v.Frame()
	if d.pin != a.Pin || !v.HasText("Materials") || !v.HasText("共享资料") || !s.center.locations[b.Pin].listing {
		t.Fatal(v.Texts())
	}
	before := cloneRGBA(v.Image())
	local := folderBounds(t, v, "Materials")
	must(t, v.Click("共享资料"))
	v.Advance(16 * time.Millisecond)
	folderPoll(s)()
	v.Frame()
	assertRectPixelsEqual(t, "local folder during handoff", before, v.Image(), local)
	if s.browser == nil || s.browser.peer.Pin != a.Pin || !s.browser.listing {
		t.Fatal(v.Texts())
	}
	q.flushOne()
	v.Frame()
	if d.pin != b.Pin || s.browser.peer.Pin != a.Pin || !s.browser.listing {
		t.Fatal("sibling result changed opened browser")
	}
	q.flushOne()
	v.Frame()
	if !v.HasText("一页.pdf") || d.pin != a.Pin {
		t.Fatal(v.Texts())
	}
	must(t, v.Click("返回"))
	if s.browser != nil || !v.HasText("Materials") || !v.HasText("共享资料") {
		t.Fatal(v.Texts())
	}
	must(t, v.Click(i18n.Text("files.local")))
	q.flushOne()
	v.Frame()
	if v.HasText("共享资料") || !v.HasText("Materials") || s.center.locations != nil {
		t.Fatal("stale listing restored remote rows", v.Texts())
	}
}

func TestAllLocationsSearchIncludesPeersByDefault(t *testing.T) {
	s, v, base := workspacePanel(t)
	d := &centerService{workspaceService: base}
	s.d, s.remoteTree = d, true
	v.SetSize(windowWidth, 620)
	must(t, v.Click(i18n.Text("nav.folders")))
	s.center.query = "summary"
	v.Frame()
	if len(d.searched) != 2 || s.center.search.count() != 2 {
		t.Fatal("all locations omitted shared folders", d.searched, v.Texts())
	}
}

func TestFileScopeSurvivesClearAndOffline(t *testing.T) {
	s, v, base := workspacePanel(t)
	d := &centerService{workspaceService: base}
	s.d, s.remoteTree = d, true
	v.SetSize(windowWidth, 620)
	must(t, v.Click(i18n.Text("nav.folders")))
	a := s.list[0]
	label := i18n.Text("format.deviceID", a.Name, a.Pin)
	must(t, v.Click(i18n.Text("files.scope")))
	clickScopeItem(t, v, i18n.Text("files.all"))
	clickScopeItem(t, v, label)
	v.Key(0, ui.KeyEscape)
	v.Key(ui.Cmd, ui.KeyF)
	v.Type("summary")
	if !slices.Equal(d.searched, []string{a.Pin}) || s.center.index != nil || s.center.historyLoaded || !v.HasText("Summary.pdf") {
		t.Fatal("single source was not isolated", d.searched, v.Texts())
	}
	must(t, v.Click(i18n.Text("files.scope")))
	if item, ok := v.AccessByRole(ui.RoleMenuItemCheckBox, label); !ok || !item.Checked {
		t.Fatal("completed search deselected the device", item)
	}
	v.Key(0, ui.KeyEscape)
	must(t, v.Click(i18n.Text("action.clear")))
	if !s.center.includes(a.Pin) || len(s.center.selected) != 1 || !v.HasText(i18n.Text("files.searchPeer", a.Name)) {
		t.Fatal("clearing the query discarded the source", v.Texts())
	}
	v.Type("sum")
	var q queuedAsyncTasks
	s.taskRunner = q.runner
	must(t, v.Click(i18n.Text("action.refresh")))
	state := s.states[a.Pin]
	state.offline = true
	s.states[a.Pin] = state
	v.Frame()
	for q.flushOne() {
		v.Frame()
	}
	if !s.center.includes(a.Pin) || v.HasText("Summary.pdf") || s.center.search.remote[a.Pin].unavailable != "status.offline" {
		t.Fatal("disconnect lost the scope or leaked a stale result", v.Texts())
	}
	state.offline = false
	s.states[a.Pin] = state
	v.Frame()
	for q.flushOne() {
		v.Frame()
	}
	if !v.HasText("Summary.pdf") || s.center.query != "sum" || len(s.center.selected) != 1 {
		t.Fatal("reconnect failed", v.Texts())
	}
	v.Key(0, ui.KeyEscape)
	if s.center.search != nil || len(s.center.selected) != 1 {
		t.Fatal("escape failed", v.Texts())
	}
}

func clickScopeItem(t *testing.T, v *ui.Tester, name string) {
	t.Helper()
	item, ok := v.AccessByRole(ui.RoleMenuItemCheckBox, name)
	if !ok || item.Disabled {
		t.Fatal(name, item, v.Texts())
	}
	v.ClickAt(item.Bounds.X+5, item.Bounds.Y+item.Bounds.H/2)
}

func TestFileCenterSubtreeAndBack(t *testing.T) {
	cfg, path := localFixture(t)
	if err := os.WriteFile(filepath.Join(path, "SummaryOutside.txt"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	s, v, base := workspacePanel(t)
	d := &centerService{workspaceService: base}
	s.d, s.remoteTree = d, true
	d.rows = []api.Transfer{{Name: "Summary.zip", ID: "history"}}
	s.loadBookmarks(cfg)
	root, err := files.SelectLocalFolder(path, cfg)
	if err != nil {
		t.Fatal(err)
	}
	s.setBookmarks([]files.LocalFolder{root})
	v.SetSize(windowWidth, 620)
	must(t, v.Click(i18n.Text("nav.folders")))
	must(t, v.Click(i18n.Text("files.local")))
	v.Key(ui.Cmd, ui.KeyF)
	v.Type("Reports")
	must(t, v.Click("Reports"))
	v.Key(ui.Cmd, ui.KeyF)
	v.Type("summary")
	if !v.HasText("Summary.txt") || v.HasText("SummaryOutside.txt") || v.HasText("Summary.zip") || v.HasText(i18n.Text("files.scope")) || len(d.searched) != 0 {
		t.Fatal("directory search escaped its scope", v.Texts())
	}
	v.Key(0, ui.KeyEscape)
	if s.center.current.Relative != "Reports" || s.center.query != "" {
		t.Fatal("Esc left the directory", v.Texts())
	}
	must(t, v.Click(i18n.Text("action.back")))
	if s.center.query != "Reports" || !v.HasText("Reports") {
		t.Fatal("Back lost the search", v.Texts())
	}
	v.Key(ui.Cmd, ui.KeyK)
	if !v.Focused(i18n.Text("files.search")) || !s.center.allLocations() {
		t.Fatal("global shortcut remained scoped", v.Texts())
	}
}

func TestFileScopeHistoryAndUnavailableDevice(t *testing.T) {
	defer i18n.SetLanguage(i18n.Language())
	for _, lang := range []i18n.Locale{i18n.English, i18n.Chinese} {
		i18n.SetLanguage(lang)
		s, v, base := workspacePanel(t)
		d := &centerService{workspaceService: base}
		s.d, s.remoteTree = d, true
		d.rows = []api.Transfer{{Name: "Summary.zip", ID: "row"}}
		v.SetSize(420, 560)
		v.Key(ui.Cmd, ui.KeyK)
		a := s.list[0]
		s.center.locations[a.Pin].page.Items[0].RootAccess = 3
		must(t, v.Click(i18n.Text("files.scope")))
		if item, ok := v.AccessByRole(ui.RoleMenuItemCheckBox, i18n.Text("format.deviceID", a.Name, a.Pin)); !ok || !item.Disabled || item.Checked || !v.HasText(i18n.Text("files.noShares")) {
			t.Fatal(item, v.Texts())
		}
		clickScopeItem(t, v, i18n.Text("files.all"))
		clickScopeItem(t, v, i18n.Text("history.title"))
		v.Key(0, ui.KeyEscape)
		v.Key(ui.Cmd, ui.KeyF)
		v.Type("summary")
		input, ok := v.Find(i18n.Text("files.searchHistory"))
		scope, found := v.Find(i18n.Text("files.scope"))
		if !ok || !found || input.W < 100 || input.X+input.W > scope.X || scope.X+scope.W > 420 || !v.HasText("Summary.zip") || s.center.index != nil || len(d.searched) != 0 {
			t.Fatal(input, scope, v.Texts())
		}
		must(t, v.Click("Summary.zip"))
		must(t, v.Click(i18n.Text("nav.folders")))
		if s.center == nil || s.center.query != "summary" || s.center.local || !s.center.history || !v.HasText("Summary.zip") {
			t.Fatal("history handoff lost scope", v.Texts())
		}
	}
}

func TestFileSourceIndependentProgressAndRetry(t *testing.T) {
	s, v, base := workspacePanel(t)
	a, b := s.list[0], s.list[1]
	d := &centerService{workspaceService: base, fail: a.Pin}
	s.d, s.remoteTree = d, true
	v.SetSize(windowWidth, 620)
	v.Key(ui.Cmd, ui.KeyK)
	var q queuedAsyncTasks
	s.taskRunner = q.runner
	s.center.query = "summary"
	v.Frame()
	v.Advance(160 * time.Millisecond)
	if len(q.jobs) != 4 || !v.HasText(i18n.Text("search.running")) {
		t.Fatal(len(q.jobs), v.Texts())
	}
	q.jobs[3]()
	q.jobs = q.jobs[:3]
	v.Frame()
	if !v.HasText("Summary.pdf") || !s.center.search.remote[a.Pin].pending || !s.center.search.localPending {
		t.Fatal("first reply blocked by siblings", v.Texts())
	}
	for q.flushOne() {
		v.Frame()
	}
	if !v.HasText("Summary.pdf") || !v.HasText(i18n.Text("files.failed")) {
		t.Fatal(v.Texts())
	}
	d.fail = ""
	must(t, v.Click(i18n.Text("action.retry")))
	v.Advance(16 * time.Millisecond)
	if !v.HasText("Summary.pdf") || len(q.jobs) != 1 {
		t.Fatal(v.Texts())
	}
	q.flushOne()
	v.Frame()
	if !slices.Equal(d.searched, []string{b.Pin, a.Pin, a.Pin}) || s.center.search.count() != 2 {
		t.Fatal(d.searched, v.Texts())
	}
}

type parallelSearchService struct {
	api.Service
	started chan string
	release chan struct{}
}

func (d *parallelSearchService) Remote(ctx context.Context, pin string, q api.RemoteRequest) (api.FolderPage, error) {
	d.started <- q.Query
	select {
	case <-d.release:
		return api.FolderPage{Matches: []api.RemoteMatch{{Path: pin}}}, nil
	case <-ctx.Done():
		return api.FolderPage{}, ctx.Err()
	}
}

func TestFilePeerConcurrencyAndDebounce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := &parallelSearchService{started: make(chan string, 8), release: make(chan struct{})}
		defer close(d.release)
		s := newPanel(t.Context(), d)
		s.remoteTree = true
		s.showLocations()
		v := s.center
		v.fileScope = fileScope{selected: make(map[string]device)}
		for i := range 4 {
			p := device{Pin: fmt.Sprintf("peer-%d", i)}
			s.list = append(s.list, p)
			v.selected[p.Pin] = p
		}
		replies := make(chan func(), 8)
		s.taskRunner = func(work func(func(func()))) { go work(func(apply func()) { replies <- apply }) }
		v.query = "first"
		s.searchFiles(v, false)
		time.Sleep(remoteSearchDelay / 2)
		v.query = "second"
		s.searchFiles(v, false)
		time.Sleep(remoteSearchDelay)
		synctest.Wait()
		if len(d.started) != 3 || <-d.started != "second" {
			t.Fatal("search was not bounded, concurrent and debounced")
		}
		d.release <- struct{}{}
		synctest.Wait()
		if len(d.started) != 3 {
			t.Fatal("queued peer never started")
		}
		(<-replies)()
		if v.search.count() != 1 {
			t.Fatal("fast peer blocked by slow ones")
		}
		v.query = ""
		s.searchFiles(v, false)
		synctest.Wait()
		for len(replies) > 0 {
			(<-replies)()
		}
		if v.search != nil || len(s.searchSlots) != 0 || len(v.selected) != 4 {
			t.Fatal("cancellation leaked a task or changed scope")
		}
	})
}

func TestGlobalPreviewKeepsSearchAcrossPendingFrames(t *testing.T) {
	s, v, base := workspacePanel(t)
	d := &centerService{workspaceService: base}
	shell := &recordingShell{}
	s.d, s.remoteTree, s.shell, s.session = d, true, shell, t.TempDir()
	s.prefs.ReducedMotion = true
	s.list = s.list[:1]
	v.SetSize(windowWidth, 620)
	v.Frame()
	v.Key(ui.Cmd, ui.KeyK)
	v.Type("Summary")
	v.Move(0, 0)
	v.Advance(time.Second)
	origin := s.center
	sibling := folderBounds(t, v, i18n.Text("files.scope"))
	before := cloneRGBA(v.Image())
	poll := folderPoll(s)
	var q queuedAsyncTasks
	s.taskRunner = q.runner
	must(t, v.Click("Summary.pdf"))
	check := func() {
		t.Helper()
		if s.center != origin || origin.query != "Summary" || !v.HasText("Summary.pdf") {
			t.Fatal("lost search while opening preview", v.Texts())
		}
		assertRectPixelsEqual(t, "scope", before, v.Image(), sibling)
	}
	check()
	v.Advance(16 * time.Millisecond)
	check()
	poll()
	v.Frame()
	check()
	for q.flushOne() {
		v.Frame()
		check()
	}
	if s.browser != nil || len(shell.opened) != 1 || len(d.located) != 1 || len(d.searched) != 1 {
		t.Fatal("preview changed the browser or repeated the query", v.Texts(), shell.opened, d.located, d.searched)
	}
}

func TestLocalSearchUpMovesReturnBoundary(t *testing.T) {
	cfg, path := localFixture(t)
	s, v, _ := workspacePanel(t)
	s.loadBookmarks(cfg)
	root, err := files.SelectLocalFolder(path, cfg)
	if err != nil {
		t.Fatal(err)
	}
	s.setBookmarks([]files.LocalFolder{root})
	must(t, v.Click(i18n.Text("nav.folders")))
	must(t, v.Click(i18n.Text("files.local")))
	v.Key(ui.Cmd, ui.KeyF)
	v.Type("Rep")
	must(t, v.Click("Reports"))
	must(t, v.Click(i18n.Text("action.up")))
	if s.center.current.Relative != "." {
		t.Fatal(v.Texts())
	}
	must(t, v.Click("Reports"))
	must(t, v.Click(i18n.Text("action.back")))
	if s.center.current.Relative != "." {
		t.Fatal("skipped browsed parent")
	}
	must(t, v.Click(i18n.Text("action.back")))
	if s.center.query != "Rep" {
		t.Fatal("lost search")
	}
}

func TestGlobalEnterAndExplicitLocalLocation(t *testing.T) {
	cfg, path := localFixture(t)
	s, v, _ := workspacePanel(t)
	shell := &recordingShell{}
	s.shell = shell
	s.loadBookmarks(cfg)
	root, err := files.SelectLocalFolder(path, cfg)
	if err != nil {
		t.Fatal(err)
	}
	pdf := filepath.Join(root.Path, "Report.pdf")
	if err := os.WriteFile(pdf, []byte("%PDF-1.7\n"), 0600); err != nil {
		t.Fatal(err)
	}
	s.setBookmarks([]files.LocalFolder{root})
	v.Frame()
	v.Key(ui.Cmd, ui.KeyK)
	v.Type(".pdf")
	v.Frame()
	v.Key(0, ui.KeyEnter)
	v.Frame()
	if !slices.Equal(shell.opened, []string{pdf}) {
		t.Fatal("Enter did not open the preview", v.Texts(), shell.opened)
	}
	must(t, v.Click(i18n.Text("action.locateName", pdf)))
	if !slices.Equal(shell.shown, []string{pdf}) || len(shell.opened) != 1 || s.center.query != ".pdf" {
		t.Fatal(shell.shown, shell.opened, v.Texts())
	}
}

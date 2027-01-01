package gui

import (
	"context"
	"os"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"flitkin/internal/api"
	"flitkin/internal/diag"
	fileops "flitkin/internal/files"
	"flitkin/internal/i18n"
)

type panel struct {
	clipEnabled               bool
	clipBusy                  map[string]bool
	offer                     *api.Offer
	offerPage                 int
	answeredOffer             string
	offerProblem              string
	localPin                  string
	nearby                    *nearbyView
	nearbyHint                string
	daemonBLE                 bool
	bleRetry                  nearbySchedule
	lanGeneration             uint64
	watchers                  sync.WaitGroup
	focus                     chan string
	lastPoll, nextLANCheck    time.Time
	rename                    *renameDialog
	folders                   *folderDialog
	connections               bool
	routePhone                *device
	routeExpanded             bool
	clipExpanded              bool
	localName                 string
	diagnostics               *diagnosticView
	localTests                map[string]routeSamples
	ssh                       *sshDialog
	computerAddress           computerAddress
	computerLAN               bool
	tailIPs                   []string
	tailAvailable             bool
	tailAutoCap               bool
	prompt                    *confirmation
	d                         api.Service
	win                       *mygo.Window
	taskRunner                func(func(func(func())))
	writeText                 func(string) error
	writeImage                func([]byte) error
	openDialog                func(mygo.OpenDialogOptions) ([]string, error)
	pairing                   *pairingView
	tailPair                  *tailPairView
	tailPairCap               bool
	tailDiscoverable          bool
	tailDiscover              tailDiscoverState
	tailPairRequests          []api.TailPairRequest
	selected                  int
	picked, preparing         bool
	dragOrder                 *deviceOrder
	drafts                    map[string]*fileDraft
	composers                 map[string]*composerDraft
	textInput                 ui.Handle
	session                   string
	job                       *packJob
	offlineOpen, allCollapsed bool
	list                      []device
	listNote                  feedback
	routeFailure              string
	ctx                       context.Context
	states                    map[string]presence
	reconnectShowAt           map[string]time.Time
	lastReceived              receiptCursor
	inbox                     inboxPanel
	disconnected              bool
	finished                  string
	finishedAt                time.Time
	sending                   context.CancelFunc
	sendTarget                device
	waiting                   bool
	sendSource                draftSource
	fileBatch                 *fileBatch
	multi                     *multiSend
	upload                    sendProgress
	page, shownPage           int
	pageTabs                  ui.Handle
	about                     bool
	welcome                   *welcomeGuide
	inboxFolder               inboxFolder
	appearance                appearanceSettings
	settingsPage              int
	notifications             permissionSettings
	bluetooth                 permissionSettings
	noticeIntro               bool
	testingNotice             bool
	noticeResult              string
	renderedTheme             *ui.Theme
	logs                      exportState
	daemon                    daemonStatus
	language                  languageSettings
	prefs                     uiPrefs
	appearanceWriter          settingsWriter
	prefsWriter               settingsWriter
	colorsWriter              settingsWriter
	commands                  map[commandKey]bool
	deviceWrites              map[deviceWriteKey]*deviceFieldWriter
	deviceGen                 atomic.Uint64
	folderColors              folderColorStore
	folderWorkspace
	mediaPanel
	historyPanel
	sharePanel
}

func newPanel(ctx context.Context, d api.Service) *panel {
	host, _ := os.Hostname()
	_, hasOneShot := d.(api.OneShotService)
	mode := 1
	if hasOneShot {
		mode = 0
	}
	return &panel{localName: host, d: d, ctx: ctx, focus: make(chan string, 1), states: map[string]presence{}, openDialog: mygo.Dialog.Open,
		sharePanel: sharePanel{ask: true, shareMode: mode}}
}

func (s *panel) loadAppSettings(app *mygo.Application, dir string) {
	app.SetName("FlitKin")
	app.SetPath(mygo.PathUserData, dir)
	s.loadSettings(dir)
	s.folderColors = loadFolderColors(dir)
	s.loadBookmarks(dir)
}

func Run(d api.Service, initial api.Snapshot, dir string) error {
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	s := newPanel(ctx, d)
	s.writeText = writeLocalText
	s.writeImage = writeLocalImage
	if initial.Received != nil {
		s.lastReceived.record(initial.Received.At, initial.Received.ID)
	}
	if base, err := os.UserCacheDir(); err == nil {
		s.session, _ = fileops.NewPackSession(base)
		if s.session != "" {
			defer os.RemoveAll(s.session)
		}
	}
	s.loadAppSettings(mygo.App, dir)
	if runtime.GOOS == "linux" {
		if !mygo.App.RequestSingleInstanceLock() {
			return nil
		}
		defer mygo.App.OnSecondInstance(func([]string, string) {
			if s.win != nil {
				if s.win.IsMinimized() {
					s.win.Restore()
				}
				s.win.Focus()
			}
		})()
	}
	mygo.App.SetLanguages(string(i18n.English), string(i18n.Chinese))
	s.startWelcome(initial)
	mygo.Theme.SetSource(s.appearance.mode)
	offLocale := mygo.App.OnLocaleChanged(func(tag string) {
		s.useLanguage(i18n.Match(tag))
	})
	defer offLocale()
	mygo.App.WhenReady(func() {
		if tag := mygo.App.ChosenLocale(); tag != "" {
			s.language.choice = string(i18n.Match(tag))
		}
		i18n.SetLanguage(i18n.Match(mygo.App.Locale()))
		diag.Configuration(i18n.Language(), s.prefs.ReducedMotion)
		opts := mygo.WindowOptions{
			Title: i18n.Text("window.title"), StateKey: "main",
			Width: windowWidth, Height: windowHeight, MinWidth: 420, MinHeight: 560,
			Content: ui.View(s.view),
		}
		if runtime.GOOS == "darwin" {
			opts.TitleBarStyle = mygo.TitleBarHiddenInset
			opts.TrafficLightPosition = &mygo.Point{X: 16, Y: 16}
			opts.Vibrancy = mygo.VibrancySidebar
		}
		s.win = mygo.NewWindow(opts)
		if runtime.GOOS == "windows" || runtime.GOOS == "linux" {
			if err := s.win.SetIcon(windowIcon); err != nil {
				diag.Warn(diag.Startup, err)
			}
		}
		s.win.OnClosed(stop)
		s.initPermissions()
		s.refreshNotifications("--status")
		s.useLanguage(i18n.Language())
		s.inbox.seed(initial.Arrivals)
		s.applySnapshot(initial)
		s.watchers.Go(s.poll)
		s.win.OnFocus(func() {
			if s.appearance.open {
				s.refreshPermissions()
			} else if s.welcome != nil || s.noticeIntro {
				s.refreshNotifications("--status")
			}
			s.refreshAt = time.Time{}
			s.checkPhones()
			s.autoNearby()
			s.win.Invalidate()
		})
		s.win.OnBlur(s.windowBlur)
		s.checkPhones()
		s.autoNearby()
		s.win.Invalidate()
	})
	err := mygo.App.Run()
	stop()
	s.watchers.Wait()
	s.closeWindowMovie()
	return err
}

func (s *panel) windowBlur() {
	s.bleRetry = nearbySchedule{}
	if s.nearby != nil && s.nearby.pin == "" {
		s.stopNearby()
	}
}

func (s *panel) fileTask(work func(update func(func()))) {
	s.runTask(s.win.Update, work)
}

// Without a window, tests run both steps inline unless taskRunner is injected.
func (s *panel) runTask(update func(func()), work func(func(func()))) {
	if s.taskRunner != nil {
		s.taskRunner(work)
		return
	}
	if s.win == nil {
		work(func(apply func()) { apply() })
		return
	}
	s.watchers.Go(func() { defer diag.Catch(); work(update) })
}

func (s *panel) sendFiles(p device, paths []string) {
	s.sendBatch(p, paths, nil)
}

type deviceOrder struct {
	front, offline []int
	expanded       bool
	stagePin       string
}

func (s *panel) deviceGroups() *deviceOrder {
	var front, offline, connecting []int
	for i, p := range s.list {
		status := s.states[p.Pin]
		switch {
		case status.online || status.recovering && !status.offline:
			front = append(front, i)
		case status.offline:
			offline = append(offline, i)
		default:
			connecting = append(connecting, i)
		}
	}
	online := len(front)
	front = append(front, connecting...)
	if !s.picked && s.sending == nil && len(front) > 0 && (s.states[s.list[s.selected].Pin].offline || online > 0 && !s.states[s.list[s.selected].Pin].online && !s.states[s.list[s.selected].Pin].recovering) {
		s.selected = front[0]
	}
	expanded := s.offlineOpen
	if len(front) == 0 {
		expanded = !s.allCollapsed
	}
	return &deviceOrder{front: front, offline: offline, expanded: expanded}
}

func (s *panel) view(c *ui.Context) {
	defer diag.Catch()
	appReduceMotion = s.prefs.ReducedMotion
	theme := s.appearance.theme(c.Theme().Dark)
	changed := s.renderedTheme != nil && s.renderedTheme != theme
	if appReduceMotion || changed {
		c.DisableAnimations()
	}
	s.renderedTheme = theme
	c.SetTheme(theme)
	if c.Vibrancy() && !s.prefs.SolidSidebar {
		c.Root().Background(ui.Transparent)
	} else {
		c.Root().Background(c.Theme().Background)
	}
	if s.active != nil && s.upload.sent < s.upload.total {
		now := time.Now()
		s.upload.meter.sample(now, s.upload.sent)
		c.After(time.Second - now.Sub(s.upload.meter.sampled))
	}
	s.refreshFileBatch(c)
	if v := s.pairing; v != nil && v.background {
		if left := v.invite.Until.Sub(c.Now()); left > 0 {
			c.After(left)
		} else {
			s.closePair()
		}
	}
	s.ensureDeviceColors()
	s.historyVisible = false
	s.workspace(c)
	s.updateHistoryCovers(c)
	switch {
	case s.offer != nil:
		s.stopLocalPair()
		sheetDialog(c, i18n.Text("offer.title"), s.offerView)
	case len(s.tailPairRequests) > 0:
		s.stopLocalPair()
		sheetDialog(c, i18n.Text("tailpair.incomingTitle"), s.tailPairOfferView)
	case s.job != nil && s.job.visible(c):
		sheetDialog(c, i18n.Text("archive.title"), s.packView)
	case s.nearby != nil && s.nearby.pin != "":
		if sheetDialog(c, i18n.Text("device.scan"), s.reconnectView) {
			s.stopNearby()
		}
	case s.folders != nil:
		if sheetDialog(c, i18n.Text("folder.title"), s.foldersView) && s.folders != nil && !s.folders.busy {
			s.folders = nil
		}
	case s.rename != nil:
		if sheetDialog(c, i18n.Text("rename.title"), s.renameView) && s.rename != nil && !s.rename.saving {
			s.rename = nil
		}
	case s.routePhone != nil && s.ssh != nil:
		if sheetDialog(c, i18n.Text("ssh.title"), s.sshView) {
			s.ssh = nil
		}
	case s.routePhone != nil && s.diagnostics != nil:
		if sheetDialog(c, i18n.Text("diagnostics.heading"), func(c *ui.Context) { s.diagnostics.render(c, s) }) {
			s.diagnostics = nil
		}
	case s.routePhone != nil:
		if sheetDialog(c, i18n.Text("device.connection"), s.routeView) {
			s.routePhone = nil
		}
	case s.prompt != nil:
		labels := s.prompt.labels()
		if sheetDialog(c, labels.title, func(c *ui.Context) { s.confirmView(c, labels) }) {
			s.prompt = nil
		}
	case s.multi != nil:
		if sheetDialog(c, i18n.Text("multi.title"), s.multiView) {
			s.closeMulti()
		}
	case s.oneShotRecv != nil:
		if sheetDialog(c, i18n.Text("oneshot.receive"), s.oneShotReceiveView) {
			s.closeOneShotReceiveDialog()
		}
	case s.welcome != nil && (s.pairing == nil || !s.pairing.joining && s.pairing.check == "") && (s.tailPair == nil || s.tailPair.confirmReq == nil):
		s.welcomeDialog(c)
	case s.tailPair != nil:
		if sheetDialog(c, i18n.Text("device.add"), s.tailPairDialogView) {
			s.closeTailPair()
		}
	case s.pairing != nil && !s.pairing.background && (!s.shareActive() || s.pairing.check != ""):
		if sheetDialog(c, i18n.Text("device.add"), s.pairView) {
			s.dismissPair(c)
		}
	case s.connections:
		if sheetDialog(c, i18n.Text("connections.title"), s.connectionsView) {
			s.connections = false
		}
	case s.noticeIntro && s.notificationStatus() == "pending":
		if sheetDialog(c, i18n.Text("notice.intro"), s.noticeIntroView) {
			s.noticeIntro = false
		}
	case s.about:
		if sheetDialog(c, i18n.Text("about.title"), s.aboutView) {
			s.about = false
		}
	case s.picker != nil && s.picker.visible(c):
		if s.viewer != nil {
			s.mediaDialog(c)
		} else if s.appearance.open {
			s.appearanceDialog(c)
		}
		if s.picker != nil {
			s.playerDialog(c)
		}
	case s.viewer != nil:
		s.mediaDialog(c)
	default:
		s.inboxView(c)
		s.appearanceDialog(c)
	}
}

func sheetDialog(c *ui.Context, label string, view func(*ui.Context)) bool {
	open := true
	ui.DialogBase(c.Key(label), &open, func(back, dialog ui.Element) {
		back.Background(dialogBackdropColor(c.Theme())).PaddingY(spaceS)
		dialog.Label(label).Column().MaxHeightPercent(100).Transition(activeTransition(dialogTransition))
		view(c)
	})
	return !open
}

func (s *panel) workspace(c *ui.Context) {
	width, _ := c.Size()
	wide := width >= splitAt
	if !wide && s.share != nil {
		s.sharingView(c, false)
		return
	}
	if !wide && s.oneShotSend != nil {
		s.oneShotSendingView(c, false)
		return
	}
	sidebar := width >= sidebarAt
	layout := ui.Column(c).Fill().FontFeatures("tnum")
	if sidebar {
		layout.Row()
	}
	layout.Children(func() {
		s.navigation(c, sidebar)
		subtleDivider(c)
		var peers []device
		hold := false
		if s.page == pageFolders {
			var expires time.Time
			peers, expires = s.folderPeers(c.Now())
			if !expires.IsZero() {
				c.After(expires.Sub(c.Now()))
			}
			hold = s.shownPage != pageFolders && s.waitForOverview(c)
		}
		if !hold {
			s.shownPage = s.page
		}
		body := ui.Column(c.Key(s.shownPage)).Grow(1).MinWidth(0).AlignSelf(ui.Stretch).
			Background(surfaces(c.Theme()).pane)
		body.Disabled(hold).DimDisabled(false).Children(func() {
			s.mainPage(c, wide, peers)
			if s.playback != nil && (s.viewer == nil || s.viewer.movie == nil) && (s.shownPage == pageDevices || s.shownPage == pageFolders) && s.share == nil && s.oneShotSend == nil {
				s.playbackBar(c)
			}
		})
	})
}

func (s *panel) mainPage(c *ui.Context, wide bool, peers []device) {
	if s.share != nil {
		s.sharingView(c, wide)
		return
	}
	if s.oneShotSend != nil {
		s.oneShotSendingView(c, wide)
		return
	}
	switch s.shownPage {
	case pageFolders:
		s.folderPage(c, wide, peers)
	case pageHistory:
		s.historyView(c, wide)
	case pageShare:
		s.shareView(c, wide)
	default:
		zone := ui.Column(c.Key("devices")).FillWidth().Grow(1)
		over := false
		if s.sending == nil && !s.preparing {
			over = zone.FileDragOver()
			if over {
				t := c.Theme()
				zone.Background(accents(t).selected)
			}
			if paths := zone.DroppedFiles(); len(paths) > 0 {
				s.stageDrop(paths, -1, false)
			}
		}
		zone.Children(func() { s.devicesView(c, wide, over) })
	}
}

type confirmationLabels struct {
	title, subject, detail, action string
}

type confirmation struct {
	labels  func() confirmationLabels
	style   buttonStyle
	confirm func()
}

func (s *panel) confirmView(c *ui.Context, labels confirmationLabels) {
	prompt := s.prompt
	dialogBody(c).Gap(spaceL).Children(func() {
		medallion(c, warningIcon, 54, c.Theme().Warning)
		ui.Text(c, labels.title).FontSize(dialogSize).Bold()
		inset(c).Children(func() {
			ui.Text(c, labels.subject).FillWidth().MaxLines(3).TruncateMiddle().TextAlign(ui.Center).Tooltip(labels.subject)
		})
		ui.Text(c, labels.detail).MaxWidth(dialogWidth).TextAlign(ui.Center).TextColor(c.Theme().TextMuted)
		ui.Row(c).Gap(spaceM).Children(func() {
			if secondary.button(c, i18n.Text("action.cancel"), false).MinWidth(pickerMinWidth).Clicked() {
				s.prompt = nil
			}
			if prompt.style.button(c, labels.action, false).MinWidth(pickerMinWidth).Clicked() {
				s.prompt = nil
				prompt.confirm()
			}
		})
	})
}

func (s *panel) confirmForget(p device) {
	s.prompt = &confirmation{func() confirmationLabels {
		hint := i18n.Text("device.unpairHint")
		if len(s.staged(p.Pin)) > 0 {
			hint += "\n" + i18n.Text("queue.unpair")
		}
		return confirmationLabels{i18n.Text("device.unpairTitle"), i18n.Text("format.deviceID", p.Name, p.Pin), hint, i18n.Text("device.unpair")}
	}, destructive, func() {
		s.editDevice(p.Pin, func() error { return s.d.Forget(p.Pin) }, func(err error) {
			if err != nil {
				s.deviceProblem(p, i18n.Wire("device.removeFailed"))
				return
			}
			delete(s.states, p.Pin)
			delete(s.localTests, p.Pin)
			delete(s.remoteRoots, p.Pin)
			s.clearDeviceWrites(p.Pin)
			s.forgetFolderColor(p.Pin)
			if i := s.deviceIndex(p.Pin); i >= 0 && s.dragOrder == nil {
				s.list = slices.Delete(s.list, i, i+1)
				s.pruneDrafts()
				switch {
				case s.selected == i:
					s.selected, s.picked = 0, false
				case s.selected > i:
					s.selected--
				}
			}
			s.refreshDeviceLabel()
			s.allCollapsed = false
			if s.dragOrder != nil {
				s.listNote = info("device.removed").forPeer(p.Name)
			}
		})
	}}
}

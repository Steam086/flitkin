package gui

import (
	"context"
	"reflect"
	"slices"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"flitkin/internal/api"
	"flitkin/internal/diag"
	"flitkin/internal/i18n"
)

const desktopVersion = api.Version

type device = api.Device
type transfer api.Transfer
type direction = string

const (
	sent      = api.Sent
	received  = api.Received
	confirmed = api.Confirmed
	failed    = api.Failed
	stopped   = api.Stopped
	uncertain = api.Uncertain
)

type presence struct {
	event               *api.LANEvent
	lan, tail, endpoint string
	sending, receiving  string
	lastTest            *api.Diagnostic
	hintSent            bool
	standby, recovering bool
	sleeping, parked    bool
	lost, retried       time.Time
	issue, tailIssue    string
	text                string
	online, offline     bool
	at                  time.Time
}

func (p presence) sleepingLAN(d device) bool {
	return p.sleeping && !d.Manual && d.Policy != "tail" && p.tail == ""
}

func (p presence) sleepingStandby(d device) bool {
	return p.online && p.standby && p.sleepingLAN(d)
}

func (s *panel) recoveryHint(c *ui.Context, peer device) string {
	p := s.states[peer.Pin]
	if s.disconnected || peer.Manual || peer.Policy == "tail" || p.online || p.sleeping || p.parked || p.recovering || p.lost.IsZero() {
		return ""
	}
	if left := p.lost.Add(15 * time.Second).Sub(c.Now()); left > 0 {
		c.After(left)
		return i18n.Text("service.openPhone")
	}
	if p.issue != "" {
		return i18n.Display(p.issue)
	}
	return i18n.Text("service.check")
}

func (p presence) label() string {
	if p.text == "" {
		return i18n.Text("status.connecting")
	}
	if p.offline {
		if raw, ok := i18n.StringArg(p.text, "status.retryIn"); ok {
			if delay, err := time.ParseDuration(raw); err == nil && delay > 0 {
				if delay%time.Minute == 0 {
					return i18n.Text("device.retry", i18n.Text("duration.minutes", int(delay/time.Minute)))
				}
				seconds := int((delay-1)/time.Second) + 1
				return i18n.Text("device.retry", i18n.Text("duration.seconds", seconds))
			}
		}
	}
	if !p.online {
		return i18n.Display(p.text)
	}
	return i18n.Display(p.text) + "  ·  " + p.at.Local().Format(i18n.Text("date.clock"))
}

func (r transfer) averageSpeed() int64 {
	if r.Status != confirmed || r.Size <= 0 || r.ElapsedMillis < 1000 {
		return 0
	}
	return scaledBytes(r.Size, 1000, r.ElapsedMillis)
}

func (s *panel) deleteRecords(batch []transfer) map[string]bool {
	var ids []string
	for _, r := range batch {
		if !r.Unsaved {
			ids = append(ids, r.ID)
		}
	}
	removed, err := s.d.Delete(ids)
	if err != nil {
		diag.Warn(diag.History, err)
	}
	if removed == nil {
		removed = map[string]bool{}
	}
	for _, r := range batch {
		if r.Unsaved {
			removed[r.ID] = true
		}
	}
	return removed
}

func (s *panel) checkPhones() {
	var selected string
	if s.page == pageDevices && s.selected < len(s.list) && !s.list[s.selected].Manual {
		selected = s.list[s.selected].Pin
	}
	select {
	case s.focus <- selected:
	default:
	}
}

func (s *panel) checkVisiblePhones(now time.Time, focused bool) {
	if !focused || now.Before(s.nextLANCheck) {
		return
	}
	for _, p := range s.list {
		st := s.states[p.Pin]
		if p.Manual || p.Policy == "tail" || st.sleeping || st.parked || !st.offline && (!st.standby || now.Sub(st.at) < 15*time.Second) {
			continue
		}
		select {
		case s.focus <- "":
			s.nextLANCheck = now.Add(15 * time.Second)
		default:
		}
		return
	}
}

func snapshotDelay(previous time.Duration, failed bool) time.Duration {
	if !failed {
		return time.Second
	}
	return min(5*time.Second, max(time.Second, previous*2))
}

func (s *panel) poll() {
	defer diag.Catch()
	tick := time.NewTimer(time.Second)
	defer tick.Stop()
	var retry time.Duration
	for {
		select {
		case <-s.ctx.Done():
			return
		case selected := <-s.focus:
			var err error
			if client, ok := s.d.(interface {
				RefreshLANContext(context.Context, string) error
			}); ok {
				err = client.RefreshLANContext(s.ctx, selected)
			} else {
				err = s.d.RefreshLAN(selected)
			}
			if err != nil && retry == 0 && s.ctx.Err() == nil {
				diag.Warn(diag.LANRetry, err)
			}
			tick.Reset(150 * time.Millisecond)
		case <-tick.C:
			started := time.Now()
			gen := s.deviceGen.Load()
			state, err := api.ReadSnapshot(s.ctx, s.d)
			if s.ctx.Err() != nil {
				return
			}
			var quitInstance string
			if err != nil {
				if client, ok := s.d.(interface{ QuitInstance() string }); ok {
					quitInstance = client.QuitInstance()
				}
			}
			wait := snapshotDelay(retry, err != nil)
			tick.Reset(wait)
			if err == nil {
				retry = 0
			} else {
				retry = wait
			}
			if s.ctx.Err() != nil {
				return
			}
			mygo.RunOnMain(func() {
				if s.ctx.Err() != nil {
					return
				}
				if quitInstance != "" && quitInstance == s.daemon.instance {
					s.win.Close()
					return
				}
				if s.finishPoll(started, gen, state, err, s.win.IsFocused()) {
					s.win.Invalidate()
				} else {
					s.refreshHistory()
				}
			})
		}
	}
}

func (s *panel) finishPoll(started time.Time, gen uint64, state api.Snapshot, err error, focused bool) bool {
	if !s.daemon.pending.IsZero() || !started.After(s.lastPoll) {
		return false
	}
	s.lastPoll = started
	if err != nil {
		if s.disconnected {
			return false
		}
		diag.Warn(diag.LocalService, err)
		s.daemon.feedback = ""
		s.disconnected = true
		s.autoNearby()
		for pin := range s.states {
			s.states[pin] = presence{text: i18n.Wire("service.offline"), offline: true}
		}
		s.recheckMulti()
		return true
	}
	restored := s.disconnected
	if restored {
		diag.Info(diag.LocalService)
		s.disconnected = false
		s.refreshAt = time.Time{}
	}
	// A poll can outlive several consecutive jobs, not just the last one.
	if started.Before(s.finishedAt) {
		state.Running = ""
	}
	changed := s.applyPolledSnapshot(state, gen)
	if focused {
		s.offerReconnectBluetooth()
	}
	if !slices.Contains(state.Capabilities, api.AutomaticLAN) {
		s.checkVisiblePhones(started, focused)
	}
	return restored || changed
}

func (s *panel) applySnapshot(st api.Snapshot) {
	s.applySnapshotState(st, false)
}

func (s *panel) applyPolledSnapshot(st api.Snapshot, startGen uint64) bool {
	return s.applySnapshotState(st, startGen != s.deviceGen.Load())
}

// Apply every snapshot, even when only background checks are due. Report
// changes to the effective UI state, after write and selection guards.
func (s *panel) applySnapshotState(st api.Snapshot, staleDevices bool) bool {
	// A poll started before Decide may arrive after the answer or the next offer.
	if st.Offer != nil && s.answeredOffer != "" && st.Offer.ID == s.answeredOffer {
		st.Offer = s.offer
	}
	changed := s.localPin != st.LocalPin || !slices.Equal(s.tailIPs, st.TailIPs) || !reflect.DeepEqual(s.offer, st.Offer) || !reflect.DeepEqual(s.tailPairRequests, st.TailPairRequests)
	capability := func(enabled *bool, name string) {
		next := slices.Contains(st.Capabilities, name)
		changed = changed || *enabled != next
		*enabled = next
	}
	instance := st.DaemonInstance
	if !slices.Contains(st.Capabilities, api.RestartDaemon) {
		instance = ""
	}
	changed = changed || s.daemon.version != st.Version || s.daemon.instance != instance
	s.daemon.version, s.daemon.instance = st.Version, instance
	nearbyHint := s.nearbyHint
	wasMissing := s.needsNearby()
	if st.Offer == nil || s.offer == nil || s.offer.ID != st.Offer.ID {
		if s.offer != nil && s.offerProblem != "" {
			s.listNote = problem(s.offerProblem).forPeer(s.offer.Name)
		}
		s.offerProblem = ""
		s.offerPage = 0
	}
	capability(&s.daemonBLE, api.AutomaticBLE)
	capability(&s.inbox.thumbnails, api.InboxThumbnails)
	capability(&s.historyThumbCap, api.HistoryThumbnails)
	capability(&s.clipEnabled, "clip-sync")
	capability(&s.computerLAN, api.ComputerLAN)
	capability(&s.liveSearch, api.LiveSearch)
	capability(&s.remoteTree, api.RemoteTree)
	capability(&s.tailPairCap, api.TailPair)
	capability(&s.tailAutoCap, api.TailAuto)
	changed = changed || s.tailAvailable != st.TailAvailable
	s.tailAvailable = st.TailAvailable
	s.offer = st.Offer
	s.tailPairRequests = st.TailPairRequests
	s.tailIPs = st.TailIPs
	s.localPin = st.LocalPin
	if !staleDevices {
		if !s.tailDiscover.running && !s.tailDiscover.hasPending {
			changed = changed || s.tailDiscoverable != st.TailDiscoverable
			s.tailDiscoverable = st.TailDiscoverable
			s.tailDiscover.confirmed = st.TailDiscoverable
		}
		capability(&s.artworkCap, api.FolderMedia)
		capability(&s.playbackCap, api.VideoPlayback)
		if !s.playbackPending {
			changed = changed || !reflect.DeepEqual(s.playback, st.Playback)
			s.playback = st.Playback
			if s.playback == nil || s.playback.ID != s.stopFailed {
				s.stopFailed = ""
			}
		}
		if !s.inboxFolder.saving {
			changed = changed || s.inboxFolder.path != st.Inbox
			s.inboxFolder.path = st.Inbox
		}
		devices := st.Devices
		if len(s.deviceWrites) > 0 && len(devices) > 0 {
			devices = slices.Clone(devices)
			for i := range devices {
				s.applyPendingDeviceWrites(&devices[i])
			}
		}
		// A drag or picker may still reference the old index.
		if !s.preparing && s.dragOrder == nil && !slices.Equal(s.list, devices) {
			changed = true
			var pin string
			if s.selected < len(s.list) {
				pin = s.list[s.selected].Pin
			}
			s.list = devices
			s.ensureDeviceColors()
			s.pruneDrafts()
			s.refreshDeviceLabel()
			s.selected = slices.IndexFunc(s.list, func(p device) bool { return p.Pin == pin })
			if s.selected < 0 {
				s.selected = 0
				s.picked = false
			}
			for pin := range s.localTests {
				if s.deviceIndex(pin) < 0 {
					delete(s.localTests, pin)
				}
			}
		}
		if p := s.routePhone; p != nil {
			i := slices.IndexFunc(devices, func(d device) bool { return d.Pin == p.Pin })
			if i < 0 {
				changed = true
				s.routePhone, s.ssh, s.diagnostics = nil, nil, nil
			} else {
				live := devices[i]
				changed = changed || *p != live
				if p.Policy != live.Policy || p.Expires != live.Expires {
					s.computerAddress = computerAddress{}
				}
				*p = live
			}
		}
	}
	for pin := range s.states {
		if _, ok := st.States[pin]; !ok {
			changed = true
			delete(s.states, pin)
			delete(s.remoteRoots, pin)
		}
	}
	for pin, v := range st.States {
		old, exists := s.states[pin]
		retried := old.retried
		if v.Online {
			retried = time.Time{}
		}
		// An explicit retry can precede any recorded connection loss.
		recovering := !v.Online && !v.Parked && (time.Since(v.LostAt) < 3*time.Second || time.Since(retried) < 3*time.Second)
		if recovering {
			v.Offline, v.Text = old.offline && !retried.IsZero(), i18n.Wire("device.recovering")
		}
		if v.Offline && !old.offline && s.picked && s.selected < len(s.list) && s.list[s.selected].Pin == pin {
			s.offlineOpen = true
			s.allCollapsed = false
		}
		next := presence{recovering: recovering, lost: v.LostAt, retried: retried, issue: v.LANIssue, tailIssue: v.TailIssue, event: v.LANEvent, sending: v.Sending, receiving: v.Receiving, lan: v.LANPeer, endpoint: v.LANEndpoint, tail: v.TailPeer, lastTest: v.LastTest, hintSent: v.HintSent, sleeping: v.Sleeping, parked: v.Parked, standby: v.Standby, text: v.Text, online: v.Online, offline: v.Offline, at: v.At}
		changed = changed || !exists || old != next && !reflect.DeepEqual(old, next)
		s.states[pin] = next
	}
	if pin := s.listNote.retryPin; pin != "" && !staleDevices && (s.deviceIndex(pin) < 0 || s.states[pin].online && !s.states[pin].sleeping) {
		s.listNote = feedback{}
		changed = true
	}
	if !s.needsNearby() {
		if wasMissing {
			s.nearbyHint = ""
		}
		if s.nearby != nil && s.nearby.pin == "" {
			s.stopNearby()
		}
	}
	s.lanGeneration = st.LANGeneration
	s.autoNearby()
	if r := st.Received; r != nil && s.lastReceived.record(r.At, r.ID) {
		changed = true
		s.addRecord(transfer(*r))
		s.refreshAt = time.Time{}
		if r.BatchID == "" {
			s.inbox.enqueue(api.InboxNotice{
				ID: api.SingleArrivalID(r.ID), Peer: s.peerName((*transfer)(r)), Count: 1, Saved: 1,
				Bytes: r.Size, Samples: []api.Transfer{*r}, Finished: r.At,
			}, s.page == pageHistory)
		}
	}
	inboxChanged := s.inbox.update(st, s.page == pageHistory)
	if s.multi != nil {
		s.recheckMulti()
	} else if st.Running != "" && s.sending == nil && !s.preparing && st.Running != s.finished {
		s.track(st.Running, nil, nil)
		changed = true
	}
	return changed || inboxChanged || nearbyHint != s.nearbyHint
}

func (s *panel) sendBatch(p device, paths []string, q *fileDraft) {
	var onResult func(transfer)
	if q != nil {
		onResult = func(r transfer) { s.pendingResult(q, r) }
	}
	status := s.states[p.Pin]
	wait := status.sleepingStandby(p) || q != nil && !status.online
	input := make([]api.File, len(paths))
	for i, path := range paths {
		if q != nil && (i >= len(q.files) || q.files[i].Path != path) {
			s.finishSend(info("queue.stopped"))
			return
		}
		input[i] = api.File{Path: path, Temporary: q != nil && q.files[i].Packed != nil}
	}
	s.submitBatch(p, wait, onResult, func() (string, error) { return s.d.Submit(p.Pin, input, wait) })
}

func (s *panel) submitBatch(p device, wait bool, onResult func(transfer), submit func() (string, error)) {
	s.sendTarget = p
	cancelRequested := false
	s.sending = func() { cancelRequested = true }
	s.picked = true
	s.fileTask(func(update func(func())) {
		id, err := submit()
		if err != nil {
			diag.Error(diag.Submit, err)
		}
		update(func() {
			if err != nil {
				if api.Code(err) == "SUBMISSION_UNKNOWN" {
					s.markBatchUnconfirmed()
				}
				s.finishSend(problem(err.Error()))
				return
			}
			if cancelRequested {
				s.cancelJob(id)
			}
			s.waiting = wait
			s.track(id, onResult, nil)
		})
	})
}

func (s *panel) readJob(id string, offset int) (api.Job, error) {
	for retry := 0; ; retry++ {
		job, err := api.ReadJob(s.ctx, s.d, id, offset)
		if err == nil && job.ID != "" && job.ID != id {
			return api.Job{}, i18n.Error("daemon.job")
		}
		if err == nil || api.Code(err) == "JOB_NOT_FOUND" || retry == 4 {
			return job, err
		}
		select {
		case <-s.ctx.Done():
			return api.Job{}, s.ctx.Err()
		case <-time.After(200 * time.Millisecond << retry):
		}
	}
}

func (s *panel) track(id string, onResult func(transfer), observe func(api.Job)) {
	s.sending = func() { s.cancelJob(id) }
	var lastName string
	s.watchJob(id, func(job api.Job, err error) {
		if err != nil {
			s.markBatchUnconfirmed()
			s.finishSend(problem(job.Error))
		} else {
			if n := len(job.Results); n > 0 {
				lastName = job.Results[n-1].Name
			}
			s.recordJobResults(job, onResult)
			s.updateSend(job, lastName)
		}
		if observe != nil {
			observe(job)
		}
	})
}

func (s *panel) recordJobResults(job api.Job, onResult func(transfer)) {
	records := make([]transfer, 0, len(job.Results))
	for _, item := range job.Results {
		r := transfer(item)
		if onResult != nil {
			onResult(r)
		}
		if r.Temporary && r.Status == confirmed {
			r.Missing = true
		}
		if r.ID != "" || r.Unsaved || job.Kind == "" {
			records = append(records, r)
		}
	}
	s.addRecords(records)
}

func (s *panel) watchJob(id string, apply func(api.Job, error)) {
	s.fileTask(func(update func(func())) {
		offset := 0
		for s.ctx.Err() == nil {
			job, err := s.readJob(id, offset)
			if err != nil {
				if s.ctx.Err() != nil {
					return
				}
				diag.Warn(diag.Submit, err)
				job = api.Job{ID: id, Done: true, Error: i18n.Wire("service.noProgress")}
			}
			offset += len(job.Results)
			update(func() {
				if job.Done {
					s.finished, s.finishedAt = id, time.Now()
				}
				apply(job, err)
			})
			if job.Done {
				return
			}
			select {
			case <-s.ctx.Done():
				return
			case <-time.After(200 * time.Millisecond):
			}
		}
	})
}

func (s *panel) sendingTo(pin string) bool {
	return s.sending != nil && (s.sendTarget.Pin == "" || s.sendTarget.Pin == pin)
}

func (s *panel) finishSend(result feedback) {
	pin := s.sendTarget.Pin
	if result.label != nil {
		background := s.backgroundSend(s.selected) || (s.sendSource != sourceNone && !s.picked)
		switch s.sendSource {
		case sourceFiles:
			if q := s.drafts[pin]; q != nil {
				if b := s.fileBatch; b != nil && b.pin == pin && result.failed && len(q.files) > 0 && len(q.files) < len(b.view.files) {
					total, remaining, reason := len(b.view.files), len(q.files), result.label
					result.label = func() string { return i18n.Text("queue.partial", total-remaining, total, reason()) }
				}
				q.result = result
			}
		case sourceText:
			if draft := s.composerState(pin); draft != nil {
				draft.setResult(result)
			}
		}
		if s.sendSource == sourceNone || background {
			if pin != "" {
				result = result.forPeer(s.recipientLabel())
			}
			if s.page == pageHistory && result.failed {
				s.notice = result
			}
			browserOwnsResult := s.page == pageFolders && s.browser != nil && s.browser.batch
			if !browserOwnsResult && (result.failed || !s.listNote.failed) {
				s.listNote = result
			}
		}
	}
	s.fileBatch = nil
	s.sendSource = sourceNone
	s.sending, s.active = nil, nil
	s.sendTarget, s.waiting = device{}, false
	s.pruneDrafts()
	s.upload = sendProgress{}
}

func (s *panel) recipientLabel() string {
	p := s.sendTarget
	name := s.peerName(&transfer{Pin: p.Pin, Peer: p.Name})
	return i18n.Text("format.deviceID", name, p.Pin)
}

func (s *panel) backgroundSend(target int) bool {
	return s.sending != nil && s.sendTarget.Pin != "" &&
		(target < 0 || target >= len(s.list) || s.list[target].Pin != s.sendTarget.Pin)
}

func (s *panel) updateSend(job api.Job, lastName string) {
	if job.Target.Pin != "" {
		s.sendTarget = job.Target
	}
	if job.Done {
		b := s.fileBatch
		switch {
		case job.ErrorCode == "NETWORK_INTERRUPTED" && s.sendSource == sourceFiles && len(s.staged(s.sendTarget.Pin)) > 0:
			s.finishSend(problem(i18n.Wire("queue.interrupted")))
		case job.Error != "":
			s.finishSend(problem(job.Error))
		case s.sendSource == sourceFiles && len(s.staged(s.sendTarget.Pin)) != 0:
			s.markBatchUnconfirmed()
			s.finishSend(problem(i18n.Wire("service.noProgress")))
		case b != nil && s.sendSource == sourceFiles && s.page == pageDevices && s.picked && s.targetPin(s.selected) == b.pin:
			s.finishSend(feedback{})
			s.fileBatch = b
		case job.Kind == api.Download:
			s.finishSend(info("service.downloaded", job.Count))
		case job.Count == 1 && lastName != "":
			s.finishSend(info("service.delivered", lastName))
		default:
			s.finishSend(info("service.sent", job.Count))
		}
		return
	}
	s.waiting = job.Waiting
	s.upload.download = job.Kind == api.Download
	if job.Active == nil {
		return
	}
	r := transfer(*job.Active)
	if s.active == nil || r.Path != s.active.Path || s.upload.index != job.Index {
		s.upload = sendProgress{download: job.Kind == api.Download, index: job.Index}
		if b := s.fileBatch; b != nil && b.view.list.scroll != nil {
			b.view.list.scroll.ScrollIntoView(job.Index)
		}
	}
	s.active = &r
	if job.Started && s.upload.meter.sampled.IsZero() {
		s.upload.meter.sampled = time.Now()
	}
	s.upload.sent, s.upload.total = job.Sent, job.Total
	s.upload.count = job.Count
	s.upload.pending = !job.Started && !s.upload.download
}

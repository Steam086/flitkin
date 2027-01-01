package gui

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"

	"flitkin/internal/api"
	"flitkin/internal/diag"
	fileops "flitkin/internal/files"
	"flitkin/internal/i18n"
)

type oneShotSendUI struct {
	session    api.OneShotSendSession
	files      []shareFile
	copyUntil  time.Time
	copyFailed bool
	confirm    bool
	zoomed     bool

	rpc    sync.Mutex
	closed bool

	state               api.OneShotSendState
	nextCheck           time.Time
	checking, answering bool
	decision            uint64
}

func openOneShotSend(ctx context.Context, d api.Service, ip string, items []shareFile, confirm bool) (*oneShotSendUI, error) {
	svc, ok := d.(api.OneShotService)
	if !ok {
		return nil, api.Fail("UNSUPPORTED_CAPABILITY", i18n.Text("daemon.upgradeCapability", api.OneShotTransfer))
	}
	req := api.OneShotSendRequest{IP: ip, Confirm: confirm, Dual: true}
	for _, f := range items {
		req.Paths = append(req.Paths, f.path)
	}
	session, err := svc.OneShotSend(ctx, req)
	if err != nil {
		return nil, err
	}
	st, err := session.Status()
	if err != nil {
		_ = session.Close()
		return nil, err
	}
	return &oneShotSendUI{
		session:   session,
		files:     items,
		confirm:   confirm,
		state:     st,
		nextCheck: nextOneShotSendPoll(st),
	}, nil
}

func nextOneShotSendPoll(st api.OneShotSendState) time.Time {
	if st.Peer != "" {
		return time.Now().Add(250 * time.Millisecond)
	}
	return time.Now().Add(time.Second)
}

func (o *oneShotSendUI) stop() {
	o.rpc.Lock()
	defer o.rpc.Unlock()
	if !o.closed {
		o.closed = true
		_ = o.session.Close()
	}
}

func (o *oneShotSendUI) snapshot() api.OneShotSendState {
	o.rpc.Lock()
	defer o.rpc.Unlock()
	if !o.closed {
		if st, err := o.session.Status(); err == nil {
			return st
		}
		o.closed = true
		_ = o.session.Close()
	}
	return api.OneShotSendState{Result: i18n.Wire("share.interrupted")}
}

func (o *oneShotSendUI) approve(st api.OneShotSendState, allow bool) {
	o.rpc.Lock()
	defer o.rpc.Unlock()
	if !o.closed {
		_ = o.session.Approve(st.Prompt, allow)
	}
}

type oneShotRecvUI struct {
	browseCancel context.CancelFunc
	candidates   []api.OneShotCandidate
	selected     *api.OneShotCandidate
	qrInput      string
	codeInput    string
	errMsg       string

	attempt *oneShotRecvAttempt
}

type oneShotRecvAttempt struct {
	ctx     context.Context
	cancel  context.CancelFunc
	session api.OneShotReceiveSession
	rpc     sync.Mutex
	closed  bool

	state     api.OneShotReceiveState
	nextCheck time.Time
	showAt    time.Time
	checking  bool
	answering bool
	answered  bool
	decision  uint64
	answerErr string
	meter     speedMeter
}

func (a *oneShotRecvAttempt) stop() {
	a.rpc.Lock()
	defer a.rpc.Unlock()
	if !a.closed {
		a.closed = true
		_ = a.session.Close()
	}
}

func (a *oneShotRecvAttempt) snapshot() api.OneShotReceiveState {
	a.rpc.Lock()
	defer a.rpc.Unlock()
	if !a.closed && a.ctx.Err() == nil {
		if st, err := a.session.Status(); err == nil {
			return st
		}
		a.closed = true
		_ = a.session.Close()
	}
	return api.OneShotReceiveState{Stage: "error", Error: i18n.Wire("share.interrupted")}
}

func (a *oneShotRecvAttempt) approve(prompt uint64, allow bool) error {
	a.rpc.Lock()
	defer a.rpc.Unlock()
	if a.closed || a.ctx.Err() != nil {
		return context.Canceled
	}
	return a.session.Approve(prompt, allow)
}

func (a *oneShotRecvAttempt) showWait(c *ui.Context) bool {
	if a.showAt.IsZero() {
		a.showAt = c.Now().Add(120 * time.Millisecond)
	}
	if delay := a.showAt.Sub(c.Now()); delay > 0 {
		c.After(delay)
		return false
	}
	return true
}

func (s *panel) openOneShotReceiveDialog() {
	if s.oneShotRecv != nil {
		return
	}
	r := &oneShotRecvUI{}
	s.oneShotRecv = r
	svc, ok := s.d.(api.OneShotService)
	if !ok {
		r.errMsg = i18n.Wire("daemon.upgradeCapability", api.OneShotTransfer)
		return
	}
	s.browseOneShot(r, svc)
}

func (s *panel) browseOneShot(r *oneShotRecvUI, svc api.OneShotService) {
	ctx, cancel := context.WithCancel(s.ctx)
	r.browseCancel = cancel
	s.fileTask(func(update func(func())) {
		_ = svc.OneShotBrowse(ctx, func(list []api.OneShotCandidate) {
			update(func() {
				if s.oneShotRecv == r && ctx.Err() == nil {
					r.candidates = list
					if r.selected != nil {
						found := false
						for i := range list {
							if list[i].ID == r.selected.ID {
								cand := list[i]
								r.selected = &cand
								found = true
								break
							}
						}
						if !found {
							r.selected = nil
						}
					}
				}
			})
		})
	})
}

func (s *panel) closeOneShotReceiveDialog() {
	r := s.oneShotRecv
	if r == nil {
		return
	}
	s.oneShotRecv = nil
	if r.browseCancel != nil {
		r.browseCancel()
	}
	if a := r.attempt; a != nil {
		a.cancel()
		if a.session != nil {
			s.fileTask(func(update func(func())) {
				a.stop()
				update(func() { s.refreshAt = time.Time{} })
			})
		}
	}
}

func (s *panel) ownsOneShotRecv(a *oneShotRecvAttempt) bool {
	return s.oneShotRecv != nil && s.oneShotRecv.attempt == a && a.ctx.Err() == nil
}

func (s *panel) startOneShotReceive(req api.OneShotReceiveRequest) {
	r := s.oneShotRecv
	if r == nil || r.attempt != nil {
		return
	}
	svc, ok := s.d.(api.OneShotService)
	if !ok {
		r.errMsg = i18n.Wire("daemon.upgradeCapability", api.OneShotTransfer)
		return
	}
	ctx, cancel := context.WithCancel(s.ctx)
	a := &oneShotRecvAttempt{ctx: ctx, cancel: cancel}
	r.attempt = a
	browsing := r.browseCancel != nil
	if browsing {
		r.browseCancel()
		r.browseCancel = nil
	}
	s.fileTask(func(update func(func())) {
		if ctx.Err() != nil {
			return
		}
		sess, err := svc.OneShotReceive(ctx, req)
		var st api.OneShotReceiveState
		if err == nil {
			if ctx.Err() == nil {
				st, err = sess.Status()
			}
			if ctx.Err() != nil {
				_ = sess.Close()
				return
			}
			if err != nil {
				_ = sess.Close()
			}
		}
		if err != nil {
			update(func() {
				if s.ownsOneShotRecv(a) {
					r.attempt = nil
					r.errMsg = err.Error()
					if browsing {
						s.browseOneShot(r, svc)
					}
				}
				cancel()
			})
			return
		}
		update(func() {
			if !s.ownsOneShotRecv(a) {
				cancel()
				s.closeLateSession(func() { _ = sess.Close() })
				return
			}
			r.errMsg = ""
			a.session = sess
			s.applyOneShotRecvState(a, st)
		})
	})
}

func (s *panel) beginOneShotSend(files []shareFile) {
	if s.preparing || s.shareReplacing {
		return
	}
	old := s.oneShotSend
	s.shareGen++
	gen := s.shareGen
	s.shareError = ""
	if old != nil {
		s.shareReplacing = true
	} else {
		s.qr = nil
		s.preparing = true
	}
	var ip string
	if s.address >= 0 && s.address < len(s.addresses) {
		ip = s.addresses[s.address].IP.String()
	}
	confirm := s.ask
	s.fileTask(func(update func(func())) {
		if old != nil {
			old.stop()
		}
		failed := func(msg string) {
			update(func() {
				if s.shareGen != gen {
					return
				}
				s.preparing = false
				s.shareReplacing = false
				s.oneShotSend, s.qr = nil, nil
				s.shareError = msg
				s.releaseShareFiles()
			})
		}
		if ip == "" {
			failed(i18n.Wire("nearby.offline"))
			return
		}
		osSess, err := openOneShotSend(s.ctx, s.d, ip, files, confirm)
		if err != nil {
			failed(err.Error())
			return
		}
		qr, err := desktopQR(osSess.state.QR, pairQRVersion)
		if err != nil {
			diag.Warn(diag.WebShare, err)
			osSess.stop()
			failed(i18n.Wire("share.qrFailed"))
			return
		}
		image := qr.Image(-1)
		if s.ctx != nil && s.ctx.Err() != nil {
			osSess.stop()
			return
		}
		update(func() {
			if s.shareGen != gen {
				s.closeLateSession(osSess.stop)
				return
			}
			s.preparing = false
			s.shareReplacing = false
			s.qr = ui.NewBitmap(image).Pixelated()
			s.oneShotSend = osSess
			s.shareMeter = speedMeter{sampled: time.Now()}
		})
	})
}

func (s *panel) oneShotSendSnapshot(c *ui.Context, o *oneShotSendUI) api.OneShotSendState {
	if s.shareReplacing {
		return o.state
	}
	if s.win == nil && s.taskRunner == nil {
		o.state = o.snapshot()
		return o.state
	}
	if o.state.Result != "" || o.checking || o.answering {
		return o.state
	}
	if delay := time.Until(o.nextCheck); delay > 0 {
		c.After(delay)
		return o.state
	}
	o.checking = true
	decision := o.decision
	gen := s.shareGen
	s.fileTask(func(update func(func())) {
		state := o.snapshot()
		update(func() {
			o.checking = false
			if o == s.oneShotSend && gen == s.shareGen && !s.shareReplacing && decision == o.decision {
				o.state, o.nextCheck = state, nextOneShotSendPoll(state)
				if state.Result != "" {
					s.refreshAt = time.Time{}
				}
			}
		})
	})
	return o.state
}

func (s *panel) answerOneShotSend(o *oneShotSendUI, st api.OneShotSendState, allow bool) {
	if o.answering || s.oneShotSend != o {
		return
	}
	o.answering = true
	o.decision++
	s.fileTask(func(update func(func())) {
		o.approve(st, allow)
		state := o.snapshot()
		update(func() {
			if o == s.oneShotSend {
				o.answering = false
				o.state, o.nextCheck = state, nextOneShotSendPoll(state)
			}
		})
	})
}

func (s *panel) oneShotSendingView(c *ui.Context, wide bool) {
	o := s.oneShotSend
	st := s.oneShotSendSnapshot(c, o)
	if st.Result != "" && st.Complete == len(o.files) {
		s.releaseShareFiles()
	}
	s.shareMeter.sample(time.Now(), st.Sent)
	name := i18n.Text("share.count", len(o.files))
	if len(o.files) == 1 {
		name = o.files[0].Name
	}
	main := func() {
		ui.Column(c).FillWidth().Grow(1).Center().Children(func() {
			ui.Scroll(c).FillWidth().MaxHeightPercent(100).Padding(spaceM, gutter).AlignItems(ui.Center).Gap(spaceS).Children(func() {
				if !wide {
					titleText(c, i18n.Text("oneshot.send"), headingSize)
					ui.Text(c, name+"   "+fileops.FileSize(st.Total)).MaxWidth(dialogWidth).SingleLine().TruncateMiddle().Tooltip(name)
				}
				s.oneShotSendStatus(c, o, st)
			})
		})
		actionBar(c).Children(func() { s.oneShotSendActions(c, o, st) })
	}
	if !wide {
		ui.Column(c).Fill().Background(c.Theme().Surface).FontFeatures("tnum").Children(main)
		return
	}
	splitPage(c, func() {
		t := c.Theme()
		sf := surfaces(t)
		paneHeader(c, sf.pane, func() {
			titleText(c, i18n.Text("share.count", len(o.files)), headingSize)
			ui.Spacer(c)
			metadata(c, fileops.FileSize(st.Total))
		})
		ui.Column(c).FillWidth().Grow(1).Padding(pageTop, gutter).Gap(spaceL).Children(func() {
			ui.Scroll(c).Grow(1).FillWidth().Gap(spaceS).Children(func() {
				for _, f := range o.files {
					ui.Row(c).FillWidth().Gap(spaceS).AlignItems(ui.Center).Children(func() {
						fileBadge(c, f.Name)
						ui.Text(c, f.Name).MinWidth(0).SingleLine().TruncateMiddle().Tooltip(f.Name)
					})
				}
			})
			subtleDivider(c)
			shareEncryptedNotice(c, false)
		})
	}, main)
}

func (s *panel) oneShotSendStatus(c *ui.Context, o *oneShotSendUI, st api.OneShotSendState) {
	t := c.Theme()
	sf := surfaces(t)
	muted := func(str string) {
		ui.Text(c, str).FontSize(bodySize).TextColor(t.TextMuted).MaxWidth(dialogWidth).TextAlign(ui.Center)
	}
	switch {
	case st.Result != "":
		titleText(c, i18n.Display(st.Result), headingSize).MaxWidth(dialogWidth).TextAlign(ui.Center)
	case st.Pending != "":
		o.zoomed = false
		ui.Icon(c, devicesIcon).Size(uploadSize, uploadSize).TextColor(t.TextMuted).MarginBottom(spaceXS)
		titleText(c, i18n.Text("share.request"), headingSize)
		ui.Text(c, st.Pending).Font("monospace").FontSize(detailSize).MaxWidth(dialogWidth).TextAlign(ui.Center)
		muted(i18n.Text("share.checkAddress"))
	case st.Peer != "":
		titleText(c, i18n.Text("oneshot.active"), headingSize)
		metadata(c, st.Peer).TextColor(t.TextMuted).MaxWidth(dialogWidth)
		fraction := float64(st.Sent) / float64(max(1, st.Total))
		progressBar(c, fraction).Width(dialogWidth)
		ui.Row(c).Width(dialogWidth).AlignItems(ui.Center).Children(func() {
			ui.Textf(c, i18n.Text("format.shareProgress"), fraction*100, fileops.FileSize(st.Sent), fileops.FileSize(st.Total)).
				ContentTransition(numericRoll(false))
			ui.Spacer(c)
			metadata(c, fileops.FileSize(s.shareMeter.speed)+"/s").TextColor(t.TextMuted).
				ContentTransition(numericRoll(false))
		})
		muted(i18n.Text("share.sent", st.Complete, len(o.files)))
	default:
		shortTag := strings.ToUpper(st.ShortID)
		if len(shortTag) > 6 {
			shortTag = shortTag[:6]
		}
		muted(i18n.Text("oneshot.codeHint", shortTag))
		seconds := secondsLeft(c, st.Until)
		countdown := i18n.Text("oneshot.expires", seconds)
		codeDisplay := qrDisplay{bitmap: s.qr, label: i18n.Text("share.qr"), zoomed: &o.zoomed, caption: countdown}
		if s.shareReplacing {
			codeDisplay.zoomed = nil
		}
		if seconds == 0 {
			codeDisplay.bitmap = nil
		}
		codeDisplay.frame(c, 240)
		if seconds == 0 {
			muted(i18n.Text("share.expired"))
			return
		}
		ui.Row(c).Width(dialogWidth).Radius(cardRadius).Background(sf.subtle).Border(1, sf.borderSubtle).
			Padding(spaceS, spaceM).AlignItems(ui.Center).Children(func() {
			ui.Column(c).Grow(1).Gap(2).Children(func() {
				ui.Text(c, i18n.Text("oneshot.code")).FontSize(captionSize).TextColor(t.TextMuted)
				ui.Text(c, st.Code).Font("monospace").FontSize(22).FontWeight(semiBold)
			})
			ui.Text(c, i18n.Text("oneshot.sessionID", shortTag)).Font("monospace").FontSize(captionSize).TextColor(t.TextMuted)
		})
		ui.Row(c).Width(dialogWidth).AlignItems(ui.Center).Gap(spaceS).Children(func() {
			ui.Text(c, countdown).Grow(1).MinWidth(0).TextColor(t.Warning).ContentTransition(numericRoll(true))
			label, shape := i18n.Text("oneshot.copyQR"), copyIcon
			if c.Now().Before(o.copyUntil) {
				c.After(o.copyUntil.Sub(c.Now()))
				if o.copyFailed {
					label, shape = i18n.Text("share.retryCopy"), warningIcon
				} else {
					label, shape = i18n.Text("copy.copied"), checkIcon
				}
			}
			copyBtn := primary.iconButton(c, shape, label, false).Shrink(0).MinWidth(pickerMinWidth)
			if copyBtn.Disabled(s.shareReplacing).Clicked() && !s.shareReplacing {
				o.copyFailed = s.writeText == nil || s.writeText(st.QR) != nil
				o.copyUntil = c.Now().Add(2 * time.Second)
				c.Invalidate()
			}
		})
	}
}

func (s *panel) oneShotSendActions(c *ui.Context, o *oneShotSendUI, st api.OneShotSendState) {
	if s.shareExitButton(c, st.Result != "").Clicked() {
		files := s.shareSources
		s.shareGen++
		s.oneShotSend, s.qr, s.shareSources, s.shareReplacing = nil, nil, nil, false
		if st.Result == "" {
			s.preparing = true
		}
		s.fileTask(func(update func(func())) {
			o.stop()
			fileops.ReleaseZips(files)
			update(func() {
				if st.Result == "" {
					s.preparing = false
				}
				s.refreshAt = time.Time{}
			})
		})
		return
	}
	ui.Spacer(c)
	switch {
	case st.Result != "":
		if st.Complete < len(o.files) {
			regen := primary.button(c, i18n.Text("share.regenerate"), s.preparing)
			if regen.Disabled(s.preparing || s.shareReplacing).Clicked() && !s.preparing && !s.shareReplacing {
				s.beginOneShotSend(o.files)
			}
		}
	case st.Pending != "":
		if secondary.button(c, i18n.Text("action.decline"), o.answering).Clicked() {
			s.answerOneShotSend(o, st, false)
		}
		if primary.button(c, i18n.Text("share.allow"), o.answering).Clicked() {
			s.answerOneShotSend(o, st, true)
		}
	case st.Peer == "":
		if s.shareRefreshRequested(c, i18n.Text("share.refresh")) {
			s.beginOneShotSend(o.files)
		}
	}
}

func (s *panel) applyOneShotRecvState(a *oneShotRecvAttempt, st api.OneShotReceiveState) {
	if st.Prompt != a.state.Prompt {
		a.answered, a.answerErr = false, ""
	}
	a.state, a.nextCheck = st, time.Time{}
	if st.Stage == "done" {
		s.refreshAt = time.Time{}
	}
}

func (s *panel) oneShotRecvSnapshot(c *ui.Context, a *oneShotRecvAttempt) api.OneShotReceiveState {
	if s.win == nil && s.taskRunner == nil {
		s.applyOneShotRecvState(a, a.snapshot())
		return a.state
	}
	if a.state.Stage == "done" || a.state.Stage == "error" || a.checking || a.answering {
		return a.state
	}
	if a.nextCheck.IsZero() {
		a.nextCheck = c.Now().Add(200 * time.Millisecond)
	}
	if delay := a.nextCheck.Sub(c.Now()); delay > 0 {
		c.After(delay)
		return a.state
	}
	a.checking = true
	decision := a.decision
	s.fileTask(func(update func(func())) {
		state := a.snapshot()
		update(func() {
			if !s.ownsOneShotRecv(a) || decision != a.decision {
				return
			}
			a.checking = false
			s.applyOneShotRecvState(a, state)
		})
	})
	return a.state
}

func (s *panel) answerOneShotRecv(a *oneShotRecvAttempt, st api.OneShotReceiveState, allow bool) {
	if !s.ownsOneShotRecv(a) || a.answering || a.answered || a.state.Stage != "offer" || st.Prompt != a.state.Prompt {
		return
	}
	a.checking, a.answering = false, true
	a.showAt = time.Time{}
	a.decision++
	decision := a.decision
	s.fileTask(func(update func(func())) {
		err := a.approve(st.Prompt, allow)
		state := a.snapshot()
		update(func() {
			if !s.ownsOneShotRecv(a) || decision != a.decision {
				return
			}
			a.answering, a.answered = false, err == nil
			a.answerErr = ""
			if err != nil {
				a.answerErr = err.Error()
			}
			s.applyOneShotRecvState(a, state)
		})
	})
}

func (s *panel) oneShotReceiveView(c *ui.Context) {
	r := s.oneShotRecv
	if r == nil {
		return
	}
	t := c.Theme()
	sf := surfaces(t)
	w, h := c.Size()
	a := r.attempt
	var st api.OneShotReceiveState
	if a != nil && a.session != nil {
		st = s.oneShotRecvSnapshot(c, a)
	}
	form := a == nil || a.session == nil || st.Stage == "connecting"
	body := ui.Column(c).Width(min(w-24, 440)).MaxHeightPercent(100).Radius(14).Background(sf.elevated).
		Border(1, sf.borderSubtle).Padding(spaceL).Gap(spaceM)
	if form {
		body.Height(min(h-2*spaceL, 592)).Gap(spaceS)
	}
	body.Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
			titleText(c, i18n.Text("oneshot.receive"), headingSize).Grow(1)
			if secondary.button(c, i18n.Text("action.cancel"), false).Clicked() {
				s.closeOneShotReceiveDialog()
				return
			}
		})

		if s.oneShotRecv != r {
			return
		}
		if !form {
			if a.meter.sampled.IsZero() {
				a.meter.sampled = c.Now()
			}
			a.meter.sample(c.Now(), st.Received)
			switch st.Stage {
			case "offer":
				titleText(c, i18n.Text("oneshot.offerTitle"), detailSize)
				if st.Peer != "" {
					metadata(c, st.Peer).TextColor(t.TextMuted)
				}
				ui.Scroll(c).FillWidth().MaxHeight(200).Gap(spaceXS).Children(func() {
					for _, f := range st.Files {
						ui.Row(c).FillWidth().Gap(spaceS).AlignItems(ui.Center).Children(func() {
							fileGlyph(c, f.Name)
							ui.Text(c, f.Name).Grow(1).MinWidth(0).SingleLine().TruncateMiddle()
							metadata(c, fileops.FileSize(f.Size)).TextColor(t.TextMuted).Shrink(0)
						})
					}
				})
				ui.Row(c).FillWidth().Height(buttonHeight).Gap(spaceS).AlignItems(ui.Center).Children(func() {
					busy := a.answering || a.answered
					msg, color := i18n.Display(a.answerErr), t.Danger
					if busy && a.showWait(c) {
						msg, color = i18n.Text("progress.waiting"), t.TextMuted
					}
					ui.Text(c, msg).Grow(1).MinWidth(0).MaxLines(2).Tooltip(msg).FontSize(captionSize).TextColor(color)
					if secondary.button(c, i18n.Text("action.decline"), false).Disabled(busy).DimDisabled(false).Clicked() {
						s.answerOneShotRecv(a, st, false)
					}
					if primary.button(c, i18n.Text("action.receive"), false).Disabled(busy).DimDisabled(false).Clicked() {
						s.answerOneShotRecv(a, st, true)
					}
				})
			case "receiving":
				titleText(c, i18n.Text("oneshot.receiving"), detailSize)
				fraction := float64(st.Received) / float64(max(1, st.Total))
				progressBar(c, fraction).FillWidth()
				ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
					ui.Textf(c, i18n.Text("format.shareProgress"), fraction*100, fileops.FileSize(st.Received), fileops.FileSize(st.Total))
					ui.Spacer(c)
					metadata(c, fileops.FileSize(a.meter.speed)+"/s").TextColor(t.TextMuted)
				})
				metadata(c, fmt.Sprintf("%d / %d", st.Complete, st.FileCount)).TextColor(t.TextMuted)
			case "done":
				titleText(c, i18n.Display(st.Result), detailSize).TextColor(t.Success)
				ui.Row(c).FillWidth().Children(func() {
					ui.Spacer(c)
					if primary.button(c, i18n.Text("action.done"), false).Clicked() {
						s.closeOneShotReceiveDialog()
					}
				})
			default:
				inlineBanner(c, "oneshot-recv-err", warningIcon, i18n.Display(st.Error), t.Danger)
				ui.Row(c).FillWidth().Children(func() {
					ui.Spacer(c)
					if primary.button(c, i18n.Text("action.back"), false).Clicked() {
						s.closeOneShotReceiveDialog()
					}
				})
			}
			return
		}

		busy := a != nil
		hint, color := i18n.Text("oneshot.manualHint"), t.TextMuted
		if busy && a.showWait(c) {
			hint = i18n.Text("oneshot.connecting")
		} else if r.errMsg != "" {
			hint, color = i18n.Display(r.errMsg), t.Danger
		}
		ui.Text(c, hint).FillWidth().Height(36).MaxLines(2).Tooltip(hint).FontSize(captionSize).TextColor(color)
		titleText(c, i18n.Text("oneshot.nearbyTitle"), detailSize)
		if len(r.candidates) == 0 {
			ui.Column(c).FillWidth().Grow(1).Center().Gap(spaceXS).Children(func() {
				ui.Text(c, i18n.Text("oneshot.nearbyEmpty")).FontSize(captionSize).TextColor(t.TextMuted)
				metadata(c, i18n.Text("oneshot.browse")).TextColor(t.TextMuted)
			})
		} else {
			ui.Scroll(c.Key("oneshot-nearby")).FillWidth().Grow(1).Basis(0).MinHeight(0).Gap(spaceXS).Children(func() {
				for i := range r.candidates {
					cand := r.candidates[i]
					tag := strings.ToUpper(cand.ID)
					if len(tag) > 6 {
						tag = tag[:6]
					}
					selected := r.selected != nil && r.selected.ID == cand.ID
					row := peerRow(c.Key("os-"+cand.ID), i18n.Text("oneshot.sessionID", tag), selected).Height(42).Disabled(busy).DimDisabled(false)
					row.Children(func() {
						titleText(c, i18n.Text("oneshot.sessionID", tag), bodySize).Grow(1)
						if cand.V4.IsValid() {
							metadata(c, cand.V4.Addr().String()).TextColor(t.TextMuted)
						} else if cand.V6.IsValid() {
							metadata(c, "IPv6").TextColor(t.TextMuted)
						}
					})
					if row.Clicked() && !busy {
						r.selected = &cand
						r.errMsg = ""
					}
				}
			})
			code := i18n.Text("oneshot.enterCode")
			ui.TextInput(c.Key("oneshot-code"), &r.codeInput).Label(code).Placeholder(code).FillWidth().ReadOnly(busy)
			canConnect := r.selected != nil && len(strings.TrimSpace(r.codeInput)) == 6
			if oneShotConnectButton(c, canConnect, busy) {
				req := api.OneShotReceiveRequest{Code: strings.TrimSpace(r.codeInput)}
				if r.selected.V4.IsValid() {
					req.IP = r.selected.V4.Addr().String()
					req.Port = int(r.selected.V4.Port())
					if r.selected.V6.IsValid() {
						req.IP2 = r.selected.V6.Addr().String()
						req.Port2 = int(r.selected.V6.Port())
					}
				} else if r.selected.V6.IsValid() {
					req.IP = r.selected.V6.Addr().String()
					req.Port = int(r.selected.V6.Port())
				}
				s.startOneShotReceive(req)
			}
		}

		subtleDivider(c)
		titleText(c, i18n.Text("oneshot.manual"), detailSize)
		qr := i18n.Text("oneshot.pasteQR")
		ui.TextInput(c.Key("oneshot-qr"), &r.qrInput).Label(qr).Placeholder(qr).FillWidth().ReadOnly(busy)
		canQR := strings.HasPrefix(strings.TrimSpace(r.qrInput), "FKT1|")
		if oneShotConnectButton(c, canQR, busy) {
			s.startOneShotReceive(api.OneShotReceiveRequest{QR: strings.TrimSpace(r.qrInput)})
		}
	})
}

func oneShotConnectButton(c *ui.Context, valid, busy bool) bool {
	button := primary.button(c, i18n.Text("oneshot.connect"), !valid).FillWidth()
	return button.Disabled(!valid || busy).DimDisabled(false).Clicked() && valid && !busy
}

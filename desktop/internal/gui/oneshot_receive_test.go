package gui

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"flitkin/internal/api"
	"flitkin/internal/i18n"
)

type receiveTasks struct {
	queuedAsyncTasks
	updates []func()
}

func (q *receiveTasks) run(work func(func(func()))) {
	q.runner(func(func(func())) {
		work(func(apply func()) { q.updates = append(q.updates, apply) })
	})
}

func (q *receiveTasks) result(t *testing.T) func() {
	t.Helper()
	if len(q.jobs) != 1 || !q.flushOne() || len(q.updates) != 1 {
		t.Fatalf("expected one worker and one reply, jobs=%d replies=%d", len(q.jobs), len(q.updates))
	}
	apply := q.updates[0]
	q.updates = nil
	return apply
}

type receiveService struct {
	*fakeOneShotService
	requests []api.OneShotReceiveRequest
	openErr  error
	show     func([]api.OneShotCandidate)
}

func (d *receiveService) OneShotBrowse(_ context.Context, show func([]api.OneShotCandidate)) error {
	d.show = show
	show(d.candidates)
	return nil
}

func (d *receiveService) OneShotReceive(_ context.Context, req api.OneShotReceiveRequest) (api.OneShotReceiveSession, error) {
	d.requests = append(d.requests, req)
	if d.openErr != nil {
		return (*receiveSession)(nil), d.openErr
	}
	return d.recvSession, nil
}

type receiveSession struct {
	state                  api.OneShotReceiveState
	statusErr, approvalErr error
	statuses, closes       int
	prompts                []uint64
	allowed                bool
}

func (d *receiveSession) Status() (api.OneShotReceiveState, error) {
	d.statuses++
	return d.state, d.statusErr
}

func (d *receiveSession) Approve(prompt uint64, allow bool) error {
	d.prompts = append(d.prompts, prompt)
	d.allowed = allow
	return d.approvalErr
}

func (d *receiveSession) Close() error { d.closes++; return nil }

func receivePanel(t *testing.T, count int) (*panel, *ui.Tester, *receiveService, *receiveTasks) {
	t.Helper()
	d := &receiveService{fakeOneShotService: &fakeOneShotService{fakeService: testBackend(t)}}
	for i := 1; i <= count; i++ {
		d.candidates = append(d.candidates, api.OneShotCandidate{
			ID: fmt.Sprintf("%06X0000000000", i),
			V4: netip.MustParseAddrPort(fmt.Sprintf("192.0.2.%d:42000", i)),
			V6: netip.MustParseAddrPort("[2001:db8::1]:43000"),
		})
	}
	q := &receiveTasks{}
	s := newPanel(t.Context(), d)
	s.page, s.prefs.ReducedMotion, s.taskRunner = pageShare, true, q.run
	v := ui.NewTester(s.view, 420, 560)
	v.SetDark(i18n.Language() == i18n.English)
	must(t, v.Click(i18n.Text("oneshot.receive")))
	q.result(t)()
	v.Frame()
	return s, v, d, q
}

func receiveButtons(t *testing.T, v *ui.Tester, busy bool) [2]ui.Rect {
	t.Helper()
	var buttons []ui.Rect
	for _, el := range v.AccessAll() {
		if el.Role == ui.RoleButton && el.Name == i18n.Text("oneshot.connect") {
			r := el.Bounds
			if el.Disabled != busy || r.H < buttonHeight || r.W <= 0 || r.X < 0 || r.X+r.W > 420 || r.Y < 0 || r.Y+r.H > 560 {
				t.Fatalf("clipped or incorrectly disabled connect button: %+v", el)
			}
			buttons = append(buttons, r)
		}
	}
	if len(buttons) != 2 || buttons[0].Y+buttons[0].H > buttons[1].Y {
		t.Fatalf("missing or overlapping connect buttons: %v", buttons)
	}
	return [2]ui.Rect(buttons)
}

func TestOneShotReceiveScrollAndSingleFlight(t *testing.T) {
	defer i18n.SetLanguage(i18n.Language())
	for _, lang := range []i18n.Locale{i18n.Chinese, i18n.English} {
		t.Run(string(lang), func(t *testing.T) {
			i18n.SetLanguage(lang)
			s, v, d, q := receivePanel(t, 32)
			r := s.oneShotRecv
			first := i18n.Text("oneshot.sessionID", "000001")
			last := i18n.Text("oneshot.sessionID", "000020")
			top := qrBounds(t, v, first)
			if el, ok := v.AccessByRole(ui.RoleButton, last); !ok || !el.Offscreen {
				t.Fatalf("expected a scrollable candidate list: %+v", el)
			}
			cancel := qrBounds(t, v, i18n.Text("action.cancel"))
			qr := qrBounds(t, v, i18n.Text("oneshot.pasteQR"))
			v.Scroll(top.X+10, top.Y+10, 0, 5000)
			must(t, v.Click(last))
			if r.selected == nil || r.selected.ID != d.candidates[31].ID || qrBounds(t, v, i18n.Text("oneshot.pasteQR")) != qr {
				t.Fatal("last candidate not selectable or QR input moved")
			}
			must(t, v.Click(i18n.Text("oneshot.enterCode")))
			v.Type("123456")
			must(t, v.Click(i18n.Text("oneshot.pasteQR")))
			v.Type("FKT1|fictional")
			buttons := receiveButtons(t, v, false)
			before := cloneRGBA(v.Image())
			gen, stale := s.deviceGen.Load(), api.Snapshot{LocalPin: "example"}
			d.show(nil)
			staleBrowse := q.updates[0]
			q.updates = nil
			failure := errors.New("sample connection failed")
			failed := &receiveSession{statusErr: failure}
			d.recvSession = failed
			wantCloses := 1
			if lang == i18n.English {
				d.openErr, wantCloses = failure, 0
			}
			click := func(b ui.Rect) { v.ClickAt(b.X+b.W/2, b.Y+b.H/2) }
			click(buttons[0])
			checkBusy := func() {
				t.Helper()
				if r.attempt == nil || receiveButtons(t, v, true) != buttons || len(q.jobs) != 1 || v.HasText(i18n.Text("oneshot.connecting")) {
					t.Fatalf("connect lost its silent single-flight state: %v", v.Texts())
				}
				assertRectPixelsEqual(t, "cancel", before, v.Image(), cancel)
				assertRectPixelsEqual(t, "QR connect", before, v.Image(), buttons[1])
			}
			checkBusy()
			s.applyPolledSnapshot(stale, gen)
			v.Advance(16 * time.Millisecond)
			v.Frame()
			checkBusy()
			click(buttons[0])
			click(buttons[1])
			v.Advance(105 * time.Millisecond)
			if !v.HasText(i18n.Text("oneshot.connecting")) || receiveButtons(t, v, true) != buttons {
				t.Fatal("long connection did not use the reserved status slot")
			}
			q.result(t)()
			staleBrowse()
			s.applyPolledSnapshot(stale, gen)
			v.Frame()
			want := api.OneShotReceiveRequest{Code: "123456", IP: "192.0.2.32", Port: 42000, IP2: "2001:db8::1", Port2: 43000}
			if len(d.requests) != 1 || d.requests[0] != want || failed.closes != wantCloses || r.attempt != nil || !v.HasText(failure.Error()) || receiveButtons(t, v, false) != buttons {
				t.Fatalf("connection failure did not restore the form: requests=%+v, %v", d.requests, v.Texts())
			}
			assertRectPixelsEqual(t, "cancel on rollback", before, v.Image(), cancel)
			q.result(t)()
			session := &receiveSession{state: api.OneShotReceiveState{Stage: "connecting"}}
			d.recvSession, d.openErr = session, nil
			click(buttons[1])
			click(buttons[0])
			q.result(t)()
			s.applyPolledSnapshot(stale, gen)
			v.Frame()
			v.Advance(16 * time.Millisecond)
			if len(d.requests) != 2 || d.requests[1].QR != "FKT1|fictional" || receiveButtons(t, v, true) != buttons || session.statuses != 1 || len(q.jobs) != 0 {
				t.Fatalf("QR retry or headless poll escaped its task queue: %+v", d.requests)
			}
			v.Advance(185 * time.Millisecond)
			session.state = api.OneShotReceiveState{Stage: "offer", Prompt: 9}
			q.result(t)()
			v.Frame()
			if !v.HasText(i18n.Text("oneshot.offerTitle")) || session.statuses != 2 {
				t.Fatal("delayed receive poll not applied", v.Texts())
			}
			must(t, v.Click(i18n.Text("action.cancel")))
			if session.closes != 0 {
				t.Fatal("session closed on the UI thread")
			}
			q.result(t)()
			if session.closes != 1 || s.oneShotRecv != nil {
				t.Fatal("cancel did not close exactly the active session")
			}
		})
	}
}

func startReceiveOffer(t *testing.T, v *ui.Tester, d *receiveService, q *receiveTasks) (*receiveSession, func()) {
	t.Helper()
	session := &receiveSession{state: api.OneShotReceiveState{Stage: "offer", Prompt: 7, Peer: "example", Files: []api.OfferedFile{{Name: "report.txt", Size: 24}}}}
	d.recvSession = session
	must(t, v.Click(i18n.Text("oneshot.pasteQR")))
	v.Type("FKT1|fictional")
	must(t, v.Click(i18n.Text("oneshot.connect")))
	return session, q.result(t)
}

func TestOneShotReceiveApprovalRejectsStalePoll(t *testing.T) {
	s, v, d, q := receivePanel(t, 0)
	session, apply := startReceiveOffer(t, v, d, q)
	apply()
	v.Frame()
	cancel := qrBounds(t, v, i18n.Text("action.cancel"))
	decline := qrBounds(t, v, i18n.Text("action.decline"))
	gen, stale := s.deviceGen.Load(), api.Snapshot{LocalPin: "example"}
	for _, fail := range []bool{true, false} {
		v.Advance(201 * time.Millisecond)
		session.state.Peer = "obsolete status"
		poll := q.result(t)
		session.state.Peer = "example"
		v.Move(0, 0)
		before := cloneRGBA(v.Image())
		session.approvalErr = nil
		if fail {
			session.approvalErr = errors.New("sample approval failed")
		}
		must(t, v.Click(i18n.Text("action.receive")))
		s.applyPolledSnapshot(stale, gen)
		if fail {
			poll()
		}
		v.Advance(16 * time.Millisecond)
		v.Frame()
		if v.HasText("obsolete status") {
			t.Fatal("pre-decision poll overwrote the in-flight offer")
		}
		assertRectPixelsEqual(t, "decline", before, v.Image(), decline)
		assertRectPixelsEqual(t, "cancel", before, v.Image(), cancel)
		v.ClickAt(decline.X+4, decline.Y+4)
		q.result(t)()
		s.applyPolledSnapshot(stale, gen)
		v.Frame()
		if fail {
			if !v.HasText(session.approvalErr.Error()) || !v.HasText("report.txt") {
				t.Fatal("failed approval did not restore the offer", v.Texts())
			}
			assertRectPixelsEqual(t, "cancel on approval failure", before, v.Image(), cancel)
			continue
		}
		v.ClickAt(decline.X+4, decline.Y+4)
		v.Advance(201 * time.Millisecond)
		poll()
		v.Frame()
		if v.HasText("obsolete status") || !v.HasText(i18n.Text("progress.waiting")) || len(session.prompts) != 2 || session.prompts[1] != 7 || !session.allowed || len(q.jobs) != 1 {
			t.Fatalf("stale status revived an answered offer: %+v, %v", session, v.Texts())
		}
		session.state.Stage = "receiving"
		q.result(t)()
		v.Frame()
		if !v.HasText(i18n.Text("oneshot.receiving")) {
			t.Fatal("newer status did not advance the transfer", v.Texts())
		}
	}
	session.statusErr = errors.New("sample disconnection")
	v.Advance(201 * time.Millisecond)
	q.result(t)()
	v.Frame()
	if session.closes != 1 || !v.HasText(i18n.Text("share.interrupted")) {
		t.Fatal("lost status did not close and explain the interruption", v.Texts())
	}
	must(t, v.Click(i18n.Text("action.back")))
	q.result(t)()
	if session.closes != 1 {
		t.Fatal("dismissal closed the interrupted session twice")
	}
}

func TestOneShotReceiveCancelBeforeApprovalIPC(t *testing.T) {
	_, v, d, q := receivePanel(t, 0)
	session, apply := startReceiveOffer(t, v, d, q)
	apply()
	v.Frame()
	must(t, v.Click(i18n.Text("action.decline")))
	v.Advance(16 * time.Millisecond)
	must(t, v.Click(i18n.Text("action.cancel")))
	if len(q.jobs) != 2 || !q.flushOne() || len(session.prompts) != 0 || session.statuses != 1 || session.closes != 0 {
		t.Fatalf("canceled work reached the session: %+v", session)
	}
	if !q.flushOne() || session.closes != 1 {
		t.Fatal("missing background Close")
	}
}

func TestOneShotReceiveCanceledAttemptCannotReplaceReopenedSession(t *testing.T) {
	for _, stage := range []string{"connect", "poll", "approve"} {
		t.Run(stage, func(t *testing.T) {
			s, v, d, q := receivePanel(t, 0)
			old, late := startReceiveOffer(t, v, d, q)
			if stage != "connect" {
				late()
				v.Frame()
				old.state.Stage = "done"
				if stage == "poll" {
					v.Advance(201 * time.Millisecond)
				} else {
					must(t, v.Click(i18n.Text("action.receive")))
				}
				late = q.result(t)
			}
			must(t, v.Click(i18n.Text("action.cancel")))
			if stage != "connect" {
				q.result(t)()
			}
			must(t, v.Click(i18n.Text("oneshot.receive")))
			q.result(t)()
			v.Frame()
			current, apply := startReceiveOffer(t, v, d, q)
			apply()
			v.Frame()
			before := cloneRGBA(v.Image())
			cancel := qrBounds(t, v, i18n.Text("action.cancel"))
			late()
			if stage == "connect" && (old.closes != 0 || !q.flushOne()) {
				t.Fatal("late successful result not closed by a separate background task")
			}
			v.Advance(16 * time.Millisecond)
			v.Frame()
			assertRectPixelsEqual(t, "reopened cancel", before, v.Image(), cancel)
			if old.closes != 1 || current.closes != 0 || len(current.prompts) != 0 || s.oneShotRecv.attempt.session != current || !v.HasText("report.txt") {
				t.Fatalf("delayed %s crossed sessions: old=%+v current=%+v", stage, old, current)
			}
		})
	}
}

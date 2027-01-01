package gui

import (
	"context"
	"path/filepath"
	"slices"
	"time"

	"github.com/egoist/mygo/ui"

	"flitkin/internal/api"
	fileops "flitkin/internal/files"
	"flitkin/internal/i18n"
)

// The source draft owns the ZIPs. Recipients share one immutable selection,
// never the queues stored under their device fingerprints.
type multiSend struct {
	owner            *fileDraft
	files            []fileops.PendingFile
	recipients       []multiRecipient
	pending          []int
	active           *multiAttempt
	started, visible bool
	showAt           time.Time
	list, preview    ui.ListState
}

type multiRecipient struct {
	peer    device
	checked bool
	// A send stops at the first failure. Only a prefix can be confirmed,
	// and the next files can still be uncertain after a lost job.
	confirmed, uncertain int
	result               feedback
}

type multiAttempt struct {
	to        *multiRecipient
	ctx       context.Context
	cancel    context.CancelFunc
	id, issue string
	invalid   bool
	waiting   bool
	progress  sendProgress
}

func (s *panel) openMulti(q *fileDraft) {
	if s.multi != nil || s.sending != nil || s.preparing || len(q.files) == 0 || q.files[0].Unconfirmed {
		return
	}
	m := &multiSend{owner: q, files: slices.Clone(q.files)}
	seen := make(map[string]bool)
	for _, p := range s.list {
		if p.Pin != "" && !seen[p.Pin] {
			m.recipients = append(m.recipients, multiRecipient{peer: p})
			seen[p.Pin] = true
		}
	}
	s.multi = m
}

func (s *panel) closeMulti() {
	if s.multi != nil && s.multi.active == nil {
		s.multi = nil
		s.pruneDrafts()
	}
}

func (s *panel) recipientIssue(p device) string {
	i := s.deviceIndex(p.Pin)
	if i < 0 || s.list[i].Name != p.Name || s.list[i].Expires != p.Expires || p.Expires != 0 && p.Expires <= time.Now().UnixMilli() {
		return i18n.Wire("multi.unavailable")
	}
	if s.disconnected || !s.states[p.Pin].online {
		return i18n.Wire("status.offline")
	}
	return ""
}

func (s *panel) startMulti(m *multiSend) {
	if s.multi != m || m.started || s.sending != nil || s.preparing {
		return
	}
	for i := range m.recipients {
		if m.recipients[i].checked {
			m.pending = append(m.pending, i)
		}
	}
	if len(m.pending) != 0 {
		m.started = true
		s.nextMulti(m)
	}
}

func (s *panel) retryMulti(m *multiSend, i int) {
	r := &m.recipients[i]
	if s.multi != m || !m.started || m.active != nil || !r.checked || r.confirmed == len(m.files) || s.prompt != nil {
		return
	}
	retry := func() {
		if s.multi == m && m.active == nil && s.sending == nil && !s.preparing {
			m.pending = []int{i}
			m.showAt = time.Time{}
			s.nextMulti(m)
		}
	}
	if r.uncertain > 0 {
		s.confirmResend(r.peer, m.files[r.confirmed].Path, r.uncertain, retry)
		return
	}
	retry()
}

func (s *panel) nextMulti(m *multiSend) {
	for len(m.pending) > 0 && s.ctx.Err() == nil {
		i := m.pending[0]
		m.pending = m.pending[1:]
		r := &m.recipients[i]
		if issue := s.multiIssue(m, r.peer); issue != "" {
			r.result = problem(issue)
			continue
		}
		ctx, cancel := context.WithCancel(s.ctx)
		a := &multiAttempt{to: r, ctx: ctx, cancel: cancel}
		m.active = a
		m.list.ScrollIntoView(i)
		s.submitMulti(m, a)
		return
	}
}

func (s *panel) multiIssue(m *multiSend, p device) string {
	if !slices.Equal(m.owner.files, m.files) {
		return i18n.Wire("job.moved")
	}
	return s.recipientIssue(p)
}

// A snapshot can withdraw the selected peer while the worker checks files.
func (s *panel) recheckMulti() {
	m := s.multi
	if m == nil || m.active == nil || m.active.id != "" || m.active.ctx.Err() != nil {
		return
	}
	a := m.active
	if a.issue = s.multiIssue(m, a.to.peer); a.issue != "" {
		a.cancel()
	}
}

func (s *panel) submitMulti(m *multiSend, a *multiAttempt) {
	p := a.to.peer
	batch := m.files[a.to.confirmed:]
	wait := s.states[p.Pin].sleepingStandby(p)
	s.fileTask(func(update func(func())) {
		paths, err := fileops.PendingPaths(batch)
		input := make([]api.File, len(paths))
		for i, path := range paths {
			input[i] = api.File{Path: path, Temporary: batch[i].Packed != nil}
		}
		if err != nil || a.ctx.Err() != nil {
			update(func() {
				switch {
				case a.issue != "":
					s.finishMulti(m, problem(a.issue))
				case err != nil:
					m.stopPending()
					s.finishMulti(m, problem(err.Error()))
				default:
					s.finishMulti(m, info("multi.skipped"))
				}
			})
			return
		}
		id, err := s.d.Submit(p.Pin, input, wait)
		update(func() {
			if id == "" && err == nil {
				err = api.Fail("SUBMISSION_UNKNOWN", i18n.Wire("daemon.jobID"))
			}
			if err != nil {
				if api.Code(err) == "SUBMISSION_UNKNOWN" {
					a.to.uncertain = len(input)
				}
				s.finishMulti(m, problem(err.Error()))
				return
			}
			a.id, a.waiting = id, wait
			if a.ctx.Err() != nil {
				s.skipMulti(m)
			}
			s.watchJob(id, func(job api.Job, err error) {
				s.multiUpdate(m, a, job, err)
			})
		})
	})
}

func (r *multiRecipient) receipt(files []fileops.PendingFile, item api.Transfer) bool {
	if r.confirmed >= len(files) || item.Pin != "" && item.Pin != r.peer.Pin || item.Direction != "" && item.Direction != sent {
		return false
	}
	f := files[r.confirmed]
	if item.Name != "" && item.Name != filepath.Base(f.Path) {
		return false
	}
	// The daemon keeps its own link to a temporary archive.
	if item.Path != "" && item.Path != f.Path && (f.Packed == nil || filepath.Base(item.Path) != filepath.Base(f.Path)) {
		return false
	}
	switch item.Status {
	case confirmed:
		r.confirmed++
		r.uncertain = max(0, r.uncertain-1)
	case uncertain:
		r.uncertain = max(1, r.uncertain)
	case failed, stopped:
	default:
		return false
	}
	return true
}

func (s *panel) multiUpdate(m *multiSend, a *multiAttempt, job api.Job, err error) {
	r := a.to
	if err != nil || job.Target.Pin != "" && job.Target.Pin != r.peer.Pin || job.Kind != "" && job.Kind != api.Send {
		a.invalid = true
	}
	if !a.invalid {
		for i, item := range job.Results {
			if i > 0 && job.Results[i-1].Status != confirmed || !r.receipt(m.files, item) {
				a.invalid = true
				job.Results = job.Results[:i]
				break
			}
		}
		s.recordJobResults(job, nil)
	}
	if !job.Done {
		a.waiting = job.Waiting
		a.progress = sendProgress{sent: job.Sent, total: job.Total}
		if job.Started {
			a.progress.meter.sampled = time.Now()
		}
		return
	}
	switch {
	case r.confirmed == len(m.files):
		s.finishMulti(m, info("status.delivered"))
	case a.invalid || job.Error == "":
		r.uncertain = len(m.files) - r.confirmed
		s.finishMulti(m, problem(i18n.Wire("service.noProgress")))
	case job.ErrorCode == "RECEIPT_UNCERTAIN":
		r.uncertain = max(1, r.uncertain)
		s.finishMulti(m, problem(job.Error))
	case job.ErrorCode == "CANCELLED":
		s.finishMulti(m, info("multi.skipped"))
	case job.ErrorCode == "NETWORK_INTERRUPTED":
		s.finishMulti(m, problem(i18n.Wire("queue.interrupted")))
	default:
		s.finishMulti(m, problem(job.Error))
	}
}

func (s *panel) finishMulti(m *multiSend, result feedback) {
	m.active.cancel()
	m.active.to.result = result
	m.active = nil
	s.nextMulti(m)
}

func (m *multiSend) stopPending() {
	for _, i := range m.pending {
		m.recipients[i].result = info("status.stopped")
	}
	m.pending = nil
}

func (s *panel) skipMulti(m *multiSend) {
	a := m.active
	a.cancel()
	if id := a.id; id != "" {
		a.issue = ""
		s.command(commandKey{"cancel", id}, func() error { return s.d.Cancel(id) }, func(err error) {
			if err != nil && m.active == a {
				a.issue = err.Error()
			}
		})
	}
}

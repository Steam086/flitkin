package core

import (
	"context"
	"crypto/rand"
	"errors"
	"io"
	"net"
	"os"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"flitkin/internal/api"
	"flitkin/internal/diag"
	"flitkin/internal/i18n"
)

type inboxRun struct {
	info    api.InboxNotice
	current atomic.Int64
}

func (r *inboxRun) progress(done, _ int64) { r.current.Store(done) }

type inboxFeedback struct {
	sync.Mutex
	active map[*inboxRun]*incomingBatch
	recent []api.InboxNotice
	notify func(api.InboxNotice)
}

func (e *Engine) OnArrival(notify func(api.InboxNotice)) {
	f := &e.d.arrivals
	f.Lock()
	defer f.Unlock()
	f.notify = notify
}

func (f *inboxFeedback) start(m *manifest, peer string, batch *incomingBatch) *inboxRun {
	f.Lock()
	defer f.Unlock()
	if m.feedback == nil {
		r := &inboxRun{info: api.InboxNotice{ID: rand.Text(), Peer: peer, Count: m.count, Started: time.Now()}}
		for _, item := range m.items {
			r.info.Total += item.Size
		}
		m.feedback = r
	}
	r := m.feedback
	r.info.Name = m.items[m.index].Name
	if f.active == nil {
		f.active = make(map[*inboxRun]*incomingBatch)
	}
	f.active[r] = batch
	return r
}

func (f *inboxFeedback) saved(r *inboxRun, file transfer) {
	f.Lock()
	defer f.Unlock()
	r.current.Store(0)
	r.info.Saved++
	r.info.Bytes += file.Size
	r.info.Peer = file.Peer
	if len(r.info.Samples) < 3 {
		r.info.Samples = append(r.info.Samples, file.public())
	}
}

func inboxUnavailable(err error) bool {
	err = transferBusiness(err)
	return errors.Is(err, errInboxTimeout) || errors.Is(err, os.ErrPermission) || api.Code(err) == "INBOX_UNWRITABLE"
}

func inboxProblem(err error) string {
	err = transferBusiness(err)
	var network net.Error
	switch {
	case errors.Is(err, errInboxTimeout):
		return i18n.Wire("inbox.timeout")
	case errors.Is(err, os.ErrPermission):
		return i18n.Wire("inbox.permission")
	case api.Code(err) == "INBOX_UNWRITABLE":
		return i18n.Wire("inbox.folder")
	case errors.Is(err, errReceiveSpace):
		return i18n.Wire("inbox.space")
	case errors.Is(err, errReceiveChecksum):
		return i18n.Wire("inbox.checksum")
	case errors.As(err, &network), errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF), errors.Is(err, context.Canceled):
		return i18n.Wire("inbox.network")
	default:
		return i18n.Wire("inbox.retry")
	}
}

func (f *inboxFeedback) end(batch *incomingBatch, err error) {
	r := batch.run
	if r == nil {
		return
	}
	f.Lock()
	defer f.Unlock()
	if f.active[r] != batch {
		return
	}
	delete(f.active, r)
	n := r.info
	if n.Saved < n.Count {
		if err == nil {
			return
		}
		n.Problem = inboxProblem(err)
	}
	n.Finished = time.Now()
	n.Done = n.Bytes
	f.recent = append(f.recent, n)
	if len(f.recent) > 8 {
		f.recent = slices.Delete(f.recent, 0, 1)
	}
	if f.notify != nil {
		go diag.Invoke(f.notify, n)
	}
}

func (f *inboxFeedback) snapshot() (*api.InboxNotice, []api.InboxNotice) {
	f.Lock()
	defer f.Unlock()
	var front *api.InboxNotice
	for r := range f.active {
		if front == nil || r.info.Started.Before(front.Started) {
			n := r.info
			n.Done = n.Bytes + r.current.Load()
			n.Samples = nil
			front = &n
		}
	}
	return front, slices.Clone(f.recent)
}

func (f *inboxFeedback) forget(ids map[string]bool) {
	f.Lock()
	defer f.Unlock()
	f.recent = slices.DeleteFunc(f.recent, func(n api.InboxNotice) bool {
		return slices.ContainsFunc(n.Samples, func(file api.Transfer) bool { return ids[file.ID] })
	})
}

func (e *Engine) inboxSamples(id string) []api.Transfer {
	e.mu.Lock()
	last := e.last
	e.mu.Unlock()
	if last != nil && last.BatchID == "" && last.ID != "" && id == api.SingleArrivalID(last.ID) {
		return []api.Transfer{*last}
	}
	_, notices := e.d.arrivals.snapshot()
	for _, n := range notices {
		if n.ID == id {
			return n.Samples
		}
	}
	return nil
}

func (e *Engine) InboxThumbnails(ctx context.Context, id string) ([][]byte, error) {
	files := e.inboxSamples(id)
	if len(files) == 0 || ctx.Err() != nil {
		return nil, ctx.Err()
	}
	out, err := localThumbnails(ctx, len(files), func(i int) api.Transfer {
		file := files[i]
		if file.Direction != api.Received || file.Status != api.Confirmed || file.Missing || file.Temporary {
			return api.Transfer{}
		}
		return file
	})
	if err != nil || !slices.Equal(files, e.inboxSamples(id)) {
		return nil, err
	}
	return out, nil
}

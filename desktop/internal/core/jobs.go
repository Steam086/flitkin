package core

import (
	"context"
	"crypto/rand"
	"errors"
	"io"
	"net"
	"os"
	"path"
	"path/filepath"
	"slices"
	"time"

	"flitkin/internal/api"
	"flitkin/internal/diag"
	"flitkin/internal/files"
	"flitkin/internal/i18n"
)

type batch struct {
	api.Job
	pin          string
	cancel       context.CancelFunc
	ready        chan struct{}
	connectUntil time.Time
}

func (e *Engine) active() *batch {
	if len(e.jobs) == 0 || e.jobs[0].Done {
		return nil
	}
	return e.jobs[0]
}

func (e *Engine) Submit(pin string, input []api.File, wait bool) (string, error) {
	return e.SubmitBatch(pin, api.FileSendBatch(input, wait))
}

func (b *batch) revoke() {
	b.ErrorCode = "ACCESS_REVOKED"
	b.cancel()
}

func (e *Engine) SubmitBatch(pin string, req api.Batch) (string, error) {
	return e.submitBatch(pin, req, files.Snapshot)
}

func (e *Engine) reserveBatch(pin, kind string) (*controller, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	c := e.phones[pin]
	if c == nil || c.ctx.Err() != nil || c.phone.expired() || kind != api.Send && c.phone.Expires != 0 {
		return nil, errUnknown
	}
	if e.preparing || e.active() != nil {
		return nil, api.Fail("TRANSFER_BUSY", i18n.Wire("job.busy"))
	}
	e.preparing = true
	e.wg.Add(1)
	return c, nil
}

func (e *Engine) submitBatch(pin string, req api.Batch, stat func(string) (os.FileInfo, error)) (string, error) {
	c, err := e.reserveBatch(pin, req.Kind)
	if err != nil {
		return "", err
	}
	defer e.wg.Done()
	defer func() {
		e.mu.Lock()
		e.preparing = false
		e.mu.Unlock()
	}()
	if req.Recursive && req.Kind != api.Download || req.TreeHash != "" && !req.Recursive ||
		(req.Recursive || req.GrantID != "") && len(req.Remote) != 1 {
		return "", errPath
	}
	remote := len(req.Remote) > 0
	if remote {
		if req.Kind == api.Send || req.Parent != "" || len(req.Items) > 0 || req.Kind == api.Upload && len(req.Remote) != 1 {
			return "", errPath
		}
		req.Remote = slices.Clone(req.Remote)
		for _, path := range req.Remote {
			parts, err := remoteParts(path)
			if err != nil || len(parts) == 0 || req.Kind == api.Download && !req.Recursive && len(parts) < 2 {
				return "", errPath
			}
		}
	}
	n := len(req.Files)
	switch req.Kind {
	case api.Download:
		if n != 0 || req.Parent != "" {
			return "", errManifest
		}
		n = len(req.Items) + len(req.Remote)
	case api.Upload, api.Send:
		if len(req.Items) != 0 || (req.Kind == api.Upload) != (remote || req.Parent != "") || len(req.Parent) > 64 {
			return "", errManifest
		}
	default:
		return "", errManifest
	}
	if n == 0 || n > api.MaxBatchFiles {
		return "", errManifest
	}
	req.Files = slices.Clone(req.Files)
	req.Items = slices.Clone(req.Items)
	b := &batch{pin: pin, Job: api.Job{Kind: req.Kind, ID: rand.Text(), Count: n}}
	if req.Recursive {
		b.Count = 0
	}
	if remote && req.Kind == api.Download && !req.Recursive {
		for _, path := range req.Remote {
			b.Manifest = append(b.Manifest, api.OfferedFile{Name: path, Size: -1})
		}
	}
	for _, f := range req.Items {
		if f.ID == "" || len(f.ID) > 64 || f.Size < 0 {
			return "", errManifest
		}
		if _, err := files.Metadata(f.Name, f.Size); err != nil {
			return "", err
		}
		b.Manifest = append(b.Manifest, api.OfferedFile{Name: f.Name, Size: f.Size})
	}
	offer := newOutgoing(n)
	offer.sources = make([]os.FileInfo, n)
	var cache string
	clean := func() {
		if cache != "" {
			if err := os.RemoveAll(cache); err != nil {
				diag.Warn(diag.Cleanup, err)
			}
		}
	}
	revoked := api.Fail("ACCESS_REVOKED", i18n.Wire("job.revoked"))
	for i, f := range req.Files {
		if c.ctx.Err() != nil {
			clean()
			return "", revoked
		}
		info, err := stat(f.Path)
		if err != nil || !filepath.IsAbs(f.Path) || !info.Mode().IsRegular() {
			clean()
			return "", transferProblem("source_stat", "source_changed", api.Fail("FILE_CHANGED", i18n.Wire("job.files")), err)
		}
		offer.sources[i] = info
		name := filepath.Base(f.Path)
		header, err := files.Metadata(name, info.Size())
		if err != nil {
			clean()
			return "", err
		}
		offer.headers[i] = header
		b.Manifest = append(b.Manifest, api.OfferedFile{Name: name, Size: info.Size()})
		if !f.Temporary {
			continue
		}
		if cache == "" {
			cache, err = files.NewPackSession(e.cache)
			if err != nil {
				return "", err
			}
		}
		dir, err := os.MkdirTemp(cache, "item-")
		if err != nil {
			clean()
			return "", err
		}
		dst := filepath.Join(dir, name)
		if err = os.Link(f.Path, dst); err != nil {
			clean()
			return "", err
		}
		req.Files[i].Path = dst
	}
	e.mu.Lock()
	if e.phones[pin] != c || c.ctx.Err() != nil || c.phone.expired() {
		e.mu.Unlock()
		clean()
		return "", revoked
	}
	defer e.mu.Unlock()
	ctx, cancel := context.WithCancel(e.ctx)
	b.cancel = cancel
	p := c.phone
	b.Target = public(p)
	if req.Wait || req.QuickConnect && directPhoneSend(req, p) {
		limit := recoveryWindow
		if !req.Wait {
			limit = quickConnectWindow
		}
		b.Waiting = true
		b.connectUntil = time.Now().Add(limit)
	}
	if b.Waiting && !p.isComputer() {
		b.ready = make(chan struct{}, 1)
		e.retryPhone(c, b)
	} else if req.Kind == api.Send {
		e.checkSleepingStandby(c)
	}
	e.jobs = append([]*batch{b}, e.jobs[:min(7, len(e.jobs))]...)
	event := diag.Send
	switch req.Kind {
	case api.Upload:
		event = diag.Upload
	case api.Download:
		event = diag.Download
	}
	var bytes int64
	for _, entry := range b.Manifest {
		if entry.Size > 0 {
			bytes += entry.Size
		}
	}
	ctx = diag.WithTrace(ctx, req.DiagnosticTrace)
	task := diag.BeginPeerContext(ctx, event, b.Count, bytes, p.diagnosticPeer())
	ctx = diag.WithTask(ctx, task)
	e.wg.Go(func() {
		defer diag.Catch()
		defer cancel()
		defer clean()
		err := e.runBatch(ctx, b, p, req, offer)
		e.mu.Lock()
		defer func() {
			code, count, completed := b.ErrorCode, b.Count, len(b.Results)
			if completed > 0 && b.Results[completed-1].Status != confirmed {
				completed--
			}
			e.mu.Unlock()
			detail := diag.Detail{Count: count, Completed: completed}
			if err != nil && completed < count {
				detail.ItemIndex = completed + 1
			}
			task.FinishDetail(err, code, detail)
		}()
		b.Done, b.Waiting, b.Active = true, false, nil
		if err == nil {
			b.ErrorCode = ""
			return
		}
		switch {
		case errors.Is(err, errReceipt):
			b.ErrorCode, b.Error = "RECEIPT_UNCERTAIN", errReceipt.Error()
		case b.ErrorCode == "ACCESS_REVOKED":
			b.Error = i18n.Wire("job.revoked")
		case ctx.Err() != nil:
			b.ErrorCode, b.Error = "CANCELLED", i18n.Wire("job.stopped")
		default:
			b.ErrorCode, b.Error = api.Code(err), err.Error()
			if b.ErrorCode == "REQUEST_FAILED" {
				var nerr net.Error
				if visible := transferBusiness(err); errors.As(visible, &nerr) || errors.Is(visible, io.EOF) || errors.Is(visible, io.ErrUnexpectedEOF) {
					b.ErrorCode = "NETWORK_INTERRUPTED"
				} else {
					b.ErrorCode = "TRANSFER_FAILED"
				}
			}
		}
	})
	return b.ID, nil
}

func (e *Engine) runBatch(ctx context.Context, b *batch, p device, req api.Batch, offer *outgoing) error {
	defer func() {
		if offer.stream != nil {
			offer.stream.Close()
		}
	}()
	if b.Waiting {
		winner, err := e.connectBatch(ctx, b, p, req)
		if err != nil {
			return err
		}
		offer.stream = winner
	}
	var resume []bool
	var tree *downloadTree
	if len(req.Remote) > 0 {
		plan, err := e.resolve(ctx, p.Pin, api.RemoteRequest{Op: req.Kind, Paths: req.Remote, GrantID: req.GrantID, Recursive: req.Recursive})
		if err != nil {
			return err
		}
		if req.Kind == api.Upload {
			req.Parent = plan.page.Items[0].ID
		} else {
			req.Items, resume = plan.page.Items, plan.resume
			if req.Recursive {
				if req.TreeHash != "" && req.TreeHash != plan.page.Tree.Hash {
					return api.Fail("FILE_CHANGED", i18n.Wire("job.preview"))
				}
				inbox := e.d.inboxDir()
				tree, err = newDownloadTree(ctx, inbox, plan.page.Tree)
				e.d.pairs.Lock()
				e.d.browser.invalidatePath(inbox, false)
				if tree != nil {
					e.d.browser.invalidatePath(tree.dest, true)
				}
				e.d.pairs.Unlock()
				if err != nil {
					return err
				}
				defer tree.root.Close()
			}
			manifest := make([]api.OfferedFile, len(req.Items))
			for i, f := range req.Items {
				name := f.Name
				if tree != nil {
					name = plan.page.Tree.Files[i]
				}
				manifest[i] = api.OfferedFile{Name: name, Size: f.Size}
			}
			e.mu.Lock()
			if tree != nil {
				b.Destination = tree.dest
			}
			b.Manifest, b.Count = manifest, len(manifest)
			e.mu.Unlock()
		}
	}
	check := func(i int) error {
		now, err := files.Snapshot(req.Files[i].Path)
		if err != nil || !files.SameSource(offer.sources[i], now) {
			return transferProblem("source_stat", "source_changed", api.Fail("FILE_CHANGED", i18n.Wire("job.moved")), err)
		}
		return nil
	}
	for i := range req.Files {
		if err := check(i); err != nil {
			return err
		}
	}
	if winner := offer.stream; winner != nil {
		if _, err := winner.beginPhone(ctx, tailUpload); err != nil {
			return err
		}
	}
	for i, f := range b.Manifest {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if req.Kind != api.Download {
			if err := check(i); err != nil {
				return err
			}
		}
		begin := func(t api.Transfer) {
			e.mu.Lock()
			defer e.mu.Unlock()
			b.Waiting = false
			b.Active, b.Index, b.Sent, b.Total, b.Started = &t, i, 0, t.Size, false
		}
		update := func(sent, total int64) {
			e.mu.Lock()
			defer e.mu.Unlock()
			b.Sent, b.Total, b.Started = sent, total, true
		}
		var row api.Transfer
		var err error
		if req.Kind == api.Send {
			offer.index = i
			src := req.Files[i]
			var r transfer
			r, err = e.d.recordSend(ctx, p, src.Path, src.Temporary, func(start transfer) { begin(start.public()) }, update, offer)
			row = r.public()
		} else {
			q := api.BrowseRequest{Parent: req.Parent, Resume: req.Resume}
			row = api.Transfer{Pin: p.Pin, Peer: p.Name, Name: f.Name, Size: f.Size, Direction: received}
			if req.Kind == api.Download {
				q.File = &req.Items[i]
				if resume != nil {
					q.Resume = resume[i]
				}
			} else {
				q.Upload = req.Files[i].Path
				row.Direction, row.Path = sent, q.Upload
			}
			begin(row)
			a := browseAttempt{batch: offer, more: i+1 < len(b.Manifest), update: update, route: func(v string) { row.Route = v; begin(row) }}
			if req.Kind == api.Upload {
				a.source = offer.sources[i]
			}
			if tree != nil {
				a.target, err = tree.open(path.Dir(f.Name))
				if err != nil {
					return err
				}
			}
			_, err = e.browse(ctx, p.Pin, q, &a)
			if a.target.root != nil {
				a.target.root.Close()
			}
			if a.row.Status != "" {
				row = a.row
			} else if err != nil {
				row.At, row.Reason, row.Status = time.Now(), err.Error(), failed
				if ctx.Err() != nil {
					row.Status = stopped
				}
			}
		}
		e.mu.Lock()
		b.Results = append(b.Results, row)
		b.Active = nil
		e.mu.Unlock()
		if err != nil {
			return err
		}
	}
	return nil
}

func (e *Engine) Jobs() ([]api.Job, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	list := make([]api.Job, 0, len(e.jobs))
	for _, b := range e.jobs {
		j := b.snapshot()
		j.Manifest, j.Results = nil, nil
		list = append(list, j)
	}
	return list, nil
}

func (e *Engine) Job(id string, offset int) (api.Job, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, b := range e.jobs {
		if b.ID == id && offset >= 0 && offset <= len(b.Results) {
			job := b.snapshot()
			job.Results = slices.Clone(job.Results[offset:])
			if offset > 0 {
				job.Manifest = nil
			} else {
				job.Manifest = slices.Clone(job.Manifest)
			}
			return job, nil
		}
	}
	return api.Job{}, api.Fail("JOB_NOT_FOUND", i18n.Wire("job.notFound"))
}

func (e *Engine) Cancel(id string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if b := e.active(); b != nil && b.ID == id {
		b.cancel()
		return nil
	}
	return api.Fail("JOB_NOT_FOUND", i18n.Wire("job.finished"))
}

package core

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"flitkin/internal/api"
	"flitkin/internal/diag"
	"flitkin/internal/files"
	"flitkin/internal/i18n"
)

const inboxPrepareTimeout = 8 * time.Second

var errInboxTimeout = errors.New(i18n.Wire("inbox.timeout"))

type inboxPreparation struct {
	mu        sync.Mutex
	busy      map[string]chan struct{}
	openRoot  func(string) (*os.Root, error)
	probeLink func(*os.Root, string, string) error
}

func (g *inboxPreparation) open(dir string) (*os.Root, error) {
	if g.openRoot != nil {
		return g.openRoot(dir)
	}
	return os.OpenRoot(dir)
}

func (g *inboxPreparation) acquire(ctx context.Context, dir string) (func(), error) {
	for {
		if ctx.Err() != nil {
			return nil, context.Cause(ctx)
		}
		g.mu.Lock()
		wait := g.busy[dir]
		if wait == nil {
			if len(g.busy) >= 4 {
				g.mu.Unlock()
				return nil, errInboxTimeout
			}
			if g.busy == nil {
				g.busy = make(map[string]chan struct{})
			}
			wait = make(chan struct{})
			g.busy[dir] = wait
			g.mu.Unlock()
			return func() {
				g.mu.Lock()
				delete(g.busy, dir)
				close(wait)
				g.mu.Unlock()
			}, nil
		}
		g.mu.Unlock()
		select {
		case <-ctx.Done():
			return nil, context.Cause(ctx)
		case <-wait:
		}
	}
}

type preparedDownload struct {
	target           folderTarget
	staged           os.FileInfo
	file             *os.File
	tmp, slot        string
	offset, required int64
	budget           diskBudget
	keep             bool
	phase            atomic.Value // Only the phase may be read while a timed-out worker still owns the target.
	task             diag.Task
}

func (f *preparedDownload) close(d *desktop) {
	if f.tmp != "" {
		if err := f.closeStage(); err != nil {
			f.task.Warn(diag.Cleanup, err, diag.Detail{})
		}
	} else if f.file != nil {
		f.file.Close()
		if !f.keep {
			if err := os.Remove(f.file.Name()); err != nil && !errors.Is(err, os.ErrNotExist) {
				f.task.Warn(diag.Cleanup, err, diag.Detail{Stage: "part_cleanup"})
			}
		}
	}
	if f.slot != "" {
		d.partialLocks.Delete(f.slot)
	}
	if f.target.root != nil {
		f.target.root.Close()
	}
}

func (d *desktop) prepareDownload(ctx context.Context, t folderTarget, file api.OfferedFile, slot, scope string, limit int) (*preparedDownload, error) {
	return d.prepareTarget(ctx, t, func(ctx context.Context, f *preparedDownload) error {
		f.required = file.Size
		return f.open(ctx, d, file, slot, scope, limit)
	})
}

func (d *desktop) prepareTarget(ctx context.Context, t folderTarget, open func(context.Context, *preparedDownload) error) (*preparedDownload, error) {
	ctx, cancel := context.WithTimeoutCause(ctx, inboxPrepareTimeout, errInboxTimeout)
	defer cancel()
	f := &preparedDownload{target: t, task: diag.FromContext(ctx)}
	f.phase.Store("inbox_queue")
	interrupted := func(err error) error {
		detail := diag.Detail{Stage: f.phase.Load().(string)}
		if errors.Is(err, errInboxTimeout) {
			detail.Reason = "timeout"
			detail.TimeoutMS = int(inboxPrepareTimeout.Milliseconds())
			if ctx.Err() == nil {
				detail.Reason = "prepare_busy"
			}
		}
		return &transferFailure{public: err, detail: detail}
	}
	release, err := d.preparation.acquire(ctx, t.dir)
	if err != nil {
		return nil, interrupted(err)
	}
	f.phase.Store("inbox_open")
	done := make(chan error)
	go func() {
		defer diag.Catch()
		defer release()
		var err error
		if t.root != nil {
			f.target.root, err = t.root.OpenRoot(".")
			err = atStage("inbox_open", err)
		}
		if err == nil {
			err = open(ctx, f)
		}
		if err != nil {
			f.close(d)
		}
		select {
		case done <- err:
		case <-ctx.Done():
			if err == nil {
				f.close(d)
			}
		}
	}()
	select {
	case err = <-done:
		if ctx.Err() != nil {
			if err == nil {
				f.close(d)
			}
			return nil, interrupted(context.Cause(ctx))
		}
		if err != nil {
			return nil, err
		}
		return f, nil
	case <-ctx.Done():
		return nil, interrupted(context.Cause(ctx))
	}
}

func (f *preparedDownload) openTarget(ctx context.Context, g *inboxPreparation, direct bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	t := &f.target
	if t.root == nil {
		f.phase.Store("inbox_mkdir")
		if err := os.MkdirAll(t.dir, 0700); err != nil {
			return inboxFailure("inbox_mkdir", err)
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		f.phase.Store("inbox_open")
		root, err := g.open(t.dir)
		if err != nil {
			return inboxFailure("inbox_open", err)
		}
		t.root = root
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	f.phase.Store("directory_identity")
	if err := t.checkDirectory(errPath); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := f.probePublication(ctx, g, direct); err != nil {
		return err
	}
	f.phase.Store("directory_identity")
	if err := t.checkDirectory(errPath); err != nil {
		return err
	}
	return ctx.Err()
}

func (f *preparedDownload) open(ctx context.Context, d *desktop, file api.OfferedFile, slot, scope string, limit int) error {
	direct := slot == "" || file.Size < api.ResumeMin
	if err := f.openTarget(ctx, &d.preparation, direct); err != nil {
		return err
	}
	t := &f.target
	var err error
	if !direct {
		if _, busy := d.partialLocks.LoadOrStore(slot, true); busy {
			return errManifest
		}
		f.slot = slot
		key := fmt.Sprintf("%s\x00%s\x00%d", scope, file.Name, file.Size)
		f.phase.Store("part_open")
		f.file, err = d.openPartLimit(slot, key, file.Size, limit)
		if err != nil {
			return atStage("part_open", err)
		}
		info, err := f.file.Stat()
		if err != nil {
			return atStage("part_stat", err)
		}
		f.offset = info.Size()
		f.keep = f.offset > 0
		if sameDisk(f.file, t.root) {
			f.required -= f.offset
		}
		free, err := files.DiskAvailable(d.partsDir())
		if err != nil || free < uint64(file.Size-f.offset)+(64<<20) {
			return transferProblem("part_space", "", errors.New(i18n.Wire("resume.noSpace")), err)
		}
	}
	f.phase.Store("inbox_space")
	f.budget = d.downloadBudget()
	f.budget.free, err = files.DiskAvailable(t.dir)
	if err != nil {
		return transferProblem("inbox_space", "", errReceiveSpace, err)
	}
	return ctx.Err()
}

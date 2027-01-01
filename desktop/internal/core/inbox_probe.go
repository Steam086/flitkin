package core

import (
	"context"
	"crypto/rand"
	"os"

	"flitkin/internal/api"
	"flitkin/internal/diag"
	"flitkin/internal/i18n"
)

var errInboxUnwritable = api.Fail("INBOX_UNWRITABLE", i18n.Wire("inbox.folder"))

func inboxFailure(stage string, cause error) error {
	return transferProblem(stage, "", errInboxUnwritable, cause)
}

func (d *desktop) prepareInboxRoot(ctx context.Context, dir string) (*preparedDownload, error) {
	return d.prepareTarget(ctx, folderTarget{dir: dir}, func(ctx context.Context, f *preparedDownload) error {
		return f.openTarget(ctx, &d.preparation, false)
	})
}

func (f *preparedDownload) openStage(tmp string) error {
	root := f.target.root
	file, err := root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return inboxFailure("stage_open", err)
	}
	info, err := file.Stat()
	if err != nil {
		file.Close()
		if removeErr := root.Remove(tmp); removeErr != nil {
			f.task.Warn(diag.Cleanup, removeErr, diag.Detail{Stage: "stage_cleanup"})
		}
		return inboxFailure("stage_stat", err)
	}
	f.tmp, f.file, f.staged = tmp, file, info
	return nil
}

func (f *preparedDownload) probePublication(ctx context.Context, g *inboxPreparation, direct bool) error {
	root := f.target.root
	tmp := ".flitkin-" + rand.Text()
	f.phase.Store("stage_open")
	if err := f.openStage(tmp); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	link := g.probeLink
	if link == nil {
		link = (*os.Root).Link
	}
	alias := tmp + ".link"
	f.phase.Store("probe_link")
	if err := link(root, tmp, alias); err != nil {
		return inboxFailure("probe_link", err)
	}
	f.phase.Store("probe_identity")
	linked, err := root.Lstat(alias)
	if err != nil {
		return inboxFailure("probe_identity", err)
	}
	if !os.SameFile(f.staged, linked) {
		// A replaced alias may belong to another writer. Check identity before unlinking.
		src, err := root.Lstat(tmp)
		if err == nil && os.SameFile(src, linked) {
			if removeErr := root.Remove(alias); removeErr != nil {
				f.task.Warn(diag.Cleanup, removeErr, diag.Detail{Stage: "probe_cleanup"})
			}
		}
		return transferProblem("probe_identity", "identity_changed", errInboxUnwritable, err)
	}
	f.phase.Store("probe_cleanup")
	if err := root.Remove(alias); err != nil {
		return inboxFailure("probe_cleanup", err)
	}
	if !direct {
		return f.closeStage()
	}
	if err := f.checkStage(); err != nil {
		return err
	}
	return ctx.Err()
}

func (f *preparedDownload) checkStage() error {
	info, err := f.target.root.Lstat(f.tmp)
	if err != nil {
		return inboxFailure("stage_identity", err)
	}
	if !info.Mode().IsRegular() || !os.SameFile(f.staged, info) {
		return transferProblem("stage_identity", "identity_changed", errInboxUnwritable, nil)
	}
	return nil
}

func (f *preparedDownload) closeStage() error {
	var closeErr error
	if f.file != nil {
		closeErr = f.file.Close()
	}
	err := f.checkStage()
	if err == nil {
		if removeErr := f.target.root.Remove(f.tmp); removeErr != nil {
			err = inboxFailure("stage_cleanup", removeErr)
		}
	}
	f.file, f.tmp, f.staged = nil, "", nil
	if err == nil && closeErr != nil {
		return inboxFailure("stage_close", closeErr)
	}
	return err
}

package gui

import (
	"context"
	"net"
	"path/filepath"
	"slices"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"flitkin/internal/diag"
	fileops "flitkin/internal/files"
	"flitkin/internal/i18n"
)

type selectionRequest struct {
	target                int
	recipient             string
	share, direct, folder bool
	skipped               int
}

type packJob struct {
	ctx                    context.Context
	cancel                 context.CancelFunc
	request                selectionRequest
	plan                   *fileops.PackPlan
	progress               fileops.PackProgress
	showScanAt             time.Time
	mode                   fileops.PackMode
	merge, hidden, waiting bool
	free                   uint64
	paths                  []string
}

func (s *panel) prepareSelection(paths []string, req selectionRequest) {
	if s.sending != nil || s.multi != nil || s.preparing || s.prompt != nil || s.shareActive() {
		return
	}
	if req.target >= 0 && !req.share {
		if req.target >= len(s.list) || s.list[req.target].Pin == "" {
			req.target, req.direct = -1, false
		} else {
			req.recipient = s.list[req.target].Pin
		}
	}
	ctx, cancel := context.WithCancel(s.ctx)
	j := &packJob{ctx: ctx, cancel: cancel, request: req, paths: slices.Clone(paths)}
	s.job, s.preparing = j, true
	if req.share {
		s.shareError = ""
	}
	s.scanJob(j)
}

func reporter(j *packJob, update func(func())) func(fileops.PackProgress) {
	var last time.Time
	var archive string
	return func(p fileops.PackProgress) {
		if p.Archive == archive && time.Since(last) < 100*time.Millisecond {
			return
		}
		last, archive = time.Now(), p.Archive
		update(func() { j.progress = p })
	}
}

func (s *panel) scanJob(j *packJob) {
	j.waiting = false
	j.showScanAt = time.Time{}
	j.progress = fileops.PackProgress{}
	req, paths, hidden := j.request, j.paths, j.hidden
	staged := make(map[string]bool)
	if !req.share {
		for _, f := range s.staged(req.recipient) {
			if f.Packed != nil && f.Packed.Source != "" {
				staged[f.Packed.Source] = true
			}
		}
	}
	s.fileTask(func(update func(func())) {
		var err error
		if paths == nil {
			title, label := i18n.Text("picker.files"), i18n.Text("action.select")
			if req.folder {
				title, label = i18n.Text("picker.archive"), i18n.Text("archive.action")
			}
			paths, err = s.openDialog(mygo.OpenDialogOptions{Parent: s.win, Title: title, ButtonLabel: label, Multiple: true, Directory: req.folder})
		}
		var p *fileops.PackPlan
		var free uint64
		if err == nil && len(paths) > 0 {
			if len(staged) > 0 {
				paths = slices.DeleteFunc(slices.Clone(paths), func(path string) bool {
					return staged[filepath.Clean(path)]
				})
			}
			p, err = fileops.ScanSelection(j.ctx, paths, req.share, hidden, reporter(j, update))
			if err == nil && p.Confirm() && s.session != "" {
				free, _ = fileops.DiskAvailable(s.session)
			}
		}
		update(func() {
			if err != nil || j.ctx.Err() != nil || p == nil {
				s.finishJob(j, nil, nil, err)
				return
			}
			if len(paths) == 0 {
				s.finishJob(j, nil, nil, nil)
				s.stageFiles(nil, req)
				return
			}
			rescan := j.plan != nil
			j.paths, j.plan, j.free = paths, p, free
			if rescan || p.Confirm() {
				if !rescan {
					j.merge = p.Merged != nil
				}
				j.waiting = true
				return
			}
			s.buildJob(j)
		})
	})
}

func (s *panel) buildJob(j *packJob) {
	j.waiting = false
	plan, mode, merge := j.plan, j.mode, j.merge
	s.fileTask(func(update func(func())) {
		files, err := plan.Build(j.ctx, s.session, mode, merge, reporter(j, update))
		var nets []*net.IPNet
		if j.request.share && err == nil {
			if _, err = fileops.PendingPaths(files); err == nil {
				nets = fileops.Interfaces()
			}
		}
		update(func() { s.finishJob(j, files, nets, err) })
	})
}

func (s *panel) finishJob(j *packJob, files []fileops.PendingFile, nets []*net.IPNet, err error) {
	defer j.cancel()
	s.job, s.preparing = nil, false
	if j.ctx.Err() != nil || err != nil || len(files) == 0 {
		s.releaseZips(files)
		if err != nil && j.ctx.Err() == nil {
			diag.Warn(diag.Submit, err)
			if j.request.share {
				s.shareError = err.Error()
			} else {
				s.selectionFeedback(j.request, problem(err.Error()))
			}
		}
		return
	}
	req := j.request
	if req.share {
		s.shareSources = files
		s.setShareAddresses(nets)
		s.beginShare(shareList(files))
		return
	}
	if len(j.plan.Folders) > 0 || j.merge {
		req.direct = false
		req.skipped = j.plan.Skipped
	}
	s.stageFiles(files, req)
}

func (j *packJob) visible(c *ui.Context) bool {
	if j.waiting || j.progress.Archive != "" {
		return true
	}
	if j.progress.Current == "" {
		return false
	}
	if j.showScanAt.IsZero() {
		j.showScanAt = c.Now().Add(300 * time.Millisecond)
	}
	if delay := j.showScanAt.Sub(c.Now()); delay > 0 {
		c.After(delay)
		return false
	}
	return true
}

func (s *panel) packView(c *ui.Context) {
	j := s.job
	t := c.Theme()
	muted := func(text string) {
		ui.Text(c, text).MaxWidth(dialogWidth).TextAlign(ui.Center).FontSize(detailSize).TextColor(t.TextMuted)
	}
	body := dialogBody(c)
	cancel := body.OverlayShortcut(0, ui.KeyEscape)
	body.Children(func() {
		if j.waiting {
			p := j.plan
			n, size, _, large := p.Totals(j.merge)
			title := i18n.Text("archive.confirm")
			if p.Merged != nil && len(p.Folders) == 0 {
				title = i18n.Text("archive.merge", len(p.Loose))
			}
			sheetTitle(c, folderIcon, title)
			if len(p.Folders) == 1 {
				ui.Text(c, p.Folders[0].Name).MaxWidth(dialogWidth).MaxLines(1).TruncateMiddle()
			}
			if p.Merged != nil {
				ui.Checkbox(c, &j.merge, i18n.Text("archive.mergeName", len(p.Loose), i18n.Text("archive.name")))
			}
			pack := len(p.Folders) > 0 || j.merge
			if pack {
				muted(i18n.Text("archive.summary", n, fileops.FileSize(size), p.Skipped))
				if j.free > 0 {
					muted(i18n.Text("archive.free", fileops.FileSize(int64(j.free))))
				}
				inset(c).Gap(spaceM).Children(func() {
					ui.Radio(c, &j.mode, fileops.SmartZip, i18n.Text("archive.smart"))
					ui.Radio(c, &j.mode, fileops.StoreZip, i18n.Text("archive.store"))
					ui.Radio(c, &j.mode, fileops.SmallZip, i18n.Text("archive.smallest"))
				})
				if len(p.Folders) > 0 {
					if ui.Checkbox(c, &j.hidden, i18n.Text("archive.includeHidden")).Changed() {
						s.scanJob(j)
						return
					}
				}
				if large {
					ui.Text(c, i18n.Text("archive.zip64")).MaxWidth(dialogWidth).FontSize(bodySize).TextColor(t.Warning)
				}
			} else {
				muted(i18n.Text("archive.separate"))
			}
			ui.Row(c).Gap(spaceM).Children(func() {
				if secondary.button(c, i18n.Text("action.cancel"), false).MinWidth(pickerMinWidth).Clicked() || cancel {
					j.cancel()
					s.finishJob(j, nil, nil, nil)
					return
				}
				label := i18n.Text("archive.start")
				if !pack {
					label = i18n.Text("archive.originals")
				}
				if primary.button(c, label, false).MinWidth(pickerMinWidth).Clicked() {
					s.buildJob(j)
				}
			})
			return
		}
		p := j.progress
		if p.Archive == "" {
			ui.Spinner(c).FontSize(36).Label(i18n.Text("archive.scanning"))
			ui.Text(c, i18n.Text("archive.scanningFolder")).FontSize(dialogSize).Bold()
			indeterminateBar(c).Width(dialogWidth)
			muted(i18n.Text("archive.found", p.Done, fileops.FileSize(p.Read), p.Skipped))
		} else {
			medallion(c, folderIcon, 56, t.Accent)
			ui.Text(c, i18n.Text("archive.creating")).FontSize(dialogSize).Bold()
			ui.Text(c, p.Archive).Bold().MaxWidth(dialogWidth).MaxLines(1).TruncateMiddle()
			fraction := float64(p.Read) / float64(max(int64(1), p.Size))
			if p.Size == 0 {
				fraction = float64(p.Done) / float64(max(1, p.Total))
			}
			progressBar(c, fraction).Width(dialogWidth).Height(8)
			ui.Text(c, i18n.Text("archive.progress", fraction*100, p.Done, p.Total)).
				MaxWidth(dialogWidth).TextAlign(ui.Center).FontSize(detailSize).TextColor(t.TextMuted).
				ContentTransition(numericRoll(false))
			speed := int64(float64(p.Read) / max(.001, p.Elapsed.Seconds()))
			muted(i18n.Text("format.archiveRate", fileops.FileSize(p.Read), fileops.FileSize(p.Size), fileops.FileSize(speed)))
			muted(i18n.Text("archive.written", fileops.FileSize(p.Written)))
		}
		ui.Text(c, p.Current).FontSize(bodySize).MaxWidth(dialogWidth).MaxLines(1).TruncateMiddle().TextColor(t.TextMuted)
		if secondary.button(c, i18n.Text("action.cancel"), j.ctx.Err() != nil).MinWidth(pickerMinWidth).Clicked() || cancel {
			j.cancel()
		}
	})
}

func (s *panel) releaseZips(files []fileops.PendingFile) {
	if len(files) != 0 {
		s.fileTask(func(_ func(func())) { fileops.ReleaseZips(files) })
	}
}

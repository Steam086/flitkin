package gui

import (
	"context"
	"path/filepath"
	"time"

	"github.com/egoist/mygo/ui"

	"flitkin/internal/api"
	"flitkin/internal/files"
	"flitkin/internal/i18n"
)

func (h *historyPanel) stopForward() {
	if h.forwardCancel != nil {
		h.forwardCancel()
		h.forwardCancel = nil
	}
}

func (s *panel) historyRecipients(m *ui.Menu, batch []transfer) {
	if len(batch) > api.MaxBatchFiles {
		m.Item(i18n.Text("queue.limit", api.MaxBatchFiles)).Disabled(true)
		return
	}
	original := make(map[string]bool)
	for _, r := range batch {
		if !s.usableHistoryFile(r) {
			m.Item(i18n.Text("history.sourceUnavailable", r.Name)).Disabled(true)
			return
		}
		if r.Direction == sent {
			original[r.Pin] = true
		}
	}
	found := false
	for _, p := range s.list {
		if p.Pin == "" || original[p.Pin] {
			continue
		}
		found = true
		item := m.Item(i18n.Text("format.deviceID", p.Name, p.Pin)).ID("history-send:" + p.Pin)
		if len(s.staged(p.Pin)) != 0 {
			item.Disabled(true).Tooltip(i18n.Text("history.draftBusy"))
		} else if item.Chosen() {
			s.forwardHistory(p.Pin, batch)
		}
	}
	if !found {
		m.Item(i18n.Text("history.noRecipient")).Disabled(true)
	}
}

func historyFiles(ctx context.Context, batch []transfer) ([]files.PendingFile, error) {
	pending := make([]files.PendingFile, 0, len(batch))
	for _, r := range batch {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if !api.Transfer(r).HasHistorySource() {
			return nil, i18n.Error("history.sourceUnavailable", r.Name)
		}
		info, version := files.HistoryFile(r.Path, r.Size, r.At, r.FileVersion)
		if version == "" {
			return nil, i18n.Error("history.sourceUnavailable", r.Name)
		}
		if _, err := files.NormalizeMetadata(filepath.Base(r.Path), info.Size()); err != nil {
			return nil, err
		}
		pending = append(pending, files.PendingFile{Path: r.Path, Info: info})
	}
	return pending, nil
}

func (s *panel) forwardHistory(pin string, batch []transfer) {
	if len(batch) == 0 || s.forwardCancel != nil || s.sending != nil || s.preparing || s.deleting || s.page != pageHistory {
		return
	}
	ctx, cancel := context.WithCancel(s.ctx)
	s.forwardCancel = cancel
	s.fileTask(func(update func(func())) {
		pending, err := historyFiles(ctx, batch)
		if ctx.Err() != nil {
			return
		}
		update(func() {
			defer cancel()
			if ctx.Err() != nil {
				return
			}
			s.forwardCancel = nil
			if s.page != pageHistory || s.sending != nil || s.preparing || s.deleting || s.prompt != nil {
				return
			}
			if err != nil {
				s.notice = problem(err.Error())
				s.refreshAt = time.Time{}
				return
			}
			idx := s.deviceIndex(pin)
			if idx < 0 || len(s.staged(pin)) != 0 {
				s.notice = problem(i18n.Wire("history.recipientChanged"))
				return
			}
			if !s.historySourcesCurrent(batch) {
				s.notice = problem(i18n.Wire("file.reselect"))
				return
			}
			s.notice = feedback{}
			s.stageFiles(pending, selectionRequest{recipient: pin, target: idx})
			s.page = pageDevices
			s.pageChanged()
		})
	})
}

// A refresh can replace a record while its file is being checked.
func (h *historyPanel) historySourcesCurrent(batch []transfer) bool {
	remaining := make(map[historyFileKey]bool, len(batch))
	for _, r := range batch {
		remaining[r.historyKey()] = true
	}
	for _, r := range h.rows {
		if key := r.historyKey(); remaining[key] && h.usableHistoryFile(r) {
			delete(remaining, key)
			if len(remaining) == 0 {
				return true
			}
		}
	}
	return false
}

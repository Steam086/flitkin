package gui

import (
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"flitkin/internal/diag"
	"flitkin/internal/i18n"
)

type exportState uint8

const (
	noExport exportState = iota
	savingLogs
	savedLogs
	partialLogs
	failedLogs
)

func (s *panel) diagnosticExport(c *ui.Context) {
	formSection(c, i18n.Text("diagnostics.logsTitle"), func() {
		t := c.Theme()
		ui.Text(c, i18n.Text("diagnostics.hint")).FillWidth().FontSize(captionSize).TextColor(t.TextMuted)
		label := i18n.Text("diagnostics.export")
		if s.logs == savingLogs {
			label = i18n.Text("diagnostics.saving")
		}
		ui.Row(c).FillWidth().PaddingTop(spaceS).Children(func() {
			if secondary.tool(c, downloadIcon, label, s.logs == savingLogs).Clicked() {
				s.exportLogs()
			}
		})
		switch s.logs {
		case savedLogs:
			ui.Text(c, i18n.Text("diagnostics.saved")).FillWidth().FontSize(captionSize).TextColor(t.Success)
		case partialLogs:
			ui.Text(c, i18n.Text("diagnostics.partial")).FillWidth().FontSize(captionSize).TextColor(t.Danger)
		case failedLogs:
			ui.Text(c, i18n.Text("diagnostics.failed")).FillWidth().FontSize(captionSize).TextColor(t.Danger)
		}
	})
}

func (s *panel) exportLogs() {
	if s.logs == savingLogs {
		return
	}
	s.logs = savingLogs
	s.fileTask(func(update func(func())) {
		paths, err := s.openDialog(mygo.OpenDialogOptions{Parent: s.win, Directory: true, Title: i18n.Text("diagnostics.folder"), ButtonLabel: i18n.Text("diagnostics.export")})
		result := noExport
		if err == nil && len(paths) == 1 {
			result = savedLogs
			var checkpoint error
			if daemon, ok := s.d.(interface{ CheckpointDiagnostics() error }); ok {
				checkpoint = daemon.CheckpointDiagnostics()
			}
			err = diag.ExportWithCheckpoint(paths[0], checkpoint)
			if err == diag.ErrPartial {
				result = partialLogs
				err = nil
			}
		}
		if err != nil {
			diag.Warn(diag.ExportLogs, err)
			result = failedLogs
		}
		update(func() { s.logs = result })
	})
}

package gui

import (
	"context"
	"path/filepath"
	"time"

	"flitkin/internal/api"
	"flitkin/internal/diag"
	"flitkin/internal/files"
	"flitkin/internal/i18n"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

func accessLabel(level string) string {
	switch level {
	case api.AddFiles:
		return i18n.Text("access.add")
	case api.DropOnly:
		return i18n.Text("access.drop")
	}
	return i18n.Text("access.read")
}

func (s *panel) writeControls(c *ui.Context, v *remoteBrowser, busy bool) bool {
	if v.creating {
		ui.TextInput(c.Key("mkdir"), &v.newName).Label(i18n.Text("folder.name")).FillWidth().Height(42)
		if primary.button(c, i18n.Text("folder.create"), busy || files.ValidateName(v.newName, files.MaxNameBytes) != nil).Clicked() {
			s.pushRemote(v)
		}
		return true
	}
	if len(v.paths) > 0 {
		ui.Text(c, i18n.Text("upload.noOverwrite")).MaxLines(2)
		ui.Scroll(c.Key("uploads")).Grow(1).MinHeight(0).FillWidth().Children(func() {
			for _, p := range v.paths {
				ui.Text(c, filepath.Base(p)).SingleLine().TruncateMiddle().Tooltip(p)
			}
		})
		if primary.button(c, i18n.Text("upload.confirm", len(v.paths)), busy).Clicked() {
			s.pushRemote(v)
		}
		return true
	}
	tools := ui.Row(c).Gap(spaceS)
	if v.access == api.DropOnly {
		tools = dropSurface(c, false).Grow(1).MinHeight(0).Center().Gap(spaceM)
	}
	tools.Children(func() {
		if v.access == api.DropOnly {
			medallion(c, uploadIcon, 48, c.Theme().Success)
			titleText(c, i18n.Text("upload.drop"), headingSize)
		}
		if primary.button(c, i18n.Text("upload.files"), busy).Clicked() {
			ctx, cancel := context.WithCancel(s.ctx)
			v.cancel = cancel
			s.fileTask(func(update func(func())) {
				paths, err := s.openDialog(mygo.OpenDialogOptions{Parent: s.win, Title: i18n.Text("upload.choose"), Multiple: true, ButtonLabel: i18n.Text("action.nextStep")})
				update(func() {
					defer cancel()
					v.cancel = nil
					if ctx.Err() != nil {
						return
					}
					if err != nil {
						diag.Warn(diag.FilePicker, err)
						v.status = i18n.Wire("picker.unavailable")
						return
					}
					if len(paths) > 0 {
						v.paths = paths
						v.status = ""
					}
				})
			})
		}
		if v.access == api.AddFiles && secondary.button(c, i18n.Text("action.newFolder"), busy).Clicked() {
			v.creating = true
			v.newName = ""
			v.status = ""
		}
	})
	metadata(c, i18n.Text("upload.hint"))
	return v.access == api.DropOnly
}

func (s *panel) pushRemote(v *remoteBrowser) {
	parent := v.stack[len(v.stack)-1].id
	if !v.creating {
		req := api.Batch{Kind: api.Upload, Parent: parent}
		for _, path := range v.paths {
			req.Files = append(req.Files, api.File{Path: path})
		}
		s.remoteBatch(v, req)
		return
	}
	name := v.newName
	ctx, cancel := context.WithCancel(s.ctx)
	v.cancel = cancel
	v.status = i18n.Wire("status.connecting")
	s.fileTask(func(update func(func())) {
		defer cancel()
		page, err := s.d.Browse(ctx, v.peer.Pin, api.BrowseRequest{Parent: parent, Mkdir: name})
		update(func() {
			v.cancel = nil
			s.refreshAt = time.Time{}
			if err != nil {
				diag.Warn(diag.Browse, err)
				v.status = i18n.Wire("folder.createFailed")
				return
			}
			v.creating = false
			v.notice = i18n.Wire("folder.created", page.Saved)
			s.readRemote(v)
		})
	})
}

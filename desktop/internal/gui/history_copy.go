package gui

import (
	"os"
	"time"

	"github.com/egoist/mygo"
	clip "github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"

	"flitkin/internal/diag"
	"flitkin/internal/files"
	"flitkin/internal/i18n"
)

func (r transfer) copyKind() string {
	if !r.hasLocalFile() {
		return ""
	}
	return files.CopyKind(r.Path)
}

type fileCopy struct {
	id, path string
	failure  string
	until    time.Time
}

func (s *panel) copyFile(r transfer) {
	kind := r.copyKind()
	if kind == "" {
		return
	}
	task := &fileCopy{id: r.ID, path: r.Path}
	s.copyStatus = task
	s.fileTask(func(update func(func())) {
		var write func() error
		var err error
		if kind == files.CopyImage {
			var data []byte
			data, err = files.ReadCopyImage(r.Path, nil)
			write = func() error {
				if s.writeImage == nil {
					return os.ErrInvalid
				}
				return s.writeImage(data)
			}
		} else {
			var text string
			text, err = files.ReadCopyText(r.Path, nil)
			write = func() error {
				if s.writeText == nil {
					return os.ErrInvalid
				}
				return s.writeText(text)
			}
		}
		update(func() {
			if s.copyStatus != task {
				return
			}
			if err != nil {
				diag.Warn(diag.Clipboard, err)
				task.failure = err.Error()
				s.refreshAt = time.Time{}
			} else if err := write(); err != nil {
				diag.Warn(diag.Clipboard, err)
				task.failure = i18n.Wire("copy.clipboard")
			}
			task.until = time.Now().Add(2 * time.Second)
			if task.failure != "" {
				task.until = time.Now().Add(5 * time.Second)
			}
		})
	})
}

func writeLocalText(text string) error {
	return mygo.Clipboard.Write(clip.TextData(text))
}

func (s *panel) copyFeedback(c *ui.Context, r transfer) *fileCopy {
	task := s.copyStatus
	if task == nil || task.id != r.ID || task.path != r.Path {
		return nil
	}
	if task.until.IsZero() {
		return task
	}
	left := time.Until(task.until)
	if left <= 0 {
		return nil
	}
	c.After(left)
	return task
}

func (s *panel) copyButton(c *ui.Context, r *transfer) {
	kind := r.copyKind()
	if kind == "" {
		ui.Box(c).Width(compactHeight)
		return
	}
	shape, fg, tip := copyIcon, c.Theme().TextMuted, i18n.Text("copy.kind", i18n.Text(kind))
	b := historyAction(c, tip, r.Name)
	if task := s.copyFeedback(c, *r); task != nil {
		switch {
		case task.until.IsZero():
			b.Disabled(true).DimDisabled(false)
			tip = i18n.Text("copy.reading", i18n.Text(kind))
		case task.failure == "":
			shape, fg = checkIcon, c.Theme().Success
			tip = i18n.Text("copy.done", i18n.Text(kind))
		default:
			shape, fg = warningIcon, c.Theme().Danger
			tip = i18n.Display(task.failure)
		}
	}
	b.Tooltip(tip).Children(func() {
		ui.Icon(c, shape).Size(iconSize, iconSize).Shrink(0).TextColor(fg).ContentTransition(iconSwapTransition).AccessHidden(true)
	})
	if b.Clicked() {
		s.copyFile(*r)
	}
}

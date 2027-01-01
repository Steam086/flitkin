package gui

import (
	"time"

	"github.com/egoist/mygo/ui"

	"flitkin/internal/i18n"
)

// Render local copy in the current language without translating user data.
type feedback struct {
	label    func() string
	failed   bool
	until    time.Time
	retryPin string
}

func info(key string, args ...any) feedback {
	return feedback{label: func() string { return i18n.Text(key, args...) }}
}

func problem(reason string) feedback {
	return feedback{failed: true, label: func() string { return i18n.Display(reason) }}
}

func (f feedback) forPeer(peer string) feedback {
	label := f.label
	f.label = func() string { return peer + "  ·  " + label() }
	return f
}

func (f *feedback) visible(c *ui.Context) string {
	if f.label == nil {
		return ""
	}
	if !f.failed {
		if f.until.IsZero() {
			f.until = c.Now().Add(5 * time.Second)
		}
		left := f.until.Sub(c.Now())
		if left <= 0 {
			*f = feedback{}
			return ""
		}
		c.After(left)
	}
	return f.label()
}

func (s *panel) paired(name, folder string) {
	s.listNote = feedback{label: func() string {
		text := i18n.Text("pair.verified", name)
		if folder != "" {
			text += " · " + i18n.Text("welcome.folder") + " " + folder
		}
		return text
	}}
}

func (s *panel) deviceProblem(p device, reason string) {
	s.listNote = problem(reason).forPeer(i18n.Text("format.deviceID", p.Name, p.Pin))
}

func (s *panel) routeProblem(p *device, reason string) {
	if s.routePhone == p {
		s.routeFailure = reason
	} else {
		s.deviceProblem(*p, reason)
	}
}

func (s *panel) deviceListFooter(c *ui.Context, wide, hint bool) {
	t := c.Theme()
	text, fg := s.listNote.visible(c), t.TextMuted
	warn := s.writeWarning && !s.warningSeen && text == ""
	if warn {
		text = i18n.Text("history.unsaved")
	}
	dismiss := warn || s.listNote.failed
	if dismiss {
		fg = t.Danger
	}
	if text == "" && hint && wide {
		text = i18n.Text("device.dropHint")
	}
	if text == "" {
		return
	}
	row := ui.Row(c).FillWidth().Shrink(0).Gap(spaceXS).AlignItems(ui.Center).Justify(ui.Center).MarginTop(spaceXS)
	if wide {
		row.MarginTop(spaceM)
	}
	row.Children(func() {
		lines := 1
		if wide {
			lines = 3
		}
		ui.Text(c, text).MinWidth(0).MaxLines(lines).TextAlign(ui.Center).FontSize(captionSize).TextColor(fg).Tooltip(text)
		if dismiss && ghost.tool(c, closeRouteIcon, "", false).Label(i18n.Text("feedback.dismiss")).Size(24, 24).PaddingX(0).Clicked() {
			if warn {
				s.warningSeen = true
			} else {
				s.listNote = feedback{}
			}
		}
	})
}

package gui

import (
	"context"
	"time"

	"github.com/egoist/mygo/ui"

	"flitkin/internal/api"
	"flitkin/internal/diag"
	"flitkin/internal/i18n"
)

type daemonStatus struct {
	version, instance string
	pending           time.Time
	feedback          string
}

type daemonRestarter interface {
	RestartDaemon(context.Context, string) (api.Snapshot, error)
}

func (s *panel) serviceSettings(c *ui.Context) {
	t, d := c.Theme(), &s.daemon
	client, supported := s.d.(daemonRestarter)
	pending := !d.pending.IsZero()
	status, color := "service.running", t.Success
	message, fg := d.feedback, t.Danger
	switch message {
	case "":
		message, fg = "service.restartHint", t.TextMuted
	case "service.restarted":
		fg = t.Success
	}
	blocked := true
	switch {
	case s.disconnected:
		status, color = "status.disconnected", t.Danger
		message = "daemon.reconnecting"
	case !supported || d.instance == "":
		message, fg = "service.restartOld", t.TextMuted
	case s.preparing || s.sending != nil || s.inbox.active != nil || s.offer != nil || len(s.tailPairRequests) > 0 || s.pairing != nil || s.tailPair != nil ||
		s.shareLive() || s.oneShotRecv != nil || s.playbackPending || s.playback != nil && s.playback.Problem == "":
		message, fg = "service.restartWait", t.TextMuted
	default:
		blocked = false
	}
	if pending {
		if delay := d.pending.Add(120 * time.Millisecond).Sub(c.Now()); delay > 0 {
			c.After(delay)
		} else {
			status, color = "service.restarting", t.Accent
		}
	}
	formSection(c, i18n.Text("settings.service"), func() {
		settingsCard(c).Children(func() {
			ui.Row(c).FillWidth().Padding(10, spaceM).AlignItems(ui.Center).Children(func() {
				ui.Text(c, i18n.Text("service.status")).FontSize(bodySize).FontWeight(500)
				ui.Spacer(c)
				statusPill(c, color, i18n.Text(status), "", false)
			})
			subtleDivider(c)
			ui.Row(c).FillWidth().Padding(10, spaceM).AlignItems(ui.Center).Gap(spaceS).Children(func() {
				ui.Text(c, i18n.Text("service.version")).FontSize(bodySize).FontWeight(500)
				ui.Spacer(c)
				version := d.version
				if version == "" {
					version = "—"
				}
				ui.Text(c, version).FontSize(bodySize).TextColor(t.TextMuted).SingleLine().Tooltip(version)
			})
			if s.supportsTailPair() {
				subtleDivider(c)
				s.tailDiscoverRow(c)
			}
		})
		ui.Text(c, i18n.Text("service.background")).FillWidth().FontSize(captionSize).TextColor(t.TextMuted)
		ui.Row(c).FillWidth().PaddingTop(spaceS).Children(func() {
			if secondary.tool(c, refreshIcon, i18n.Text("service.restart"), blocked).
				Disabled(blocked || pending).DimDisabled(false).Clicked() {
				s.restartDaemon(client, c.Now())
			}
		})
		ui.Text(c, i18n.Text(message)).FillWidth().FontSize(captionSize).TextColor(fg)
	})
}

func (s *panel) restartDaemon(client daemonRestarter, now time.Time) {
	d := &s.daemon
	d.pending, d.feedback = now, ""
	instance, gen := d.instance, s.deviceGen.Load()
	s.fileTask(func(update func(func())) {
		state, err := client.RestartDaemon(s.ctx, instance)
		if s.ctx.Err() != nil {
			return
		}
		update(func() {
			// Ignore polls started before the new instance was confirmed.
			s.lastPoll = time.Now()
			d.pending = time.Time{}
			switch {
			case err == nil:
				s.applyPolledSnapshot(state, gen)
				d.feedback = "service.restarted"
			case api.Code(err) == "BUSY":
				d.feedback = "service.restartBusy"
			default:
				diag.Warn(diag.LocalService, err)
				d.feedback = "service.restartFailed"
			}
		})
	})
}

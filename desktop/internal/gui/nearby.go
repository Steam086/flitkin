package gui

import (
	"context"
	"time"

	"flitkin/internal/api"
	"flitkin/internal/diag"
	"flitkin/internal/i18n"
	"github.com/egoist/mygo/ui"
	"github.com/skip2/go-qrcode"
)

type nearbyView struct {
	pin    string
	cancel context.CancelFunc
	qr     *ui.Bitmap
	until  time.Time
	zoomed bool
}

func (s *panel) stopNearby() {
	if s.nearby != nil {
		s.nearby.cancel()
		s.nearby = nil
	}
}

func (s *panel) needsNearby() bool {
	for _, p := range s.list {
		if !p.Manual && p.Policy != "tail" && !s.states[p.Pin].online && !s.states[p.Pin].parked {
			return true
		}
	}
	return false
}

func (s *panel) discoveryLocked() bool {
	return s.preparing || s.sending != nil && !s.waiting
}

func (s *panel) discoveryDimmed() bool {
	return s.discoveryLocked() && !s.fileSendStarting() && !(s.preparing && len(s.list) == 0)
}

var nearbyStarts = [...]time.Duration{500 * time.Millisecond, 20 * time.Second, time.Minute, 100 * time.Second}

type nearbySchedule struct {
	missing string
	network uint64
	start   time.Time
	next    int
}

func (r *nearbySchedule) resetIfChanged(missing string, network uint64, now time.Time) bool {
	if r.missing == missing && r.network == network {
		return false
	}
	*r = nearbySchedule{missing: missing, network: network, start: now}
	return true
}

func (r *nearbySchedule) stop() { r.next = len(nearbyStarts) }

func (r *nearbySchedule) due(now time.Time) bool {
	if now.Sub(r.start) >= 2*time.Minute {
		r.stop()
	}
	if r.missing == "" || r.next >= len(nearbyStarts) || now.Sub(r.start) < nearbyStarts[r.next] {
		return false
	}
	for r.next < len(nearbyStarts) && now.Sub(r.start) >= nearbyStarts[r.next] {
		r.next++
	}
	return true
}

func (s *panel) nearbyBlocked() bool {
	return s.page != pageDevices || s.disconnected || s.pairing != nil || s.offer != nil ||
		s.prompt != nil || s.rename != nil || s.folders != nil || s.browser != nil || s.connections || s.routePhone != nil ||
		s.about || s.appearance.open || s.noticeIntro || s.discoveryLocked()
}

func (s *panel) offerReconnectBluetooth() {
	n := &s.bluetooth
	if n.query == nil || n.authorizing || s.notifications.authorizing || s.nearbyBlocked() ||
		s.welcome != nil || s.tailPair != nil || s.nearby != nil && s.nearby.pin != "" {
		return
	}
	// Recheck foreground eligibility on the next poll before prompting.
	mode := "--authorize"
	if n.status == "" && n.generation == 0 {
		mode = "--status"
	} else if n.status != "pending" {
		return
	}
	for _, p := range s.list {
		st := s.states[p.Pin]
		if !p.Manual && p.Policy != "tail" && !st.sleeping && !st.parked {
			s.refreshPermission(n, mode)
			return
		}
	}
}

func (s *panel) retryAfterBluetoothGrant() {
	if !s.daemonBLE {
		s.bleRetry = nearbySchedule{}
		return
	}
	if s.disconnected || s.pairing != nil || s.nearby != nil {
		return
	}
	// The daemon has one radio slot. Prefer the waiting transfer, then the selected phone.
	var pin string
	for i, p := range s.list {
		st := s.states[p.Pin]
		if p.Manual || p.Policy == "tail" || st.online || st.sleeping || st.parked ||
			!st.offline && !st.recovering || s.reconnectLocked(p.Pin) || s.waiting && !s.sendingTo(p.Pin) {
			continue
		}
		if pin == "" || i == s.selected {
			pin = p.Pin
		}
	}
	if pin != "" {
		s.requestReconnect(pin, nil)
	}
}

func (s *panel) autoNearby() {
	if s.nearby != nil && s.nearby.pin != "" {
		return
	}
	// Only older daemons need the window to advertise reconnect tickets.
	if s.daemonBLE || !hasBeacon || s.win == nil || !s.win.IsFocused() || s.nearbyBlocked() {
		s.bleRetry = nearbySchedule{}
		s.stopNearby()
		return
	}
	var missing string
	for _, p := range s.list {
		if !p.Manual && p.Policy != "tail" && !s.states[p.Pin].online && !s.states[p.Pin].parked {
			missing += p.Pin
		}
	}
	now := time.Now()
	if s.bleRetry.resetIfChanged(missing, s.lanGeneration, now) {
		s.stopNearby()
		s.nearbyHint = ""
		if missing != "" {
			s.watchers.Go(func() {
				defer diag.Catch()
				select {
				case <-s.ctx.Done():
				case <-time.After(nearbyStarts[0]):
					s.win.Update(func() {
						if s.bleRetry.start == now {
							s.autoNearby()
						}
					})
				}
			})
		}
	}
	if s.nearby == nil && s.bleRetry.due(now) {
		s.beginNearby("")
	}
}

func (s *panel) beginNearby(pin string) {
	s.stopNearby()
	ctx, cancel := context.WithCancel(s.ctx)
	view := &nearbyView{pin: pin, cancel: cancel}
	s.nearby = view
	s.nearbyHint = ""
	s.watchers.Go(func() {
		defer diag.Catch()
		var beaconDone chan error
		phone, err := s.d.Rediscover(ctx, pin, func(info api.Nearby) {
			if pin == "" {
				beaconDone = make(chan error, 1)
				go func() {
					defer diag.Catch()
					err := advertise(ctx, info, func() {
						diag.Info(diag.LANBluetooth)
						s.win.Update(func() {
							if s.nearby == view {
								view.until = info.Until
							}
						})
					})
					beaconDone <- err
					if err != nil {
						diag.Warn(diag.LANBluetooth, err)
						cancel()
					}
				}()
				return
			}
			code, err := qrcode.New(info.Code, qrcode.Medium)
			if err != nil {
				cancel()
				return
			}
			image := code.Image(-1)
			s.win.Update(func() {
				if s.nearby == view {
					view.qr = ui.NewBitmap(image).Pixelated()
					view.until = info.Until
				}
			})
		})
		cancel()
		if beaconDone != nil {
			if why := <-beaconDone; why != nil {
				err = why
			}
		}
		if s.ctx.Err() != nil {
			return
		}
		s.win.Update(func() {
			if s.nearby != view {
				return
			}
			s.nearby = nil
			if err == nil {
				s.nearbyHint = i18n.Wire("nearby.verified", phone.Name)
			} else if pin != "" {
				if i := s.deviceIndex(pin); i >= 0 {
					s.deviceProblem(s.list[i], err.Error())
				} else {
					s.listNote = problem(err.Error())
				}
			} else if s.needsNearby() {
				s.nearbyHint = err.Error()
			}
		})
	})
}

func (s *panel) reconnectView(c *ui.Context) {
	view := s.nearby
	seconds := secondsLeft(c, view.until)
	code := qrDisplay{bitmap: view.qr, label: i18n.Text("nearby.reconnectQR"), zoomed: &view.zoomed,
		caption: i18n.Text("nearby.scan", seconds)}
	if seconds == 0 {
		code.bitmap = nil
	}
	code.dialog(c, 300, func(inline func()) {
		ui.Text(c, i18n.Text("device.scan")).Bold().FontSize(dialogSize)
		ui.Text(c, i18n.Text("nearby.scanHint")).MaxWidth(dialogWidth).TextAlign(ui.Center)
		inline()
		if view.qr == nil {
			ui.Text(c, i18n.Text("nearby.generating"))
		} else if seconds == 0 {
			ui.Text(c, i18n.Text("nearby.expired"))
		} else {
			ui.Text(c, i18n.Text("nearby.expires", seconds)).TextColor(c.Theme().TextMuted)
		}
		ui.Row(c).Gap(spaceM).Children(func() {
			if secondary.button(c, i18n.Text("nav.backDevices"), false).Clicked() {
				s.stopNearby()
			}
			if primary.button(c, i18n.Text("qr.refresh"), false).Clicked() {
				s.beginNearby(view.pin)
			}
		})
	})
}

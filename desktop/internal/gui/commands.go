package gui

import (
	"slices"

	"flitkin/internal/diag"
)

type commandKey struct {
	kind, id string
}

func (s *panel) deviceBusy(pin string) bool { return s.commands[commandKey{"device", pin}] }

func (s *panel) command(key commandKey, work func() error, apply func(error)) {
	if s.commands[key] {
		return
	}
	if s.commands == nil {
		s.commands = make(map[commandKey]bool)
	}
	s.commands[key] = true
	s.fileTask(func(update func(func())) {
		err := work()
		if err != nil {
			event := diag.LocalService
			switch key.kind {
			case "device":
				event = diag.Devices
			case "reconnect":
				event = diag.RouteCheck
			case "offer":
				event = diag.Inbox
			case "cancel":
				event = diag.Send
			case "local":
				event = diag.History
			}
			diag.Warn(event, err)
		}
		if s.ctx != nil && s.ctx.Err() != nil {
			return
		}
		update(func() {
			delete(s.commands, key)
			apply(err)
		})
	})
}

func (s *panel) editDevice(pin string, work func() error, apply func(error)) {
	s.deviceGen.Add(1)
	s.command(commandKey{"device", pin}, work, func(err error) {
		s.deviceGen.Add(1)
		apply(err)
	})
}

type deviceField uint8

const (
	deviceFieldClipboardText deviceField = iota
	deviceFieldClipboardImage
	deviceFieldRoute
	deviceFieldDisplay
	deviceFieldSync
)

type deviceWriteKey struct {
	pin   string
	field deviceField
}

type deviceFieldWrite struct {
	apply   func(*device)
	work    func() error
	onError func(error)
	onDone  func()
}

// Apply edits in pass 0 so the second layout pass cannot restore stale values.
type deviceFieldWriter struct {
	confirmed func(*device)
	desired   func(*device)
	running   bool
	hasNext   bool
	next      deviceFieldWrite
}

func (s *panel) applyDevicePatch(pin string, patch func(*device)) {
	if patch == nil {
		return
	}
	if s.routePhone != nil && s.routePhone.Pin == pin {
		patch(s.routePhone)
	}
	if i := s.deviceIndex(pin); i >= 0 {
		patch(&s.list[i])
	}
}

func (s *panel) writeDeviceField(pin string, field deviceField, confirmed func(*device), write deviceFieldWrite) {
	if s.routePhone != nil && s.routePhone.Pin == pin {
		s.routeFailure = ""
	}
	if s.deviceWrites == nil {
		s.deviceWrites = make(map[deviceWriteKey]*deviceFieldWriter)
	}
	key := deviceWriteKey{pin: pin, field: field}
	w := s.deviceWrites[key]
	if w == nil {
		w = &deviceFieldWriter{confirmed: confirmed}
		s.deviceWrites[key] = w
	}
	w.desired = write.apply
	s.applyDevicePatch(pin, write.apply)
	s.deviceGen.Add(1)
	if w.running {
		w.next = write
		w.hasNext = true
		return
	}
	w.running = true
	s.runDeviceFieldWrite(key, w, write)
}

func (s *panel) runDeviceFieldWrite(key deviceWriteKey, w *deviceFieldWriter, current deviceFieldWrite) {
	s.fileTask(func(update func(func())) {
		err := current.work()
		if err != nil {
			diag.Warn(diag.Devices, err)
		}
		if s.ctx != nil && s.ctx.Err() != nil {
			return
		}
		update(func() {
			s.deviceGen.Add(1)
			if s.deviceWrites[key] != w {
				return
			}
			if err == nil {
				w.confirmed = current.apply
				if current.onDone != nil {
					current.onDone()
				}
			} else if !w.hasNext {
				s.applyDevicePatch(key.pin, w.confirmed)
				if current.onError != nil {
					current.onError(err)
				}
			}
			if w.hasNext {
				next := w.next
				w.hasNext = false
				w.next = deviceFieldWrite{}
				s.runDeviceFieldWrite(key, w, next)
				return
			}
			w.running = false
			delete(s.deviceWrites, key)
		})
	})
}

func (s *panel) applyPendingDeviceWrites(target *device) {
	if target == nil || len(s.deviceWrites) == 0 {
		return
	}
	for key, w := range s.deviceWrites {
		if key.pin == target.Pin && w.running && w.desired != nil {
			w.desired(target)
		}
	}
}

func (s *panel) clearDeviceWrites(pin string) {
	for key := range s.deviceWrites {
		if key.pin == pin {
			delete(s.deviceWrites, key)
		}
	}
}

func (s *panel) deviceIndex(pin string) int {
	return slices.IndexFunc(s.list, func(p device) bool { return p.Pin == pin })
}

func (s *panel) cancelJob(id string) {
	s.command(commandKey{"cancel", id}, func() error { return s.d.Cancel(id) }, func(err error) {
		if err != nil && s.finished != id && s.sending != nil {
			s.deviceProblem(s.sendTarget, err.Error())
		}
	})
}

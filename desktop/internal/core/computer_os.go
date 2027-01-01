package core

import (
	"context"
	"runtime"

	"flitkin/internal/diag"
)

func localOSCode() byte {
	switch runtime.GOOS {
	case "darwin":
		return 1
	case "windows":
		return 2
	case "linux":
		return 3
	default:
		return 0
	}
}

func computerOS(code byte) string {
	switch code {
	case 1:
		return "macos"
	case 2:
		return "windows"
	case 3:
		return "linux"
	default:
		return ""
	}
}

func (e *Engine) rememberComputerOS(lifetime context.Context, pin, name string) {
	if name == "" {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	ctrl := e.phones[pin]
	if ctrl == nil || !ctrl.phone.isComputer() || ctrl.ctx != lifetime || lifetime.Err() != nil || ctrl.phone.expired() {
		return
	}
	diag.ReportPeerOS(pin, name)
	if ctrl.phone.OS == name {
		return
	}
	e.d.pairs.Lock()
	defer e.d.pairs.Unlock()
	p, err := e.d.readPair(pin)
	if err != nil || !p.isComputer() || p.expired() || p.Expires != ctrl.phone.Expires || p.Discovery != ctrl.phone.Discovery {
		return
	}
	// Only metadata changed. A temporary peer's pending receipts must survive.
	p.OS = name
	if e.d.writePair(p) == nil {
		ctrl.phone.OS = name
	}
}

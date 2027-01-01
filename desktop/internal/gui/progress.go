package gui

import (
	"math/bits"
	"time"

	fileops "flitkin/internal/files"
	"flitkin/internal/i18n"
)

func scaledBytes(value, scale, divisor int64) int64 {
	hi, lo := bits.Mul64(uint64(value), uint64(scale))
	quotient, _ := bits.Div64(hi, lo, uint64(divisor))
	return int64(quotient)
}

type speedMeter struct {
	sampled          time.Time
	lastBytes, speed int64
	ready            bool
}

func (m *speedMeter) sample(now time.Time, bytes int64) {
	elapsed := now.Sub(m.sampled)
	if elapsed < time.Second {
		return
	}
	m.speed = int64(float64(bytes-m.lastBytes) / elapsed.Seconds())
	m.sampled, m.lastBytes, m.ready = now, bytes, true
}

type sendProgress struct {
	download    bool
	index       int
	count       int
	pending     bool
	sent, total int64
	meter       speedMeter
}

func (p sendProgress) detail(r *transfer) string {
	label := i18n.Text("format.currentItem", p.index+1, p.count, r.Name)
	if r.Route != "" {
		label += " · " + i18n.Display(r.Route)
		if p.pending {
			label = i18n.Text("service.waiting", label)
		}
	}
	return label
}

func (p sendProgress) stopLabel() string {
	if p.download {
		return i18n.Text("progress.stopDownload")
	}
	return i18n.Text("progress.stopSend")
}

func (p sendProgress) peerLabel(name string) string {
	if p.download {
		return i18n.Text("transfer.downloadingFrom", name)
	}
	return i18n.Text("transfer.to", name)
}

func (p sendProgress) fraction() float64 {
	if p.meter.sampled.IsZero() {
		return 0
	}
	if p.total == 0 {
		return 1
	}
	return float64(p.sent) / float64(p.total)
}

func (p sendProgress) label() string {
	if p.meter.sampled.IsZero() {
		return i18n.Text("progress.preparing")
	}
	if p.sent == p.total {
		if p.download {
			return i18n.Text("inbox.verifying")
		}
		return i18n.Text("progress.waiting")
	}
	if p.total <= 0 {
		return i18n.Text("progress.preparing")
	}
	label := i18n.Text("format.percentage", scaledBytes(max(0, min(p.sent, p.total)), 100, p.total))
	if p.meter.ready {
		label = i18n.Text("format.transferRate", label, fileops.FileSize(p.meter.speed))
	}
	return label
}

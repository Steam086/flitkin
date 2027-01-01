package gui

import (
	"strings"

	"github.com/egoist/mygo/ui"

	"flitkin/internal/api"
	"flitkin/internal/i18n"
)

type tailQR struct {
	qr        *ui.Bitmap
	qrPayload string
	zoomed    bool
}

func tailQRAddress(pin string, ips []string) (ip, payload string) {
	for _, addr := range ips {
		if text := api.TailPairQR(pin, addr); text != "" {
			ip, payload = addr, text
			if !strings.Contains(addr, ":") {
				break
			}
		}
	}
	return ip, payload
}

func (q *tailQR) button(c *ui.Context, payload string) bool {
	if !secondary.tool(c, qrIcon, i18n.Text("guiTail.androidQR"), false).Height(compactHeight).Clicked() {
		return false
	}
	qr, err := desktopQR(payload, pairQRVersion)
	if err == nil {
		q.qr, q.qrPayload = ui.NewBitmap(qr.Image(-1)).Pixelated(), payload
	}
	return true
}

func (s *panel) phoneRouteQR(c *ui.Context) {
	ip, payload := tailQRAddress(s.localPin, s.tailIPs)
	v := &s.computerAddress
	if payload != v.qrPayload {
		v.tailQR = tailQR{}
	}
	if payload == "" {
		return
	}
	if v.tailQR.button(c, payload) {
		if v.qr == nil {
			s.routeFailure = i18n.Wire("qr.failed")
			return
		}
		v.zoomed = true
	}
	if v.zoomed {
		code := qrDisplay{bitmap: v.qr, label: i18n.Text("guiTail.androidQR"), zoomed: &v.zoomed, caption: ip}
		code.zoomDialog(c)
	}
}

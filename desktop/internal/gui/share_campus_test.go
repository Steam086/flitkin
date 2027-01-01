package gui

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"flitkin/internal/i18n"
)

func TestShareCampusFilterOnlyAppliesToWeb(t *testing.T) {
	s := newPanel(t.Context(), &fakeOneShotService{fakeService: testBackend(t)})
	s.page, s.prefs.ReducedMotion = pageShare, true
	v := ui.NewTester(s.view, 420, 560)
	nets := qrTestAddresses()
	must(t, v.Click(i18n.Text("oneshot.web")))
	must(t, v.Click(i18n.Text("share.campus")))
	checkCampus := func() {
		t.Helper()
		s.setShareAddresses(nets)
		if !s.campus || len(s.addresses) != 1 || s.addresses[0] != nets[1] {
			t.Fatalf("web campus mode lost its IPv6-only selection: %v", s.addresses)
		}
	}
	checkCampus()
	must(t, v.Click(i18n.Text("oneshot.encrypted")))
	s.setShareAddresses(nets[:1])
	if len(s.addresses) != 1 || s.addresses[0] != nets[0] {
		t.Fatalf("hidden campus preference blocked IPv4-only direct share: %v", s.addresses)
	}
	s.setShareAddresses(nets)
	if len(s.addresses) != 2 || s.addresses[0] != nets[0] || s.addresses[1] != nets[1] {
		t.Fatalf("direct share lost original address order: %v", s.addresses)
	}
	must(t, v.Click(i18n.Text("oneshot.web")))
	checkCampus()
}

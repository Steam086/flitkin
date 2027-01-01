package notices

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPreferencesAtDelivery(t *testing.T) {
	dir := t.TempDir()
	if Load(dir) != (Preferences{}) {
		t.Fatal("missing preferences changed defaults")
	}
	for _, tc := range []struct {
		data string
		want Preferences
	}{
		{`{"welcomeDone":true}`, Preferences{}},
		{`{"linuxNotifications":true,"muteArrivals":true}`, Preferences{LinuxNotifications: true, MuteArrivals: true}},
		{`{"muteArrivals":true}`, Preferences{MuteArrivals: true}},
		{`{"muteOffers":true}`, Preferences{MuteOffers: true}},
		{`{"muteOffers":`, Preferences{MuteArrivals: true, MuteOffers: true}},
		{`null`, Preferences{MuteArrivals: true, MuteOffers: true}},
	} {
		if err := os.WriteFile(filepath.Join(dir, "ui-prefs.json"), []byte(tc.data), 0600); err != nil {
			t.Fatal(err)
		}
		if got := Load(dir); got != tc.want {
			t.Fatal(got)
		}
	}
}

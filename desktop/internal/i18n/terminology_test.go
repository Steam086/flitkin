package i18n

import (
	"encoding/xml"
	"os"
	"path/filepath"
	"testing"
)

func TestSharedTerminology(t *testing.T) {
	base := filepath.Join("..", "..", "..", "android")
	read := func(folder string) map[string]string {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(base, "src", "main", "res", folder, "strings.xml"))
		if err != nil {
			t.Fatal(err)
		}
		var doc struct {
			Strings []struct {
				Name string `xml:"name,attr"`
				Text string `xml:",chardata"`
			} `xml:"string"`
		}
		if err := xml.Unmarshal(data, &doc); err != nil {
			t.Fatal(err)
		}
		values := make(map[string]string, len(doc.Strings))
		for _, s := range doc.Strings {
			values[s.Name] = s.Text
		}
		return values
	}
	androidEn, androidZh := read("values"), read("values-zh-rCN")
	shared := map[string]string{
		"access.add":                  "allow_add",
		"access.drop":                 "drop_only",
		"access.read":                 "read_only",
		"action.cancel":               "cancel",
		"action.receive":              "receive",
		"action.retry":                "retry",
		"activity.clear":              "clear_history",
		"activity.empty":              "no_access_history",
		"cli.inboxPath":               "destination_folder",
		"cli.send":                    "send",
		"device.add":                  "add_device",
		"device.connection":           "connection",
		"device.removed":              "unpaired",
		"diagnostics.heading":         "connection_diagnostics",
		"diagnostics.inboundVerified": "verified_inbound",
		"folder.activity":             "access_history",
		"folder.local":                "local_shares",
		"folder.permissions":          "local_access",
		"folder.title":                "shared_folders",
		"grant.allowTail":             "allow_tail_access",
		"grant.confirm":               "confirm_share",
		"grant.forever":               "permanent",
		"grant.pause":                 "freeze_share",
		"grant.resume":                "unfreeze_share",
		"grant.tail":                  "allow_tail",
		"grant.tenMinutes":            "minutes_ten",
		"history.noReceived":          "no_received",
		"history.noSent":              "no_sent",
		"history.title":               "transfer_history",
		"history.viewDevices":         "show_all_devices",
		"inbox.dismiss":               "close_incoming",
		"language.system":             "language_system",
		"language.title":              "language",
		"nav.devices":                 "devices",
		"nav.folders":                 "shared",
		"nearby.title":                "nearby_devices",
		"nearby.short":                "nearby_short",
		"offer.title":                 "receive_request",
		"pair.action":                 "pair",
		"pair.compare":                "compare_code",
		"pair.sixDigits":              "pairing_code",
		"picker.files":                "select_files",
		"device.color":                "device_color",
		"color.slate":                 "palette_slate",
		"color.amber":                 "palette_amber",
		"color.teal":                  "palette_teal",
		"color.plum":                  "palette_plum",
		"color.clay":                  "palette_clay",
		"color.indigo":                "palette_indigo",
		"color.rose":                  "palette_rose",
		"color.graphite":              "palette_graphite",
		"device.rename":               "rename",
		"rename.title":                "edit_device_name",
		"rename.icon":                 "device_icon",
		"rename.default":              "device_icon_default",
		"rename.laptop":               "device_icon_laptop",
		"rename.workstation":          "device_icon_workstation",
		"rename.linux":                "device_icon_linux",
		"rename.mac":                  "device_icon_mac",
		"rename.android":              "device_icon_android",
		"rename.windows":              "device_icon_windows",
		"rename.server":               "device_icon_server",
		"rename.miniPC":               "device_icon_mini_pc",
		"rename.name":                 "device_name",
		"route.duplex":                "duplex",
		"route.lan":                   "lan",
		"route.pending":               "pending_sync",
		"search.best":                 "top_results",
		"search.checking":             "rechecking_access",
		"settings.title":              "settings",
		"share.regenerate":            "regenerate",
		"transfer.declined":           "recipient_declined",
		"trust.guest":                 "temporary_device",
		"trust.trusted":               "trusted_device",
	}
	for desktop, android := range shared {
		if en[desktop] == "" || en[desktop] != androidEn[android] {
			t.Errorf("en: %s %q differs from Android %s %q", desktop, en[desktop], android, androidEn[android])
		}
		if zhCN[desktop] == "" || zhCN[desktop] != androidZh[android] {
			t.Errorf("zh-CN: %s %q differs from Android %s %q", desktop, zhCN[desktop], android, androidZh[android])
		}
	}
	t.Logf("%d equivalent controls matched in both languages", len(shared))
}

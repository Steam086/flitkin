package cli

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"flitkin/internal/api"
	"flitkin/internal/i18n"
)

func TestDeviceListJSON(t *testing.T) {
	s := tailAutoFixture(t)
	s.state.Capabilities = append(s.state.Capabilities, api.ComputerLAN, "aliases")
	s.state.Devices = []api.Device{
		{Name: "Mac", Pin: "abc", Icon: api.IconMac, Policy: "auto", ClipNotice: "private"},
		{Name: "Android", Pin: "def", Icon: api.IconAndroid, Manual: true, Expires: 1900000000000},
	}
	s.state.Aliases = map[string]string{"work": "abc", "desk": "abc", "forgotten": "removed"}
	s.state.States = map[string]api.Presence{
		"abc": {Online: true, Standby: true, LANPeer: "192.0.2.1", TailPeer: "100.64.0.1", Receiving: i18n.Wire("route.lan"), LastTest: &api.Diagnostic{PhoneNode: "private"}},
		"def": {Offline: true, LANPeer: "192.0.2.2", LANIssue: "retry"},
	}
	check := func(args ...string) string {
		t.Helper()
		code, out, log := runTailCLI(t, s, append([]string{"devices"}, args...), "", true)
		if code != 0 || log != "" {
			t.Fatal(code, out, log)
		}
		return out
	}
	out := check("--json")
	var got, want any
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(`{"schema_version":1,"devices":[
		{"name":"Mac","pin":"abc","aliases":["desk","work"],"icon":"mac","os":"android","device_type":"mobile",
		 "online":true,"connection_state":"standby","policy":"auto","active_routes":["lan","tailscale"],"trust":"trusted","expires":0,
		 "activity":{"sending":false,"receiving":true},"presence":{"standby":true,"sleeping":false,"parked":false}},
		{"name":"Android","pin":"def","aliases":[],"icon":"android","os":"unknown","device_type":"computer",
		 "online":false,"connection_state":"offline","policy":"lan","active_routes":[],"trust":"temporary","expires":1900000000000,
		 "activity":{"sending":false,"receiving":false},"presence":{"standby":false,"sleeping":false,"parked":false,"lan_issue":"retry"}}
	]}`), &want); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatal(out)
	}
	if filtered := check("--online", "--json"); strings.Contains(filtered, `"pin":"def"`) || !strings.Contains(filtered, `"pin":"abc"`) {
		t.Fatal(filtered)
	}
	if human := check(); !strings.Contains(human, `"Mac" ["desk" "work"]  abc  Android`) || !strings.Contains(human, `"Android"  def  Computer`) {
		t.Fatal(human)
	}
}

func TestDeviceConnectionState(t *testing.T) {
	s := tailAutoFixture(t)
	d := &s.state.Devices[0]
	d.Manual = false
	for _, tc := range []struct {
		state api.Presence
		want  string
	}{
		{api.Presence{Online: true, Sleeping: true, Standby: true}, "sleeping"},
		{api.Presence{Offline: true, Sleeping: true, Parked: true}, "sleeping"},
		{api.Presence{Offline: true, Parked: true}, "parked"},
		{api.Presence{Online: true, HintSent: true}, "online"},
		{api.Presence{HintSent: true}, "on_demand"},
		{api.Presence{Offline: true, LastTest: &api.Diagnostic{}}, "on_demand"},
		{api.Presence{Offline: true, HintSent: true, TailIssue: "problem"}, "offline"},
		{api.Presence{Text: "Online"}, "unknown"},
	} {
		s.state.States[d.Pin] = tc.state
		code, out, _ := runTailCLI(t, s, []string{"devices", "--json"}, "", false)
		if code != 0 || !strings.Contains(out, `"connection_state":"`+tc.want+`"`) {
			t.Errorf("want %s, got %s", tc.want, out)
		}
	}
	_, out, _ := runTailCLI(t, legacy{}, []string{"devices", "--json"}, "", false)
	if !strings.Contains(out, `"device_type":"unknown"`) || !strings.Contains(out, `"os":"unknown"`) {
		t.Fatal(out)
	}
}

func TestDeviceSchemaValidation(t *testing.T) {
	for _, args := range []string{"devices --json --schema-version 1", "devices --json --schema-version 2", "status --json --schema-version 2"} {
		if code, out, _ := runTailCLI(t, legacy{}, strings.Fields(args), "", false); code != 2 {
			t.Fatal(args, code, out)
		}
	}
}

func TestComputerOSDisplay(t *testing.T) {
	s := tailAutoFixture(t)
	d := &s.state.Devices[0]
	d.Icon = api.IconAndroid
	for os, label := range map[string]string{"macos": "macOS", "windows": "Windows", "linux": "Linux", "android": "Computer", "other": "Computer"} {
		d.OS = os
		want := os
		if label == "Computer" {
			want = "unknown"
		}
		_, out, _ := runTailCLI(t, s, []string{"devices", "--json"}, "", false)
		_, text, _ := runTailCLI(t, s, []string{"devices"}, "", true)
		if !strings.Contains(out, `"os":"`+want+`"`) || !strings.Contains(text, d.Pin+"  "+label+"  ") {
			t.Fatal(out, text)
		}
	}
}

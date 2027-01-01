package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"flitkin/internal/api"
	"flitkin/internal/i18n"
)

func TestMain(m *testing.M) {
	i18n.SetLanguage(i18n.Chinese)
	os.Exit(m.Run())
}

func TestHumanAndMachineOutput(t *testing.T) {
	old := i18n.Language()
	t.Cleanup(func() { i18n.SetLanguage(old) })
	i18n.SetLanguage(i18n.English)
	if !MachineOutput([]string{"devices", "--json"}) || MachineOutput([]string{"send", "device", "--", "--json"}) {
		t.Fatal("literal file name confused with --json")
	}
	var out, log bytes.Buffer
	if Run(t.Context(), []string{"--help"}, nil, &out, &log, false) != 0 || !strings.Contains(out.String(), "Use @favoriteID") {
		t.Fatal("English help not selected")
	}
	out.Reset()
	if Run(t.Context(), []string{"--name"}, nil, &out, &log, false) != 2 || !strings.Contains(log.String(), "Invalid arguments.") {
		t.Fatal("English diagnostics not selected")
	}
	out.Reset()
	log.Reset()
	if Run(t.Context(), []string{"--json", "--name"}, nil, &out, &log, false) != 2 || !json.Valid(out.Bytes()) || !strings.Contains(out.String(), "INVALID_ARGUMENT") || !strings.Contains(out.String(), `"schema_version":1`) || log.Len() != 0 {
		t.Fatal("JSON schema or exit code changed")
	}
	data := result{
		"devices":   []result{{"name": "局域网\n%s", "online": true, "pin": "A"}},
		"history":   []api.Transfer{displayTransfer(api.Transfer{Name: "status.online", Peer: "设备", Status: api.Confirmed, Direction: api.Sent, Route: i18n.Wire("route.lan")})},
		"sample":    displayDiagnostic(api.Diagnostic{Origin: i18n.Wire("diagnostics.auto"), Path: "direct"}),
		"lan_event": &api.LANEvent{Method: "notice", Endpoint: "192.0.2.1:12345"},
		"name":      "running", "status": "running",
	}
	before, _ := json.Marshal(data)
	out.Reset()
	printResult(&out, data)
	for _, want := range []string{`"局域网\n%s"`, "Devices (1)", "Online", "Transfer history (1)", "Confirmed", "LAN", `"status.online"`, `"设备"`, `Name: "running"`, "Running", `"Automatic"`, `"Direct"`, `"Device announcement"`} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("human output missing %q in:\n%s", want, out.String())
		}
	}
	after, _ := json.Marshal(data)
	if !bytes.Equal(before, after) {
		t.Fatal("human display mutated JSON data")
	}
	i18n.SetLanguage(i18n.Chinese)
	out.Reset()
	printResult(&out, data)
	for _, want := range []string{`"直连"`, `"主动通知"`} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("Chinese human output missing %q in:\n%s", want, out.String())
		}
	}
}

func TestLanguageFlag(t *testing.T) {
	old := i18n.Language()
	t.Cleanup(func() { i18n.SetLanguage(old) })
	i18n.SetLanguage(i18n.Chinese)

	if loc, set, err := LanguageOverride([]string{"send", "device", "--", "--lang", "en"}); set || err != nil || loc != "" {
		t.Fatalf("literal arg after -- treated as --lang: (%q, %v, %v)", loc, set, err)
	}
	if loc, set, err := LanguageOverride([]string{"--lang", "en", "--language", "zh-CN"}); err == nil || set || loc != "" {
		t.Fatalf("duplicate language flags accepted: (%q, %v, %v)", loc, set, err)
	}

	var out, log bytes.Buffer
	if Run(t.Context(), []string{"--lang", "en"}, nil, &out, &log, false) != 0 || !strings.Contains(out.String(), "Use @favoriteID") {
		t.Fatalf("--lang en did not render English help: %s", out.String())
	}
	if i18n.Language() != i18n.Chinese {
		t.Fatal("Run leaked language change")
	}

	out.Reset()
	log.Reset()
	if Run(t.Context(), []string{"--language=en", "--name"}, nil, &out, &log, false) != 2 || !strings.Contains(log.String(), "Invalid arguments.") {
		t.Fatalf("--language=en did not render English usage error: %s", log.String())
	}

	out.Reset()
	log.Reset()
	if Run(t.Context(), []string{"--lang", "fr", "--help"}, nil, &out, &log, false) != 2 || !strings.Contains(log.String(), "INVALID_ARGUMENT") || !strings.Contains(log.String(), "en") || !strings.Contains(log.String(), "zh-CN") {
		t.Fatalf("invalid --lang did not fail cleanly: %s", log.String())
	}

	i18n.SetLanguage(i18n.English)
	out.Reset()
	log.Reset()
	if Run(t.Context(), []string{"--lang=zh-CN", "pair", "--help"}, nil, &out, &log, false) != 0 || !strings.Contains(out.String(), "让附近的设备发现本机") {
		t.Fatalf("--lang=zh-CN did not render Chinese pair help: %s", out.String())
	}

	out.Reset()
	log.Reset()
	if Run(t.Context(), []string{"--json", "--lang", "en", "--name"}, nil, &out, &log, false) != 2 || !json.Valid(out.Bytes()) || !strings.Contains(out.String(), "Invalid arguments.") {
		t.Fatalf("--json --lang en did not localize JSON error message: %s", out.String())
	}
}

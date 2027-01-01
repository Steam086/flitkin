package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"flitkin/internal/api"
	"flitkin/internal/i18n"
	"github.com/skip2/go-qrcode"
)

type tailCLIStub struct {
	api.Service
	state        api.Snapshot
	discoverable bool
	requests     []api.TailPairRequest
	discovery    api.TailscaleDiscovery
	newBinding   string
	joinedTarget string
	phone        bool
	testedPin    string
	testErr      error
	retriedPin   string
	decidedID    string
	decidedCode  string
	decidedAllow bool
}

func (f *tailCLIStub) Snapshot() (api.Snapshot, error) {
	s := f.state
	s.Capabilities = append(append([]string(nil), s.Capabilities...), api.TailPair)
	s.TailDiscoverable = f.discoverable
	s.TailPairRequests = f.requests
	return s, nil
}

func (f *tailCLIStub) TailscaleDiscover(context.Context) (api.TailscaleDiscovery, error) {
	return f.discovery, nil
}

func (f *tailCLIStub) TailscaleListen(ctx context.Context, show func(api.TailscaleDiscovery), confirm func(context.Context, api.TailPairRequest) bool) (api.Device, error) {
	d := f.discovery
	d.DiscoverableUntil = time.Now().Add(5 * time.Minute)
	show(d)
	show(d)
	if f.newBinding != "" {
		d.SelfIPs = []string{f.newBinding}
		show(d)
	}
	req := api.TailPairRequest{
		ID: "r1", Name: "MacBook-Pro", PeerNode: "macbook-pro", PeerIP: "100.64.0.10",
		PinPrefix: "abcd1234", Code: "382196", SameUser: true, Until: time.Now().Add(2 * time.Minute),
	}
	if !confirm(ctx, req) {
		return api.Device{}, api.Fail("APPROVAL_REQUIRED", "declined")
	}
	return api.Device{Pin: strings.Repeat("a", 64), Name: "MacBook-Pro", Policy: "auto", Manual: !f.phone, Inviter: true}, nil
}

func (f *tailCLIStub) TailscaleJoin(ctx context.Context, target string, confirm func(context.Context, api.TailPairRequest) bool) (api.Device, error) {
	f.joinedTarget = target
	req := api.TailPairRequest{
		ID: "r2", Name: "Ubuntu-Server", PeerNode: "ubuntu-server", PeerIP: "100.64.0.20",
		PinPrefix: "ef012345", Code: "382196", SameUser: true, Until: time.Now().Add(2 * time.Minute),
	}
	if !confirm(ctx, req) {
		return api.Device{}, api.Fail("APPROVAL_REQUIRED", "declined")
	}
	return api.Device{Pin: strings.Repeat("b", 64), Name: "Ubuntu-Server", Policy: "auto", Manual: true}, nil
}

func (f *tailCLIStub) Diagnose(_ context.Context, pin string, tail bool) (api.Diagnostic, error) {
	if tail {
		f.testedPin = pin
	}
	return api.Diagnostic{At: time.Now(), Micros: 1200, Path: "direct", TailWarning: i18n.Wire("tail.keySoon")}, f.testErr
}

func (f *tailCLIStub) Reconnect(pin string) error {
	f.retriedPin = pin
	return nil
}

func (f *tailCLIStub) SetTailscaleDiscoverable(enabled bool) error {
	f.discoverable = enabled
	return nil
}

func (f *tailCLIStub) DecideTailPair(id, code string, allow bool) error {
	f.decidedID, f.decidedCode, f.decidedAllow = id, code, allow
	return nil
}

func runTailCLI(t *testing.T, svc api.Service, args []string, stdin string, tty bool) (int, string, string) {
	t.Helper()
	var out, log bytes.Buffer
	c := &command{ctx: t.Context(), in: strings.NewReader(stdin), log: &log, tty: tty, flags: map[string]string{}, out: result{"schema_version": 1}, Service: svc}
	if err := c.parse(args); err != nil {
		return 2, "", err.Error()
	}
	machine := MachineOutput(args)
	c.tty = tty && !machine && !c.has("non-interactive")
	err := c.run()
	code := 0
	if err != nil {
		code = 1
		if api.Code(err) == "INVALID_ARGUMENT" {
			code = 2
		}
		c.out["error"] = &api.Failure{Code: api.Code(err), Message: err.Error()}
	}
	if machine {
		_ = json.NewEncoder(&out).Encode(c.out)
	} else if err == nil {
		delete(c.out, "schema_version")
		delete(c.out, "error")
		printResult(&out, c.out)
	}
	return code, out.String(), log.String()
}

func TestTailscaleCLICommands(t *testing.T) {
	svc := &tailCLIStub{
		state: api.Snapshot{IPCVersion: 1, Capabilities: []string{"pair"}},
		discovery: api.TailscaleDiscovery{
			State: "running", CLIAvailable: true, Connected: true, SelfName: "Ubuntu-Server", SelfIPs: []string{"100.64.0.20"},
			Peers: []api.TailPeer{{Name: "Ubuntu-Server", OS: "Linux", IP: "100.64.0.20", Discoverable: true, SameUser: true}},
		},
		requests: []api.TailPairRequest{{
			ID: "req-42", Name: "MacBook-Pro", PeerNode: "macbook-pro", PeerIP: "100.64.0.10",
			PinPrefix: "11223344", Code: "382196", SameUser: true, Until: time.Now().Add(time.Minute),
		}},
	}

	// 1. pair pending --json works non-interactively
	code, out, _ := runTailCLI(t, svc, []string{"pair", "pending", "--json"}, "", false)
	if code != 0 || !strings.Contains(out, "req-42") || strings.Contains(out, "382196") || strings.Contains(out, `"code"`) {
		t.Fatalf("pair pending --json failed: code=%d out=%s", code, out)
	}
	for _, tc := range []struct {
		tty, interactive bool
		args             string
	}{
		{true, true, "pair pending"}, {false, false, "pair pending"}, {true, false, "pair pending --non-interactive"},
	} {
		code, out, log := runTailCLI(t, svc, strings.Fields(tc.args), "", tc.tty)
		if code != 0 || strings.Contains(out+log, "382 196") != tc.interactive || strings.Contains(out, "<nil>") {
			t.Fatal(tc, code, out, log)
		}
	}

	// 2. pair accept requires TTY and exact 6-digit confirmation code
	code, _, _ = runTailCLI(t, svc, []string{"pair", "accept", "req-42"}, "382196\n", false)
	if code == 0 {
		t.Fatal("pair accept succeeded without TTY")
	}
	code, _, _ = runTailCLI(t, svc, []string{"pair", "accept", "req-42"}, "999999\n", true)
	if code == 0 {
		t.Fatal("pair accept succeeded with wrong code")
	}
	code, _, _ = runTailCLI(t, svc, []string{"pair", "accept", "req-42"}, "382 196\n", true)
	if code != 0 || svc.decidedID != "req-42" || svc.decidedCode != "382196" || !svc.decidedAllow {
		t.Fatalf("pair accept failed: code=%d id=%q code=%q allow=%v", code, svc.decidedID, svc.decidedCode, svc.decidedAllow)
	}

	// 3. pair reject works without TTY
	code, _, _ = runTailCLI(t, svc, []string{"pair", "reject", "req-42"}, "", false)
	if code != 0 || svc.decidedAllow {
		t.Fatalf("pair reject failed: code=%d allow=%v", code, svc.decidedAllow)
	}

	// 4. pair discoverable read-only + toggle
	code, out, _ = runTailCLI(t, svc, []string{"pair", "discoverable", "--json"}, "", false)
	if code != 0 || !strings.Contains(out, `"discoverable":false`) {
		t.Fatalf("pair discoverable read failed: code=%d out=%s", code, out)
	}
	code, _, _ = runTailCLI(t, svc, []string{"pair", "discoverable", "on"}, "yes\n", true)
	if code != 0 || !svc.discoverable {
		t.Fatalf("pair discoverable on failed: code=%d discoverable=%v", code, svc.discoverable)
	}

	checkJSON(t, svc, "pair discoverable off --yes", 0, `"discoverable":false`)
	if svc.discoverable {
		t.Fatal("discovery still enabled")
	}

	// 5. pair --tailscale (temporary discoverable host)
	code, out, _ = runTailCLI(t, svc, []string{"pair", "--tailscale"}, "382196\n", true)
	if code != 0 || !strings.Contains(out, "MacBook-Pro") {
		t.Fatalf("pair --tailscale failed: code=%d out=%s", code, out)
	}

	// 6. pair join --tailscale (discovery selection & explicit target)
	code, out, _ = runTailCLI(t, svc, []string{"pair", "join", "--tailscale"}, "1\n382196\n", true)
	if code != 0 || svc.joinedTarget != "100.64.0.20" || !strings.Contains(out, "Ubuntu-Server") {
		t.Fatalf("pair join --tailscale selection failed: code=%d target=%q out=%s", code, svc.joinedTarget, out)
	}
	code, _, _ = runTailCLI(t, svc, []string{"pair", "join", "--tailscale", "ubuntu-server"}, "382196\n", true)
	if code != 0 || svc.joinedTarget != "ubuntu-server" {
		t.Fatalf("pair join --tailscale explicit target failed: code=%d target=%q", code, svc.joinedTarget)
	}
}

func tailAutoFixture(t *testing.T) *tailCLIStub {
	t.Helper()
	old := i18n.Language()
	t.Cleanup(func() { i18n.SetLanguage(old) })
	i18n.SetLanguage(i18n.English)
	return &tailCLIStub{
		state: api.Snapshot{
			IPCVersion: 1, Capabilities: []string{"pair", api.TailAuto}, TailAvailable: true,
			LocalPin: strings.Repeat("c", 64), TailIPs: []string{"100.64.0.99"},
			Devices: []api.Device{{Name: "Work station", Pin: "def01234", Manual: true, Policy: "auto"}},
			States:  map[string]api.Presence{"def01234": {Online: true, LANPeer: "192.0.2.4", Text: i18n.Wire("status.onlineLan"), TailIssue: i18n.Wire("tail.verify")}},
		},
		discovery: api.TailscaleDiscovery{Connected: true, CLIAvailable: true, SelfIPs: []string{"100.64.0.20"}},
	}
}

func TestTailPairQRAndVerification(t *testing.T) {
	s := tailAutoFixture(t)
	args := strings.Fields("pair --tailscale --qr")
	qr, err := qrcode.New(api.TailPairQR(s.state.LocalPin, s.discovery.SelfIPs[0]), qrcode.Medium)
	if err != nil {
		t.Fatal(err)
	}
	code, out, log := runTailCLI(t, s, args, "382 196\n", true)
	if code != 0 || strings.Count(log, qr.ToSmallString(false)) != 1 || strings.Contains(out, "█") || strings.Contains(log+out, s.state.LocalPin) {
		t.Fatalf("expected a single private QR for the listening IP, code=%d", code)
	}
	for _, want := range []string{"Android", "flitkin pair join --tailscale 100.64.0.20", "5 minutes", "2 minutes", "both devices", "382 196", i18n.Text("tail.dataFailed")} {
		if !strings.Contains(log, want) {
			t.Errorf("missing %q", want)
		}
	}
	if code, out, log := runTailCLI(t, s, args, "382195\n", true); code == 0 || out != "" || strings.Contains(log, i18n.Text("tail.dataVerified")) {
		t.Fatal("QR bypassed comparison")
	}
	for _, flag := range []string{"--json", "--non-interactive"} {
		code, out, log := runTailCLI(t, s, append(args, flag), "382196\n", true)
		if code != 1 || log != "" || flag == "--json" && !strings.Contains(out, "APPROVAL_REQUIRED") {
			t.Fatalf("unsafe %s output: %d %s", flag, code, out)
		}
	}
	s.newBinding = "fd7a:115c:a1e0::9"
	updated, err := qrcode.New(api.TailPairQR(s.state.LocalPin, s.newBinding), qrcode.Medium)
	if err != nil {
		t.Fatal(err)
	}
	if code, _, log := runTailCLI(t, s, args, "382196\n", true); code != 0 || !strings.Contains(log, updated.ToSmallString(false)) {
		t.Fatal("QR did not follow listener change")
	}
	s.phone = true
	if code, _, log := runTailCLI(t, s, args[:2], "382196\n", true); code != 0 || strings.Contains(log, "█") || !strings.Contains(log, i18n.Text("tail.phoneDemand")) {
		t.Fatal("phone should show on-demand testing without an unsolicited QR", code, log)
	}
	s.state.Capabilities = []string{"pair"}
	if code, out, log := runTailCLI(t, s, append(args, "--json"), "", false); code != 1 || !strings.Contains(out, "UNSUPPORTED_CAPABILITY") || log != "" {
		t.Fatal("old daemon offered a QR", code, out, log)
	}
}

func TestTailKnownPeersAndDataTest(t *testing.T) {
	s := tailAutoFixture(t)
	s.discovery.KnownPeers = []api.TailPeer{{PairedPin: "def01234", Name: "desk", IP: "100.64.0.12", Paired: true}}
	args := strings.Fields("pair join --tailscale")
	_, _, log := runTailCLI(t, s, args, "100.64.0.12\n382196\n", true)
	if s.joinedTarget != "" || !strings.Contains(log, "Work station") || !strings.Contains(log, "flitkin reconnect def01234") {
		t.Fatal("known peer should use existing pairing", s.joinedTarget, log)
	}
	s.state.Devices[0].Policy = ""
	s.discovery.Peers = []api.TailPeer{{Name: "new", IP: "100.64.0.30"}}
	if code, _, _ := runTailCLI(t, s, args, "100.64.0.12\n382196\n", true); code == 0 || s.joinedTarget != "" {
		t.Fatal("known peer was still selectable by IP")
	}
	if code, _, _ := runTailCLI(t, s, args, "desk\n382196\n", true); code != 0 || s.joinedTarget != "desk" {
		t.Fatal("a display name is not an identity; do not block another manual target")
	}
	code, _, log := runTailCLI(t, s, args, "1\n382196\n", true)
	if code != 0 || !strings.Contains(log, "flitkin route def01234 auto") || s.joinedTarget != "100.64.0.30" || s.testedPin != strings.Repeat("b", 64) || !strings.Contains(log, i18n.Text("tail.dataVerified")) {
		t.Fatal("new device pairing must use the selected peer and verify data", code, s.joinedTarget, s.testedPin, log)
	}
	s.testErr = context.DeadlineExceeded
	code, out, log := runTailCLI(t, s, append(args, "new"), "382196\n", true)
	if code != 0 || !strings.Contains(out, "Ubuntu-Server") || !strings.Contains(log, i18n.Text("tail.dataFailed")) || strings.Contains(log, i18n.Text("tail.dataVerified")) {
		t.Fatal("saved pairing is distinct from a verified connection", code, out, log)
	}
}

func TestTailRouteFeedback(t *testing.T) {
	s := tailAutoFixture(t)
	code, out, log := runTailCLI(t, s, []string{"devices"}, "", true)
	if code != 0 || !strings.Contains(out, "Online · LAN") || !strings.Contains(out, "Automatic") || !strings.Contains(out, i18n.Text("tail.verify")) {
		t.Fatal(code, out, log)
	}
	code, out, log = runTailCLI(t, s, []string{"reconnect", "def0"}, "", true)
	if code != 0 || s.retriedPin != "def01234" || !strings.Contains(out, "Reconnection requested") || !strings.Contains(log, "flitkin diagnose def01234 --tailscale") || s.testedPin != "" {
		t.Fatal("reconnect is a request, not a test", code, out, log)
	}
	s.testErr = context.DeadlineExceeded
	code, _, log = runTailCLI(t, s, []string{"diagnose", "def0", "--tailscale"}, "", true)
	if code != 1 || !strings.Contains(log, i18n.Text("tail.verify")) || strings.Contains(log, "verified.") {
		t.Fatal("missing localized failure guidance", code, log)
	}
	s.testErr = nil
	code, out, log = runTailCLI(t, s, []string{"diagnose", "def0", "--tailscale"}, "", true)
	if code != 0 || !strings.Contains(out, "1.2 ms") || !strings.Contains(out, i18n.Text("tail.keySoon")) || !strings.Contains(log, "Tailscale") || strings.Contains(log, i18n.Text("tail.verify")) {
		t.Fatal("result must supersede stale issue", code, out, log)
	}
	for _, cmd := range []string{"devices", "diagnose def0 --tailscale", "reconnect def0"} {
		code, out, log = runTailCLI(t, s, strings.Fields(cmd+" --json"), "", true)
		if code != 0 || !json.Valid([]byte(out)) || log != "" || strings.Contains(out, "flitkin ") || strings.Contains(out, i18n.Text("tail.verify")) != (cmd == "devices") {
			t.Error(cmd, code, out, log)
		}
	}
}

func TestTailCLIHelp(t *testing.T) {
	for _, tc := range []struct{ locale, cmd, text string }{
		{"en", "pair", "pair --tailscale [--qr]"}, {"en", "pair", "5 minutes"}, {"en", "pair", "2 minutes"},
		{"zh-CN", "pair", "5 分钟"}, {"zh-CN", "pair", "2 分钟"}, {"en", "pair", "mobile data"},
		{"en", "folder", "--ttl forever"}, {"zh-CN", "folder", "--ttl forever"}, {"en", "tail-address", "MagicDNS"},
	} {
		var out bytes.Buffer
		if Run(t.Context(), []string{"--lang", tc.locale, tc.cmd, "--help"}, nil, &out, &out, false) != 0 || !strings.Contains(out.String(), tc.text) {
			t.Errorf("%s %s help missing %q", tc.locale, tc.cmd, tc.text)
		}
	}
}

func TestTailOnDemandAndRouteRecovery(t *testing.T) {
	s := tailAutoFixture(t)
	d := &s.state.Devices[0]
	d.Manual = false
	s.state.States[d.Pin] = api.Presence{Text: i18n.Wire("status.retry"), HintSent: true}
	code, out, _ := runTailCLI(t, s, []string{"devices"}, "", true)
	if code != 0 || !strings.Contains(out, "on demand") || strings.Contains(out, "Online") {
		t.Fatal("idle phone is not a live data connection", code, out)
	}
	s.testErr = context.DeadlineExceeded
	args := []string{"diagnose", d.Pin, "--tailscale"}
	if code, _, log := runTailCLI(t, s, args, "", true); code != 1 || !strings.Contains(log, "test from the phone") {
		t.Fatal("missing on-demand testing instructions", code, log)
	}
	d.Manual = true
	s.state.States[d.Pin] = api.Presence{TailIssue: i18n.Wire("tail.notMatched")}
	if code, _, log := runTailCLI(t, s, args, "", true); code != 1 || !strings.Contains(log, "flitkin tail-address def01234") {
		t.Fatal("missing joining computer fallback", code, log)
	}
	s.state.States[d.Pin] = api.Presence{TailIssue: i18n.Wire("tail.identityMismatch")}
	if code, _, log := runTailCLI(t, s, args, "", true); code != 1 || strings.Contains(log, "tail-address") || !strings.Contains(log, i18n.Text("tail.identityMismatch")) {
		t.Fatal("identity failures require a fingerprint check", code, log)
	}
}

func TestTailStatusDistinguishesInterfaceFromListener(t *testing.T) {
	s := tailAutoFixture(t)
	s.state.TailIPs = nil
	for _, available := range []bool{false, true} {
		s.state.TailAvailable = available
		code, out, log := runTailCLI(t, s, []string{"status", "--json"}, "", false)
		var status result
		if code != 0 || json.Unmarshal([]byte(out), &status) != nil || status["tail_available"] != available || log != "" || strings.Contains(out, "Work station") {
			t.Fatal("expected only the interface flag", code, out, log)
		}
	}
	s.state.Capabilities = []string{"pair"}
	if code, out, _ := runTailCLI(t, s, []string{"status", "--json"}, "", false); code != 0 || strings.Contains(out, "tail_available") {
		t.Fatal("legacy status asserted unknown interface state", code, out)
	}
}

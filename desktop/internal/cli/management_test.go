package cli

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"flitkin/internal/api"
)

func TestFocusedHelpOffline(t *testing.T) {
	for _, cmd := range []string{"send --help", "help send"} {
		var out bytes.Buffer
		if Run(t.Context(), strings.Fields(cmd), nil, &out, &out, false) != 0 || !strings.Contains(out.String(), "--files-from") || strings.Contains(out.String(), "folder grant") {
			t.Errorf("%s did not return focused send help", cmd)
		}
	}
}

type managementStub struct {
	api.Service
	state                      api.Snapshot
	before, after              api.FolderGrant
	action, token, ip, deleted string
	icon                       api.DeviceIcon
	field                      int
}

func managementFixture() *managementStub {
	return &managementStub{
		state: api.Snapshot{
			IPCVersion:   1,
			Capabilities: []string{"pair", "inbox", "folders", "update-folder", "folder-write", "clip-sync", api.OneShotTransfer, api.ComputerLAN},
			Devices:      []api.Device{{Pin: "abc", Name: "desk", Manual: true, ClipNotice: "private", ClipSync: 4}},
			Receiving:    &api.InboxNotice{Name: "notes", Count: 3, Saved: 1, Done: 7, Total: 12},
		},
		before: api.FolderGrant{ID: "grant", Name: "reports", Path: "/reports", Until: 1234, Tail: true},
	}
}
func (s *managementStub) Snapshot() (api.Snapshot, error) { return s.state, nil }
func (s *managementStub) Folders(string) ([]api.FolderGrant, error) {
	return []api.FolderGrant{s.before}, nil
}
func (s *managementStub) UpdateFolder(pin string, b, a api.FolderGrant) error {
	if pin != "abc" || b != s.before {
		return context.Canceled
	}
	s.after = a
	return nil
}
func (s *managementStub) SetComputerTailIP(_ context.Context, pin, ip string) error {
	s.ip = pin + ip
	return nil
}
func (s *managementStub) SetDeviceDisplay(pin, name string, id api.DeviceIcon) error {
	s.icon = id
	return nil
}
func (s *managementStub) ClipAction(pin, action, token string) error {
	s.action, s.token = action, token
	return nil
}
func (s *managementStub) SetClipSync(pin string, field int, allow bool) error {
	if !allow {
		return context.Canceled
	}
	s.field = field
	return nil
}
func (s *managementStub) History() ([]api.Transfer, error) {
	return []api.Transfer{
		{ID: "record", Pin: "abc", Name: "Report.txt", Direction: api.Sent, Status: api.Confirmed},
		{ID: "other", Pin: "xyz", Name: "report.txt", Direction: api.Sent, Status: api.Confirmed},
		{ID: "third", Pin: "abc", Name: "Report.txt", Direction: api.Received, Status: api.Failed},
	}, nil
}
func (s *managementStub) Delete(ids []string) (map[string]bool, error) {
	s.deleted = ids[0]
	return map[string]bool{ids[0]: true}, nil
}

func TestManagementApproval(t *testing.T) {
	svc := managementFixture()
	for _, cmd := range []string{
		"history delete record",
		"clipboard push desk",
		"clipboard pull desk",
		"clipboard allow desk direct on",
		"folder pause desk grant",
		"folder resume desk grant",
		"folder update desk grant --access add",
		"folder update desk grant --ttl forever",
		"share web --ip 192.0.2.1 file",
		"share send --ip 192.0.2.1 file",
		"share receive",
		"rediscover desk",
	} {
		for _, flag := range []string{"--json", "--non-interactive"} {
			code, out, log := runTailCLI(t, svc, append(strings.Fields(cmd), flag), "yes\n", true)
			if code != 1 || log != "" || flag == "--json" && !strings.Contains(out, "APPROVAL_REQUIRED") {
				t.Errorf("%s %s: %d %s %s", cmd, flag, code, out, log)
			}
		}
	}
	if svc.after.ID != "" || svc.action != "" || svc.deleted != "" || svc.field != 0 {
		t.Fatal("bypassed confirmation")
	}
}

func TestManagement(t *testing.T) {
	svc := managementFixture()
	run := func(cmd string) string {
		t.Helper()
		code, out, log := runTailCLI(t, svc, strings.Fields(cmd), "yes\n", true)
		if code != 0 {
			t.Fatal(cmd, code, out, log)
		}
		return out
	}
	if out := run("history --json --search repORT --direction sent --status confirmed -- desk"); !strings.Contains(out, `"id":"record"`) || strings.Count(out, `"id"`) != 1 {
		t.Fatal(out)
	}
	run("history delete record")
	run("tail-address --json -- desk 100.64.0.1")
	run("rename --json --icon mini-pc -- desk Office")
	if svc.deleted != "record" || svc.ip != "abc100.64.0.1" || svc.icon != api.IconMiniPC {
		t.Fatal("wrong target")
	}
	if out := run("inbox progress --json"); !strings.Contains(out, `"transferred":7`) {
		t.Fatal(out)
	}
	if out := run("clipboard status --json -- desk"); strings.Contains(out, "private") || !strings.Contains(out, `"receive_text":true`) {
		t.Fatal(out)
	}
	run("clipboard pull desk")
	run("clipboard allow desk direct on")
	if svc.action != "pull" || svc.token != "private" || svc.field != 5 {
		t.Fatal("wrong clipboard action")
	}
	run("folder update desk grant --access drop --lan-only")
	want := svc.before
	want.Tail = false
	want.Access = "drop"
	if svc.after != want {
		t.Fatal(svc.after)
	}
	run("folder update desk grant --ttl forever")
	want = svc.before
	want.Until = 0
	if svc.after != want {
		t.Fatal(svc.after)
	}
	run("folder pause desk grant")
	want = svc.before
	want.Frozen = true
	if svc.after != want {
		t.Fatal(svc.after)
	}
	svc.before = want
	run("folder resume desk grant")
	want.Frozen = false
	if svc.after != want {
		t.Fatal(svc.after)
	}
}

func TestManagementRejectsInvalidChanges(t *testing.T) {
	svc := managementFixture()
	for _, cmd := range []string{
		"folder update desk grant",
		"folder update desk grant --access wrong",
		"folder update desk grant --lan-only --tailscale",
		"folder update desk grant --ttl 2h",
		"clipboard allow desk typo on",
		"clipboard allow desk direct maybe",
		"history --direction both",
		"history --status unread",
		"rename desk Office --icon unknown",
		"share send file",
	} {
		if code, _, _ := runTailCLI(t, svc, strings.Fields(cmd), "yes\n", true); code != 2 {
			t.Error(cmd, code)
		}
	}
	for _, cmd := range []string{
		"folder update desk grant --access add",
		"folder update desk grant --ttl forever",
		"folder pause desk grant",
		"history delete record",
		"clipboard pull desk",
		"clipboard allow desk direct on",
	} {
		if code, _, _ := runTailCLI(t, svc, strings.Fields(cmd), "no\n", true); code != 1 {
			t.Error(cmd, code)
		}
	}
	svc.state.Capabilities = []string{"folders"}
	for _, cmd := range []string{"folder pause desk grant", "clipboard pull desk", "share receive"} {
		if code, _, _ := runTailCLI(t, svc, strings.Fields(cmd), "yes\n", true); code != 1 {
			t.Error(cmd, code)
		}
	}
	if svc.after.ID != "" || svc.action != "" || svc.deleted != "" || svc.field != 0 {
		t.Fatal("unexpected mutation")
	}
}

func (s *managementStub) Rediscover(_ context.Context, pin string, show func(api.Nearby)) (api.Device, error) {
	s.action = pin
	show(api.Nearby{Code: "private-recovery-fixture"})
	return s.state.Devices[0], nil
}

func TestAddressAndRecovery(t *testing.T) {
	s := managementFixture()
	s.state.TailIPs = []string{"100.64.0.8"}
	args := []string{"tail-address", "--json", "--", "desk"}
	if code, out, _ := runTailCLI(t, s, args, "", false); code != 1 || strings.Contains(out, "100.64.0.8") {
		t.Fatal("address on wrong side")
	}
	s.state.Devices[0].Inviter = true
	s.state.Devices[0].Policy = "auto"
	if code, out, _ := runTailCLI(t, s, args, "", false); code != 0 || !strings.Contains(out, `"addresses":["100.64.0.8"]`) {
		t.Fatal(out)
	}
	s.state.Devices = []api.Device{{Name: "phone", Pin: "verified"}}
	if code, out, log := runTailCLI(t, s, []string{"rediscover", "phone"}, "", true); code != 0 || s.action != "verified" || log == "" || strings.Contains(out, "private-recovery-fixture") {
		t.Fatal("missing private recovery QR")
	}
}

func (s *managementStub) SetClipboard(pin string, allow bool) error {
	if allow {
		s.action = "text:" + pin
	}
	return nil
}
func (s *managementStub) SetImageClipboard(pin string, allow bool) error {
	if allow {
		s.action = "image:" + pin
	}
	return nil
}

func TestClipboardGrants(t *testing.T) {
	s := managementFixture()
	s.state.Devices[0].Manual = false
	for field, key := range []string{"share-text", "share-image", "receive-text", "receive-image", "auto-copy", "direct"} {
		s.field = -1
		code, _, _ := runTailCLI(t, s, []string{"clipboard", "allow", "desk", key, "on"}, "yes\n", true)
		if code != 0 || s.field != field {
			t.Error(key, code, s.field)
		}
	}
	for cmd, action := range map[string]string{"clipboard allow desk write-text on": "text:abc", "clipboard allow desk write-image on": "image:abc", "clipboard push desk": "push"} {
		code, _, _ := runTailCLI(t, s, strings.Fields(cmd), "yes\n", true)
		if code != 0 || s.action != action {
			t.Error(cmd, code, s.action)
		}
	}
	s.state.Devices[0].ClipSync = 0
	s.field = -1
	if code, _, _ := runTailCLI(t, s, strings.Fields("clipboard allow desk auto-copy on"), "yes\n", true); code != 1 || s.field != -1 {
		t.Fatal("enabled auto-copy without text reception")
	}
	s.state.Devices[0].Expires = 1234
	if code, _, _ := runTailCLI(t, s, strings.Fields("clipboard allow desk share-text on"), "yes\n", true); code != 1 || s.field != -1 {
		t.Fatal("granted a temporary peer clipboard access")
	}
}

func TestTailAddressMagicDNSCapability(t *testing.T) {
	s := managementFixture()
	args := strings.Fields("tail-address desk host.example.ts.net --json")
	if code, out, log := runTailCLI(t, s, args, "", false); code != 1 || !strings.Contains(out, "UNSUPPORTED_CAPABILITY") || s.ip != "" || log != "" {
		t.Fatal("tried MagicDNS on old daemon", code, out, log)
	}
	s.state.Capabilities = append(s.state.Capabilities, api.TailAuto)
	if code, out, log := runTailCLI(t, s, args, "", false); code != 0 || s.ip != "abchost.example.ts.net" || log != "" {
		t.Fatal(code, out, log)
	}
}

func (s *managementStub) SetTrusted(pin string, trusted bool) error {
	if !trusted {
		return context.Canceled
	}
	s.action = "trust:" + pin
	return nil
}
func (s *managementStub) SetRoute(pin, mode string) error {
	s.action = pin + ":" + mode
	return nil
}
func (s *managementStub) Forget(pin string) error {
	s.action = "forget:" + pin
	return nil
}
func (s *managementStub) SetInbox(path string) error {
	s.state.Inbox = path
	return nil
}

func TestExplicitConfirmation(t *testing.T) {
	s := managementFixture()
	for cmd, action := range map[string]string{
		"trust desk trusted": "trust:abc", "route desk auto": "abc:auto", "forget desk": "forget:abc",
		"clipboard push desk": "push", "clipboard pull desk": "pull",
	} {
		checkJSON(t, s, cmd+" --yes", 0, `"pin":"abc"`, `"status":`)
		if s.action != action {
			t.Fatalf("%s: %s", cmd, s.action)
		}
	}
	if s.token != "private" {
		t.Fatal("lost clipboard token")
	}
	if code, _, log := runTailCLI(t, s, strings.Fields("trust desk trusted --yes"), "no\n", true); code != 0 || log != "" {
		t.Fatal("--yes should not prompt on a terminal", code, log)
	}
	checkJSON(t, s, "clipboard allow desk direct on --yes", 0, `"pin":"abc"`, `"status":"updated"`)
	checkJSON(t, s, "history delete record --yes", 0, `"id":"record"`, `"status":"removed"`)
	if s.field != 5 || s.deleted != "record" {
		t.Fatal("wrong permission or record")
	}
	s.before.Access = api.DropOnly
	checkJSON(t, s, "folder update desk grant --access read --yes", 0)
	if s.after.ID != "grant" || s.after.Access != "" {
		t.Fatal(s.after)
	}
	checkJSON(t, s, "folder pause desk grant --yes", 0, `"pin":"abc"`, `"id":"grant"`)
	if !s.after.Frozen {
		t.Fatal(s.after)
	}
	s.before = s.after
	checkJSON(t, s, "folder resume desk grant --yes", 0)
	if s.after.Frozen {
		t.Fatal(s.after)
	}
	dir := t.TempDir()
	if code, _, log := runTailCLI(t, s, []string{"inbox", "dir", dir, "--yes", "--non-interactive"}, "", false); code != 0 || log != "" || s.state.Inbox != dir {
		t.Fatal(code, log, s.state.Inbox)
	}
	s.state.Devices[0].Expires = 1
	checkJSON(t, s, "clipboard push desk --yes", 1, "TRUST_REQUIRED")
	checkJSON(t, s, "folder resume desk grant --yes", 1, "TRUST_REQUIRED")
	checkJSON(t, s, "history delete record", 1, "APPROVAL_REQUIRED", "--yes")
	for _, cmd := range []string{"pair accept req", "share receive", "rediscover desk", "clipboard status desk", "inbox pending", "pair discoverable"} {
		checkJSON(t, s, cmd+" --yes", 2, "INVALID_ARGUMENT")
	}
}

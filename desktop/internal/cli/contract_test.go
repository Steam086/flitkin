package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"flitkin/internal/api"
)

func checkJSON(t *testing.T, svc api.Service, cmd string, exit int, fields ...string) string {
	t.Helper()
	code, out, log := runTailCLI(t, svc, append([]string{"--json"}, strings.Fields(cmd)...), "", true)
	if code != exit || log != "" || !json.Valid([]byte(out)) || !strings.Contains(out, `"schema_version":1`) {
		t.Fatalf("%s: %d %s %s", cmd, code, out, log)
	}
	for _, field := range fields {
		if !strings.Contains(out, field) {
			t.Errorf("%s: missing %s in %s", cmd, field, out)
		}
	}
	for _, private := range []string{"private", "ClipSync", "Manual", `"Pin"`, `"Size"`, "FileVersion"} {
		if strings.Contains(out, private) {
			t.Errorf("%s: leaked %s", cmd, private)
		}
	}
	return out
}

func TestSelectorsAndFilters(t *testing.T) {
	s := tailAutoFixture(t)
	s.state.Devices = []api.Device{
		{Pin: "abc", Name: "Desktop", ClipNotice: "private"},
		{Pin: "def", Name: "Android", Manual: true, OS: "macos"},
		{Pin: "fed", Name: "desktop", Manual: true, Icon: api.IconWindows},
	}
	s.state.States = map[string]api.Presence{"abc": {Online: true}, "def": {Online: true}}
	s.state.Aliases = map[string]string{"Daily": "abc", "Main": "def", "MAIN": "fed", "stale": "gone"}
	for q, pin := range map[string]string{"@android": "abc", "@mobile": "abc", "@macos": "def", "daily": "abc", "Main": "def", "Desktop": "abc", "desktop": "fed", "ANDROID": "def"} {
		checkJSON(t, s, "reconnect "+q, 0, `"pin":"`+pin+`"`)
	}
	for _, q := range []string{"@computer", "DESKTOP", "main"} {
		checkJSON(t, s, "reconnect "+q, 1, "DEVICE_AMBIGUOUS", `"candidates":[`, `"online":true`, `"online":false`, `"policy":"lan"`, `"aliases":[`)
	}
	checkJSON(t, s, "reconnect @windows", 1, "DEVICE_PLATFORM_UNKNOWN", `"pin":"fed"`)
	checkJSON(t, s, "reconnect @ios", 1, "DEVICE_NOT_FOUND")
	out := checkJSON(t, s, "devices --os macos --type computer --online", 0, `"pin":"def"`)
	if strings.Count(out, `"pin"`) != 1 {
		t.Fatal(out)
	}
	checkJSON(t, s, "devices --type mobile --os linux", 0, `"devices":[]`)
	checkJSON(t, s, "devices --os phone", 2, "INVALID_ARGUMENT")
	checkJSON(t, s, "devices --type android", 2, "INVALID_ARGUMENT")
	s.state.Devices = s.state.Devices[1:]
	checkJSON(t, s, "reconnect @android", 1, "DEVICE_NOT_FOUND")
	s.state.Devices[0].Name = "Stale"
	checkJSON(t, s, "reconnect STALE", 1, "DEVICE_NOT_FOUND")
}

type contractService struct {
	*managementStub
	rows []api.Transfer
	job  api.Job
}

func (s *contractService) History() ([]api.Transfer, error)   { return s.rows, nil }
func (s *contractService) Job(string, int) (api.Job, error)   { return s.job, nil }
func (s *contractService) SetAlias(name, pin string) error    { s.action = name + pin; return nil }
func (s *contractService) Decide(id string, allow bool) error { s.action = id; return nil }
func (s *contractService) RevokeFolder(pin, id string) error  { s.action = pin + id; return nil }

func TestBoundedHistory(t *testing.T) {
	s := &contractService{managementStub: managementFixture()}
	for i := 0; i < 55; i++ {
		s.rows = append(s.rows, api.Transfer{ID: fmt.Sprint(i), Name: fmt.Sprintf("row-%02d", i), FileVersion: "private", Size: 12, OneShot: true, ElapsedMillis: 25, Unsaved: true})
	}
	out := checkJSON(t, s, "history", 0, `"total":55`, `"truncated":true`, `"id":"49"`, `"bytes":12`, `"one_shot":true`, `"history_saved":false`, `"elapsed_ms":25`)
	if strings.Count(out, `"id"`) != 50 {
		t.Fatal("wrong default limit")
	}
	checkJSON(t, s, "history --all", 0, `"truncated":false`, `"id":"54"`)
	out = checkJSON(t, s, "history --limit 2 --search row-5", 0, `"total":5`, `"id":"50"`, `"id":"51"`)
	if strings.Count(out, `"id"`) != 2 {
		t.Fatal(out)
	}
	for _, flags := range []string{"--limit 0", "--limit -2", "--limit bad", "--limit 1 --all"} {
		checkJSON(t, s, "history "+flags, 2, "INVALID_ARGUMENT")
	}
}

func TestWriteReceiptsAndOffer(t *testing.T) {
	s := &contractService{managementStub: managementFixture()}
	s.state.Capabilities = append(s.state.Capabilities, "aliases")
	s.state.Aliases = map[string]string{"office": "abc"}
	s.state.Offer = &api.Offer{ID: "req", Pin: "abc", Files: []api.OfferedFile{{Name: "report", Size: 23}}, Until: time.Now().Add(time.Minute)}
	checkJSON(t, s, "inbox pending", 0, `"id":"req"`, `"files":[`, `"bytes":23`)
	checkJSON(t, s, "folder list desk", 0, `"access":"read"`, `"paused":false`, `"id":"grant"`)
	checkJSON(t, s, "alias set @android desk", 2, "INVALID_ARGUMENT")
	if s.action != "" {
		t.Fatal("reserved alias reached daemon")
	}
	checkJSON(t, s, "inbox accept other --yes", 1, "OFFER_EXPIRED")
	if s.action != "" {
		t.Fatal("accepted wrong offer")
	}
	checkJSON(t, s, "inbox accept req --yes", 0, `"status":"accepted"`, `"id":"req"`)
	if s.action != "req" {
		t.Fatal("missing decision")
	}
	for _, cmd := range []string{"alias set office desk", "alias remove office", "rename --icon server desk Office", "folder revoke desk grant", "inbox reject req"} {
		checkJSON(t, s, cmd, 0, `"status":`, `"pin":"abc"`)
	}
}

func TestSendJSON(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.WriteFile("report", []byte("report"), 0600); err != nil {
		t.Fatal(err)
	}
	d := api.Device{Pin: "abc", Name: "Mobile", ClipNotice: "private", ClipSync: 12}
	s := &batchService{device: d, job: api.Job{ID: "id", Kind: api.Send, Target: d, Count: 1, Done: true,
		Manifest: []api.OfferedFile{{Name: "report"}}, Results: []api.Transfer{{Name: "report", Status: api.Confirmed}}}}
	checkJSON(t, s, "send --dry-run -- @android report", 0, `"status":"preview"`, `"all_confirmed":false`)
	checkJSON(t, s, "send --detach -- @android report", 0, `"status":"submitted"`, `"count":1`, `"all_confirmed":false`)
	checkJSON(t, s, "send --timeout 60s -- @android report", 0, `"status":"confirmed"`, `"all_confirmed":true`, `"pin":"abc"`)
	if s.calls != 2 || !s.batch.QuickConnect || s.batch.Wait {
		t.Fatal(s.calls, s.batch)
	}
}

func TestJobJSONSummary(t *testing.T) {
	s := &contractService{managementStub: managementFixture()}
	s.state.Capabilities = append(s.state.Capabilities, "jobs")
	s.job = api.Job{ID: "one", Target: s.state.Devices[0], Count: 3, Manifest: make([]api.OfferedFile, 3), Results: []api.Transfer{{Status: api.Confirmed}}, Index: 1, Active: &api.Transfer{Size: 32, FileVersion: "private"}}
	checkJSON(t, s, "job status one", 0, `"bytes":32`, `"summary":`, `"confirmed":1`, `"running":1`, `"not_started":1`, `"all_confirmed":false`)
	s.job.Done, s.job.Active = true, nil
	checkJSON(t, s, "job wait one", 0, `"all_confirmed":false`)
	s.job.Results = append(s.job.Results, api.Transfer{Status: api.Confirmed}, api.Transfer{Status: api.Confirmed})
	checkJSON(t, s, "job wait one", 0, `"confirmed":3`, `"all_confirmed":true`, `"history_saved":true`)
	s.job.Results[1].Status, s.job.Results[2].Status = api.Uncertain, api.Stopped
	s.job.Error, s.job.ErrorCode = "missing", "RECEIPT_UNCERTAIN"
	checkJSON(t, s, "job wait one", 1, `"uncertain":1`, `"stopped":1`, `"all_confirmed":false`)
}

func TestRemoteSelectorAndWaitFlags(t *testing.T) {
	s := &treeClient{state: api.Snapshot{IPCVersion: 1, Capabilities: []string{"jobs", "remote"}, Devices: []api.Device{{Pin: "abc", Manual: true, OS: "linux", ClipNotice: "private"}}}}
	checkJSON(t, s, "remote download --no-wait --wait-online --detach -- @linux:/docs/file", 2, "INVALID_ARGUMENT")
	if s.submitted.Kind != "" {
		t.Fatal("submitted conflicting flags")
	}
	checkJSON(t, s, "remote download --no-wait --detach -- @linux:/docs/file", 0, `"count":1`, `"pin":"abc"`)
	if s.submitted.Wait || s.submitted.QuickConnect || s.submitted.Kind != api.Download {
		t.Fatal(s.submitted)
	}
	t.Chdir(t.TempDir())
	if err := os.WriteFile("report", nil, 0600); err != nil {
		t.Fatal(err)
	}
	checkJSON(t, s, "remote upload --no-wait --detach -- report @linux:/docs", 0, `"count":1`)
	if s.submitted.Wait || s.submitted.QuickConnect || s.submitted.Kind != api.Upload {
		t.Fatal(s.submitted)
	}
}

func TestIncrementalSummary(t *testing.T) {
	var totals fileSummary
	totals.update(api.Job{Count: 3, Results: []api.Transfer{{Status: api.Confirmed}}, Active: &api.Transfer{}, Index: 1}, 1, 3)
	totals.update(api.Job{Count: 3, Done: true, Error: "offline", Results: []api.Transfer{{Status: api.Failed}}}, 2, 3)
	if totals != (fileSummary{Total: 3, Confirmed: 1, Failed: 1, NotStarted: 1}) {
		t.Fatal(totals)
	}
}

func TestConflictUsage(t *testing.T) {
	root := t.TempDir()
	for _, key := range []string{"HOME", "USERPROFILE", "XDG_CONFIG_HOME", "AppData"} {
		t.Setenv(key, root)
	}
	for _, machine := range []bool{true, false} {
		args := strings.Fields("send --detach --timeout 10s @android report")
		if machine {
			args = append(args, "--json")
		}
		var out, log bytes.Buffer
		code := Run(t.Context(), args, nil, &out, &log, false)
		text := out.String() + log.String()
		if code != 2 || !strings.Contains(text, "--detach") || !strings.Contains(text, "--timeout") || !strings.Contains(text, "--files-from") || strings.Contains(text, "folder update") || machine && !strings.Contains(text, `"hint":`) {
			t.Fatal(code, text)
		}
	}
}

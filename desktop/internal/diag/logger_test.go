package diag

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"flitkin/internal/api"
	"flitkin/internal/privatefile"
)

const privateSample = "secretDoNotLog"

type privateError struct{}

func (privateError) Error() string { panic("diagnostics must not format an error") }
func (privateError) Unwrap() error { return privateError{} }

func TestClosedErrorSchema(t *testing.T) {
	bad := &os.PathError{Op: privateSample, Path: "/private/" + privateSample, Err: syscall.ENOSPC}
	err := errors.Join(bad, &net.OpError{Net: privateSample, Op: privateSample, Err: syscall.ECONNREFUSED}, api.Fail("ACCESS_LOST", privateSample))
	got := causes(err)
	for _, key := range []string{"filesystem", "disk_full", "network", "refused", "ACCESS_LOST"} {
		if !slices.Contains(got, key) {
			t.Fatalf("missing %q in %v", key, got)
		}
	}
	if strings.Contains(strings.Join(got, ","), privateSample) || len(causes(privateError{})) != 8 ||
		strings.Contains(strings.Join(causes(api.Fail(privateSample, privateSample)), ","), privateSample) {
		t.Fatal("unsafe error")
	}
}

func TestRateLimitRetainsFailuresAndReportsSuppressed(t *testing.T) {
	r := &recorder{role: Desktop, queue: make(chan entry, 12), rates: make(map[rateKey]bucket)}
	for range 5000 {
		r.emit(record{Event: LANRetry, Level: "WARN", Status: "warning"}, nil)
	}
	if n := len(r.queue); n != 3 {
		t.Fatalf("unexpected log volume %d", n)
	}
	r.emit(record{Event: LANRetry, Level: "ERROR", Status: "failed"}, os.ErrPermission)
	var count uint64
	for key, b := range r.rates {
		b.start = b.start.Add(-time.Minute)
		r.rates[key] = b
	}
	r.emit(record{Event: LANRetry, Level: "WARN", Status: "warning"}, nil)
	for len(r.queue) > 0 {
		item := <-r.queue
		if item.Level == "ERROR" && len(item.Cause) == 1 && item.Cause[0] == "permission" {
			count++
		}
		count += item.Suppressed
	}
	if count != 4998 {
		t.Fatalf("unexpected suppression/error count %d", count)
	}
}

func TestRunDrainAndExport(t *testing.T) {
	dir, out := t.TempDir(), t.TempDir()
	status := Run(dir, Service, func() int {
		defer Catch()
		task := Begin(Send, 13, 250)
		task.End(fmt.Errorf("%s: %w", privateSample, &os.PathError{Path: privateSample, Err: syscall.EACCES}))
		log.Printf("legacy %s", privateSample)
		Info(Event(privateSample))
		var wg sync.WaitGroup
		for range 12 {
			wg.Go(func() {
				for range 300 {
					Warn(LANRetry, errors.New(privateSample))
				}
			})
		}
		wg.Wait()
		if err := Export(out); err != nil {
			t.Fatal(err)
		}
		return 17
	})
	if status != 17 {
		t.Fatalf("changed exit code %d", status)
	}
	files, _ := os.ReadDir(out)
	if len(files) != 1 {
		t.Fatal("missing or extra file")
	}
	path := filepath.Join(out, files[0].Name())
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(data, []byte(privateSample)) || !bytes.Contains(data, []byte("permission")) || !bytes.Contains(data, []byte("app.legacy")) ||
		!bytes.Contains(data, []byte("transfer.send")) || !bytes.Contains(data, []byte("Environment")) {
		t.Fatal("unsafe or incomplete export")
	}
	if privatefile.CheckPath(path) != nil {
		t.Fatal("export is not private")
	}
	logs, err := os.ReadFile(filepath.Join(dir, directory, filename(Service, 0)))
	if err != nil || bytes.Contains(logs, []byte(privateSample)) || !bytes.Contains(logs, []byte("app.stop")) {
		t.Fatal("unsafe output or shutdown lost")
	}
}

func recordAt(now time.Time) record {
	return record{Schema: 1, Role: Service, Event: LAN, UTC: now, Level: "INFO", Status: "ok", Session: 123}
}
func TestRotationAndPrivatePermissions(t *testing.T) {
	dir := t.TempDir()
	st := storage{dir, Service}
	now := time.Now().UTC()
	v := recordAt(now)
	v.Frames = make([]string, 16)
	for i := range v.Frames {
		v.Frames[i] = "storage.go:100:TestRotationAndPrivatePermissions"
	}
	for i := 0; i < 1150; i++ {
		v.Count = i
		if err := st.append(v); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.crash(v); err != nil {
		t.Fatal(err)
	}
	logs := filepath.Join(dir, directory)
	files, err := os.ReadDir(logs)
	if err != nil || len(files) != generations+2 {
		t.Fatalf("got %d entries, err %v", len(files), err)
	}
	for _, file := range files {
		info, err := file.Info()
		if err != nil || info.Size() > limit || privatefile.CheckPath(filepath.Join(logs, file.Name())) != nil {
			t.Fatal("non-private or oversized log")
		}
	}
	var output bytes.Buffer
	if err = exportTo(dir, &output, now); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(output.String(), `"Count":1149`) || strings.Contains(output.String(), `"Count":1,`) {
		t.Fatal("did not retain newest records only")
	}
}

func TestExportRejectsForgedOldUnrelatedOrLinkedRecords(t *testing.T) {
	dir := t.TempDir()
	st := storage{dir, Service}
	now := time.Now().UTC()
	v := recordAt(now)
	if err := st.append(v); err != nil {
		t.Fatal(err)
	}
	old := recordAt(now.Add(-recent - time.Second))
	old.Count = 6789
	if err := st.append(old); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(dir, directory)
	raw, _ := json.Marshal(v)
	bad := append(append(bytes.Clone(raw[:len(raw)-1]), []byte(`,"secret":"`+privateSample+`"}`)...), '\n')
	appendBad := func(r record) { data, _ := json.Marshal(r); bad = append(bad, data...); bad = append(bad, '\n') }
	v.Event = Event(privateSample)
	appendBad(v)
	v = recordAt(now)
	v.Cause = []string{privateSample}
	appendBad(v)
	v.Frames = []string{"/Users/" + privateSample + "/source.go:35:main"}
	appendBad(v)
	for _, name := range []string{filename(Service, 1), "legacy.log"} {
		if err := os.WriteFile(filepath.Join(root, name), bad, 0600); err != nil {
			t.Fatal(err)
		}
	}
	target := filepath.Join(t.TempDir(), "target")
	if err := os.WriteFile(target, append(raw, '\n'), 0600); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		if err := os.Symlink(target, filepath.Join(root, filename(Service, 2))); err != nil {
			t.Fatal(err)
		}
	}
	var output bytes.Buffer
	if err := exportTo(dir, &output, now); err != ErrPartial {
		t.Fatal(err)
	}
	if bytes.Contains(output.Bytes(), []byte(privateSample)) || strings.Contains(output.String(), `"Count":6789`) || bytes.Count(output.Bytes(), []byte{'\n'}) != 2 || !strings.Contains(output.String(), `"InvalidLines":4`) || !strings.Contains(output.String(), `"Status":"partial"`) {
		t.Fatal("forged or stale data exported")
	}
}

func TestLogAndDirectoryNeverFollowLinks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires symlink privileges")
	}
	dir, other := t.TempDir(), t.TempDir()
	root := filepath.Join(dir, directory)
	if err := os.Symlink(other, root); err != nil {
		t.Fatal(err)
	}
	st := storage{dir, Service}
	v := recordAt(time.Now())
	if err := st.append(v); err == nil {
		t.Fatal("followed directory link")
	}
	if err := os.Remove(root); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(other, "important")
	if err := os.WriteFile(target, []byte(privateSample), 0600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, filename(Service, 0))
	for _, link := range []func(string, string) error{os.Symlink, os.Link} {
		if err := link(target, path); err != nil {
			t.Fatal(err)
		}
		if err := st.append(v); err == nil {
			t.Fatal("followed linked file")
		}
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
	data, err := os.ReadFile(target)
	if err != nil || string(data) != privateSample {
		t.Fatal("modified target")
	}
}

func TestTaskReasonAndCorruptFileRecovery(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, directory)
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, filename(Service, 0))
	if err := os.WriteFile(path, make([]byte, limit+1), 0600); err != nil {
		t.Fatal(err)
	}
	Run(dir, Service, func() int {
		Begin(Inbox, 1, 8).Finish(errors.New(privateSample), "CHECKSUM_MISMATCH", 0, 0)
		Begin(Send, 1, 0).Finish(errors.New(privateSample), privateSample, 0, 0)
		Begin(Upload, 1, 0).Finish(errors.New(privateSample), "CANCELLED", 0, 0)
		return 0
	})
	data, err := os.ReadFile(path)
	if err != nil || len(data) > limit || bytes.Contains(data, []byte(privateSample)) || !bytes.Contains(data, []byte("CHECKSUM_MISMATCH")) || !bytes.Contains(data, []byte("cancelled")) {
		t.Fatalf("unsafe or missing classification: %v", err)
	}
}

func TestLogRejectsHardLink(t *testing.T) {
	dir := t.TempDir()
	st := storage{dir, Service}
	v := recordAt(time.Now().UTC())
	if err := st.append(v); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, directory, filename(Service, 0))
	if err := os.Link(path, filepath.Join(dir, "other")); err != nil {
		t.Fatal(err)
	}
	if err := st.append(v); err == nil {
		t.Fatal("appended to a linked log")
	}
	if err := exportTo(dir, io.Discard, time.Now()); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("exported a linked log", err)
	}
}

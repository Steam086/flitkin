package diag

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"flitkin/internal/api"
	"flitkin/internal/i18n"
)

func exported(t *testing.T, dir string) string {
	t.Helper()
	var b bytes.Buffer
	if err := exportTo(dir, &b, time.Now()); err != nil && err != ErrPartial {
		t.Fatal(err)
	}
	return b.String()
}

func TestStartupLanguageByRole(t *testing.T) {
	previous := i18n.Language()
	t.Cleanup(func() { i18n.SetLanguage(previous) })
	t.Setenv("FLITKIN_LANG", "zh-CN")
	i18n.SetLanguage(i18n.English)
	for role, want := range map[Role]i18n.Locale{CLI: i18n.English, Desktop: i18n.Chinese, Service: i18n.Chinese} {
		dir := t.TempDir()
		if err := i18n.Chinese.Save(dir); err != nil {
			t.Fatal(err)
		}
		Run(dir, role, func() int { return 0 })
		data := exported(t, dir)
		if !strings.Contains(data, `"Language":"`+string(want)+`"`) {
			t.Errorf("%s: expected startup language %s in %s", role, want, data)
		}
	}
}

func TestDistinctFailureCancellationAndExit(t *testing.T) {
	dir := t.TempDir()
	Run(dir, Service, func() int {
		for range 3 {
			Begin(Send, 1, 501).End(os.ErrNotExist)
		}
		Begin(Send, 1, 501).End(os.ErrPermission)
		Begin(Pair, 0, 0).End(fmt.Errorf("%s: %w", privateSample, context.Canceled))
		Warn(Browse, api.Fail("INVALID_STREAM", privateSample))
		return 1
	})
	data := exported(t, dir)
	for _, s := range []string{`"permission"`, `"Status":"cancelled"`, `"ExitCode":1`, `"INVALID_STREAM"`} {
		if !strings.Contains(data, s) {
			t.Errorf("no %s in %s", s, data)
		}
	}
	if strings.Contains(data, privateSample) || strings.Contains(data, `"Bytes":501`) {
		t.Error("private metadata exported")
	}
}
func TestExportAfterOversizedLineAndOldStartup(t *testing.T) {
	dir := t.TempDir()
	st := storage{dir, Service}
	now := time.Now().UTC()
	old := recordAt(now.Add(-8 * 24 * time.Hour))
	old.Event, old.Environment = Startup, system(i18n.English)
	if err := st.append(old); err != nil {
		t.Fatal(err)
	}
	if err := st.append(recordAt(now)); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, directory, filename(Service, 0))
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.WriteString(strings.Repeat("x", 2*maxLine) + "\n"); err != nil {
		t.Fatal(err)
	}
	f.Close()
	v := recordAt(now)
	v.Event, v.Level, v.Status, v.Cause = Send, "ERROR", "failed", []string{"permission"}
	if err := st.append(v); err != nil {
		t.Fatal(err)
	}
	got := exported(t, dir)
	for _, s := range []string{`"permission"`, `"Environment"`, `"InvalidLines":1`} {
		if !strings.Contains(got, s) {
			t.Errorf("no %s in %s", s, got)
		}
	}
}
func TestExportReportsPendingLoss(t *testing.T) {
	dir := t.TempDir()
	out := t.TempDir()
	Run(dir, Service, func() int {
		r := active.Load()
		if !r.flush() {
			t.Fatal("flush")
		}
		f, err := os.OpenFile(filepath.Join(dir, directory, "service.lock"), os.O_RDWR, 0)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err = lock(f); err != nil {
			t.Fatal(err)
		}
		Error(Send, os.ErrPermission)
		if err = Export(out); err != ErrPartial {
			t.Fatal(err)
		}
		files, _ := os.ReadDir(out)
		b, err := os.ReadFile(filepath.Join(out, files[0].Name()))
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Contains(b, []byte(`"WriteFailures":1`)) || !bytes.Contains(b, []byte(`"partial"`)) {
			t.Error(string(b))
		}
		return 0
	})
}
func TestTerminalSurvivesLANBurst(t *testing.T) {
	r := &recorder{role: Service, queue: make(chan entry, 128), rates: make(map[rateKey]bucket)}
	active.Store(r)
	defer active.Store(nil)
	for range 8 {
		l := StartLAN(LANProbe, "search")
		for range 16 {
			l.Start(4).End("tcp", os.ErrDeadlineExceeded)
		}
		l.End("search", 0, os.ErrDeadlineExceeded)
	}
	Begin(Send, 1, 0).End(os.ErrPermission)
	for len(r.queue) > 0 {
		v := (<-r.queue).record
		if v.Event == Send && v.Status == "failed" {
			return
		}
	}
	t.Fatal("lost terminal error")
}
func TestClosedDiagnosticMetadata(t *testing.T) {
	raw, _ := json.Marshal(recordAt(time.Now()))
	for _, field := range []string{"Stage", "Reason", "Route"} {
		var v record
		if json.Unmarshal([]byte(fmt.Sprintf(`%s,"%s":"%s"}`, raw[:len(raw)-1], field, privateSample)), &v) == nil && v.valid(Service) {
			t.Error(field)
		}
	}
}

func TestExportReportsPriorSessionLossAndSuppression(t *testing.T) {
	dir := t.TempDir()
	out := t.TempDir()
	Run(dir, Service, func() int {
		r := active.Load()
		if !r.flush() {
			t.Fatal("flush")
		}
		for range 7 {
			Warn(LANRetry, os.ErrNotExist)
		}
		r.writeFailures.Add(2)
		return 0
	})
	Run(dir, Desktop, func() int {
		if err := Export(out); err == nil {
			t.Error("failure in another process not reported")
		}
		return 0
	})
	files, _ := os.ReadDir(out)
	if len(files) != 1 {
		t.Fatal("partial export removed")
	}
	data, err := os.ReadFile(filepath.Join(out, files[0].Name()))
	if err != nil {
		t.Fatal(err)
	}
	for _, marker := range []string{`"RateLimited":4`, `"WriteFailures":2`, `"Status":"partial"`} {
		if !bytes.Contains(data, []byte(marker)) {
			t.Error(marker)
		}
	}
}

func TestWriterRetriesBriefLockContention(t *testing.T) {
	dir := t.TempDir()
	Run(dir, Service, func() int {
		r := active.Load()
		if !r.flush() {
			t.Fatal("flush")
		}
		f, err := os.OpenFile(filepath.Join(dir, directory, "service.lock"), os.O_RDWR, 0)
		if err != nil {
			t.Fatal(err)
		}
		if err = lock(f); err != nil {
			f.Close()
			t.Fatal(err)
		}
		Error(Send, os.ErrPermission)
		time.Sleep(5 * time.Millisecond)
		f.Close()
		if !r.flush() || r.health().WriteFailures != 0 {
			t.Error("brief contention lost the record")
		}
		return 0
	})
	if !strings.Contains(exported(t, dir), `"permission"`) {
		t.Error("no terminal evidence")
	}
}

func TestExportRejectsExactSizesDisguisedAsBuckets(t *testing.T) {
	v := recordAt(time.Now())
	v.SizeBucket = 741
	if v.valid(Service) {
		t.Error("non-bucket metadata accepted")
	}
}

func TestWriterFailureReportedWithoutTheWriter(t *testing.T) {
	dir := t.TempDir()
	r := &recorder{dir: dir, role: Service, session: 1234, queue: make(chan entry, 1), store: &storage{dir, Service}, stop: make(chan struct{}), done: make(chan struct{})}
	done := make(chan struct{})
	close(done)
	r.queue <- entry{barrier: done}
	r.run()
	if !r.writerFailed.Load() {
		t.Fatal("no writer failure")
	}
	data := exported(t, dir)
	if !strings.Contains(data, `"Stage":"logger"`) || !strings.Contains(data, `"WriterFailed":true`) {
		t.Fatal("lost crash marker")
	}
}

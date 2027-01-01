package gui

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"flitkin/internal/diag"
	"flitkin/internal/i18n"
)

func TestLogExportFromSettings(t *testing.T) {
	original := i18n.Language()
	t.Cleanup(func() { i18n.SetLanguage(original) })
	for _, lang := range []i18n.Locale{i18n.Chinese, i18n.English} {
		i18n.SetLanguage(lang)
		dir, output := t.TempDir(), t.TempDir()
		calls := 0
		s := &panel{openDialog: func(opts mygo.OpenDialogOptions) ([]string, error) {
			calls++
			if !opts.Directory || opts.Title != i18n.Text("diagnostics.folder") {
				t.Fatal("wrong picker")
			}
			switch calls {
			case 1:
				return nil, nil
			case 2:
				return nil, errors.New("example")
			default:
				return []string{output}, nil
			}
		}}
		v := ui.NewTester(s.diagnosticExport, 320, 420)
		result := diag.Run(dir, diag.Desktop, func() int {
			for _, state := range []exportState{noExport, failedLogs, savedLogs} {
				must(t, v.Click(i18n.Text("diagnostics.export")))
				v.Frame()
				if s.logs != state {
					t.Fatalf("got %v want %v", s.logs, state)
				}
			}
			if !v.HasText(i18n.Text("diagnostics.saved")) {
				t.Errorf("missing export feedback")
			}
			return 0
		})
		files, err := filepath.Glob(filepath.Join(output, "FlitKin-Diagnostics-*.jsonl"))
		if result != 0 || err != nil || len(files) != 1 {
			t.Fatal("exported more than one file or none")
		}
		info, err := os.Stat(files[0])
		if err != nil || info.Size() == 0 {
			t.Fatal("missing log")
		}
	}
}

func TestSnapshotBackoffResetsAfterRecovery(t *testing.T) {
	var delay time.Duration
	for _, seconds := range []time.Duration{1, 2, 4, 5, 5, 5} {
		delay = snapshotDelay(delay, true)
		if delay != seconds*time.Second {
			t.Fatalf("unexpected retry %v", delay)
		}
	}
	if snapshotDelay(delay, false) != time.Second {
		t.Fatal("recovery did not restore normal polling")
	}
}

func TestPartialLogExportKeepsFileAndNoticeStable(t *testing.T) {
	dir, out := t.TempDir(), t.TempDir()
	var tasks queuedAsyncTasks
	s := &panel{taskRunner: tasks.runner, openDialog: func(mygo.OpenDialogOptions) ([]string, error) { return []string{out}, nil }}
	diag.Run(dir, diag.Desktop, func() int {
		v := ui.NewTester(s.diagnosticExport, 360, 420)
		v.Advance(300 * time.Millisecond)
		header := ui.Rect{X: 0, Y: 0, W: 350, H: 38}
		before := cloneRGBA(v.Image())
		must(t, v.Click(i18n.Text("diagnostics.export")))
		for range 2 {
			v.Frame()
			if s.logs != savingLogs {
				t.Fatal("not busy")
			}
			assertRectPixelsEqual(t, "header", before, v.Image(), header)
			v.Advance(16 * time.Millisecond)
		}
		must(t, os.MkdirAll(filepath.Join(dir, "Diagnostics-v1"), 0700))
		must(t, os.WriteFile(filepath.Join(dir, "Diagnostics-v1", "service-0.jsonl"), []byte("invalid\n"), 0600))
		if !tasks.flushOne() {
			t.Fatal("missing export")
		}
		v.Frame()
		if !v.HasText(i18n.Text("diagnostics.partial")) {
			t.Fatal("missing partial export warning")
		}
		assertRectPixelsEqual(t, "header", before, v.Image(), header)
		files, err := os.ReadDir(out)
		if err != nil || len(files) != 1 {
			t.Fatal("lost usable rows")
		}
		return 0
	})
}

type unavailableLogService struct{ fakeService }

func (*unavailableLogService) CheckpointDiagnostics() error { return errors.New("private-marker") }

func TestCheckpointFailureVisibleInSavedAttachment(t *testing.T) {
	dir, out := t.TempDir(), t.TempDir()
	s := &panel{d: &unavailableLogService{}, openDialog: func(mygo.OpenDialogOptions) ([]string, error) { return []string{out}, nil }}
	diag.Run(dir, diag.Desktop, func() int {
		s.exportLogs()
		if s.logs != partialLogs {
			t.Fatal("unreachable daemon reported as complete")
		}
		return 0
	})
	files, err := os.ReadDir(out)
	must(t, err)
	if len(files) != 1 {
		t.Fatal("missing usable export")
	}
	raw, err := os.ReadFile(filepath.Join(out, files[0].Name()))
	must(t, err)
	if !bytes.Contains(raw, []byte(`"CheckpointFailed":true`)) || !bytes.Contains(raw, []byte(`"Status":"partial"`)) || bytes.Contains(raw, []byte("private-marker")) {
		t.Error("attachment missing partial checkpoint status or leaked error")
	}
}

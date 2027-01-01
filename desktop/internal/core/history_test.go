package core

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestHistoryStorage(t *testing.T) {
	root := t.TempDir()
	d, err := loadDesktop(root)
	must(t, err)
	p := device{Name: "手机", Pin: strings.Repeat("b", 64), IP: "192.168.1.2", Discovery: "test-credential"}
	must(t, d.save(p))
	path := filepath.Join(root, "照片.jpg")
	must(t, os.WriteFile(path, nil, 0600))
	now := time.Now()
	t.Run("writers", func(t *testing.T) {
		for i := range 8 {
			t.Run(fmt.Sprint(i), func(t *testing.T) {
				t.Parallel()
				r := transfer{Direction: sent, Name: "照片.jpg", Path: path, Pin: p.Pin, Peer: p.Name, Status: confirmed, At: now.Add(time.Duration(i) * time.Second), ElapsedMillis: int64(i) * 1000}
				must(t, d.saveTransfer(&r))
				if strings.Contains(readText(filepath.Join(d.dir, "history", r.id)), p.Discovery) {
					t.Fatal("stored discovery key")
				}
			})
		}
	})
	d, err = loadDesktop(root)
	must(t, err)
	list, err := d.devices()
	must(t, err)
	if len(list) != 1 || list[0] != p {
		t.Fatal("history mixed with device files")
	}
	must(t, os.WriteFile(filepath.Join(d.dir, "history", "broken.json"), []byte("{"), 0600))
	rows, err := d.history()
	if err == nil || len(rows) != 8 || rows[0].ElapsedMillis != 7000 || rows[7].ElapsedMillis != 0 {
		t.Fatal("corrupt record hid valid rows")
	}
	other, err := loadDesktop(t.TempDir())
	must(t, err)
	rows, err = other.history()
	must(t, err)
	if len(rows) != 0 {
		t.Fatal("mixed identities")
	}
}

func TestRecordedFailureAndCancellation(t *testing.T) {
	d, err := loadDesktop(t.TempDir())
	must(t, err)
	p := device{Name: "手机", Pin: strings.Repeat("c", 64), Discovery: "private-key"}
	var active transfer
	r, err := d.sendRecorded(t.Context(), p, filepath.Join(t.TempDir(), "missing.png"), func(r transfer) { active = r }, nil)
	if err == nil || active.Name != "missing.png" || active.Status != "" || r.Status != failed || r.Reason == "" || !r.missing {
		t.Fatal("missing failure")
	}
	must(t, r.saveErr)
	if strings.Contains(readText(filepath.Join(d.dir, "history", r.id)), p.Discovery) {
		t.Fatal("credential stored")
	}
	rows, err := d.history()
	must(t, err)
	if len(rows) != 1 || rows[0].Status != failed {
		t.Fatal("not persisted")
	}
	for _, tc := range []struct {
		err  error
		want string
	}{
		{errors.New("cancelled"), stopped}, {errReceipt, uncertain}, {nil, confirmed},
	} {
		r := transfer{Path: active.Path}
		r.finish(receipt{name: "renamed.png"}, tc.err, true)
		if r.Status != tc.want || r.Status == uncertain && r.Reason == "" {
			t.Fatal("cancellation changed delivery state", r.Status)
		}
	}
}

func (d *desktop) history() ([]transfer, error) {
	var rows []transfer
	err := d.walkHistory(context.Background(), func(r transfer) error { rows = append(rows, r); return nil })
	slices.SortFunc(rows, func(a, b transfer) int {
		if diff := b.At.Compare(a.At); diff != 0 {
			return diff
		}
		return strings.Compare(a.id, b.id)
	})
	return rows, err
}

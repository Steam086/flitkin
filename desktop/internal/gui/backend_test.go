package gui

import (
	"context"
	"fmt"
	"net"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"flitkin/internal/api"
	"flitkin/internal/share"
)

type fakeService struct {
	api.Service
	list []device
	rows []api.Transfer
	dir  string
	job  api.Job
}

func testBackend(t *testing.T) *fakeService { return &fakeService{dir: t.TempDir()} }

func TestSnapshotDropsRetiredDeviceState(t *testing.T) {
	s := newPanel(t.Context(), testBackend(t))
	p := device{Pin: "example"}
	s.applySnapshot(api.Snapshot{Devices: []device{p}, States: map[string]api.Presence{p.Pin: {Online: true}}})
	if !s.states[p.Pin].online {
		t.Fatal("missing live status")
	}
	s.remoteRoots = map[string]api.FolderPage{p.Pin: {}}
	s.applySnapshot(api.Snapshot{})
	s.applySnapshot(api.Snapshot{Devices: []device{p}})
	if _, ok := s.states[p.Pin]; ok || len(s.remoteRoots) != 0 {
		t.Fatal("a new pairing inherited retired connection state")
	}
}

func (d *fakeService) saveTransfer(r *transfer) error {
	r.ID = fmt.Sprintf("%d.json", len(d.rows))
	d.rows = append([]api.Transfer{api.Transfer(*r)}, d.rows...)
	return nil
}

func (d *fakeService) History() ([]api.Transfer, error) { return slices.Clone(d.rows), nil }

func (d *fakeService) Delete(ids []string) (map[string]bool, error) {
	ok := map[string]bool{}
	d.rows = slices.DeleteFunc(d.rows, func(r api.Transfer) bool {
		if !slices.Contains(ids, r.ID) {
			return false
		}
		ok[r.ID] = true
		return true
	})
	return ok, nil
}

func (d *fakeService) Forget(pin string) error {
	d.list = slices.DeleteFunc(d.list, func(p device) bool { return p.Pin == pin })
	return nil
}

func (d *fakeService) Submit(pin string, files []api.File, wait bool) (string, error) {
	f := files[0]
	r := transfer{Pin: pin, Name: filepath.Base(f.Path), Path: f.Path, Temporary: f.Temporary, At: time.Now(), Status: failed, Direction: sent, Reason: "未配对"}
	d.saveTransfer(&r)
	d.job = api.Job{Done: true, Error: r.Reason, Results: []api.Transfer{api.Transfer(r)}}
	return "test", nil
}

func (d *fakeService) Job(string, int) (api.Job, error) { return d.job, nil }

func (d *fakeService) Share(ctx context.Context, q api.ShareRequest) (api.ShareSession, error) {
	return share.Start(ctx, &net.IPNet{IP: net.ParseIP(q.IP), Mask: net.CIDRMask(8, 32)}, q)
}

type observer struct {
	api.Service
	reads int
}

func (o *observer) Job(id string, offset int) (api.Job, error) {
	o.reads++
	if id != "in-flight" || offset != 0 {
		return api.Job{}, fmt.Errorf("unexpected request %q at %d", id, offset)
	}
	r := api.Transfer{ID: "out", Direction: api.Sent, Name: "file.zip", Status: api.Confirmed}
	return api.Job{ID: id, Count: 1, Done: true, Results: []api.Transfer{r}}, nil
}

func TestReopenFollowsExistingJobOnce(t *testing.T) {
	service := &observer{}
	s := &panel{ctx: t.Context(), d: service, states: map[string]presence{}}
	state := api.Snapshot{Running: "in-flight"}
	s.applySnapshot(state)
	s.applySnapshot(state)
	if service.reads != 1 || s.sending != nil || len(s.rows) != 1 || s.rows[0].ID != "out" || s.listNote.label == nil || s.listNote.label() != "对方已接收  ·  file.zip" {
		t.Fatalf("unexpected completion: %d reads, %d records", service.reads, len(s.rows))
	}
}

func (d *fakeService) SetRoute(pin, mode string) error {
	for i, p := range d.list {
		if p.Pin == pin {
			d.list[i].Policy = mode
			return nil
		}
	}
	return fmt.Errorf("unknown phone")
}

func (d *fakeService) Diagnose(ctx context.Context, pin string, tail bool) (api.Diagnostic, error) {
	if !tail {
		return api.Diagnostic{Origin: "fk:route.lan", Micros: 1400, At: time.Now()}, nil
	}
	return api.Diagnostic{PhoneIP: "100.64.0.17", DesktopIP: "100.64.0.9", PhoneNode: "phone-proxy", DesktopNode: "pc", Path: "direct", Micros: 7200, At: time.Now()}, nil
}

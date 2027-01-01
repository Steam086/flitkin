package core

import (
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"flitkin/internal/api"
)

func TestSlowBatchPreparationDoesNotBlockReconnectOrRevocation(t *testing.T) {
	e, p, _ := tailFixture(t)
	e.cache = t.TempDir()
	path := filepath.Join(e.cache, "staged.txt")
	must(t, os.WriteFile(path, []byte("private"), 0600))
	req := api.Batch{Kind: api.Send, Wait: true, Files: []api.File{{Path: path, Temporary: true}}}
	started, release := make(chan struct{}), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	defer unblock()
	result := make(chan error, 1)
	go func() {
		_, err := e.submitBatch(p.Pin, req, func(name string) (os.FileInfo, error) {
			close(started)
			<-release
			return os.Lstat(name)
		})
		result <- err
	}()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("batch did not start")
	}

	timer := time.AfterFunc(3*time.Second, unblock)
	defer timer.Stop()
	_, err := e.Snapshot()
	must(t, err)
	must(t, e.Reconnect(p.Pin))
	if _, err := e.SubmitBatch(p.Pin, req); api.Code(err) != "TRANSFER_BUSY" {
		t.Fatalf("reservation not exclusive: %v", err)
	}
	e.WhileIdle(func() { t.Fatal("daemon updated during staging") })
	must(t, e.Forget(p.Pin))
	if !timer.Stop() {
		t.Fatal("snapshot, reconnect or unpair waited for disk I/O")
	}
	unblock()
	if err := <-result; api.Code(err) != "ACCESS_REVOKED" {
		t.Fatalf("committed stale job: %v", err)
	}
	jobs, err := e.Jobs()
	must(t, err)
	if len(jobs) != 0 {
		t.Fatalf("uncommitted batch visible: %v", jobs)
	}
	idle := false
	e.WhileIdle(func() { idle = true })
	if !idle {
		t.Fatal("batch slot never released")
	}
	entries, err := os.ReadDir(filepath.Join(e.cache, "FlitKin", "archives-v1"))
	must(t, err)
	if len(entries) != 0 {
		t.Fatal("failed submission left hard links behind")
	}
	data, err := os.ReadFile(path)
	must(t, err)
	if string(data) != "private" {
		t.Fatal("submission changed its source")
	}
}

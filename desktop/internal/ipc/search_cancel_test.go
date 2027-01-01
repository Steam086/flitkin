package ipc

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"flitkin/internal/api"
)

type drainingSearch struct {
	api.Service
	interrupted, release chan struct{}
}

func (s drainingSearch) Search(ctx context.Context, _ string, _ api.RemoteRequest, _ <-chan string, emit func(api.SearchUpdate) error) error {
	if err := emit(api.SearchUpdate{Query: "first"}); err != nil {
		return err
	}
	<-ctx.Done()
	close(s.interrupted)
	_ = emit(api.SearchUpdate{Query: "late"})
	<-s.release
	return ctx.Err()
}

func TestCancelSearchWaitsForDaemonBeforeLocate(t *testing.T) {
	dir, err := os.MkdirTemp("", "ll-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	l, err := Listen(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	service := drainingSearch{interrupted: make(chan struct{}), release: make(chan struct{})}
	server, stop := context.WithCancel(t.Context())
	defer stop()
	go l.Serve(server, service)
	cl, err := New(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	updates := make(chan string, 2)
	go func() {
		done <- cl.Search(ctx, "pin", api.RemoteRequest{Op: "search"}, nil, func(u api.SearchUpdate) error {
			updates <- u.Query
			cancel()
			return ctx.Err()
		})
	}()
	select {
	case <-service.interrupted:
	case <-time.After(2 * time.Second):
		close(service.release)
		t.Fatal("server did not receive cancellation")
	}
	select {
	case err := <-done:
		close(service.release)
		t.Fatalf("client released before daemon: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	close(service.release)
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) || len(updates) != 1 || <-updates != "first" {
			t.Fatal("cancelled search emitted stale data", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("client remained blocked after daemon exit")
	}
}

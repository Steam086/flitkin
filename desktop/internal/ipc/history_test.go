package ipc

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"flitkin/internal/api"
)

type historyFixture struct {
	fixture
	rows    []api.Transfer
	partial bool
	drain   chan struct{}
}

func (f historyFixture) History() ([]api.Transfer, error) {
	rows := slices.Clone(f.rows)
	slices.SortFunc(rows, api.CompareHistory)
	return rows, nil
}
func (f historyFixture) WalkHistory(ctx context.Context, visit func(api.Transfer) error) error {
	for _, r := range f.rows {
		if err := visit(r); err != nil {
			return err
		}
	}
	if f.drain != nil {
		<-ctx.Done()
		close(f.drain)
		return ctx.Err()
	}
	if f.partial {
		return errors.New("partial")
	}
	return nil
}
func serveHistory(t *testing.T, f historyFixture) *Client {
	t.Helper()
	dir := t.TempDir()
	l, err := Listen(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	finished := make(chan struct{})
	go func() { defer close(finished); l.Serve(ctx, f) }()
	t.Cleanup(func() { cancel(); l.Close(); <-finished })
	cl, err := New(dir)
	if err != nil {
		t.Fatal(err)
	}
	return cl
}

func TestHistoryFrames(t *testing.T) {
	f := historyFixture{partial: true}
	for i := range historyBatch*3 + 19 {
		f.rows = append(f.rows, api.Transfer{ID: strconv.Itoa(i), At: time.Unix(int64(i%3), 0), Size: int64(i), Name: "document 🗂"})
	}
	f.rows[2].Reason = strings.Repeat("x", historyBytes+1)
	cl := serveHistory(t, f)
	legacy, err := cl.call(request{Op: "history"})
	if err != nil || legacy.MoreHistory || len(legacy.Records) != len(f.rows) {
		t.Fatal(err, len(legacy.Records))
	}
	sorted, err := cl.History()
	if err == nil || err.Error() != "partial" || !slices.EqualFunc(sorted, legacy.Records, func(a, b api.Transfer) bool {
		return a.ID == b.ID && a.Reason == b.Reason && a.Name == b.Name && a.At.Equal(b.At)
	}) {
		t.Fatal("valid rows or warning lost", len(sorted), err)
	}
	if sorted[0].ID != "101" || sorted[len(sorted)-1].ID != "99" {
		t.Fatal("unstable ties", sorted[0].ID, sorted[len(sorted)-1].ID)
	}
	c, err := cl.open(t.Context(), request{Op: "history", StreamHistory: true})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	for i, want := range []int{2, 1, historyBatch, historyBatch, historyBatch, 16} {
		r, e := c.read()
		if len(r.Records) != want || r.MoreHistory != (i < 5) || (e != nil) != (i == 5) {
			t.Fatal(i, len(r.Records), e)
		}
	}
}

func TestHistoryLegacy(t *testing.T) {
	dir := t.TempDir()
	l, err := Listen(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	cl, err := New(dir)
	if err != nil {
		t.Fatal(err)
	}
	server := make(chan error, 1)
	go func() {
		c, e := l.Accept()
		if e != nil {
			server <- e
			return
		}
		defer c.Close()
		var req struct{ Op string }
		if e = json.NewDecoder(c).Decode(&req); e == nil && req.Op == "history" {
			_, e = c.Write([]byte(`{"Records":[{"ID":"legacy"}],"ID":"","Name":"","Code":""}` + "\n"))
		}
		server <- e
	}()
	rows, err := cl.History()
	if e := <-server; e != nil || err != nil || len(rows) != 1 || rows[0].ID != "legacy" {
		t.Fatal(err, e, len(rows))
	}
}

func TestHistoryStop(t *testing.T) {
	f := historyFixture{rows: make([]api.Transfer, historyBatch+1), drain: make(chan struct{})}
	cl := serveHistory(t, f)
	stop := errors.New("stop")
	calls := 0
	err := cl.WalkHistory(t.Context(), func(api.Transfer) error { calls++; return stop })
	if err != stop || calls != 1 {
		t.Fatal(err, calls)
	}
	select {
	case <-f.drain:
	case <-time.After(2 * time.Second):
		t.Fatal("daemon did not release the history walk")
	}
}

func TestHistoryEmpty(t *testing.T) {
	cl := serveHistory(t, historyFixture{})
	rows, err := cl.History()
	if err != nil || len(rows) != 0 {
		t.Fatal(err, len(rows))
	}
}

func TestHistoryWriteFailureEndsStream(t *testing.T) {
	client, server := net.Pipe()
	defer server.Close()
	client.Close()
	f := historyFixture{rows: make([]api.Transfer, historyBatch+1)}
	if _, err, connected := sendHistory(t.Context(), server, f); err == nil || connected {
		t.Fatal("attempted a second write to a failed stream", err)
	}
}

type historyThumbnailFixture struct{ thumbnailFixture }

func (f historyThumbnailFixture) HistoryThumbnails(ctx context.Context, ids []string) ([][]byte, error) {
	if len(ids) == 1 && ids[0] == "slow" {
		close(f.started)
		<-ctx.Done()
		close(f.canceled)
		return nil, ctx.Err()
	}
	out := make([][]byte, len(ids))
	for i, id := range ids {
		out[i] = []byte(id)
	}
	return out, nil
}

func TestHistoryThumbnailsIPC(t *testing.T) {
	old := serveHistory(t, historyFixture{})
	if _, err := old.HistoryThumbnails(t.Context(), []string{"one.json"}); api.Code(err) != "UNSUPPORTED_CAPABILITY" {
		t.Fatal("missing old daemon fallback", err)
	}
	dir := t.TempDir()
	l, err := Listen(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	ctx, stop := context.WithTimeout(t.Context(), 3*time.Second)
	defer stop()
	f := historyThumbnailFixture{thumbnailFixture{started: make(chan struct{}), canceled: make(chan struct{})}}
	go l.Serve(ctx, f)
	cl, err := New(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, ids := range [][]string{nil, make([]string, api.HistoryThumbnailLimit+1)} {
		if _, err := cl.HistoryThumbnails(ctx, ids); api.Code(err) != "INVALID_REQUEST" {
			t.Fatal("accepted invalid batch", err)
		}
	}
	images, err := cl.HistoryThumbnails(ctx, []string{"one.json", "two.json"})
	if err != nil || len(images) != 2 || string(images[0]) != "one.json" || string(images[1]) != "two.json" {
		t.Fatal(images, err)
	}
	read, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := cl.HistoryThumbnails(read, []string{"slow"})
		done <- err
	}()
	select {
	case <-f.started:
		cancel()
	case <-ctx.Done():
		t.Fatal("request never started")
	}
	select {
	case <-f.canceled:
		if err := <-done; err == nil {
			t.Fatal("canceled request succeeded")
		}
	case <-ctx.Done():
		t.Fatal("client disconnect did not stop history thumbnail work")
	}
}

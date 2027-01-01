package core

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"flitkin/internal/api"
	"flitkin/internal/files"
	"flitkin/internal/i18n"
)

func TestInboxThumbnailsOnlyForRecentReceipts(t *testing.T) {
	var img bytes.Buffer
	must(t, png.Encode(&img, image.NewRGBA(image.Rect(0, 0, 12, 8))))
	path := filepath.Join(t.TempDir(), "snow.png")
	must(t, os.WriteFile(path, img.Bytes(), 0600))
	item := api.Transfer{ID: "receipt", Path: path, Name: "snow.png", Size: int64(img.Len()), Direction: api.Received, Status: api.Confirmed}
	e := &Engine{d: &desktop{}, last: &item}
	read := func(id string) [][]byte {
		t.Helper()
		v, err := e.InboxThumbnails(t.Context(), id)
		must(t, err)
		return v
	}
	check := func(id string) {
		t.Helper()
		v := read(id)
		if len(v) != 1 {
			t.Fatalf("missing thumbnail for %s", id)
		}
		_, err := jpeg.DecodeConfig(bytes.NewReader(v[0]))
		must(t, err)
	}
	check("single:receipt")
	for _, change := range []func(*api.Transfer){
		func(f *api.Transfer) { f.Missing = true },
		func(f *api.Transfer) { f.Direction = api.Sent },
		func(f *api.Transfer) { f.Status = "" },
	} {
		other := item
		change(&other)
		e.last = &other
		if v := read("single:receipt"); len(v) != 1 || len(v[0]) != 0 {
			t.Fatal("read a missing, outbound or unconfirmed file")
		}
	}
	e.last = &item
	link := filepath.Join(filepath.Dir(path), "link.png")
	if os.Symlink(path, link) == nil {
		item.Path = link
		if v := read("single:receipt"); len(v) != 1 || len(v[0]) != 0 {
			t.Fatal("followed a symlink in a receipt")
		}
		item.Path = path
	}
	for _, id := range []string{"", "single:", "receipt", path, "single:" + path} {
		if len(read(id)) != 0 {
			t.Fatal("accepted an unknown receipt")
		}
	}
	item.BatchID = "winter"
	e.d.arrivals.recent = []api.InboxNotice{{ID: item.BatchID, Samples: []api.Transfer{item}}}
	if len(read("single:receipt")) != 0 {
		t.Fatal("used a batch member as a standalone receipt")
	}
	check(item.BatchID)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if data, err := e.InboxThumbnails(ctx, item.BatchID); err != context.Canceled || len(data) != 0 {
		t.Fatal("did not stop canceled work", err)
	}
	must(t, os.WriteFile(path, append(img.Bytes(), 0), 0600))
	if v := read(item.BatchID); len(v) != 1 || len(v[0]) != 0 {
		t.Fatal("read a resized file")
	}
	e.d.arrivals.forget(map[string]bool{item.ID: true})
	if len(read(item.BatchID)) != 0 {
		t.Fatal("returned forgotten samples")
	}
}

func TestInboxPublishFailureIsNotANetworkOutage(t *testing.T) {
	err := fmt.Errorf("prepare download: %w", api.Fail("INBOX_UNWRITABLE", "private path"))
	if !inboxUnavailable(err) || inboxProblem(err) != i18n.Wire("inbox.folder") {
		t.Fatal("local publish failure lost its actionable, path-free message")
	}
}

func TestInboxFeedbackBatch(t *testing.T) {
	for _, extended := range []bool{false, true} {
		t.Run(fmt.Sprint(extended), func(t *testing.T) {
			f := newBatchFixture(t)
			job := newOutgoing(5)
			dir := t.TempDir()
			paths := make([]string, 5)
			for i := range paths {
				name := fmt.Sprintf("%d.pdf", i)
				paths[i] = filepath.Join(dir, name)
				must(t, os.WriteFile(paths[i], []byte("ab"), 0600))
				job.headers[i], _ = files.Metadata(name, 2)
			}
			var done <-chan error
			for i, path := range paths {
				if job.stream == nil {
					job.stream, done = f.connect(extended)
				}
				job.index = i
				_, err := f.d.send(t.Context(), f.peer, path, nil, nil, job)
				must(t, err)
				if job.stream == nil {
					must(t, <-done)
				}
				active, events := f.d.arrivals.snapshot()
				if i < 4 {
					if len(events) != 0 || extended && (active == nil || active.Done != int64((i+1)*2)) {
						t.Fatal(active, events)
					}
					continue
				}
				if active != nil || len(events) != 1 {
					t.Fatal(active, events)
				}
				n := events[0]
				if n.Saved != 5 || n.Bytes != 10 || n.Total != 10 || n.Problem != "" || len(n.Samples) != 3 {
					t.Fatal(n)
				}
				rows, err := f.d.history()
				must(t, err)
				for _, r := range rows {
					if r.BatchID != n.ID || r.BatchID == "" {
						t.Fatal(r)
					}
				}
			}
		})
	}
}

func TestInboxDisconnectedAfterFirstReceipt(t *testing.T) {
	f := newBatchFixture(t)
	path := filepath.Join(t.TempDir(), "one.pdf")
	must(t, os.WriteFile(path, []byte("123"), 0600))
	job := newOutgoing(2)
	job.headers[0], _ = files.Metadata("one.pdf", 3)
	job.headers[1], _ = files.Metadata("two.pdf", 20)
	c, done := f.connect(true)
	job.stream = c
	_, err := f.d.send(t.Context(), f.peer, path, nil, nil, job)
	must(t, err)
	c.Close()
	if <-done == nil {
		t.Fatal("expected interrupted second file")
	}
	active, events := f.d.arrivals.snapshot()
	if active != nil || len(events) != 1 {
		t.Fatal(active, events)
	}
	n := events[0]
	if n.Problem == "" || n.Saved != 1 || n.Count != 2 || n.Bytes != 3 || n.Total != 23 || len(n.Samples) != 1 || n.Samples[0].Name != "one.pdf" {
		t.Fatal(n)
	}
}

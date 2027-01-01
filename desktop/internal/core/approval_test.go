package core

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"flitkin/internal/api"
	"flitkin/internal/files"
)

func temporaryInbox(t *testing.T) (batchFixture, *Engine) {
	t.Helper()
	f := newBatchFixture(t)
	f.peer.setTrust(false)
	must(t, f.d.save(f.peer))
	return f, &Engine{d: f.d}
}

func TestApprovalDisconnectAndRetry(t *testing.T) {
	f, engine := temporaryInbox(t)
	shown := make(chan context.Context, 1)
	engine.OnOffer(func(ctx context.Context) { shown <- ctx })
	header, err := files.Metadata("note.txt", 1)
	must(t, err)
	offer := func(extended bool) (*channel, <-chan error) {
		t.Helper()
		c, done := f.connect(extended)
		t.Cleanup(func() { c.Close() })
		must(t, c.SetDeadline(time.Now().Add(3*time.Second)))
		wire := fileOffer(header)
		if extended {
			wire = append(wire, make([]byte, 16)...)
		}
		_, err := c.Write(wire)
		must(t, err)
		return c, done
	}
	prompt := func() (*api.Offer, context.Context) {
		t.Helper()
		select {
		case wait := <-shown:
			if req := f.d.requests.snapshot(); req != nil {
				return req, wait
			}
			t.Fatal("missing pending request")
		case <-time.After(2 * time.Second):
			t.Fatal("no approval prompt")
		}
		return nil, nil
	}

	c, done := offer(true)
	first, wait := prompt()
	must(t, c.Close())
	select {
	case err := <-done:
		if err == nil || wait.Err() == nil || f.d.requests.snapshot() != nil {
			t.Fatal("abandoned offer survived disconnect", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("disconnect waited for the approval timeout")
	}

	c, done = offer(false)
	second, wait := prompt()
	if api.Code(engine.Decide(first.ID, true)) != "OFFER_EXPIRED" || f.d.requests.snapshot() != second {
		t.Fatal("late approval reached a replacement request")
	}
	other, busy := offer(true)
	if !replyByte(other, receiverBusy) || <-busy == nil || f.d.requests.snapshot() != second {
		t.Fatal("concurrent request displaced the active prompt")
	}
	must(t, engine.Decide(second.ID, false))
	if !replyByte(c, declined) || <-done == nil || wait.Err() == nil || f.d.requests.snapshot() != nil {
		t.Fatal("decline did not end the request")
	}
	c, done = offer(false)
	_, wait = prompt()
	_, err = c.Write([]byte{42})
	must(t, err)
	if !errors.Is(<-done, errManifest) || wait.Err() == nil || f.d.requests.snapshot() != nil {
		t.Fatal("premature payload left an actionable request")
	}
	if active, recent := f.d.arrivals.snapshot(); active != nil || len(recent) != 0 {
		t.Fatal("unapproved transfer reached the inbox")
	}
}

func TestApprovalBatchHandoff(t *testing.T) {
	for _, mode := range []string{"legacy", "extended"} {
		t.Run(mode, func(t *testing.T) {
			f, engine := temporaryInbox(t)
			var prompts atomic.Int32
			engine.OnOffer(func(context.Context) {
				prompts.Add(1)
				if req := f.d.requests.snapshot(); req != nil {
					engine.Decide(req.ID, len(req.Files) == 2)
				}
			})
			extended := mode == "extended"
			data := []byte("first byte matters")
			if extended {
				data = bytes.Repeat([]byte{42}, api.ResumeMin)
			}
			dir := t.TempDir()
			names := []string{"data.bin", "empty.txt"}
			job := newOutgoing(len(names))
			for i, body := range [][]byte{data, nil} {
				must(t, os.WriteFile(filepath.Join(dir, names[i]), body, 0600))
				header, err := files.Metadata(names[i], int64(len(body)))
				must(t, err)
				job.headers[i] = header
			}
			var done <-chan error
			for i, name := range names {
				if !extended || i == 0 {
					job.stream, done = f.connect(extended)
				}
				job.index = i
				r, err := f.d.send(t.Context(), f.peer, filepath.Join(dir, name), nil, nil, job)
				must(t, err)
				if r.name != name || prompts.Load() != 1 || f.d.requests.snapshot() != nil {
					t.Fatal("lost payload or repeated approval", r.name, prompts.Load())
				}
				if !extended || i == 1 {
					must(t, <-done)
				}
			}
		})
	}
}

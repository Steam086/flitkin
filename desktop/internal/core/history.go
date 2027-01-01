package core

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"

	"flitkin/internal/api"
	"flitkin/internal/diag"
	fileops "flitkin/internal/files"
	"flitkin/internal/i18n"
	"flitkin/internal/privatefile"
)

type direction = string

const (
	received direction = api.Received
	sent     direction = api.Sent
)

type transfer struct {
	FileVersion      string `json:",omitempty"`
	BatchID          string `json:",omitempty"`
	Route            string `json:",omitempty"`
	Direction        direction
	At               time.Time
	Path, Name, Peer string
	Pin              string `json:",omitempty"`
	Size             int64
	ElapsedMillis    int64 `json:",omitempty"`
	Status           string
	Reason           string `json:",omitempty"`

	Temporary bool `json:",omitempty"`
	OneShot   bool `json:",omitempty"`

	id      string
	digest  string
	saveErr error
	missing bool
}

const (
	confirmed = api.Confirmed
	uncertain = api.Uncertain
	failed    = api.Failed
	stopped   = api.Stopped
)

func (r *transfer) finish(result receipt, err error, cancelled bool) {
	r.At = time.Now()
	switch {
	case err == nil:
		r.Status, r.Name, r.Size = confirmed, result.name, result.size
		r.ElapsedMillis = result.elapsed.Milliseconds()
	case errors.Is(err, errReceipt):
		r.Status, r.Reason = uncertain, errReceipt.Error()
	case cancelled:
		r.Status = stopped
	default:
		err = transferBusiness(err)
		r.Status, r.Reason = failed, err.Error()
		var pathErr *os.PathError
		var netErr *net.OpError
		switch {
		case errors.As(err, &pathErr):
			r.Reason = i18n.Wire("history.file")
		case errors.As(err, &netErr):
			r.Reason = i18n.Wire("history.network")
		}
	}
	r.missing = !fileops.Regular(r.Path)
}

// A history write failure must not trigger a duplicate delivery.
func (d *desktop) sendRecorded(ctx context.Context, p device, path string, begin func(transfer), update progress) (transfer, error) {
	return d.recordSend(ctx, p, path, false, begin, update, nil)
}

func (d *desktop) recordSend(ctx context.Context, p device, path string, temporary bool, begin func(transfer), update progress, batch *outgoing) (transfer, error) {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return transfer{}, err
	}
	r := transfer{Temporary: temporary, Direction: sent, Path: absolute, Name: filepath.Base(path), Peer: p.Name, Pin: p.Pin, Size: -1}
	var source os.FileInfo
	if batch != nil && batch.index < len(batch.sources) {
		source = batch.sources[batch.index]
	} else {
		source, _ = fileops.Snapshot(absolute)
	}
	if source != nil && source.Mode().IsRegular() {
		r.Size = source.Size()
		if !temporary {
			r.FileVersion = fileops.HistoryVersion(source)
		}
	}
	if begin != nil {
		begin(r)
	}
	result, err := d.send(ctx, p, absolute, update, func(via string) {
		r.Route = via
		if begin != nil {
			begin(r)
		}
	}, batch)
	r.finish(result, err, ctx.Err() != nil)
	if err == nil {
		r.digest = result.digest
	}
	r.saveErr = d.saveTransfer(&r)
	return r, err
}

func (d *desktop) saveTransfer(r *transfer) (result error) {
	defer func() {
		if result != nil {
			diag.Warn(diag.History, result)
		}
	}()
	dir := filepath.Join(d.dir, "history")
	pattern := r.At.UTC().Format(".20060102T150405.000000000-") + "*"
	f, err := privatefile.CreateTemp(dir, pattern)
	if os.IsNotExist(err) {
		if err := os.MkdirAll(dir, 0700); err != nil {
			return err
		}
		f, err = privatefile.CreateTemp(dir, pattern)
	}
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if !r.Temporary && r.FileVersion == "" && !r.missing {
		_, r.FileVersion = fileops.HistoryFile(r.Path, r.Size, r.At, "")
	}
	err = writeMetadata(f, r, maxHistoryRecord)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	r.id = filepath.Base(f.Name())[1:] + ".json"
	return os.Rename(f.Name(), filepath.Join(dir, r.id))
}

func (d *desktop) readTransfer(id string) (transfer, bool) {
	if !filepath.IsLocal(id) || filepath.Base(id) != id || !strings.HasSuffix(id, ".json") || strings.ContainsAny(id, `\:`) {
		return transfer{}, false
	}
	data, err := fileops.ReadPrivateRecord(filepath.Join(d.dir, "history", id), maxHistoryRecord)
	var r transfer
	if err != nil || json.Unmarshal(data, &r) != nil || r.At.IsZero() || !filepath.IsAbs(r.Path) ||
		r.Name == "" || (r.Direction != sent && r.Direction != received) ||
		(!r.OneShot && r.Direction == sent && !validPin(r.Pin)) {
		return transfer{}, false
	}
	r.id = id
	r.At = r.At.Local()
	return r, true
}

func (d *desktop) walkHistory(ctx context.Context, visit func(transfer) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	dir := filepath.Join(d.dir, "history")
	index, err := os.Open(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer index.Close()
	var warning error
	for {
		entries, readErr := index.ReadDir(256)
		for _, e := range entries {
			if err := ctx.Err(); err != nil {
				return err
			}
			if !e.Type().IsRegular() || !strings.HasSuffix(e.Name(), ".json") {
				continue
			}
			r, ok := d.readTransfer(e.Name())
			if !ok {
				warning = errors.New(i18n.Wire("history.partial"))
				continue
			}
			if err := visit(r); err != nil {
				return err
			}
		}
		if readErr != nil {
			if readErr != io.EOF {
				warning = errors.New(i18n.Wire("history.partial"))
			}
			break
		}
	}
	return warning
}

func (d *desktop) deleteRecord(r transfer) error {
	if r.saveErr != nil {
		return nil
	}
	if filepath.Base(r.id) != r.id || !strings.HasSuffix(r.id, ".json") {
		return errors.New(i18n.Wire("history.invalid"))
	}
	err := os.Remove(filepath.Join(d.dir, "history", r.id))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

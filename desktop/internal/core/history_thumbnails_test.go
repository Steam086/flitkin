package core

import (
	"bytes"
	"context"
	"image"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"flitkin/internal/api"
)

func TestHistoryThumbnailsUseOnlyUnchangedLocalRecords(t *testing.T) {
	d, err := loadDesktop(t.TempDir())
	must(t, err)
	e := &Engine{d: d}
	var pngData bytes.Buffer
	must(t, png.Encode(&pngData, image.NewRGBA(image.Rect(0, 0, 24, 16))))
	path := filepath.Join(t.TempDir(), "trip.png")
	must(t, os.WriteFile(path, pngData.Bytes(), 0600))
	save := func(dir, status string, temp bool) transfer {
		r := transfer{Direction: dir, Name: filepath.Base(path), Path: path, Pin: strings.Repeat("b", 64), Size: int64(pngData.Len()), At: time.Now(), Status: status, Temporary: temp}
		if dir == sent {
			r.Name = "trip (2).png"
		}
		must(t, d.saveTransfer(&r))
		return r
	}
	in, out := save(received, confirmed, false), save(sent, confirmed, false)
	temp, bad := save(sent, confirmed, true), save(received, failed, false)
	read := func(ids ...string) [][]byte {
		t.Helper()
		v, err := e.HistoryThumbnails(t.Context(), ids)
		must(t, err)
		return v
	}
	ids := []string{in.id, temp.id, out.id, bad.id, path, "../history/" + in.id, "unknown.json"}
	frames := read(ids...)
	if len(frames) != len(ids) {
		t.Fatal("lost history thumbnail positions", len(frames))
	}
	for i, b := range frames {
		if i == 0 || i == 2 {
			cfg, err := jpeg.DecodeConfig(bytes.NewReader(b))
			if err != nil || cfg.Width != 24 || cfg.Height != 16 || len(b) > thumbnailBytes {
				t.Fatal("missing or unbounded thumbnail", i, cfg, err)
			}
		} else if len(b) > 0 {
			t.Fatal("invalid history source was decoded", ids[i])
		}
	}
	if len(read(make([]string, api.HistoryThumbnailLimit+1)...)) != 0 {
		t.Fatal("accepted an oversized batch")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if frames, err := e.HistoryThumbnails(ctx, []string{in.id}); len(frames) > 0 || err != context.Canceled {
		t.Fatal("ignored cancellation", err)
	}
	must(t, d.deleteRecord(in))
	if b := read(in.id); len(b) != 1 || len(b[0]) != 0 {
		t.Fatal("read deleted record")
	}
	before, err := os.Stat(path)
	must(t, err)
	old := path + ".old"
	must(t, os.Rename(path, old))
	must(t, os.WriteFile(path, pngData.Bytes(), 0600))
	must(t, os.Chtimes(path, before.ModTime(), before.ModTime()))
	if b := read(out.id); len(b) != 1 || len(b[0]) > 0 {
		t.Fatal("accepted replacement with identical size and timestamp")
	}
	must(t, os.Remove(path))
	if os.Symlink(old, path) == nil {
		if b := read(out.id); len(b) != 1 || len(b[0]) > 0 {
			t.Fatal("followed a symlink")
		}
	}
}

func TestHistoryThumbnailRechecksSourceAfterOpening(t *testing.T) {
	var data bytes.Buffer
	must(t, png.Encode(&data, image.NewRGBA(image.Rect(0, 0, 10, 10))))
	for _, change := range []string{"legacy", "replaced", "forgotten"} {
		t.Run(change, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "source.png")
			must(t, os.WriteFile(path, data.Bytes(), 0600))
			r := api.Transfer{Path: path, Size: int64(data.Len()), At: time.Now()}
			if change == "legacy" {
				r.At = r.At.Add(-time.Hour)
			}
			lookups := 0
			images, err := localThumbnails(t.Context(), 2, func(i int) api.Transfer {
				if i == 1 {
					if change == "replaced" {
						must(t, os.Rename(path, path+".old"))
						must(t, os.WriteFile(path, data.Bytes(), 0600))
					}
					return api.Transfer{}
				}
				lookups++
				if lookups > 1 && change == "forgotten" {
					return api.Transfer{}
				}
				return r
			})
			must(t, err)
			if len(images) != 2 || len(images[0]) != 0 || change == "forgotten" && lookups != 2 {
				t.Fatal("published a stale file or record", lookups)
			}
		})
	}
}

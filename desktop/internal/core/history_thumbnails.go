package core

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"time"

	"flitkin/internal/api"
	"flitkin/internal/files"
)

func (e *Engine) HistoryThumbnails(ctx context.Context, ids []string) ([][]byte, error) {
	if len(ids) == 0 || len(ids) > api.HistoryThumbnailLimit || ctx.Err() != nil {
		return nil, ctx.Err()
	}
	return localThumbnails(ctx, len(ids), func(i int) api.Transfer {
		r, ok := e.d.readTransfer(ids[i])
		file := r.public()
		if !ok || !file.HasHistorySource() {
			return api.Transfer{}
		}
		return file
	})
}

func localThumbnails(ctx context.Context, count int, lookup func(int) api.Transfer) ([][]byte, error) {
	select {
	case thumbnailSlots <- struct{}{}:
		defer func() { <-thumbnailSlots }()
	default:
		return nil, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	rows := make([]api.Transfer, count)
	sources := make([]thumbnailSource, count)
	versions := make([]os.FileInfo, count)
	for i := range rows {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		r := lookup(i)
		if !api.Photo(r.Path) && api.VideoType(r.Path) == "" {
			continue
		}
		info, version := files.HistoryFile(r.Path, r.Size, r.At, r.FileVersion)
		if version == "" {
			continue
		}
		root, err := os.OpenRoot(filepath.Dir(r.Path))
		if err != nil {
			continue
		}
		sources[i] = folderEntry{info: info}.thumbnail(root)
		root.Close()
		if f := sources[i].file; f != nil {
			defer f.Close()
			rows[i], versions[i] = r, info
		}
	}
	decoder := nativeThumbnails(ctx, sources, mediaThumb)
	if decoder == nil {
		decoder = &thumbnailDecoder{}
	}
	defer decoder.close()
	out := make([][]byte, count)
	for i, src := range sources {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		out[i] = slices.Clone(decoder.extract(ctx, src).jpeg)
	}
	// A different file or a forgotten record must not inherit a late result.
	for i, data := range out {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if len(data) == 0 {
			continue
		}
		opened, err := files.SourceInfo(sources[i].file)
		now, statErr := files.Snapshot(rows[i].Path)
		if err != nil || statErr != nil || !files.SameSource(versions[i], opened) || !files.SameSource(versions[i], now) || lookup(i) != rows[i] {
			out[i] = nil
		}
	}
	return out, ctx.Err()
}

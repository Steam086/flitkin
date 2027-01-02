package core

import (
	"context"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"flitkin/internal/diag"
	"flitkin/internal/files"
	"flitkin/internal/i18n"
)

const (
	thumbnailBatch  byte = 7
	thumbnailPrefix      = "FKT1"
	thumbnailCount       = 12
	thumbnailEdge        = 320
	thumbnailBytes       = 64 << 10
)

var thumbnailSlots = make(chan struct{}, 2)

func readThumbnailIDs(r io.Reader) []string {
	var n [1]byte
	if _, err := io.ReadFull(r, n[:]); err != nil || n[0] == 0 || n[0] > thumbnailCount {
		return nil
	}
	ids := make([]string, n[0])
	var buf [64]byte
	for i := range ids {
		if _, err := io.ReadFull(r, n[:]); err != nil || n[0] == 0 || int(n[0]) > len(buf) {
			return nil
		}
		raw := buf[:n[0]]
		if _, err := io.ReadFull(r, raw); err != nil {
			return nil
		}
		for _, b := range raw {
			if !(b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9') {
				return nil
			}
		}
		ids[i] = string(raw)
		if slices.Contains(ids[:i], ids[i]) {
			return nil
		}
	}
	return ids
}

func (d *desktop) thumbnailEntries(pin string, parent folderEntry, ids []string) []folderEntry {
	wanted := make(map[string]int, len(ids))
	for i, id := range ids {
		wanted[id] = i
	}
	entries := make([]folderEntry, len(ids))
	d.pairs.Lock()
	defer d.pairs.Unlock()
	for _, v := range slices.Backward(d.browser.entries[pin]) {
		i, ok := wanted[v.id]
		if !ok {
			continue
		}
		d.browser.handleLookup(true)
		if v.grant != parent.grant || !v.info.Mode().IsRegular() ||
			v.relative != filepath.Join(parent.relative, v.info.Name()) {
			return nil
		}
		entries[i] = v
		delete(wanted, v.id)
		if len(wanted) == 0 {
			return entries
		}
	}
	for range wanted {
		d.browser.handleLookup(false)
	}
	return nil
}

func (d *desktop) thumbnailAllowed(pin string, g folderGrant, tail bool) bool {
	d.pairs.Lock()
	defer d.pairs.Unlock()
	p, err := d.folderPeer(pin)
	return err == nil && (!tail || p.Policy != "" && g.Tail) && (tail || p.Policy != "tail") &&
		slices.Contains(p.shared(), g)
}

type thumbnailSource struct {
	file *os.File
	ext  string
}

// Pin the demuxer to prevent playlist detection and external reads.
func movieFormat(ext string) string {
	switch ext {
	case "mp4", "mov", "m4v":
		return "mov"
	case "mkv", "webm":
		return "matroska"
	}
	if runtime.GOOS != "linux" {
		return ""
	}
	switch ext {
	case "3gp", "3gpp":
		return "mov"
	case "avi":
		return "avi"
	case "ts", "m2ts", "mts":
		return "mpegts"
	case "mpg", "mpeg":
		return "mpeg"
	}
	return ""
}

func (v folderEntry) thumbnail(root *os.Root) thumbnailSource {
	src, _ := v.mediaSource(root, mediaThumb)
	return src
}

func (v folderEntry) mediaKind() byte {
	switch strings.ToLower(filepath.Ext(v.info.Name())) {
	case ".jpg", ".jpeg", ".png", ".webp", ".gif", ".avif", ".heic", ".heif":
		return mediaImage
	case ".mp4", ".mov", ".m4v", ".mkv", ".webm", ".3gp", ".3gpp", ".avi", ".ts", ".m2ts", ".mts", ".mpg", ".mpeg":
		return mediaVideo
	}
	return 0
}

func (v folderEntry) mediaSource(root *os.Root, variant mediaVariant) (thumbnailSource, byte) {
	ext := strings.TrimPrefix(strings.ToLower(filepath.Ext(v.info.Name())), ".")
	var empty thumbnailSource
	if !thumbnailAvailable(v.info) {
		return empty, mediaNotLocal
	}
	switch v.mediaKind() {
	case mediaImage:
		if v.info.Size() > imageSourceBytes {
			return empty, mediaTooLarge
		}
		if config, _ := portableImageDecoder(ext); runtime.GOOS != "darwin" && config == nil {
			return empty, mediaUnsupported
		}
	case mediaVideo:
		if variant == mediaDetail || movieFormat(ext) == "" || runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
			return empty, mediaUnsupported
		}
		if v.info.Size() > 64<<30 {
			return empty, mediaTooLarge
		}
	default:
		return empty, mediaUnsupported
	}
	if v.info.Size() < 12 {
		return empty, mediaDecodeFailed
	}
	status := mediaStale
	f, err := v.open(root, func(info os.FileInfo) bool {
		if thumbnailAvailable(info) {
			return true
		}
		status = mediaNotLocal
		return false
	})
	if err != nil {
		return empty, status
	}
	return thumbnailSource{f, ext}, mediaOK
}

func (v folderEntry) stillShared(g folderGrant, parent folderEntry, f *os.File) bool {
	now, err := f.Stat()
	if err != nil || !files.SameSource(v.info, now) {
		return false
	}
	root, err := openFolder(g, parent)
	if err != nil {
		return false
	}
	defer root.Close()
	listed, err := root.Lstat(v.info.Name())
	return err == nil && v.matches(listed)
}

func (d *desktop) serveMedia(ctx context.Context, c net.Conn, root *os.Root, p device, g folderGrant, parent folderEntry, tail bool, ids []string, op byte, variant mediaVariant) error {
	start := time.Now()
	var first time.Time
	var hits, lookups, busy uint64
	defer func() {
		m := &d.scans
		elapsed := time.Since(start)
		m.mu.Lock()
		defer m.mu.Unlock()
		m.media.Items += uint64(len(ids))
		m.media.Busy += busy
		m.media.Hits += hits
		m.media.Lookups += lookups
		m.mediaDuration.add(uint64(elapsed))
		if !first.IsZero() {
			m.mediaFirst.add(uint64(first.Sub(start)))
		}
	}()
	entries := d.thumbnailEntries(p.Pin, parent, ids)
	if len(entries) == 0 || ctx.Err() != nil || op == mediaBatch && slices.ContainsFunc(entries, func(v folderEntry) bool {
		return !strings.HasPrefix(v.id, thumbnailPrefix) || v.mediaKind() == 0
	}) {
		_, err := c.Write([]byte{0})
		return err
	}
	if _, err := c.Write([]byte{op, byte(len(ids))}); err != nil {
		return nil
	}
	select {
	case thumbnailSlots <- struct{}{}:
		defer func() { <-thumbnailSlots }()
	default:
		busy = 1
		for _, v := range entries {
			if ctx.Err() != nil || !d.thumbnailAllowed(p.Pin, g, tail) {
				return nil
			}
			if (mediaResult{status: mediaBusy}).writeTo(c, op, v.mediaKind()) != nil {
				return nil
			}
		}
		return nil
	}

	deadline := time.Now().Add(12 * time.Second)
	ctx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	c.SetDeadline(deadline)
	done := make(chan struct{})
	go func() {
		defer diag.Catch()
		defer close(done)
		var extra [1]byte
		c.Read(extra[:])
		cancel()
	}()
	defer func() {
		c.SetReadDeadline(time.Now())
		<-done
	}()

	sources := make([]thumbnailSource, len(entries))
	results := make([]mediaResult, len(entries))
	keys := make([]mediaKey, len(entries))
	var misses []thumbnailSource
	for i, v := range entries {
		if ctx.Err() != nil {
			return nil
		}
		sources[i], results[i].status = v.mediaSource(root, variant)
		if f := sources[i].file; f != nil {
			defer f.Close()
			if version := mediaFileVersion(f); version != (mediaVersion{}) {
				keys[i] = mediaKey{p.Pin, g.ID, sources[i].ext, tail, variant, version}
				lookups++
				d.pairs.Lock()
				cached, ok := d.browser.media.get(keys[i])
				d.pairs.Unlock()
				if ok {
					hits++
					results[i] = cached
					continue
				}
			}
			misses = append(misses, sources[i])
		}
	}
	if variant == mediaThumb {
		d.noteAccess(p.Pin, tail, i18n.Wire("action.thumbnail"), g.Name, parent.relative)
	} else {
		for _, entry := range entries {
			d.noteAccess(p.Pin, tail, i18n.Wire("action.preview"), g.Name, entry.relative)
		}
	}
	if phone, ok := c.(*channel); ok && !tail && len(misses) > 0 && phone.onTransfer != nil {
		phone.onTransfer(ctx, op)
	}
	decoder := nativeThumbnails(ctx, misses, variant)
	if decoder == nil {
		decoder = &thumbnailDecoder{variant: variant}
	}
	defer decoder.close()
	for i, v := range entries {
		if ctx.Err() != nil {
			return nil
		}
		result := results[i]
		cached := len(result.jpeg) != 0
		key := keys[i]
		if src := sources[i]; src.file != nil {
			if !cached {
				result = decoder.extract(ctx, src)
			}
			if ctx.Err() != nil {
				return nil
			}
			if !v.stillShared(g, parent, src.file) || key.version != (mediaVersion{}) && mediaFileVersion(src.file) != key.version {
				result = mediaResult{status: mediaStale}
			}
		}
		if ctx.Err() != nil || !d.thumbnailAllowed(p.Pin, g, tail) {
			return nil
		}
		if !cached && key.version != (mediaVersion{}) && result.status == mediaOK {
			d.pairs.Lock()
			if ctx.Err() == nil {
				d.browser.media.put(key, result)
			}
			d.pairs.Unlock()
		}
		if ctx.Err() != nil {
			return nil
		}
		if err := result.writeTo(c, op, v.mediaKind()); err != nil {
			return nil
		}
		if i == 0 {
			first = time.Now()
		}
	}
	return nil
}

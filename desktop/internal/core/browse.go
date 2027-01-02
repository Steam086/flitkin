package core

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"time"

	"flitkin/internal/api"
	"flitkin/internal/diag"
	"flitkin/internal/files"
	"flitkin/internal/i18n"
)

const browseOffer byte = tailBrowse
const pageSize = 128

type folderEntry struct {
	id, grant, relative string
	info                os.FileInfo
}
type folderRequest struct {
	pin, grant string
	cancel     context.CancelFunc
}
type folderBrowser struct {
	cache     directoryCache
	media     mediaCache
	searches  providerCache
	handles   api.HandleStats
	snapshots api.SnapshotInventory
	indices   map[string]*folderIndex
	indexUse  uint64
	expiry    *time.Timer
	entries   map[string][]folderEntry
	active    map[*folderRequest]bool
}

func (b *folderBrowser) prune(pin string, grants folderGrants) {
	b.media.prune(pin)
	b.searches.invalidate(func(v providerIndex) bool { return v.key.pin == pin })
	allowed := func(id string) bool {
		return slices.ContainsFunc(grants, func(g folderGrant) bool { return g.ID == id })
	}
	for token, idx := range b.indices {
		if idx.key.pin == pin && !allowed(idx.key.grant) {
			b.removeIndex(token, &b.snapshots.Invalidated)
		}
	}
	for req := range b.active {
		if req.pin == pin && !allowed(req.grant) {
			req.cancel()
		}
	}
	before := len(b.entries[pin])
	if grants == nil {
		delete(b.entries, pin)
	} else if b.entries != nil {
		b.entries[pin] = slices.DeleteFunc(b.entries[pin], func(v folderEntry) bool { return !allowed(v.grant) })
	}
	removed := before - len(b.entries[pin])
	b.handles.Pruned += uint64(removed)
	b.handles.Retained -= removed
}

func (b *folderBrowser) handleLookup(hit bool) {
	b.handles.Lookups++
	if hit {
		b.handles.Hits++
	} else {
		b.handles.Misses++
	}
}

func (d *desktop) browse(ctx context.Context, c net.Conn, peer device, tail bool) error {
	if peer.Expires != 0 {
		return errUnknown
	}
	d.receiving.RLock()
	defer d.receiving.RUnlock()
	for i := 0; i < 10000; i++ {
		var more bool
		err := d.browseOne(ctx, c, peer, tail, i == 0, &more)
		if err != nil || !more {
			return err
		}
	}
	return errManifest
}

func (d *desktop) browseOne(ctx context.Context, c net.Conn, peer device, tail, first bool, more *bool) (result error) {
	c.SetDeadline(time.Now().Add(15 * time.Second))
	if first {
		if err := offerReply(c, tailBrowse); err != nil {
			return err
		}
	} else {
		c.SetDeadline(time.Now().Add(45 * time.Second))
	}
	var h [2]byte
	if _, err := io.ReadFull(c, h[:]); err != nil {
		return err
	}
	*more = h[0]&0x80 != 0
	h[0] &= 0x7f
	if (*more || !first) && (!batchWire(c) || (h[0] != 1 && h[0] != putFile && h[0] != resumeGet)) {
		return errManifest
	}
	if h[1] > 64 || h[0] > providerSearch || h[0] == resumeGet && !batchWire(c) ||
		h[0] == providerSearch && !searchWire(c) ||
		h[0] == mediaBatch && !mediaWire(c) ||
		(h[0] == streamTree || h[0] == findChild) && !streamTreeWire(c) ||
		h[0] == nameTree && !treeWire(c) {
		return errUnknown
	}
	raw := make([]byte, int(h[1])+4)
	if _, err := io.ReadFull(c, raw); err != nil {
		return err
	}
	id, offset := string(raw[:h[1]]), binary.BigEndian.Uint32(raw[h[1]:])
	var search searchRequest
	if h[0] == providerSearch {
		if id == "" || offset != 0 {
			return errManifest
		}
		var err error
		if search, err = readSearchRequest(c); err != nil {
			return err
		}
	}
	var childName string
	if h[0] == findChild {
		var err error
		childName, err = readChildName(c)
		if err != nil {
			return err
		}
	}
	var query sortedQuery
	if h[0] == sortedList {
		var err error
		if query, err = readSortedQuery(c, offset); err != nil {
			return err
		}
	}
	var ids []string
	var variant mediaVariant
	if h[0] == thumbnailBatch || h[0] == mediaBatch {
		if h[0] == mediaBatch {
			var raw [1]byte
			if _, err := io.ReadFull(c, raw[:]); err != nil || raw[0] > byte(mediaDetail) {
				return errManifest
			}
			variant = mediaVariant(raw[0])
		}
		if id == "" || offset != 0 {
			return nil
		}
		if ids = readThumbnailIDs(c); len(ids) == 0 || len(ids) > variant.limit().count {
			return nil
		}
	}
	op := h[0]
	if op == streamFile {
		task := diag.BeginContext(ctx, diag.StreamRequest, 0, 0)
		ctx = diag.WithTask(ctx, task)
		defer task.Complete(&result)
	}
	var scan *scanRequest
	if op != 0 || id != "" || offset != 0 {
		scan = d.scans.begin(op)
		if scan != nil {
			defer scan.finish()
		}
	}
	d.pairs.Lock()
	p, err := d.folderPeer(peer.Pin)
	if err != nil || ctx.Err() != nil || tail && p.Policy == "" || !tail && p.Policy == "tail" {
		d.pairs.Unlock()
		scan.fail(ctx, errUnknown)
		return errUnknown
	}
	grants := p.shared()
	if tail {
		grants = slices.DeleteFunc(grants, func(g folderGrant) bool { return !g.Tail })
	}
	if id == "" && h[0] == 0 && offset == 0 {
		d.pairs.Unlock()
		page := pageHeader(len(grants), false)
		for _, g := range grants {
			appendItem(page, sortPrefix+g.ID, g.Name, true, 0, 0)
			page.WriteByte(api.RootAccessCode(g.Access))
		}
		_, err = c.Write(page.Bytes())
		return err
	}
	b := &d.browser
	entry := folderEntry{id: id, grant: strings.TrimPrefix(id, sortPrefix)}
	for _, v := range b.entries[p.Pin] {
		if v.id == id {
			entry = v
			break
		}
	}
	index := slices.IndexFunc(grants, func(g folderGrant) bool { return g.ID == entry.grant })
	if entry.info != nil || index < 0 && id != "" && !strings.HasPrefix(id, sortPrefix) {
		b.handleLookup(entry.info != nil)
	}
	if index < 0 {
		d.pairs.Unlock()
		scan.fail(ctx, errUnknown)
		return scan.write(ctx, c, []byte{0}, 0)
	}
	g := grants[index]
	var cancel context.CancelFunc
	if g.Until != 0 {
		ctx, cancel = context.WithDeadline(ctx, time.UnixMilli(g.Until))
	} else {
		ctx, cancel = context.WithCancel(ctx)
	}
	req := &folderRequest{p.Pin, g.ID, cancel}
	if b.active == nil {
		b.active = make(map[*folderRequest]bool)
	}
	b.active[req] = true
	d.pairs.Unlock()
	stop := context.AfterFunc(ctx, func() { c.Close() })
	defer func() {
		stop()
		if scan != nil && scan.outcome == scanDisconnected {
			switch ctx.Err() {
			case context.Canceled:
				scan.outcome = scanCanceled
			case context.DeadlineExceeded:
				scan.outcome = scanTimedOut
			}
		}
		cancel()
		d.pairs.Lock()
		delete(b.active, req)
		d.pairs.Unlock()
	}()
	dir := entry.info == nil || entry.info.IsDir()
	write := op == putFile || op == makeDir
	if (op != 0 && op != sortedList && offset != 0) || ((op == thumbnailBatch || op == sortedList || op >= nameTree) && !dir) || (write && (!dir || g.Access == "")) ||
		(g.Access == api.DropOnly && (op != putFile || entry.info != nil)) {
		scan.fail(ctx, errUnknown)
		return scan.write(ctx, c, []byte{0}, 0)
	}
	if scan != nil {
		scan.view = &directoryView{cache: &b.cache, rootID: g.Directory, path: g.Path}
	}
	if op == streamTree || op == providerSearch {
		if !scan.admitStream(p.Pin) {
			if op == providerSearch {
				return scan.errorTerminal(ctx, c, []byte{receiverBusy})
			}
			return scan.errorTerminal(ctx, c, []byte{streamTree, 255, 255})
		}
		defer endStream(p.Pin)
	}
	root, err := openScanFolder(g, entry, scan)
	if err != nil && dir {
		d.pairs.Lock()
		b.invalidatePath(filepath.Join(g.Path, entry.relative), true)
		d.pairs.Unlock()
	}
	if err == nil {
		defer root.Close()
		if write {
			return d.folderWrite(ctx, c, root, p, g, entry, tail, op)
		}
		if op == thumbnailBatch || op == mediaBatch {
			return d.serveMedia(ctx, c, root, p, g, entry, tail, ids, op, variant)
		}
		if op == providerSearch {
			d.noteAccess(p.Pin, tail, i18n.Wire("action.browse"), g.Name, entry.relative)
			return d.serveSearch(ctx, c, root, directoryKey{p.Pin, g.ID, entry.relative, entry.id, tail}, search, scan)
		}
		if op == streamTree {
			d.noteAccess(p.Pin, tail, i18n.Wire("action.browse"), g.Name, entry.relative)
			return sendTree(ctx, c, root, entry.relative, scan)
		}
		if op == 0 || op == sortedList || op == nameTree || op == findChild {
			var page []byte
			switch op {
			case findChild:
				page, err = d.findChild(ctx, c, root, p.Pin, g, entry, childName, scan)
			case nameTree:
				page, err = encodeNameTree(ctx, c, root, entry.relative, scan)
			case sortedList:
				page, err = d.sortedPage(ctx, c, root, directoryKey{p.Pin, g.ID, entry.relative, entry.id, tail}, entry, query, offset, scan)
			default:
				pageCtx, stop := context.WithCancelCause(ctx)
				defer stop(nil)
				go watchScan(c, stop)
				page, err = d.folderPage(pageCtx, root, p.Pin, g, entry, offset, scan)
				if err != nil {
					scan.fail(pageCtx, err)
				}
			}
			if err == nil && ctx.Err() == nil {
				d.noteAccess(p.Pin, tail, i18n.Wire("action.browse"), g.Name, entry.relative)
				return scan.complete(ctx, c, page)
			}
		} else if offset == 0 && entry.info != nil && entry.info.Mode().IsRegular() {
			return d.download(ctx, c, root, p, g, entry, tail, op)
		}
	}
	scan.fail(ctx, err)
	return scan.write(ctx, c, []byte{0}, 0)
}

func openFolder(g folderGrant, v folderEntry) (*os.Root, error) {
	return openScanFolder(g, v, nil)
}

func openScanFolder(g folderGrant, v folderEntry, scan *scanRequest) (*os.Root, error) {
	source, err := files.Snapshot(g.Path)
	scan.lstat(err, true)
	if err != nil || !source.IsDir() || !files.Shareable(source) {
		return nil, errUnknown
	}
	root, err := os.OpenRoot(g.Path)
	if err != nil {
		return nil, err
	}
	f, err := root.Open(".")
	if err != nil {
		root.Close()
		return nil, err
	}
	opened, err := files.SourceInfo(f)
	if err != nil || !files.SameIdentity(source, opened) {
		f.Close()
		root.Close()
		return nil, errUnknown
	}
	key, err := files.DirectoryID(f)
	f.Close()
	if err != nil || key != g.Directory {
		root.Close()
		return nil, errUnknown
	}
	rel := v.relative
	if v.info != nil && !v.info.IsDir() {
		rel = filepath.Dir(rel)
	}
	if rel == "" || rel == "." {
		return root, nil
	}
	for _, part := range strings.Split(rel, string(filepath.Separator)) {
		if scan != nil && scan.view != nil {
			scan.view.ancestors = &directoryAncestor{scan.view.ancestors, source}
		}
		child, err := openChild(root, part, nil, scan)
		root.Close()
		if err != nil {
			return nil, err
		}
		root = child
		if scan != nil && scan.view != nil {
			source, err = root.Stat(".")
			if err != nil {
				root.Close()
				return nil, err
			}
		}
	}
	if v.info.IsDir() {
		now, err := root.Stat(".")
		if err != nil || !os.SameFile(now, v.info) {
			root.Close()
			return nil, errUnknown
		}
	}
	return root, nil
}

func openChild(root *os.Root, name string, expected os.FileInfo, scan *scanRequest) (*os.Root, error) {
	before, err := root.Lstat(name)
	scan.lstat(err, true)
	if err != nil || !before.IsDir() || !files.Shareable(before) || expected != nil && !os.SameFile(expected, before) {
		return nil, errUnknown
	}
	child, err := root.OpenRoot(name)
	if err != nil {
		return nil, err
	}
	after, err := child.Stat(".")
	if err != nil || !os.SameFile(before, after) {
		child.Close()
		return nil, errUnknown
	}
	return child, nil
}

func pageHeader(count int, more bool) *bytes.Buffer {
	page := bytes.NewBuffer([]byte{2, byte(count), 0})
	if more {
		page.Bytes()[2] = 1
	}
	return page
}
func appendItem(page *bytes.Buffer, id, name string, dir bool, size, modified int64) {
	page.WriteByte(byte(len(id)))
	page.WriteString(id)
	page.WriteByte(byte(len(name)))
	page.WriteString(name)
	if dir {
		size = -1
	}
	binary.Write(page, binary.BigEndian, size)
	binary.Write(page, binary.BigEndian, modified)
}

func (d *desktop) folderPage(ctx context.Context, root *os.Root, pin string, g folderGrant, parent folderEntry, offset uint32, scan *scanRequest) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	start := scan.startWalk()
	r, err := scan.openDirectory(ctx, root, parent.relative, offset != 0)
	if err != nil {
		scan.endWalk(start)
		return nil, err
	}
	if !scan.acquire(ctx) {
		r.finish(ctx)
		scan.endWalk(start)
		return nil, errUnknown
	}
	rows, more, err := r.page(ctx, offset)
	scan.release()
	r.finish(ctx)
	scan.endWalk(start)
	if err != nil {
		return nil, err
	}
	page := make([]folderEntry, 0, len(rows))
	buf := pageHeader(len(rows), more)
	for _, row := range rows {
		v := row.entry(g.ID, parent.relative)
		page = append(page, v)
		appendItem(buf, v.id, row.name, v.info.IsDir(), v.info.Size(), v.info.ModTime().UnixMilli())
	}
	d.pairs.Lock()
	defer d.pairs.Unlock()
	if ctx.Err() != nil {
		return nil, errUnknown
	}
	d.cacheFolderPage(pin, parent, page)
	scan.rows = len(page)
	return buf.Bytes(), nil
}

func (row directoryRow) entry(grant, relative string) folderEntry {
	id := rand.Text()
	if !row.info.IsDir() {
		id = thumbnailPrefix + id
	}
	return folderEntry{id, grant, filepath.Join(relative, row.info.Name()), row.info}
}

func (d *desktop) cacheFolderPage(pin string, parent folderEntry, page []folderEntry) {
	if d.browser.entries == nil {
		d.browser.entries = make(map[string][]folderEntry)
	}
	h := &d.browser.handles
	h.Created += uint64(len(page))
	before := len(d.browser.entries[pin])
	cache := append(d.browser.entries[pin], page...)
	if len(cache) > 4096 {
		h.Evicted += uint64(len(cache) - 3072)
		cache = slices.Clone(cache[len(cache)-3072:])
		if parent.info != nil {
			cache = append(cache, parent)
		}
	}
	h.Retained += len(cache) - before
	d.browser.entries[pin] = cache
}

func (v folderEntry) matches(info os.FileInfo) bool {
	return files.Shareable(info) && files.SameSource(v.info, info)
}

// Pass the verified descriptor to the decoder. Reopening by path risks substitution.
func (v folderEntry) open(root *os.Root, allow func(os.FileInfo) bool) (*os.File, error) {
	before, err := root.Lstat(v.info.Name())
	if err != nil || !v.matches(before) || allow != nil && !allow(before) {
		return nil, errUnknown
	}
	flags := os.O_RDONLY
	if runtime.GOOS != "windows" {
		flags |= syscall.O_NONBLOCK
	}
	file, err := root.OpenFile(v.info.Name(), flags, 0)
	if err != nil {
		return nil, err
	}
	info, err := file.Stat()
	if err != nil || !files.SameSource(v.info, info) || allow != nil && !allow(info) {
		file.Close()
		return nil, errUnknown
	}
	return file, nil
}

func (d *desktop) download(ctx context.Context, c net.Conn, root *os.Root, p device, g folderGrant, v folderEntry, tail bool, op byte) error {
	reject := func() error { _, err := c.Write([]byte{0}); return err }
	name, info := v.info.Name(), v.info
	preview := op == 2
	if preview && !api.Previewable(name, info.Size()) {
		return reject()
	}
	file, err := v.open(root, nil)
	if err != nil {
		return reject()
	}
	defer file.Close()
	if ctx.Err() != nil {
		return reject()
	}
	if op == streamFile {
		d.noteAccess(p.Pin, tail, i18n.Wire("action.stream"), g.Name, v.relative)
		return serveStream(ctx, c, file, info, !tail && api.VideoType(name) != "")
	}
	header, err := files.Metadata(name, info.Size())
	if err != nil {
		return reject()
	}
	if _, err = c.Write([]byte{1}); err != nil || !accepted(c) {
		return errUnknown
	}
	via := i18n.Wire("route.lan")
	if tail {
		via = "Tailscale"
	}
	if preview {
		d.noteAccess(p.Pin, tail, i18n.Wire("action.preview"), g.Name, v.relative)
		_, err = upload(c, file, info, fileOffer(header), nil)
		return err
	}
	if phone, ok := c.(*channel); ok && !tail && phone.onTransfer != nil {
		phone.onTransfer(ctx, op)
	}
	d.noteAccess(p.Pin, tail, i18n.Wire("action.download"), g.Name, v.relative)
	row := transfer{Direction: sent, Route: via, Name: name, Size: info.Size(), Path: filepath.Join(g.Path, v.relative), Pin: p.Pin, Peer: p.Name}
	result, err := uploadStreamContext(ctx, c, file, info, fileOffer(header), nil, op == resumeGet)
	row.finish(result, err, ctx.Err() != nil)
	d.saveTransfer(&row)
	return err
}

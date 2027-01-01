package core

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"flitkin/internal/api"
	"flitkin/internal/diag"
	"flitkin/internal/files"
	"flitkin/internal/i18n"
)

func (d *desktop) browseChannel(ctx context.Context, p device) (*channel, error) {
	if p.isComputer() {
		return d.computerChannel(ctx, p, true)
	}
	lan := func(ctx context.Context) (*channel, error) { return d.connect(ctx, p, tailBrowse) }
	if p.Policy == "" {
		return lan(ctx)
	}
	peer := d.tail(p.Pin)
	if peer == nil {
		return nil, errUnknown
	}
	remote := func(ctx context.Context) (*channel, error) { return peer.claim(ctx, browseOffer) }
	if p.Policy == "tail" {
		return remote(ctx)
	}
	return preferLAN(ctx, lan, remote)
}

func (e *Engine) Browse(parent context.Context, pin string, q api.BrowseRequest) (api.FolderPage, error) {
	return e.browse(parent, pin, q, nil)
}

type browseAttempt struct {
	tree, canTree, canStream bool
	stream                   func(api.RemoteMatch) error
	expectedRoute, find      string
	batch                    *outgoing
	more                     bool
	target                   folderTarget
	source                   os.FileInfo
	update                   progress
	route                    func(string)
	row                      api.Transfer
}

func (e *Engine) browse(parent context.Context, pin string, q api.BrowseRequest, a *browseAttempt) (api.FolderPage, error) {
	var update progress
	if a != nil {
		update = a.update
	}
	var page api.FolderPage
	e.mu.Lock()
	ctrl := e.phones[pin]
	if ctrl == nil || ctrl.phone.Expires != 0 {
		e.mu.Unlock()
		return page, errUnknown
	}
	p := ctrl.phone
	e.mu.Unlock()
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	stop := context.AfterFunc(ctrl.ctx, cancel)
	defer stop()
	op, id := byte(0), q.Parent
	if q.Upload != "" || q.Mkdir != "" {
		if id == "" || q.Offset != 0 || q.File != nil || q.Upload != "" && q.Mkdir != "" {
			return page, errManifest
		}
		op = putFile
		if q.Mkdir != "" {
			if err := files.ValidateName(q.Mkdir, files.MaxNameBytes); err != nil {
				return page, err
			}
			op = makeDir
		}
	}
	if item := q.File; item != nil {
		if item.ID == "" || item.Size < 0 || item.Size > files.MaxFileBytes || files.ValidateName(item.Name, files.MaxNameBytes) != nil || q.Offset != 0 {
			return page, errManifest
		}
		op, id = 1, item.ID
		if q.Resume && item.Size >= api.ResumeMin {
			op = resumeGet
		}
		if q.Preview {
			if !api.Previewable(item.Name, item.Size) {
				return page, errManifest
			}
			op = 2
		}
	}
	if len(id) > 64 || q.Preview && op != 2 {
		return page, errManifest
	}
	var c *channel
	var err error
	if a != nil && a.batch != nil {
		c = a.batch.stream
	}
	if c == nil {
		dialCtx := ctx
		if a != nil && a.batch != nil {
			dialCtx = parent
		}
		c, err = e.d.browseChannel(dialCtx, p)
		if err != nil {
			return page, err
		}
	}
	closeOnCancel := context.AfterFunc(ctx, func() { c.Close() })
	defer closeOnCancel()
	if op == resumeGet && !batchWire(c) {
		op = 1
	}
	more := a != nil && a.batch != nil && a.more && batchWire(c)
	if more {
		a.batch.stream = c
	} else {
		if a != nil && a.batch != nil {
			a.batch.stream = nil
		}
		defer c.Close()
	}
	page.Route = i18n.Wire("route.lan")
	page.Media = mediaWire(c)
	page.LimitedProvider = !p.isComputer()
	if c.overlay {
		page.Route = "Tailscale"
	}
	if a != nil {
		if a.route != nil {
			a.route(page.Route)
		}
		a.canTree, a.canStream = treeWire(c), streamTreeWire(c)
		if a.stream != nil || a.find != "" {
			if !a.canStream || op != 0 || id == "" || q.Offset != 0 || page.Route != a.expectedRoute {
				return page, errManifest
			}
			op = streamTree
			if a.find != "" {
				op = findChild
			}
		}
		if a.tree {
			if !a.canTree || op != 0 || id == "" || q.Offset != 0 {
				return page, errManifest
			}
			op = nameTree
		}
	}
	c.SetDeadline(time.Now().Add(45 * time.Second))
	msg := binary.BigEndian.AppendUint32(append([]byte{op, byte(len(id))}, id...), q.Offset)
	if more {
		msg[0] |= 0x80
	}
	if op == findChild {
		msg = append(append(msg, byte(len(a.find))), a.find...)
	}
	if op == makeDir {
		msg = append(append(msg, byte(len(q.Mkdir))), q.Mkdir...)
	}
	var reply [1]byte
	if _, err = c.Write(msg); err != nil {
		return page, transferProblem("folder_write", "", api.Fail("NETWORK_INTERRUPTED", i18n.Wire("folder.connection")), err)
	}
	if _, err = io.ReadFull(c, reply[:]); err != nil {
		return page, transferProblem("folder_read", "", api.Fail("NETWORK_INTERRUPTED", i18n.Wire("folder.connection")), err)
	}
	if reply[0] == 0 {
		return page, api.Fail("ACCESS_LOST", i18n.Wire("folder.unavailable"))
	}
	if op == findChild {
		if reply[0] == receiverBusy {
			return page, api.Fail("BUSY", i18n.Wire("search.busy"))
		}
		if reply[0] != op || binary.Read(c, binary.BigEndian, &page.FoundOffset) != nil || page.FoundOffset%pageSize != 0 || !replyByte(c, 2) || readFolderPage(c, &page) != nil || len(page.Items) != 1 || page.Items[0].Name != a.find {
			return page, errManifest
		}
		return page, ctx.Err()
	}
	if op == streamTree {
		if reply[0] != op {
			return page, errManifest
		}
		return page, readTree(c, a.stream)
	}
	if op == nameTree {
		if reply[0] != nameTree {
			return page, errManifest
		}
		page.Matches, err = readNameTree(c)
		return page, err
	}
	if op == makeDir || op == putFile {
		if reply[0] != op {
			return page, errManifest
		}
		if op == makeDir {
			e.search.invalidate(pin)
			page.Saved = q.Mkdir
			return page, nil
		}
		page, err = e.sendToFolder(ctx, c, p, page, q.Upload, a)
		if err == nil {
			e.search.invalidate(pin)
		}
		return page, err
	}
	if q.File == nil {
		if reply[0] != 2 {
			return page, errManifest
		}
		if id == "" {
			err = readRoots(c, &page, batchWire(c))
		} else {
			err = readFolderPage(c, &page)
		}
		if err == nil {
			err = ctx.Err()
		}
		return page, err
	}
	if reply[0] != 1 {
		return page, errManifest
	}
	if q.Preview {
		page.Preview, err = receivePreview(ctx, c, *q.File)
		return page, err
	}
	dir := e.d.inboxDir()
	var root *os.Root
	if a != nil && a.target.root != nil {
		dir, root = a.target.dir, a.target.root
	}
	record := func(r transfer) {
		page.Saved, page.LocalPath = r.Name, r.Path
		v := r.public()
		if a != nil {
			a.row = v
		}
		e.mu.Lock()
		e.last = &v
		e.mu.Unlock()
	}
	if op == resumeGet {
		e.d.receiving.RLock()
		defer e.d.receiving.RUnlock()
		row, receiveErr := e.d.receiveFolder(ctx, c, p, folderTarget{root: root, dir: dir}, page.Route, q.File, update)
		if row.Status == confirmed {
			record(row)
		}
		err = receiveErr
	} else {
		err = e.d.receiveSelected(ctx, c, p, dir, page.Route, q.File, record, update, root)
	}
	if page.Saved != "" {
		if err != nil {
			diag.FromContext(ctx).Warn(diag.Receipt, err, diag.Detail{PeerRef: diag.Peer(pin)})
		}
		return page, nil
	}
	return page, err
}

func (e *Engine) sendToFolder(ctx context.Context, c *channel, p device, page api.FolderPage, path string, a *browseAttempt) (api.FolderPage, error) {
	if !filepath.IsAbs(path) {
		return page, errManifest
	}
	before, err := files.Snapshot(path)
	if err != nil || !before.Mode().IsRegular() {
		return page, transferProblem("source_stat", "source_changed", errors.New(i18n.Wire("folder.regularFile")), err)
	}
	f, err := os.Open(path)
	if err != nil {
		return page, err
	}
	defer f.Close()
	info, err := files.SourceInfo(f)
	if err != nil || !files.SameSource(before, info) || a != nil && !files.SameSource(a.source, info) {
		return page, transferProblem("source_stat", "source_changed", api.Fail("FILE_CHANGED", i18n.Wire("file.changed")), err)
	}
	name := filepath.Base(path)
	header, err := files.Metadata(name, info.Size())
	if err != nil {
		return page, err
	}
	e.d.receiving.RLock()
	defer e.d.receiving.RUnlock()
	r := transfer{Direction: sent, Path: path, Pin: p.Pin, Peer: p.Name, Name: name, Size: info.Size(), Route: page.Route}
	var update progress
	if a != nil {
		update = a.update
	}
	result, err := e.d.uploadOffer(ctx, p, c, f, info, fileOffer(header), update, true)
	if result.recovered && a != nil && a.batch != nil {
		a.batch.stream = nil
	}
	r.finish(result, err, ctx.Err() != nil)
	if err == nil {
		r.digest = result.digest
	}
	r.saveErr = e.d.saveTransfer(&r)
	if a != nil {
		a.row = r.public()
	}
	page.Saved = result.name
	return page, err
}

func readFolderPage(r io.Reader, page *api.FolderPage) error {
	return readPageRows(r, page, false, false)
}

func readRoots(r io.Reader, page *api.FolderPage, resume bool) error {
	return readPageRows(r, page, true, resume)
}

func readPageRows(r io.Reader, page *api.FolderPage, roots, resume bool) error {
	var h [2]byte
	if _, err := io.ReadFull(r, h[:]); err != nil || h[0] > pageSize || h[1] > 1 || h[1] == 1 && h[0] != pageSize {
		return errManifest
	}
	page.More = h[1] != 0
	seen := map[string]bool{}
	read := func(limit byte) string {
		var n [1]byte
		if _, err := io.ReadFull(r, n[:]); err != nil || n[0] > limit {
			return ""
		}
		b := make([]byte, n[0])
		if _, err := io.ReadFull(r, b); err != nil {
			return ""
		}
		return string(b)
	}
	for range int(h[0]) {
		v := api.FolderItem{ID: read(64), Name: read(files.MaxNameBytes)}
		if !folderHandle(v.ID) || seen[v.ID] || files.ValidateName(v.Name, files.MaxNameBytes) != nil {
			return errManifest
		}
		seen[v.ID] = true
		if binary.Read(r, binary.BigEndian, &v.Size) != nil || binary.Read(r, binary.BigEndian, &v.Modified) != nil || v.Size < -1 || v.Size > files.MaxFileBytes {
			return errManifest
		}
		if roots {
			if v.Size != -1 || v.Modified != 0 || binary.Read(r, binary.BigEndian, &v.RootAccess) != nil {
				return errManifest
			}
			if v.RootAccess < 1 || v.RootAccess > 3 {
				continue
			}
			v.Resume = resume
		}
		page.Items = append(page.Items, v)
	}
	slices.SortFunc(page.Items, func(a, b api.FolderItem) int {
		if a.Size < 0 && b.Size >= 0 {
			return -1
		}
		if b.Size < 0 && a.Size >= 0 {
			return 1
		}
		return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	})
	return nil
}

func receivePreview(ctx context.Context, c net.Conn, item api.FolderItem) ([]byte, error) {
	if !api.Previewable(item.Name, item.Size) {
		return nil, errManifest
	}
	if _, err := c.Write([]byte{1}); err != nil {
		return nil, err
	}
	kind, err := readOfferKind(c)
	if err != nil || kind != offerFile {
		return nil, errManifest
	}
	m, err := readManifest(c, kind)
	if err != nil || m.items[0].Name != item.Name || m.items[0].Size != item.Size {
		return nil, errManifest
	}
	if _, err = c.Write([]byte{1}); err != nil {
		return nil, err
	}
	data := make([]byte, item.Size)
	if _, err = io.ReadFull(payloadReader{c}, data); err != nil {
		return nil, err
	}
	var received [sha256.Size]byte
	digest := sha256.Sum256(data)
	if _, err = io.ReadFull(c, received[:]); err != nil || !bytes.Equal(received[:], digest[:]) || ctx.Err() != nil {
		return nil, errors.New(i18n.Wire("preview.invalid"))
	}
	reply := binary.BigEndian.AppendUint16(append([]byte{1}, digest[:]...), uint16(len(item.Name)))
	c.SetWriteDeadline(time.Now().Add(5 * time.Second))
	_, err = c.Write(append(reply, item.Name...))
	return data, err
}

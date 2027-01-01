package core

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"flitkin/internal/api"
	"flitkin/internal/diag"
	"flitkin/internal/files"
	"flitkin/internal/i18n"
)

const (
	putFile   byte = 3
	makeDir   byte = 4
	resumeGet byte = 5
	partLife       = 24 * time.Hour
)

type folderTarget struct {
	root  *os.Root
	dir   string
	grant folderGrant
	entry folderEntry
}

// Serialize publication with revocation after reopening the exact directory.
func (d *desktop) commitFolder(ctx context.Context, p device, t folderTarget, tail bool, create func() error) error {
	d.pairs.Lock()
	defer d.pairs.Unlock()
	current, err := d.folderPeer(p.Pin)
	if err != nil || ctx.Err() != nil || tail && current.Policy == "" || !tail && current.Policy == "tail" {
		return errUnknown
	}
	if t.grant.ID == "" {
		if err := t.checkDirectory(errManifest); err != nil {
			return err
		}
	}
	if t.grant.ID != "" {
		allowed := false
		for _, g := range current.shared() {
			if g == t.grant && g.Access != "" && (!tail || g.Tail) {
				allowed = true
				break
			}
		}
		if !allowed {
			return errUnknown
		}
		checked, err := openFolder(t.grant, t.entry)
		if err != nil {
			return err
		}
		defer checked.Close()
		a, e1 := checked.Stat(".")
		b, e2 := t.root.Stat(".")
		if e1 != nil || e2 != nil || !os.SameFile(a, b) || ctx.Err() != nil {
			return transferProblem("directory_identity", "", errUnknown, errors.Join(e1, e2, ctx.Err()))
		}
	}
	if err := create(); err != nil {
		return err
	}
	d.browser.invalidatePath(t.dir, false)
	return nil
}

func (d *desktop) folderWrite(ctx context.Context, c net.Conn, root *os.Root, p device, g folderGrant, entry folderEntry, tail bool, op byte) error {
	target := folderTarget{root, filepath.Join(g.Path, entry.relative), g, entry}
	if op == makeDir {
		var length [1]byte
		if _, err := io.ReadFull(c, length[:]); err != nil {
			return err
		}
		raw := make([]byte, length[0])
		if _, err := io.ReadFull(c, raw); err != nil {
			return err
		}
		name := string(raw)
		if files.ValidateName(name, files.MaxNameBytes) != nil || g.Access != api.AddFiles ||
			d.commitFolder(ctx, p, target, tail, func() error { return root.Mkdir(name, 0700) }) != nil {
			_, err := c.Write([]byte{0})
			return err
		}
		d.noteAccess(p.Pin, tail, i18n.Wire("action.newFolder"), g.Name, filepath.Join(entry.relative, name))
		_, err := c.Write([]byte{makeDir})
		return err
	}
	via := i18n.Wire("route.lan")
	if tail {
		via = "Tailscale"
	}
	task := diag.BeginPeerContext(ctx, diag.Inbox, 1, 0, p.diagnosticPeer())
	row, err := d.receiveFolder(diag.WithTask(ctx, task), c, p, target, via, nil, nil)
	var detail diag.Detail
	var code string
	if row.Status == confirmed {
		detail.Completed, detail.Published = 1, true
		if err != nil {
			code = "RECEIPT_UNCERTAIN"
		}
	}
	task.FinishDetail(err, code, detail)
	return err
}

func (d *desktop) partsDir() string { return filepath.Join(d.dir, "folder-parts") }
func (d *desktop) expireParts() {
	entries, _ := os.ReadDir(d.partsDir())
	for _, v := range entries {
		i := strings.LastIndexByte(v.Name(), '-')
		if i < 0 {
			continue
		}
		slot := v.Name()[:i]
		if info, err := v.Info(); err != nil || time.Since(info.ModTime()) < partLife {
			continue
		}
		if _, busy := d.partialLocks.LoadOrStore(slot, true); busy {
			continue
		}
		if info, err := os.Lstat(filepath.Join(d.partsDir(), v.Name())); err == nil && info.Mode().IsRegular() && time.Since(info.ModTime()) >= partLife {
			os.Remove(filepath.Join(d.partsDir(), v.Name()))
		}
		d.partialLocks.Delete(slot)
	}
}

func (d *desktop) openPart(slot, key string, size int64) (*os.File, error) {
	return d.openPartLimit(slot, key, size, 1)
}

func (d *desktop) openPartLimit(slot, key string, size int64, limit int) (*os.File, error) {
	dir := d.partsDir()
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	name := slot + fmt.Sprintf("-%x", sha256.Sum256([]byte(key)))
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var others []os.FileInfo
	resume := false
	for _, v := range entries {
		if !strings.HasPrefix(v.Name(), slot+"-") {
			continue
		}
		info, err := v.Info()
		if err != nil || !info.Mode().IsRegular() {
			return nil, errManifest
		}
		path := filepath.Join(dir, v.Name())
		if time.Since(info.ModTime()) < partLife {
			if v.Name() != name {
				others = append(others, info)
				continue
			}
			if size >= api.ResumeMin && info.Size() <= size {
				resume = true
				continue
			}
		}
		if err := os.Remove(path); err != nil {
			return nil, err
		}
	}
	slices.SortFunc(others, func(a, b os.FileInfo) int { return b.ModTime().Compare(a.ModTime()) })
	for _, f := range others[min(len(others), limit-1):] {
		if err := os.Remove(filepath.Join(dir, f.Name())); err != nil {
			return nil, err
		}
	}
	if resume {
		return os.OpenFile(filepath.Join(dir, name), os.O_RDWR, 0600)
	}
	return os.OpenFile(filepath.Join(dir, name), os.O_RDWR|os.O_CREATE|os.O_EXCL, 0600)
}

func (d *desktop) receiveFolder(ctx context.Context, c net.Conn, p device, t folderTarget, via string, selected *api.FolderItem, update progress) (transfer, error) {
	var row transfer
	ack, slot := putFile, p.Pin+"-put"
	scope := t.grant.ID + "\x00" + t.entry.relative
	if selected != nil {
		ack, slot = 1, p.Pin+"-get"
		scope = fmt.Sprint(selected.Modified)
	}
	if !validPin(p.Pin) {
		return row, errUnknown
	}
	if _, err := c.Write([]byte{ack}); err != nil {
		return row, err
	}
	kind, err := readOfferKind(c)
	if err != nil {
		return row, transferProblem("offer_read", "", errManifest, err)
	}
	if selected == nil && batchWire(c) && kind == offerReceipt {
		return row, d.receipts.answer(ctx, c, p.Pin)
	}
	if kind != offerFile {
		return row, errManifest
	}
	m, err := readManifest(c, kind)
	if err != nil {
		return row, err
	}
	file := m.items[0]
	if selected != nil && (file.Name != selected.Name || file.Size != selected.Size) {
		return row, errManifest
	}
	var token *[16]byte
	if selected == nil {
		if batchWire(c) {
			token = new([16]byte)
			if _, err = io.ReadFull(c, token[:]); err != nil {
				return row, err
			}
		}
		d.noteAccess(p.Pin, via == "Tailscale", i18n.Wire("action.upload"), t.grant.Name, filepath.Join(t.entry.relative, file.Name))
	}
	return d.receivePart(ctx, c, p, t, via, file, slot, scope, token, "", update, nil)
}

func (d *desktop) receivePart(ctx context.Context, c net.Conn, p device, t folderTarget, via string, file api.OfferedFile, slot, scope string, token *[16]byte, batchID string, update progress, saved func(transfer)) (transfer, error) {
	var row transfer
	limit := 1
	if batchWire(c) {
		limit = 4
	}
	prepared, err := d.prepareDownload(ctx, t, file, slot, scope, limit)
	if err != nil {
		return row, err
	}
	defer prepared.close(d)
	t = prepared.target
	part, offset, tmp := prepared.file, prepared.offset, prepared.tmp
	direct := tmp != ""
	activity := &incomingFile{pin: p.Pin, via: via}
	if err := d.reserveDownload(prepared.budget, activity, prepared.required); err != nil {
		return row, err
	}
	defer d.incoming.Delete(activity)
	if _, err = c.Write(binary.BigEndian.AppendUint64([]byte{1}, uint64(offset))); err != nil {
		return row, err
	}
	start := time.Now()
	hash, proof, err := prefixHash(checkedReader{ctx, part}, offset, batchWire(c))
	if err != nil {
		return row, err
	}
	if offset > 0 && batchWire(c) {
		c.SetDeadline(time.Now().Add(15 * time.Minute))
		prefix := make([]byte, len(proof))
		if _, err = io.ReadFull(c, prefix); err != nil {
			return row, err
		}
		for i := 0; i < len(proof); i += sha256.Size {
			if !bytes.Equal(prefix[i:i+sha256.Size], proof[i:i+sha256.Size]) {
				good := int64(i/sha256.Size) * checkpoint
				prepared.keep = good > 0 && part.Truncate(good) == nil
				c.Write([]byte{0})
				return row, api.Fail("FILE_CHANGED", i18n.Wire("resume.mismatch"))
			}
		}
		if _, err = c.Write([]byte{1}); err != nil {
			return row, err
		}
	}
	if update != nil {
		update(offset, file.Size)
	}
	prepared.keep = false
	remaining, interrupted, err := readBody(c, part, hash, file.Size-offset, offset > 0 && !batchWire(c), func(left int64) {
		activity.remaining.Store(left)
		if update != nil {
			update(file.Size-left, file.Size)
		}
	})
	if err != nil {
		prepared.keep = interrupted && file.Size >= api.ResumeMin && remaining > 0 && remaining < file.Size
		return row, err
	}
	var digest [sha256.Size]byte
	if _, err = io.ReadFull(c, digest[:]); err != nil {
		prepared.keep = !direct && batchWire(c)
		return row, atStage("digest_read", err)
	}
	if !bytes.Equal(hash.Sum(nil), digest[:]) {
		return row, transferProblem("verify", "digest_mismatch", errors.New(i18n.Wire("resume.checksum")), nil)
	}
	var actual string
	if direct {
		if err = part.Sync(); err != nil {
			return row, atStage("stage_sync", err)
		}
		info, err := part.Stat()
		if err != nil || info.Size() != file.Size {
			return row, transferProblem("stage_stat", "", errManifest, err)
		}
		prepared.file = nil
		if err = part.Close(); err != nil {
			return row, atStage("stage_close", err)
		}
		name, commitErr := d.commitPart(ctx, p, t, via == "Tailscale", file, tmp, info)
		if commitErr != nil {
			return row, atStage("publish", commitErr)
		}
		actual = name
	} else {
		if _, err = part.Seek(0, io.SeekStart); err != nil {
			return row, err
		}
		actual, err = d.publishFolder(ctx, p, t, via == "Tailscale", file, part, digest)
	}
	if err != nil {
		return row, atStage("publish", err)
	}
	row = transfer{BatchID: batchID, At: time.Now(), Direction: received, Name: actual, Path: filepath.Join(t.dir, actual), Size: file.Size,
		Route: via, Pin: p.Pin, Peer: p.Name, Status: confirmed, ElapsedMillis: time.Since(start).Milliseconds()}
	row.saveErr = d.saveTransfer(&row)
	if saved != nil {
		saved(row)
	}
	return row, d.receipts.confirm(c, p.Pin, token, digest, actual)
}

type checkedReader struct {
	ctx context.Context
	r   io.Reader
}

func (r checkedReader) Read(b []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(b)
}

func (d *desktop) publishFolder(ctx context.Context, p device, t folderTarget, tail bool, file api.OfferedFile, part *os.File, digest [32]byte) (string, error) {
	tmp := ".flitkin-" + rand.Text()
	if linkPart(part, t.root, tmp) == nil {
		defer t.root.Remove(tmp)
		if err := part.Sync(); err != nil {
			return "", err
		}
		info, err := part.Stat()
		if err != nil || info.Size() != file.Size {
			return "", errManifest
		}
		// Detach before publication so a resumed write cannot append to the published inode.
		if err = os.Remove(part.Name()); err != nil {
			return "", err
		}
		return d.commitPart(ctx, p, t, tail, file, tmp, info)
	}
	if free, err := files.DiskAvailable(t.dir); err != nil || free < uint64(file.Size)+(64<<20) {
		return "", transferProblem("inbox_space", "", errors.New(i18n.Wire("folder.noSpace")), err)
	}
	f, err := t.root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return "", err
	}
	defer t.root.Remove(tmp)
	defer f.Close()
	hash := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, hash), checkedReader{ctx, part})
	if err != nil || n != file.Size {
		return "", transferProblem("publish_copy", "", errManifest, err)
	}
	if !bytes.Equal(hash.Sum(nil), digest[:]) {
		return "", transferProblem("publish_copy", "digest_mismatch", errManifest, nil)
	}
	if err = f.Sync(); err != nil {
		return "", err
	}
	info, err := f.Stat()
	if err != nil {
		return "", err
	}
	if err = f.Close(); err != nil {
		return "", err
	}
	return d.commitPart(ctx, p, t, tail, file, tmp, info)
}

func (d *desktop) commitPart(ctx context.Context, p device, t folderTarget, tail bool, file api.OfferedFile, tmp string, info os.FileInfo) (string, error) {
	actual := ""
	err := d.commitFolder(ctx, p, t, tail, func() error {
		now, err := t.root.Lstat(tmp)
		if err != nil || !files.SameSource(info, now) {
			return transferProblem("publish_identity", "identity_changed", errManifest, err)
		}
		for i := 0; i < 10000; i++ {
			suffix := ""
			if t.grant.Access == api.DropOnly {
				suffix = "-" + rand.Text()[:12]
			} else if i > 0 {
				suffix = fmt.Sprintf(" (%d)", i)
			}
			actual = numberedName(file.Name, suffix)
			err = t.root.Link(tmp, actual)
			if !errors.Is(err, os.ErrExist) {
				return atStage("publish_link", err)
			}
		}
		return os.ErrExist
	})
	return actual, err
}

func numberedName(name, suffix string) string {
	ext := filepath.Ext(name)
	if len(ext) > 80 {
		ext = ""
	}
	stem := strings.TrimSuffix(name, ext)
	for len(stem)+len(ext)+len(suffix) > files.MaxNameBytes {
		_, n := utf8.DecodeLastRuneInString(stem)
		stem = stem[:len(stem)-n]
	}
	return stem + suffix + ext
}

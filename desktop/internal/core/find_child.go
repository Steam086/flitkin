package core

import (
	"context"
	"encoding/binary"
	"io"
	"net"
	"os"
	"time"

	"flitkin/internal/api"
	"flitkin/internal/files"
	"golang.org/x/text/unicode/norm"
)

const findChild byte = 11

func readChildName(c io.Reader) (string, error) {
	var size [1]byte
	if _, err := io.ReadFull(c, size[:]); err != nil {
		return "", err
	}
	b := make([]byte, size[0])
	if _, err := io.ReadFull(c, b); err != nil || !norm.NFC.IsNormal(b) || files.ValidateName(string(b), files.MaxNameBytes) != nil {
		return "", errManifest
	}
	return string(b), nil
}

func (d *desktop) findChild(ctx context.Context, c net.Conn, root *os.Root, pin string, g folderGrant, parent folderEntry, name string, scan *scanRequest) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, treeStall)
	defer cancel()
	c.SetDeadline(time.Now().Add(treeStall))
	ctx, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	go watchScan(c, stop)
	info, offset, err := scan.findName(ctx, root, parent.relative, name)
	if err != nil || info == nil {
		scan.fail(ctx, err)
		return nil, errUnknown
	}
	target := directoryRow{info, name}.entry(g.ID, parent.relative)
	d.pairs.Lock()
	defer d.pairs.Unlock()
	if ctx.Err() != nil {
		scan.fail(ctx, ctx.Err())
		return nil, ctx.Err()
	}
	d.cacheFolderPage(pin, parent, []folderEntry{target})
	scan.rows = 1
	page := pageHeader(1, false)
	appendItem(page, target.id, name, target.info.IsDir(), target.info.Size(), target.info.ModTime().UnixMilli())
	return append(binary.BigEndian.AppendUint32([]byte{findChild}, offset), page.Bytes()...), nil
}

func (e *Engine) lookupChild(ctx context.Context, pin, route, parent, name string) (api.FolderItem, uint32, error) {
	p, err := e.browse(ctx, pin, api.BrowseRequest{Parent: parent}, &browseAttempt{find: name, expectedRoute: route})
	if err != nil {
		return api.FolderItem{}, 0, err
	}
	return p.Items[0], p.FoundOffset, nil
}

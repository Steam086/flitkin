package core

import (
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"net"
	"os"
	"path/filepath"
	"time"

	"flitkin/internal/api"
	"flitkin/internal/files"
	"flitkin/internal/i18n"
	"golang.org/x/text/unicode/norm"
)

const (
	streamTree  byte = 10
	streamDepth      = 64
	treeFrame        = 2 + 128*(2+files.MaxNameBytes+16)
	treeStall        = 45 * time.Second
)

var errTreeScan = api.Fail("SCAN_FAILED", i18n.Wire("scan.failed"))
var errTreeLost = api.Fail("NETWORK_INTERRUPTED", i18n.Wire("scan.disconnected"))

func sendTree(parent context.Context, c net.Conn, root *os.Root, base string, scan *scanRequest) error {
	scan.stream = true
	ctx, cancel := context.WithCancelCause(parent)
	defer cancel(nil)
	stop := context.AfterFunc(ctx, func() { c.Close() })
	defer stop()
	c.SetReadDeadline(time.Time{})
	go watchScan(c, cancel)
	if err := scan.write(ctx, c, []byte{streamTree}, 0); err != nil {
		return err
	}
	idle := time.AfterFunc(treeStall, func() { cancel(context.DeadlineExceeded) })
	defer idle.Stop()
	if !scan.acquire(ctx) {
		return ctx.Err()
	}
	w := treeSender{c: c, idle: idle, sent: scanRequest{start: scan.start, stream: true}}
	defer w.discard()
	frame := w.allocate()
	count := 0
	last := time.Now()
	flush := func(resume bool) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if count == 0 {
			return nil
		}
		binary.BigEndian.PutUint16(frame, uint16(len(frame)-2))
		binary.BigEndian.PutUint16(frame[2:], uint16(count))
		if resume {
			scan.yieldSlot()
		}
		var err error
		frame, err = w.send(ctx, cancel, frame, scan)
		if err != nil {
			return err
		}
		count, last = 0, time.Now()
		if resume && !scan.acquire(ctx) {
			return ctx.Err()
		}
		return nil
	}
	err := walkSharedTree(ctx, root, base, scan, func(depth int, name string, info os.FileInfo) error {
		sample := scan.startRow()
		size := info.Size()
		if info.IsDir() {
			size = -1
		}
		frame = append(frame, byte(depth), byte(len(name)))
		frame = append(frame, name...)
		frame = binary.BigEndian.AppendUint64(frame, uint64(size))
		frame = binary.BigEndian.AppendUint64(frame, uint64(info.ModTime().UnixMilli()))
		count++
		scan.endRow(sample)
		if count == 128 || time.Since(last) >= 80*time.Millisecond {
			if err := flush(true); err != nil {
				return err
			}
		}
		return nil
	})
	if !scan.slot.IsZero() {
		scan.release()
		if e := flush(false); e != nil {
			err = e
		}
	}
	scan.WalkNS = scan.SlotNS
	if e := w.join(scan); e != nil {
		return e
	}
	if ctx.Err() != nil {
		scan.fail(ctx, ctx.Err())
		return ctx.Err()
	}
	if scan.outcome != scanPending {
		return err
	}
	c.SetWriteDeadline(time.Now().Add(treeStall))
	if err != nil {
		scan.fail(ctx, err)
		return scan.errorTerminal(ctx, c, []byte{255, 255})
	}
	return scan.complete(ctx, c, []byte{0, 0})
}

func walkSharedTree(ctx context.Context, root *os.Root, base string, scan *scanRequest, emit func(int, string, os.FileInfo) error) error {
	var ancestors []os.FileInfo
	var visit func(*os.Root, string) error
	visit = func(dir *os.Root, rel string) error {
		info, err := dir.Stat(".")
		if err != nil {
			return err
		}
		if len(ancestors) > streamDepth {
			return errTreeScan
		}
		for _, a := range ancestors {
			if os.SameFile(a, info) {
				return errTreeScan
			}
		}
		ancestors = append(ancestors, info)
		defer func() { ancestors = ancestors[:len(ancestors)-1] }()
		return eachShareable(ctx, dir, rel, scan, len(ancestors)-1, func(info os.FileInfo, name string) error {
			if err := emit(len(ancestors)-1, name, info); err != nil {
				return err
			}
			if !info.IsDir() {
				return nil
			}
			child, err := openChild(dir, info.Name(), info, scan)
			if err != nil {
				return err
			}
			defer child.Close()
			return visit(child, filepath.Join(rel, info.Name()))
		})
	}
	scan.Scans++
	return visit(root, base)
}

func readTree(c net.Conn, collect func(api.RemoteMatch) error) error {
	var head [2]byte
	var buf [treeFrame]byte
	type branch struct {
		path  string
		names map[string]bool
	}
	stack := []branch{{"", map[string]bool{}}}
	for {
		c.SetReadDeadline(time.Now().Add(treeStall))
		if _, err := io.ReadFull(c, head[:]); err != nil {
			return errTreeLost
		}
		n := int(binary.BigEndian.Uint16(head[:]))
		switch n {
		case 0:
			return nil
		case 65535:
			return errTreeScan
		}
		if n < 2 || n > len(buf) {
			return errManifest
		}
		if _, err := io.ReadFull(c, buf[:n]); err != nil {
			return errTreeLost
		}
		count := binary.BigEndian.Uint16(buf[:])
		if count == 0 || count > 128 {
			return errManifest
		}
		body := bytes.NewBuffer(buf[2:n])
		for range count {
			h := body.Next(2)
			if len(h) != 2 || int(h[0]) >= len(stack) || h[0] > streamDepth || h[1] > files.MaxNameBytes {
				return errManifest
			}
			stack = stack[:int(h[0])+1]
			parent := stack[h[0]]
			name := string(body.Next(int(h[1])))
			meta := body.Next(16)
			if len(meta) != 16 || !norm.NFC.IsNormalString(name) || files.ValidateName(name, files.MaxNameBytes) != nil || parent.names[name] {
				return errManifest
			}
			parent.names[name] = true
			m := api.RemoteMatch{Path: parent.path + "/" + name, Size: int64(binary.BigEndian.Uint64(meta)), Modified: int64(binary.BigEndian.Uint64(meta[8:]))}
			if m.Size < -1 || m.Size > files.MaxFileBytes || len(m.Path) > 4096 {
				return errManifest
			}
			if m.Size < 0 {
				stack = append(stack, branch{m.Path, map[string]bool{}})
			}
			if err := collect(m); err != nil {
				return err
			}
		}
		if body.Len() != 0 {
			return errManifest
		}
	}
}

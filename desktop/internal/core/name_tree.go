package core

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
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
	nameTree       byte = 9
	maxSearchPaths      = 8 << 20
)

var errSearchLimit = api.Fail("LIST_LIMIT", i18n.Wire("search.tooLarge"))

func encodeNameTree(parent context.Context, c net.Conn, root *os.Root, base string, scan *scanRequest) ([]byte, error) {
	ctx, cancel := context.WithTimeout(parent, 10*time.Second)
	defer cancel()
	ctx, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	go watchScan(c, stop)
	if !scan.acquire(ctx) {
		return nil, errUnknown
	}
	defer scan.release()
	buf := bytes.NewBuffer([]byte{nameTree, 0, 0, 0})
	count, dirs := 0, 0
	var visit func(*os.Root, string, int, int) error
	visit = func(dir *os.Root, relative string, parent, depth int) error {
		dirs++
		if depth > maxTreeDepth || dirs > maxTreeDirs {
			return errIndexLimit
		}
		return eachShareable(ctx, dir, relative, scan, depth, func(info os.FileInfo, name string) error {
			count++
			if count > directoryLimit {
				return errIndexLimit
			}
			sample := scan.startRow()
			binary.Write(buf, binary.BigEndian, uint16(parent))
			buf.WriteByte(byte(len(name)))
			buf.WriteString(name)
			size := info.Size()
			if info.IsDir() {
				size = -1
			}
			binary.Write(buf, binary.BigEndian, size)
			binary.Write(buf, binary.BigEndian, info.ModTime().UnixMilli())
			scan.endRow(sample)
			if size >= 0 {
				return nil
			}
			child, err := openChild(dir, info.Name(), info, scan)
			if err != nil {
				return err
			}
			defer child.Close()
			return visit(child, filepath.Join(relative, info.Name()), count, depth+1)
		})
	}
	start := scan.startWalk()
	err := visit(root, base, 0, 0)
	scan.endWalk(start)
	if err != nil {
		scan.fail(ctx, err)
	}
	if errors.Is(err, errIndexLimit) || errors.Is(err, context.DeadlineExceeded) {
		return []byte{nameTree, sortLimit}, nil
	}
	if err != nil {
		return nil, err
	}
	scan.rows = count
	binary.BigEndian.PutUint16(buf.Bytes()[2:], uint16(count))
	return buf.Bytes(), nil
}

func readNameTree(r io.Reader) ([]api.RemoteMatch, error) {
	var status byte
	if binary.Read(r, binary.BigEndian, &status) != nil {
		return nil, errManifest
	}
	if status == sortLimit {
		return nil, errSearchLimit
	}
	var count uint16
	if status != 0 || binary.Read(r, binary.BigEndian, &count) != nil || count > directoryLimit {
		return nil, errManifest
	}
	rows := make([]api.RemoteMatch, 0, count)
	seen := make(map[string]bool, count)
	budget := maxSearchPaths
	for range count {
		var h [3]byte
		if _, err := io.ReadFull(r, h[:]); err != nil || h[2] > files.MaxNameBytes {
			return nil, errManifest
		}
		var row api.RemoteMatch
		if parent := int(binary.BigEndian.Uint16(h[:])); parent > 0 {
			if parent > len(rows) || rows[parent-1].Size >= 0 {
				return nil, errManifest
			}
			row.Path = rows[parent-1].Path
		}
		name := make([]byte, h[2])
		if _, err := io.ReadFull(r, name); err != nil || !norm.NFC.IsNormal(name) || files.ValidateName(string(name), files.MaxNameBytes) != nil {
			return nil, errManifest
		}
		row.Path += "/" + string(name)
		budget -= len(row.Path)
		if budget < 0 || len(row.Path) > 4096 {
			return nil, errSearchLimit
		}
		if seen[row.Path] {
			return nil, api.Fail("PATH_AMBIGUOUS", i18n.Wire("search.duplicate"))
		}
		seen[row.Path] = true
		if binary.Read(r, binary.BigEndian, &row.Size) != nil || binary.Read(r, binary.BigEndian, &row.Modified) != nil || row.Size < -1 || row.Size > files.MaxFileBytes {
			return nil, errManifest
		}
		rows = append(rows, row)
	}
	return rows, nil
}

package core

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	sortedList     byte = 8
	sortPrefix          = "FKS1"
	directoryLimit      = 10000
	indexIdle           = 10 * time.Minute
	sortExpired    byte = 1
	sortLimit      byte = 2
)

type listOrder byte
type sortedQuery struct {
	order listOrder
	token string
}

func readSortedQuery(r io.Reader, offset uint32) (sortedQuery, error) {
	var h [2]byte
	if _, err := io.ReadFull(r, h[:]); err != nil || h[0] >= 16 || h[0]&3 == 3 ||
		h[1] > 64 || offset >= directoryLimit || offset%pageSize != 0 || (offset > 0 && h[1] == 0) {
		return sortedQuery{}, errManifest
	}
	id := make([]byte, int(h[1]))
	if _, err := io.ReadFull(r, id); err != nil {
		return sortedQuery{}, err
	}
	for _, c := range id {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9') {
			return sortedQuery{}, errManifest
		}
	}
	return sortedQuery{listOrder(h[0]), string(id)}, nil
}

type directoryKey struct {
	pin, grant, parent, handle string
	tail                       bool
}
type indexRow struct {
	directoryRow
	folded string
}
type folderIndex struct {
	key    directoryKey
	token  string
	data   *directoryData
	folded []string
	path   string
	epoch  uint64
	bytes  int
	last   time.Time
	mu     sync.Mutex
	orders map[listOrder][]int32
}

func digitEnd(s string) int {
	i := 0
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		i++
	}
	return i
}

func naturalName(a, b string) int {
	for len(a) > 0 && len(b) > 0 {
		i, j := digitEnd(a), digitEnd(b)
		if i > 0 && j > 0 {
			x, y := strings.TrimLeft(a[:i], "0"), strings.TrimLeft(b[:j], "0")
			if d := cmp.Compare(len(x), len(y)); d != 0 {
				return d
			}
			if d := strings.Compare(x, y); d != 0 {
				return d
			}
			if i != j {
				return cmp.Compare(i, j)
			}
			a, b = a[i:], b[j:]
		} else {
			if a[0] != b[0] {
				return cmp.Compare(a[0], b[0])
			}
			a, b = a[1:], b[1:]
		}
	}
	return cmp.Compare(len(a), len(b))
}

func (o listOrder) compare(a, b indexRow) int {
	if o&8 != 0 && a.info.IsDir() != b.info.IsDir() {
		if a.info.IsDir() {
			return -1
		}
		return 1
	}
	var d int
	switch o & 3 {
	case 0:
		d = naturalName(a.folded, b.folded)
	case 1:
		if a.info.IsDir() != b.info.IsDir() {
			if a.info.IsDir() {
				return 1
			}
			return -1
		}
		if !a.info.IsDir() {
			d = cmp.Compare(a.info.Size(), b.info.Size())
		}
	case 2:
		x, y := a.info.ModTime().UnixMilli(), b.info.ModTime().UnixMilli()
		if (x > 0) != (y > 0) {
			if x > 0 {
				return -1
			}
			return 1
		}
		if x > 0 {
			d = cmp.Compare(x, y)
		}
	}
	if d != 0 {
		if o&4 != 0 {
			return -d
		}
		return d
	}
	if o&3 != 0 {
		if d = naturalName(a.folded, b.folded); d != 0 {
			return d
		}
	}
	if d = strings.Compare(a.name, b.name); d != 0 {
		return d
	}
	return strings.Compare(a.info.Name(), b.info.Name())
}

func (idx *folderIndex) sorted(order listOrder, scan *scanRequest) []int32 {
	idx.mu.Lock()
	defer idx.mu.Unlock()
	if ids, ok := idx.orders[order]; ok {
		scan.reused = true
		return ids
	}
	start := time.Now()
	ids := make([]int32, idx.data.count)
	for i := range ids {
		ids[i] = int32(i)
	}
	slices.SortFunc(ids, func(i, j int32) int {
		return order.compare(indexRow{idx.data.row(int(i)), idx.folded[i]}, indexRow{idx.data.row(int(j)), idx.folded[j]})
	})
	scan.SortNS = uint64(time.Since(start))
	scan.sorted = true
	idx.orders[order] = ids
	return ids
}

var errIndexLimit = errors.New("directory index budget exceeded")

func scanDirectory(ctx context.Context, root *os.Root, key directoryKey, scan *scanRequest) (*folderIndex, error) {
	r, err := scan.openDirectory(ctx, root, key.parent, true)
	if err != nil {
		return nil, err
	}
	defer r.finish(ctx)
	if !scan.acquire(ctx) {
		return nil, errUnknown
	}
	defer scan.release()
	idx := &folderIndex{key: key, token: rand.Text(), bytes: 16384, orders: make(map[listOrder][]int32)}
	if r.view != nil {
		idx.path = filepath.Join(r.view.path, key.parent)
		idx.epoch = r.epoch
	}
	add := func(row directoryRow) error {
		folded := strings.ToLower(row.name)
		idx.bytes += 512 + len(row.info.Name()) + len(row.name) + len(folded)
		if len(idx.folded) >= directoryLimit || idx.bytes > 8<<20 {
			scan.entryLimit = len(idx.folded) >= directoryLimit
			scan.memoryLimit = idx.bytes > 8<<20
			return errIndexLimit
		}
		idx.folded = append(idx.folded, folded)
		return nil
	}
	defer scan.endWalk(scan.startWalk())
	if r.snapshot != nil {
		data := r.snapshot.data
		var ok bool
		if data.count <= directoryLimit {
			ok, err = r.verify(ctx, 0, nil)
		}
		if err != nil {
			return nil, err
		}
		if ok {
			r.hit = true
			idx.data = data
			idx.folded = make([]string, 0, data.count)
			for i := range data.count {
				if err := add(data.row(i)); err != nil {
					return nil, err
				}
			}
			return idx, nil
		}
		if data.count > directoryLimit {
			r.fallback = true
		} else {
			r.rejectSnapshot()
		}
	}
	if err := r.enumerate(ctx, 0, true, add); err != nil {
		return nil, err
	}
	if r.damaged || r.version.info != nil && !r.stable() {
		return nil, errUnknown
	}
	idx.data = r.data
	return idx, nil
}

func (b *folderBrowser) removeIndex(token string, counter *uint64) {
	b.cache.sorted(b.indices[token], -1)
	b.snapshots.Bytes -= b.indices[token].bytes
	*counter++
	delete(b.indices, token)
}

func (d *desktop) retainIndex(idx *folderIndex) {
	b := &d.browser
	if b.indices == nil {
		b.indices = make(map[string]*folderIndex)
	}
	if b.indices[idx.token] == nil {
		b.cache.sorted(idx, 1)
		b.snapshots.Created++
		b.snapshots.Bytes += idx.bytes
	}
	idx.last = time.Now()
	b.indices[idx.token] = idx
	for {
		var oldest *folderIndex
		total := 0
		for _, v := range b.indices {
			total += v.bytes
			if oldest == nil || v.last.Before(oldest.last) {
				oldest = v
			}
		}
		if total <= 64<<20 && len(b.indices) <= 32 {
			break
		}
		b.removeIndex(oldest.token, &b.snapshots.Evicted)
	}
	b.snapshots.PeakBytes = max(b.snapshots.PeakBytes, b.snapshots.Bytes)
	if b.expiry == nil {
		b.expiry = time.AfterFunc(indexIdle, d.expireIndices)
	}
}

func (d *desktop) expireIndices() {
	d.pairs.Lock()
	defer d.pairs.Unlock()
	b := &d.browser
	b.expiry = nil
	next := indexIdle
	for token, v := range b.indices {
		left := indexIdle - time.Since(v.last)
		if left <= 0 {
			b.removeIndex(token, &b.snapshots.Expired)
		} else {
			next = min(next, left)
		}
	}
	if len(b.indices) > 0 {
		b.expiry = time.AfterFunc(next, d.expireIndices)
	}
}

func (d *desktop) sortedPage(ctx context.Context, c net.Conn, root *os.Root, key directoryKey, parent folderEntry, q sortedQuery, offset uint32, scan *scanRequest) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var idx *folderIndex
	if q.token == "" {
		scan.build = true
		var stop context.CancelCauseFunc
		ctx, stop = context.WithCancelCause(ctx)
		defer stop(nil)
		go watchScan(c, stop)
		var err error
		idx, err = scanDirectory(ctx, root, key, scan)
		if err != nil {
			scan.fail(ctx, err)
			scan.scanTimeout = scan.outcome == scanTimedOut
		}
		if errors.Is(err, errIndexLimit) || errors.Is(err, context.DeadlineExceeded) {
			return []byte{sortedList, sortLimit}, nil
		}
		if err != nil {
			return nil, err
		}
	} else {
		d.pairs.Lock()
		scan.query = true
		idx = d.browser.indices[q.token]
		valid := idx != nil && idx.key == key && time.Since(idx.last) < indexIdle
		d.pairs.Unlock()
		scan.hit = valid
		if !valid {
			scan.fail(ctx, errUnknown)
			return []byte{sortedList, sortExpired}, nil
		}
	}
	start := int(offset)
	if start != 0 && start >= idx.data.count {
		return nil, errManifest
	}
	if err := ctx.Err(); err != nil {
		scan.fail(ctx, err)
		return nil, err
	}
	ids := idx.sorted(q.order, scan)
	end := min(start+pageSize, len(ids))
	buf := bytes.NewBuffer([]byte{sortedList, 0, byte(len(idx.token))})
	buf.WriteString(idx.token)
	binary.Write(buf, binary.BigEndian, uint32(len(ids)))
	buf.Write(pageHeader(end-start, end < len(ids)).Bytes())
	page := make([]folderEntry, 0, end-start)
	for _, i := range ids[start:end] {
		row := idx.data.row(int(i))
		entry := row.entry(key.grant, parent.relative)
		page = append(page, entry)
		id := entry.id
		appendItem(buf, id, row.name, row.info.IsDir(), row.info.Size(), row.info.ModTime().UnixMilli())
	}
	d.pairs.Lock()
	defer d.pairs.Unlock()
	if ctx.Err() != nil {
		scan.fail(ctx, ctx.Err())
		return nil, ctx.Err()
	}
	if q.token == "" {
		c := &d.browser.cache
		c.mu.Lock()
		stale := c.closed || c.epoch != idx.epoch
		c.mu.Unlock()
		if stale {
			scan.fail(ctx, errUnknown)
			return []byte{sortedList, sortExpired}, nil
		}
	}
	if q.token != "" && d.browser.indices[q.token] != idx {
		scan.hit = false
		scan.fail(ctx, errUnknown)
		return []byte{sortedList, sortExpired}, nil
	}
	d.retainIndex(idx)
	d.cacheFolderPage(key.pin, parent, page)
	scan.rows = len(page)
	return buf.Bytes(), nil
}

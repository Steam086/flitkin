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

	"flitkin/internal/files"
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
type folderIndex struct {
	key    directoryKey
	token  string
	data   *directoryData
	folded []string
	path   string
	epoch  uint64
	bytes  int
	last   time.Time
	use    uint64
	mu     sync.Mutex
	orders map[listOrder][]int32
}

// Only ASCII digits form runs, so lowercasing cannot grow a run past the name limit.
const _ byte = files.MaxNameBytes

// Numeric runs sort by significant length, digits, then leading zero count.
// Keep the first byte in '0'..'9' so punctuation and UTF-8 retain their order.
func naturalKey(s string) string {
	var buf [2 * files.MaxNameBytes]byte
	key := buf[:0]
	start := 0
	for i := 0; i < len(s); {
		if s[i]-'0' > 9 {
			i++
			continue
		}
		key = append(key, s[start:i]...)
		first := i
		for i < len(s) && s[i] == '0' {
			i++
		}
		digits := i
		for i < len(s) && s[i]-'0' <= 9 {
			i++
		}
		n, zeros := i-digits, digits-first
		key = append(key, '0'+byte(min(n, 9)))
		if n >= 9 {
			key = append(key, byte(n))
		}
		// The last digit has a padding bit, avoiding a count byte on unpadded runs.
		if n > 0 {
			key = append(key, s[digits:i-1]...)
			key = append(key, 2*s[i-1]+byte(min(zeros, 1)))
		}
		if zeros > 0 {
			key = append(key, byte(zeros))
		}
		start = i
	}
	if start == 0 {
		return s
	}
	return string(append(key, s[start:]...))
}

func (idx *folderIndex) compareNames(i, j int32, descending bool) int {
	if d := strings.Compare(idx.folded[i], idx.folded[j]); d != 0 {
		if descending {
			return -d
		}
		return d
	}
	a, b := idx.data.row(int(i)), idx.data.row(int(j))
	if d := strings.Compare(a.name, b.name); d != 0 {
		return d
	}
	return strings.Compare(a.info.Name(), b.info.Name())
}

type folderSortKey struct {
	value int64
	rank  int32
	group byte
}

func (idx *folderIndex) sortIDs(order listOrder) []int32 {
	ids := make([]int32, idx.data.count)
	for i := range ids {
		ids[i] = int32(i)
	}
	if order&3 == 0 && order&8 == 0 {
		slices.SortFunc(ids, func(i, j int32) int { return idx.compareNames(i, j, order&4 != 0) })
		return ids
	}
	keys := make([]folderSortKey, len(ids))
	for i := range keys {
		info := idx.data.row(i).info
		k := &keys[i]
		// The low bit places unknown times last within each directory group.
		if order&8 != 0 && !info.IsDir() {
			k.group = 2
		}
		switch order & 3 {
		case 1:
			if !info.IsDir() {
				k.value = info.Size()
			} else if order&8 == 0 {
				k.group = 1
			}
		case 2:
			if ms := info.ModTime().UnixMilli(); ms > 0 {
				k.value = ms
			} else {
				k.group++
			}
		}
	}
	// Secondary names always ascend, including for descending size and time.
	ascending := idx.orders[0]
	ranked := order&3 != 0 && ascending != nil
	if ranked {
		copy(ids, ascending)
		for rank, i := range ascending {
			keys[i].rank = int32(rank)
		}
	}
	slices.SortFunc(ids, func(i, j int32) int {
		a, b := keys[i], keys[j]
		if a.group != b.group {
			return cmp.Compare(a.group, b.group)
		}
		if a.value != b.value {
			if order&4 != 0 {
				return cmp.Compare(b.value, a.value)
			}
			return cmp.Compare(a.value, b.value)
		}
		if ranked {
			return cmp.Compare(a.rank, b.rank)
		}
		return idx.compareNames(i, j, order&7 == 4)
	})
	return ids
}

func (idx *folderIndex) sorted(order listOrder, scan *scanRequest) []int32 {
	idx.mu.Lock()
	defer idx.mu.Unlock()
	if ids, ok := idx.orders[order]; ok {
		scan.reused = true
		return ids
	}
	start := time.Now()
	ids := idx.sortIDs(order)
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
		// Keep the original admission charge. The fixed allowance covers key
		// expansion (at most 110 bytes) and all twelve int32 permutations.
		idx.bytes += 512 + len(row.info.Name()) + len(row.name) + len(folded)
		if len(idx.folded) >= directoryLimit || idx.bytes > 8<<20 {
			scan.entryLimit = len(idx.folded) >= directoryLimit
			scan.memoryLimit = idx.bytes > 8<<20
			return errIndexLimit
		}
		idx.folded = append(idx.folded, naturalKey(folded))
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
	b.indexUse++
	idx.use = b.indexUse
	idx.last = time.Now()
	b.indices[idx.token] = idx
	for {
		var oldest *folderIndex
		total := 0
		for _, v := range b.indices {
			total += v.bytes
			if oldest == nil || v.use < oldest.use {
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

package core

import (
	"context"
	"encoding/binary"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"flitkin/internal/api"
	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
)

const providerSearch byte = 13
const providerBudget = 64 << 20

type searchRequest struct {
	needle  string
	refresh bool
}

func readSearchRequest(r io.Reader) (searchRequest, error) {
	var h [2]byte
	if _, err := io.ReadFull(r, h[:]); err != nil || h[0] > 1 || h[1] == 0 || h[1] > api.MaxSearchQueryBytes {
		return searchRequest{}, errManifest
	}
	raw := make([]byte, h[1])
	if _, err := io.ReadFull(r, raw); err != nil || !utf8.Valid(raw) || strings.TrimSpace(string(raw)) == "" {
		return searchRequest{}, errManifest
	}
	return searchRequest{cases.Fold().String(norm.NFC.String(string(raw))), h[0] == 1}, nil
}

// Protected by pairs. A cached name never authorizes a file operation.
type providerCache struct {
	epoch   uint64
	entries []providerIndex
	expiry  *time.Timer
}

type providerIndex struct {
	key   directoryKey
	path  string
	index *searchIndex
}

func (c *providerCache) invalidate(matches func(providerIndex) bool) {
	c.epoch++
	if matches == nil {
		c.entries = nil
	} else {
		c.entries = slices.DeleteFunc(c.entries, matches)
	}
	if len(c.entries) == 0 && c.expiry != nil {
		c.expiry.Stop()
		c.expiry = nil
	}
}

func (d *desktop) retainSearch(key directoryKey, root string, idx *searchIndex) {
	c := &d.browser.searches
	idx.until = time.Now().Add(searchTTL)
	saved := []providerIndex{{key, filepath.Join(root, key.parent), idx}}
	size := idx.weight()
	for _, v := range c.entries {
		if v.key != key && time.Now().Before(v.index.until) && size+v.index.weight() <= providerBudget && len(saved) < maxSearchIndexes {
			saved = append(saved, v)
			size += v.index.weight()
		}
	}
	c.entries = saved
	if c.expiry != nil {
		c.expiry.Stop()
	}
	c.expiry = time.AfterFunc(searchTTL, func() {
		d.pairs.Lock()
		defer d.pairs.Unlock()
		if len(c.entries) > 0 && !time.Now().Before(c.entries[0].index.until) {
			c.entries = nil
			c.expiry = nil
		}
	})
}

func indexSharedTree(ctx context.Context, root *os.Root, base string, scan *scanRequest, idx *searchIndex) error {
	fold := cases.Fold()
	var paths [streamDepth + 2]string
	paths[0] = "/"
	var names [streamDepth + 1]map[string]bool
	names[0] = map[string]bool{}
	return walkSharedTree(ctx, root, base, scan, func(depth int, name string, info os.FileInfo) error {
		if names[depth][name] {
			return errManifest
		}
		names[depth][name] = true
		size := info.Size()
		if info.IsDir() {
			size = -1
			paths[depth+1] = paths[depth] + name + "/"
			if depth < streamDepth {
				names[depth+1] = map[string]bool{}
			}
		}
		if idx.weight() >= providerBudget {
			return errSearchLimit
		}
		if err := idx.addName("", paths[depth], name, size, info.ModTime().UnixMilli(), fold); err != nil {
			return err
		}
		if idx.count%128 == 0 && scanContended() {
			return scan.rotate(ctx)
		}
		return ctx.Err()
	})
}

func (d *desktop) serveSearch(parent context.Context, c net.Conn, root *os.Root, key directoryKey, q searchRequest, scan *scanRequest) error {
	ctx, stop := context.WithTimeout(parent, 35*time.Second)
	defer stop()
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	c.SetDeadline(time.Now().Add(40 * time.Second))
	go watchScan(c, cancel)
	data, err := d.searchReply(ctx, root, key, q, scan)
	if err != nil {
		return err
	}
	return scan.complete(ctx, c, data)
}

// Keep the index and ranking out of the potentially blocking network write.
func (d *desktop) searchReply(ctx context.Context, root *os.Root, key directoryKey, q searchRequest, scan *scanRequest) ([]byte, error) {
	d.pairs.Lock()
	cache := &d.browser.searches
	if q.refresh {
		cache.invalidate(func(v providerIndex) bool { return v.key == key })
	}
	epoch := cache.epoch
	var idx *searchIndex
	for _, v := range cache.entries {
		if v.key == key && time.Now().Before(v.index.until) {
			idx = v.index
			break
		}
	}
	d.pairs.Unlock()
	if !scan.acquire(ctx) {
		return nil, ctx.Err()
	}
	defer func() {
		if !scan.slot.IsZero() {
			scan.release()
		}
	}()
	partial := byte(0)
	if idx == nil {
		idx = &searchIndex{}
		err := indexSharedTree(ctx, root, key.parent, scan, idx)
		scan.WalkNS = scan.SlotNS
		if !scan.slot.IsZero() {
			scan.WalkNS += uint64(time.Since(scan.slot))
		}
		if err == errSearchLimit {
			partial = 1
		} else if err != nil {
			scan.fail(ctx, err)
			return nil, err
		}
		d.pairs.Lock()
		if partial == 0 && idx.weight() <= providerBudget && epoch == cache.epoch && ctx.Err() == nil {
			d.retainSearch(key, scan.view.path, idx)
		}
		d.pairs.Unlock()
	}
	rank := newRanking(q.needle)
	for rank.scanned < idx.count {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		rank.advance(idx, min(idx.count, rank.scanned+chunkSize))
		if scanContended() {
			if err := scan.rotate(ctx); err != nil {
				return nil, err
			}
		}
	}
	scan.release()
	scan.rows = len(rank.hits)
	return rank.encodeProviderReply(idx.count, partial), nil
}

// The provider consumes the heap once. Live searches still need it for later edits.
func (r *ranking) encodeProviderReply(count int, partial byte) []byte {
	slices.SortFunc(r.hits, compareHit)
	size := 12
	for _, h := range r.hits {
		size += 18 + len(h.row.parent) + len(h.row.raw)
	}
	data := make([]byte, 0, size)
	data = append(data, providerSearch, partial)
	data = binary.BigEndian.AppendUint32(data, uint32(count))
	data = binary.BigEndian.AppendUint32(data, uint32(r.total))
	data = binary.BigEndian.AppendUint16(data, uint16(len(r.hits)))
	for _, h := range r.hits {
		row := h.row
		data = binary.BigEndian.AppendUint16(data, uint16(len(row.parent)+len(row.raw)))
		data = append(data, row.parent...)
		data = append(data, row.raw...)
		data = binary.BigEndian.AppendUint64(data, uint64(row.size))
		data = binary.BigEndian.AppendUint64(data, uint64(row.modified))
	}
	return data
}

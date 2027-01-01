package core

import (
	"context"
	"io"
	"os"
	"strings"
	"time"
)

const ambiguousName int32 = -1

func (d *directoryData) nameIndex() map[string]int32 {
	byName := make(map[string]int32, d.count)
	for i := range d.count {
		name := d.row(i).name
		if _, ok := byName[name]; ok {
			byName[name] = ambiguousName
		} else {
			byName[name] = int32(i)
		}
	}
	return byName
}

func (r *directoryRead) index() map[string]int32 {
	s, c := r.snapshot, r.view.cache
	s.namesOnce.Do(func() {
		cost := 256 + 48*s.data.count
		c.mu.Lock()
		if c.entries[r.key] != s || cost+s.data.bytes+snapshotCost(r.key) > c.maxBytes() || cost+s.data.bytes > c.capacity() {
			c.totals.OverBudget++
			c.mu.Unlock()
			return
		}
		s.nameBytes = cost
		c.totals.NameIndices++
		c.totals.DerivedBytes += cost
		c.totals.Bytes += cost
		c.trim()
		c.mu.Unlock()
		s.names = s.data.nameIndex()
	})
	return s.names
}

func (r *directoryRead) lookupName(ctx context.Context, name string) (os.FileInfo, uint32, bool) {
	if !time.Now().Before(r.snapshot.until) || !r.version.strong && !r.verifyNames(ctx) {
		return nil, 0, false
	}
	m := r.index()
	i, ok := m[name]
	if m == nil {
		r.scan.CacheBypasses++
		for j := range r.snapshot.data.count {
			if ctx.Err() != nil {
				return nil, 0, false
			}
			if r.snapshot.data.row(j).name == name {
				if ok {
					return nil, 0, false
				}
				i, ok = int32(j), true
			}
		}
	}
	if !ok || i == ambiguousName {
		return nil, 0, !ok && r.stable()
	}
	if i < 0 || int(i) >= r.snapshot.data.count {
		return nil, 0, false
	}
	row := r.snapshot.data.row(int(i))
	info, valid := r.recheck(row)
	return info, uint32(i) / pageSize * pageSize, valid && row.name == name && r.stable()
}

func (scan *scanRequest) findName(ctx context.Context, root *os.Root, relative, name string) (os.FileInfo, uint32, error) {
	r, err := scan.openDirectory(ctx, root, relative, true)
	if err != nil {
		return nil, 0, err
	}
	defer r.finish(ctx)
	if !scan.acquire(ctx) {
		return nil, 0, errUnknown
	}
	defer scan.release()
	defer scan.endWalk(scan.startWalk())
	if r.snapshot != nil {
		if target, offset, ok := r.lookupName(ctx, name); ok {
			r.hit = true
			return target, offset, nil
		}
		r.rejectSnapshot()
	}
	var target os.FileInfo
	var n, offset uint32
	err = r.enumerate(ctx, 0, false, func(row directoryRow) error {
		if n == ^uint32(0) {
			return errManifest
		}
		if row.name == name {
			if target != nil {
				return errManifest
			}
			target = row.info
			offset = n / pageSize * pageSize
		}
		n++
		return nil
	})
	if r.damaged || r.version.info != nil && !r.stable() {
		return nil, 0, errUnknown
	}
	return target, offset, err
}

func (r *directoryRead) verifyNames(ctx context.Context) bool {
	dir, err := r.root.Open(".")
	if err != nil {
		return false
	}
	defer dir.Close()
	r.scan.directory(0)
	r.scan.PartialDirs++
	d := r.snapshot.data
	i := 0
	for ctx.Err() == nil {
		entries, err := r.scan.readDir(dir)
		for _, entry := range entries {
			if strings.HasPrefix(entry.Name(), ".") {
				continue
			}
			if i >= d.count || d.row(i).info.Name() != entry.Name() {
				return false
			}
			i++
		}
		if err == io.EOF {
			r.scan.PartialDirs--
			r.scan.FullDirs++
			return i == d.count
		}
		if err != nil {
			return false
		}
	}
	return false
}

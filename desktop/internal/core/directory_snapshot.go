package core

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"flitkin/internal/files"
	"golang.org/x/text/unicode/norm"
)

type directoryRow struct {
	info os.FileInfo
	name string
}

const rowBlock = 256

type directoryData struct {
	blocks       [][]directoryRow
	count, bytes int
	refs         int
}

func (d *directoryData) row(i int) directoryRow { return d.blocks[i/rowBlock][i%rowBlock] }
func (d *directoryData) append(row directoryRow) {
	if d.count%rowBlock == 0 {
		n := rowBlock
		if d.count == 0 {
			n = 4
		}
		d.blocks = append(d.blocks, make([]directoryRow, 0, n))
		d.bytes += 64 + n*32
	}
	i := len(d.blocks) - 1
	block := d.blocks[i]
	if len(block) == cap(block) {
		next := make([]directoryRow, len(block), min(rowBlock, 2*cap(block)))
		copy(next, block)
		d.bytes += (cap(next) - cap(block)) * 32
		block = next
	}
	d.blocks[i] = append(block, row)
	d.count++
	d.bytes += 240 + len(row.info.Name())
	if row.name != row.info.Name() {
		d.bytes += 16 + len(row.name)
	}
}

type directoryRead struct {
	view                        *directoryView
	scan                        *scanRequest
	key                         metadataKey
	dir                         *os.File
	root                        *os.Root
	version                     directoryVersion
	snapshot                    *directorySnapshot
	load                        *directoryLoad
	data                        *directoryData
	reserved, pinned            int
	epoch                       uint64
	damaged                     bool
	complete, unsafe, oversized bool
	waited, hit, fallback       bool
}

func (scan *scanRequest) openDirectory(ctx context.Context, root *os.Root, relative string, join bool) (*directoryRead, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	dir, err := root.Open(".")
	if err != nil {
		return nil, err
	}
	r := &directoryRead{view: scan.view, scan: scan, key: metadataKey{relative: relative}, dir: dir, root: root}
	if r.view == nil {
		return r, nil
	}
	r.key.rootID, r.key.rootPath = r.view.rootID, r.view.path
	scan.CacheLookups++
	for {
		r.version = directoryStamp(dir)
		r.version.ancestors = r.view.ancestors
		if r.version.info == nil {
			r.view.cache.mu.Lock()
			r.epoch = r.view.cache.epoch
			r.view.cache.mu.Unlock()
			scan.CacheBypasses++
			return r, nil
		}
		retry, err := r.lookup(ctx, join)
		if err != nil {
			r.finish(ctx)
			return nil, err
		}
		if !retry {
			return r, nil
		}
	}
}

func (r *directoryRead) stable() bool {
	current := restampDirectory(r.dir)
	current.ancestors = r.version.ancestors
	return r.version.same(current)
}
func (r *directoryRead) record(row directoryRow, sorted bool) {
	if !sorted && (r.load == nil || r.oversized || r.unsafe) {
		return
	}
	r.data.append(row)
	if r.load == nil || r.unsafe || r.oversized {
		return
	}
	c := r.view.cache
	if r.data.bytes+snapshotCost(r.key) > min(c.maxBytes(), c.capacity()) {
		r.oversized = true
	} else if r.data.bytes > r.reserved {
		const chunk = 64 << 10
		c.mu.Lock()
		if c.totals.BuildingBytes+chunk > directoryBuildBudget || r.view.building+chunk > directoryMaxBytes {
			r.unsafe = true
		} else {
			c.totals.BuildingBytes += chunk
			c.totals.PeakBuildingBytes = max(c.totals.PeakBuildingBytes, c.totals.BuildingBytes)
			r.view.building += chunk
			r.reserved += chunk
		}
		c.mu.Unlock()
	}
	if r.oversized || r.unsafe {
		if !sorted {
			r.data = nil
		}
		r.scan.CacheBypasses++
	}
}

var errPageReady = errors.New("requested page complete")

func (r *directoryRead) enumerate(ctx context.Context, depth int, sorted bool, visit func(directoryRow) error) error {
	scan := r.scan
	scan.directory(depth)
	defer func() {
		if r.complete {
			scan.FullDirs++
		} else {
			scan.PartialDirs++
		}
	}()
	if r.load != nil || sorted {
		r.data = &directoryData{}
	}
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		if scan.stream && scanContended() {
			if err := scan.rotate(ctx); err != nil {
				return err
			}
		}
		var names []string
		var children []os.DirEntry
		var err error
		if runtime.GOOS == "linux" {
			// ReadDir on an os.Root eagerly stats every entry, even beyond the requested page.
			names, err = scan.readNames(r.dir)
		} else {
			children, err = r.dir.ReadDir(pageSize)
			scan.ReadDirs++
			scan.Entries += uint64(len(children))
		}
		if err != nil && !errors.Is(err, io.EOF) {
			return err
		}
		for i := range len(names) + len(children) {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			var raw string
			if runtime.GOOS == "linux" {
				raw = names[i]
			} else {
				raw = children[i].Name()
			}
			info, e := r.root.Lstat(raw)
			scan.lstat(e, false)
			if e != nil || !files.Shareable(info) {
				scan.Filtered++
				if e != nil {
					r.damaged = true
				}
				// A hidden flag or size can change without invalidating the directory.
				if e != nil || !strings.HasPrefix(raw, ".") && (info.IsDir() || info.Mode().IsRegular()) && files.ValidateName(raw, files.MaxNameBytes) == nil {
					r.unsafe = true
				}
				continue
			}
			name := norm.NFC.String(info.Name())
			if len(name) > files.MaxNameBytes || len(filepath.Join(r.key.relative, raw)) > 4096 {
				scan.Filtered++
				continue
			}
			scan.shareable(info.IsDir())
			row := directoryRow{info, name}
			if e := visit(row); e != nil {
				return e
			}
			r.record(row, sorted)
		}
		if errors.Is(err, io.EOF) {
			r.complete = true
			return nil
		}
	}
}

func (r *directoryRead) recheck(row directoryRow) (os.FileInfo, bool) {
	info, err := r.root.Lstat(row.info.Name())
	r.scan.lstat(err, false)
	r.scan.TargetLstats++
	return info, err == nil && files.Shareable(info) && os.SameFile(row.info, info) && info.IsDir() == row.info.IsDir()
}

// On fallback, verify the emitted prefix exactly before sending more rows.
func eachShareable(ctx context.Context, root *os.Root, relative string, scan *scanRequest, depth int, visit func(os.FileInfo, string) error) error {
	r, err := scan.openDirectory(ctx, root, relative, false)
	if err != nil {
		return err
	}
	defer r.finish(ctx)
	if r.view != nil {
		previous := r.view.ancestors
		r.view.ancestors = &directoryAncestor{previous, r.version.info}
		defer func() { r.view.ancestors = previous }()
	}
	emitted := 0
	if r.snapshot != nil {
		ok, err := r.verify(ctx, depth, func(row directoryRow) error {
			emitted++
			return visit(row.info, row.name)
		})
		if err != nil {
			return err
		}
		if ok {
			r.hit = true
			return nil
		}
		r.rejectSnapshot()
	}
	n := 0
	err = r.enumerate(ctx, depth, false, func(row directoryRow) error {
		if n < emitted {
			if r.snapshot.data.row(n).info.Name() != row.info.Name() {
				return errManifest
			}
			n++
			return nil
		}
		return visit(row.info, row.name)
	})
	if err == nil && n != emitted {
		r.unsafe = true
		return errManifest
	}
	return err
}

func (r *directoryRead) verify(ctx context.Context, depth int, visit func(directoryRow) error) (bool, error) {
	d := r.snapshot.data

	before := r.scan.ReadDirs
	ok, err := verifyDirectory(ctx, r.dir, d, r.scan, visit)
	if r.scan.ReadDirs > before {
		r.scan.MaxDepth = max(r.scan.MaxDepth, uint64(depth))
	}
	if ok && !r.stable() {
		ok = false
	}
	if ok {
		r.scan.Verifications++
	}
	if ok || err != nil {
		return ok, err
	}
	r.scan.Uncertain++
	dir, err := r.root.Open(".")
	if err != nil {
		return false, err
	}
	r.dir.Close()
	r.dir = dir
	return false, nil
}

func (r *directoryRead) livePage(ctx context.Context, offset uint32) ([]directoryRow, bool, error) {
	var page []directoryRow
	start := time.Time{}
	more := false
	err := r.enumerate(ctx, 0, false, func(row directoryRow) error {
		if uint64(r.scan.Skipped) < uint64(offset) {
			r.scan.Skipped++
			return nil
		}
		if len(page) < pageSize {
			page = append(page, row)
			return nil
		}
		more = true
		if offset == 0 || r.load == nil || r.oversized || r.unsafe {
			return errPageReady
		}
		if start.IsZero() {
			start = time.Now()
		}
		if scanContended() || time.Since(start) > 500*time.Millisecond {
			return errPageReady
		}
		return nil
	})

	if err == errPageReady || more && ctx.Err() == nil {
		err = nil
	}
	return page, more, err
}

func (r *directoryRead) page(ctx context.Context, offset uint32) ([]directoryRow, bool, error) {
	if r.snapshot != nil && !time.Now().Before(r.snapshot.until) {
		r.rejectSnapshot()
		return r.livePage(ctx, offset)
	}
	if r.snapshot != nil {
		d := r.snapshot.data
		start := int(min(uint64(offset), uint64(d.count)))
		end := min(start+pageSize, d.count)
		page := make([]directoryRow, 0, end-start)
		for i := start; i < end; i++ {
			if ctx.Err() != nil {
				return nil, false, ctx.Err()
			}
			row := d.row(i)
			info, ok := r.recheck(row)
			if !ok {
				break
			}
			page = append(page, directoryRow{info, row.name})
		}
		valid := len(page) == end-start
		if valid && end < d.count {
			_, valid = r.recheck(d.row(end))
		}
		if valid && r.stable() {
			r.hit = true
			return page, end < d.count, nil
		}
		r.rejectSnapshot()
	}
	return r.livePage(ctx, offset)
}

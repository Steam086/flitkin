package core

import (
	"context"
	"encoding/binary"
	"os"
	"runtime"
	"sync"
	"syscall"
	"time"

	"github.com/ebitengine/purego"
	"golang.org/x/sys/unix"
)

type attrCall func(int32, *unix.Attrlist, *byte, uintptr, uint64) int32

func attrSymbol(name string) attrCall {
	addr, err := purego.Dlsym(purego.RTLD_DEFAULT, name)
	if err != nil {
		return nil
	}
	var f attrCall
	purego.RegisterFunc(&f, addr)
	return f
}

var attrCalls = sync.OnceValues(func() (attrCall, attrCall) {
	return attrSymbol("fgetattrlist"), attrSymbol("getattrlistbulk")
})

func directoryStamp(f *os.File) directoryVersion {
	var fs unix.Statfs_t
	if unix.Faccessat(int(f.Fd()), ".", unix.R_OK|unix.X_OK, 0) != nil ||
		unix.Fstatfs(int(f.Fd()), &fs) != nil || unix.ByteSliceToString(fs.Fstypename[:]) != "apfs" {
		return directoryVersion{}
	}
	return restampDirectory(f)
}

func restampDirectory(f *os.File) directoryVersion {
	info, err := f.Stat()
	if err != nil {
		return directoryVersion{}
	}
	st := info.Sys().(*syscall.Stat_t)
	v := directoryVersion{info: info, change: time.Unix(st.Ctimespec.Sec, st.Ctimespec.Nsec)}
	get, _ := attrCalls()
	if get == nil {
		return directoryVersion{}
	}
	attrs := unix.Attrlist{Bitmapcount: 5, Commonattr: unix.ATTR_CMN_RETURNED_ATTRS | unix.ATTR_CMN_GEN_COUNT}
	var buf [28]byte
	result := get(int32(f.Fd()), &attrs, &buf[0], 28, unix.FSOPT_ATTR_CMN_EXTENDED)
	runtime.KeepAlive(f)
	if result != 0 || binary.NativeEndian.Uint32(buf[:]) != 28 || binary.NativeEndian.Uint32(buf[4:]) != attrs.Commonattr {
		return directoryVersion{}
	}
	v.strong, v.generation = true, binary.NativeEndian.Uint32(buf[24:])
	return v
}

const verifyCommon = unix.ATTR_CMN_RETURNED_ATTRS | unix.ATTR_CMN_ERROR | unix.ATTR_CMN_NAME | unix.ATTR_CMN_DEVID | unix.ATTR_CMN_OBJTYPE | unix.ATTR_CMN_FLAGS | unix.ATTR_CMN_MODTIME | unix.ATTR_CMN_FILEID

// Follow Darwin attr.h field order. Never open names from bulk results.
func verifyRecord(p []byte, d *directoryData, i int) (match, skip bool) {
	u32, u64 := binary.NativeEndian.Uint32, binary.NativeEndian.Uint64
	if len(p) < 72 || u32(p) != uint32(len(p)) || u32(p[4:]) != verifyCommon || u32(p[24:]) != 0 {
		return false, false
	}
	start, n := 28+uint64(u32(p[28:])), uint64(u32(p[32:]))
	if start < 72 || n < 2 || start+n > uint64(len(p)) || p[start+n-1] != 0 {
		return false, false
	}
	raw := p[start : start+n-1]
	if raw[0] == '.' {
		return true, true
	}
	if i >= d.count {
		return false, false
	}
	info := d.row(i).info
	stat := info.Sys().(*syscall.Stat_t)
	if string(raw) != info.Name() || u32(p[36:]) != uint32(stat.Dev) || u64(p[64:]) != stat.Ino ||
		u32(p[60:]) != stat.Flags || int64(u64(p[44:])) != stat.Mtimespec.Sec || int64(u64(p[52:])) != stat.Mtimespec.Nsec {
		return false, false
	}
	if info.IsDir() {
		return u32(p[40:]) == 2, false
	}
	return u32(p[40:]) == 1 && u32(p[16:]) == unix.ATTR_FILE_DATALENGTH && start >= 80 && int64(u64(p[72:])) == info.Size(), false
}

// Validate the entire batch before recursion reuses the scratch buffer.
func verifyBatch(batch []byte, count int32, d *directoryData, i int) (int, bool) {
	for range count {
		if len(batch) < 4 {
			return i, false
		}
		n := int(binary.NativeEndian.Uint32(batch))
		if n < 4 || n > len(batch) {
			return i, false
		}
		match, skip := verifyRecord(batch[:n], d, i)
		if !match {
			return i, false
		}
		batch = batch[n:]
		if !skip {
			i++
		}
	}
	return i, true
}

func (scan *scanRequest) bulkWindow(rows, verified int) int {
	if scan.view != nil && scan.view.cache.bulkWindow > 0 {
		return scan.view.cache.bulkWindow
	}
	if rows >= 4096 && verified >= pageSize {
		return 64 << 10
	}
	return 16 << 10
}

func verifyDirectory(ctx context.Context, dir *os.File, d *directoryData, scan *scanRequest, visit func(directoryRow) error) (bool, error) {
	_, bulk := attrCalls()
	if bulk == nil {
		return false, nil
	}
	attrs := unix.Attrlist{Bitmapcount: 5, Commonattr: verifyCommon, Fileattr: unix.ATTR_FILE_DATALENGTH}
	for i := 0; ; {
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		if scan.stream && scanContended() {
			if err := scan.rotate(ctx); err != nil {
				return false, err
			}
		}
		size := scan.bulkWindow(d.count, i)
		if len(scan.bulk) < size {
			scan.bulk = make([]byte, size)
			scan.BulkPeak = max(scan.BulkPeak, size)
		}
		start := time.Now()
		count := bulk(int32(dir.Fd()), &attrs, &scan.bulk[0], uintptr(size), unix.FSOPT_PACK_INVAL_ATTRS)
		runtime.KeepAlive(dir)
		scan.BulkReadNS += uint64(time.Since(start))
		scan.BulkCalls++
		if count <= 0 {
			return count == 0 && i == d.count, nil
		}
		start = time.Now()
		end, ok := verifyBatch(scan.bulk[:size], count, d, i)
		scan.BulkCompareNS += uint64(time.Since(start))
		scan.BulkRows += uint64(end - i)
		if !ok {
			return false, nil
		}
		for ; i < end; i++ {
			if ctx.Err() != nil {
				return false, ctx.Err()
			}
			if visit != nil {
				if err := visit(d.row(i)); err != nil {
					return false, err
				}
			}
		}
	}
}

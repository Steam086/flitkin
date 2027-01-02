package core

import (
	"context"
	"io"
	"os"
	"runtime"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

const ntfs3SuperMagic = 0x7366746e

func directoryStamp(f *os.File) directoryVersion {
	v := restampDirectory(f)
	if v.info == nil || !sameDirectoryTick(v.change) {
		return v
	}
	var fs unix.Statfs_t
	err := unix.Fstatfs(int(f.Fd()), &fs)
	runtime.KeepAlive(f)
	if err != nil {
		return directoryVersion{}
	}
	if fs.Type != ntfs3SuperMagic {
		return v
	}
	// NTFS3 can give a second mutation the same 100 ns timestamp within a
	// coarse clock tick. Don't start a snapshot with an ambiguous stamp.
	var tick unix.Timespec
	if unix.ClockGetres(unix.CLOCK_REALTIME_COARSE, &tick) != nil {
		return directoryVersion{}
	}
	time.Sleep(time.Duration(tick.Nano()))
	v = restampDirectory(f)
	if sameDirectoryTick(v.change) {
		return directoryVersion{}
	}
	return v
}

func sameDirectoryTick(change time.Time) bool {
	var now unix.Timespec
	return unix.ClockGettime(unix.CLOCK_REALTIME_COARSE, &now) != nil || !change.Before(time.Unix(now.Unix()).Truncate(100*time.Nanosecond))
}

func restampDirectory(f *os.File) directoryVersion {
	info, err := f.Stat()
	if err != nil {
		return directoryVersion{}
	}
	st := info.Sys().(*syscall.Stat_t)
	return directoryVersion{info: info, change: time.Unix(st.Ctim.Unix())}
}

func canVerifyDirectory(fsType int64, op byte) bool {
	return fsType == unix.XFS_SUPER_MAGIC || fsType == unix.EXT4_SUPER_MAGIC ||
		fsType == ntfs3SuperMagic && op == providerSearch
}

func verifyDirectory(ctx context.Context, dir *os.File, d *directoryData, scan *scanRequest, visit func(directoryRow) error) (bool, error) {
	fd := int(dir.Fd())
	defer runtime.KeepAlive(dir)
	var fs unix.Statfs_t
	if unix.Fstatfs(fd, &fs) != nil || !canVerifyDirectory(int64(fs.Type), scanOps[scan.op].op) {
		return false, nil
	}
	scan.directory(0)
	scan.PartialDirs++
	i := 0
	for {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		if scan.stream && scanContended() {
			if err := scan.rotate(ctx); err != nil {
				return false, err
			}
		}
		names, err := scan.readNames(dir)
		if err != nil && err != io.EOF {
			return false, nil
		}
		for _, name := range names {
			if e := ctx.Err(); e != nil {
				return false, e
			}
			if i >= d.count {
				return false, nil
			}
			row := d.row(i)
			if row.info.Name() != name {
				return false, nil
			}
			cached := row.info.Sys().(*syscall.Stat_t)
			var live unix.Stat_t
			scan.StatAt++
			if unix.Fstatat(fd, name, &live, unix.AT_SYMLINK_NOFOLLOW) != nil ||
				live.Dev != cached.Dev || live.Ino != cached.Ino || live.Mode != cached.Mode || live.Size != cached.Size ||
				live.Mtim.Sec != cached.Mtim.Sec || live.Mtim.Nsec != cached.Mtim.Nsec ||
				live.Ctim.Sec != cached.Ctim.Sec || live.Ctim.Nsec != cached.Ctim.Nsec {
				return false, nil
			}
			scan.VerifiedRows++
			if visit != nil {
				if err := visit(row); err != nil {
					return false, err
				}
			}
			i++
		}
		if err == io.EOF {
			scan.PartialDirs--
			scan.FullDirs++
			return i == d.count, nil
		}
	}
}

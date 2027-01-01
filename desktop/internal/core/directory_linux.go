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

func directoryStamp(f *os.File) directoryVersion {
	info, err := f.Stat()
	if err != nil {
		return directoryVersion{}
	}
	st := info.Sys().(*syscall.Stat_t)
	return directoryVersion{info: info, change: time.Unix(st.Ctim.Unix())}
}

func restampDirectory(f *os.File) directoryVersion { return directoryStamp(f) }

func verifyDirectory(ctx context.Context, dir *os.File, d *directoryData, scan *scanRequest, visit func(directoryRow) error) (bool, error) {
	fd := int(dir.Fd())
	defer runtime.KeepAlive(dir)
	var fs unix.Statfs_t
	if unix.Fstatfs(fd, &fs) != nil || fs.Type != unix.XFS_SUPER_MAGIC && fs.Type != unix.EXT4_SUPER_MAGIC {
		return false, nil
	}
	scan.directory(0)
	scan.PartialDirs++
	i := 0
	for {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		children, err := scan.readDir(dir)
		if err != nil && err != io.EOF {
			return false, nil
		}
		for _, child := range children {
			if e := ctx.Err(); e != nil {
				return false, e
			}
			if i >= d.count {
				return false, nil
			}
			row := d.row(i)
			if row.info.Name() != child.Name() {
				return false, nil
			}
			cached := row.info.Sys().(*syscall.Stat_t)
			var live unix.Stat_t
			scan.StatAt++
			if unix.Fstatat(fd, child.Name(), &live, unix.AT_SYMLINK_NOFOLLOW) != nil ||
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

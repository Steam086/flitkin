//go:build darwin || linux

package files

import (
	"fmt"
	"os"
	"syscall"
)

func DiskAvailable(dir string) (uint64, error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(dir, &st); err != nil {
		return 0, err
	}
	return uint64(st.Bavail) * uint64(st.Bsize), nil
}

func sessionExited(pid int) bool { return syscall.Kill(pid, 0) == syscall.ESRCH }

func DirectoryID(f *os.File) (string, error) {
	info, err := f.Stat()
	if err != nil {
		return "", err
	}
	stat := info.Sys().(*syscall.Stat_t)
	return fmt.Sprintf("%d:%d", stat.Dev, stat.Ino), nil
}

func reparsePoint(info os.FileInfo) bool { return false }

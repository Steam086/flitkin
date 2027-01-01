//go:build unix

package files

import (
	"fmt"
	"os"
	"syscall"
)

func Snapshot(path string) (os.FileInfo, error)     { return os.Lstat(path) }
func statMetadata(path string) (os.FileInfo, error) { return os.Stat(path) }
func SourceInfo(f *os.File) (os.FileInfo, error)    { return f.Stat() }
func SameIdentity(a, b os.FileInfo) bool            { return os.SameFile(a, b) }

func historyIdentity(info os.FileInfo) string {
	if st, ok := info.Sys().(*syscall.Stat_t); ok {
		return fmt.Sprintf("%d:%d", st.Dev, st.Ino)
	}
	return ""
}

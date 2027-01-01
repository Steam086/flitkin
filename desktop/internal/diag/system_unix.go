//go:build unix

package diag

import (
	"errors"
	"os"
	"strconv"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

func lock(f *os.File) error {
	return syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
}

func lockBusy(err error) bool { return errors.Is(err, syscall.EWOULDBLOCK) }

func makeLogDir(parent *os.Root) error { return parent.Mkdir(directory, 0700) }

func systemMajor() int {
	var info unix.Utsname
	if unix.Uname(&info) != nil {
		return 0
	}
	version, _, _ := strings.Cut(unix.ByteSliceToString(info.Release[:]), ".")
	major, _ := strconv.Atoi(version)
	return major
}

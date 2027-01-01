package diag

import (
	"errors"
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"

	"flitkin/internal/privatefile"
)

func lock(f *os.File) error {
	return windows.LockFileEx(windows.Handle(f.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, &windows.Overlapped{})
}

func lockBusy(err error) bool { return errors.Is(err, windows.ERROR_LOCK_VIOLATION) }

func makeLogDir(parent *os.Root) error {
	return privatefile.Mkdir(filepath.Join(parent.Name(), directory))
}

func systemMajor() int { return int(windows.RtlGetVersion().MajorVersion) }

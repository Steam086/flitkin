package files

import (
	"fmt"
	"os"
	"runtime"
	"unsafe"

	"golang.org/x/sys/windows"
)

type fileID struct {
	volume uint64
	index  [16]byte
}

type snapshot struct {
	os.FileInfo
	id fileID
}

// Stat by path can defer reading the file ID until the first SameFile call.
func Snapshot(path string) (os.FileInfo, error) {
	return snapshotPath(path, windows.FILE_FLAG_OPEN_REPARSE_POINT)
}

func statMetadata(path string) (os.FileInfo, error) {
	return snapshotPath(path, 0)
}

func snapshotPath(path string, flags uint32) (os.FileInfo, error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateFile(name, windows.FILE_READ_ATTRIBUTES,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, flags|windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return nil, &os.PathError{Op: "snapshot", Path: path, Err: err}
	}
	f := os.NewFile(uintptr(h), path)
	defer f.Close()
	return SourceInfo(f)
}

func SourceInfo(f *os.File) (os.FileInfo, error) {
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if reparsePoint(info) {
		return nil, os.ErrInvalid
	}
	var id fileID
	err = windows.GetFileInformationByHandleEx(windows.Handle(f.Fd()), windows.FileIdInfo,
		(*byte)(unsafe.Pointer(&id)), uint32(unsafe.Sizeof(id)))
	runtime.KeepAlive(f)
	if err != nil {
		return nil, &os.PathError{Op: "FileIdInfo", Path: f.Name(), Err: err}
	}
	if id.index == [16]byte{} {
		return nil, os.ErrInvalid
	}
	return snapshot{info, id}, nil
}

func SameIdentity(a, b os.FileInfo) bool {
	left, l := a.(snapshot)
	right, r := b.(snapshot)
	if l && r {
		return left.id == right.id
	}
	// Root-relative lookups and file.Stat already carry a handle-derived ID.
	if l {
		a = left.FileInfo
	}
	if r {
		b = right.FileInfo
	}
	return os.SameFile(a, b)
}

func historyIdentity(info os.FileInfo) string {
	if s, ok := info.(snapshot); ok {
		return fmt.Sprintf("%d:%x", s.id.volume, s.id.index)
	}
	return ""
}

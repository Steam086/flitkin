package core

import (
	"os"
	"runtime"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

const cloudAttributes = windows.FILE_ATTRIBUTE_OFFLINE | windows.FILE_ATTRIBUTE_RECALL_ON_OPEN | windows.FILE_ATTRIBUTE_RECALL_ON_DATA_ACCESS

func thumbnailAvailable(info os.FileInfo) bool {
	return info.Sys().(*syscall.Win32FileAttributeData).FileAttributes&cloudAttributes == 0
}

type mediaVersion struct {
	volume                           uint64
	id                               [16]byte
	size, created, modified, changed int64
}

func mediaFileVersion(f *os.File) mediaVersion {
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || !thumbnailAvailable(info) {
		return mediaVersion{}
	}
	var id struct {
		volume uint64
		index  [16]byte
	}
	var basic struct {
		created, accessed, modified, changed int64
		attributes                           uint32
		_                                    uint32
	}
	defer runtime.KeepAlive(f)
	h := windows.Handle(f.Fd())
	if windows.GetFileInformationByHandleEx(h, windows.FileIdInfo, (*byte)(unsafe.Pointer(&id)), uint32(unsafe.Sizeof(id))) != nil || id.index == [16]byte{} {
		return mediaVersion{}
	}
	if windows.GetFileInformationByHandleEx(h, windows.FileBasicInfo, (*byte)(unsafe.Pointer(&basic)), uint32(unsafe.Sizeof(basic))) != nil ||
		basic.attributes&(windows.FILE_ATTRIBUTE_REPARSE_POINT|cloudAttributes) != 0 {
		return mediaVersion{}
	}
	return mediaVersion{id.volume, id.index, info.Size(), basic.created, basic.modified, basic.changed}
}

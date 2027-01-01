package core

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"golang.org/x/sys/windows"
)

type placeholderInfo struct {
	os.FileInfo
	attrs uint32
}

func (i placeholderInfo) Sys() any {
	return &syscall.Win32FileAttributeData{FileAttributes: i.attrs}
}

func TestThumbnailSkipsCloudPlaceholder(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "cloud.jpg")
	makeThumbnailImage(t, path, 40, 20)
	info, err := os.Stat(path)
	must(t, err)
	must(t, os.Remove(path))
	root, err := os.OpenRoot(dir)
	must(t, err)
	defer root.Close()
	for _, attr := range []uint32{windows.FILE_ATTRIBUTE_OFFLINE, windows.FILE_ATTRIBUTE_RECALL_ON_OPEN, windows.FILE_ATTRIBUTE_RECALL_ON_DATA_ACCESS} {
		entry := folderEntry{info: placeholderInfo{info, attr | windows.FILE_ATTRIBUTE_ARCHIVE}}
		if thumbnailAvailable(entry.info) {
			t.Errorf("accepted placeholder attribute %#x", attr)
		}
		if src, status := entry.mediaSource(root, mediaPreview); src.file != nil || status != mediaNotLocal {
			t.Errorf("attribute %#x: status %d, want not-local before accessing the path", attr, status)
		}
	}
}

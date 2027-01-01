package files

import (
	"crypto/sha256"
	"fmt"
	"os"
	"time"
)

// Keep filesystem IDs out of history and local IPC responses.
func HistoryVersion(info os.FileInfo) string {
	id := historyIdentity(info)
	if id == "" {
		return ""
	}
	key := fmt.Sprintf("%s:%d:%d", id, info.Size(), info.ModTime().UnixNano())
	return fmt.Sprintf("%x", sha256.Sum256([]byte(key)))
}

// A changed file still exists for Open and Reveal, but has no usable version.
func HistoryFile(path string, size int64, at time.Time, expected string) (os.FileInfo, string) {
	info, err := Snapshot(path)
	if err != nil || !info.Mode().IsRegular() {
		return nil, ""
	}
	if info.Size() != size || expected == "" && !at.IsZero() && info.ModTime().After(at) {
		return info, ""
	}
	version := HistoryVersion(info)
	if expected != "" && version != expected {
		return info, ""
	}
	return info, version
}

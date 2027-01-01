package api

import (
	"path/filepath"
	"strings"
)

func Previewable(name string, size int64) bool {
	if size <= 0 || size > PreviewLimit {
		return false
	}
	switch strings.ToLower(filepath.Ext(name)) {
	case ".png", ".jpg", ".jpeg", ".webp", ".pdf":
		return true
	}
	return false
}

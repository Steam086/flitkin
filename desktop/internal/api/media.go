package api

import (
	"context"
	"path/filepath"
	"strings"
)

const FolderMedia = "folder-media"
const InboxThumbnails = "inbox-thumbnails"

type InboxThumbnailService interface {
	InboxThumbnails(context.Context, string) ([][]byte, error)
}

func SingleArrivalID(id string) string { return "single:" + id }

type ArtworkSize uint8

const (
	Thumbnail ArtworkSize = iota
	Preview
	Detail
)

type ArtworkRequest struct {
	Parent string
	Tail   bool
	Size   ArtworkSize
	Items  []FolderItem
}

type Artwork struct {
	JPEG          []byte
	Width, Height int
	Duration      int64
	Busy, Stale   bool
}

type ArtworkService interface {
	Artwork(context.Context, string, ArtworkRequest) ([]Artwork, error)
}

func Photo(name string) bool {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".jpg", ".jpeg", ".png", ".webp", ".gif", ".avif", ".heic", ".heif":
		return true
	}
	return false
}

func VideoType(name string) string {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".mp4", ".m4v":
		return "video/mp4"
	case ".mkv":
		return "video/x-matroska"
	case ".webm":
		return "video/webm"
	case ".mov":
		return "video/quicktime"
	case ".avi":
		return "video/x-msvideo"
	case ".ts", ".m2ts", ".mts":
		return "video/mp2t"
	case ".3gp", ".3gpp":
		return "video/3gpp"
	case ".flv":
		return "video/x-flv"
	case ".wmv":
		return "video/x-ms-wmv"
	case ".mpg", ".mpeg", ".vob":
		return "video/mpeg"
	case ".rm", ".rmvb":
		return "video/vnd.rn-realvideo"
	}
	return ""
}

func (v FolderItem) Video() bool {
	return v.Size > 0 && v.Size <= 64<<30 && VideoType(v.Name) != ""
}

func (v FolderItem) HasArtwork() bool {
	if v.Size <= 0 || v.Size > 64<<30 || !strings.HasPrefix(v.ID, "FKT1") {
		return false
	}
	switch strings.ToLower(filepath.Ext(v.Name)) {
	case ".mp4", ".mov", ".m4v", ".mkv", ".webm", ".3gp", ".3gpp", ".avi", ".ts", ".m2ts", ".mts", ".mpg", ".mpeg":
		return true
	}
	return Photo(v.Name)
}

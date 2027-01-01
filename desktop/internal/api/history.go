package api

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
)

const (
	HistoryThumbnails     = "history-thumbnails"
	HistoryThumbnailLimit = 12
)

type HistoryThumbnailService interface {
	HistoryThumbnails(context.Context, []string) ([][]byte, error)
}

func (r Transfer) HasHistorySource() bool {
	if r.Temporary || r.Missing || r.Unsaved || r.ID == "" || r.Size < 0 || !filepath.IsAbs(r.Path) {
		return false
	}
	if r.Direction == Received {
		return r.Status == Confirmed && r.Name == filepath.Base(r.Path)
	}
	return r.Direction == Sent && (r.Status == Confirmed || r.Status == Failed || r.Status == Stopped || r.Status == Uncertain)
}

type HistorySource interface {
	WalkHistory(context.Context, func(Transfer) error) error
}

func CompareHistory(a, b Transfer) int {
	if diff := b.At.Compare(a.At); diff != 0 {
		return diff
	}
	return strings.Compare(a.ID, b.ID)
}

func CollectHistory(source HistorySource) ([]Transfer, error) {
	var rows []Transfer
	err := source.WalkHistory(context.Background(), func(r Transfer) error {
		rows = append(rows, r)
		return nil
	})
	slices.SortFunc(rows, CompareHistory)
	return rows, err
}

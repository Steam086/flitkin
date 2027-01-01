package core

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"reflect"
	"strings"

	"flitkin/internal/api"
	"flitkin/internal/i18n"
)

const (
	maxIdentity      = 1 << 20
	maxPreferences   = 8 << 20
	maxHistoryRecord = 1 << 20
	maxAccessLog     = 4 << 20
	maxStatusOutput  = 8 << 20
	maxGrants        = 64
	maxFavorites     = 128
	maxAccessRows    = 100
)

type boundedWriter struct {
	dst       io.Writer
	remaining int64
}

var errMetadataSize = errors.New(i18n.Wire("config.recordTooLarge"))

func (w *boundedWriter) Write(data []byte) (int, error) {
	if int64(len(data)) > w.remaining {
		return 0, errMetadataSize
	}
	n, err := w.dst.Write(data)
	w.remaining -= int64(n)
	return n, err
}

func writeMetadata(dst io.Writer, value any, limit int64) error {
	return json.NewEncoder(&boundedWriter{dst: dst, remaining: limit}).Encode(value)
}

func metadataRows[T any](data []byte, limit int) ([]T, error) {
	const space = " \t\r\n"
	if bytes.Equal(bytes.Trim(data, space), []byte("null")) {
		return nil, nil
	}
	reader := json.NewDecoder(bytes.NewReader(data))
	opening, err := reader.Token()
	if err != nil {
		return nil, err
	}
	if opening != json.Delim('[') {
		return nil, fs.ErrInvalid
	}
	rows := []T{}
	for reader.More() {
		if len(rows) >= limit {
			return nil, errMetadataSize
		}
		var row T
		if err := reader.Decode(&row); err != nil {
			return nil, err
		}
		rows = append(rows, row)
	}
	if _, err := reader.Token(); err != nil {
		return nil, err
	}
	if len(bytes.Trim(data[reader.InputOffset():], space)) != 0 {
		return nil, fs.ErrInvalid
	}
	return rows, nil
}

func (g *folderGrants) UnmarshalJSON(data []byte) error {
	rows, err := metadataRows[folderGrant](data, maxGrants)
	if err == nil {
		*g = rows
	}
	return err
}

type favoritesList []api.Favorite

func (f *favoritesList) UnmarshalJSON(data []byte) error {
	rows, err := metadataRows[api.Favorite](data, maxFavorites)
	if err == nil {
		*f = rows
	}
	return err
}

// Drop known keys first so omitempty can revoke a previously saved setting.
func mergeRecord(previous []byte, value any) (map[string]json.RawMessage, error) {
	fields := make(map[string]json.RawMessage)
	if previous != nil {
		if err := json.Unmarshal(previous, &fields); err != nil {
			return nil, err
		}
		if fields == nil {
			return nil, fs.ErrInvalid
		}
		for _, field := range reflect.VisibleFields(reflect.TypeOf(value)) {
			if field.Anonymous || !field.IsExported() {
				continue
			}
			name, _, _ := strings.Cut(field.Tag.Get("json"), ",")
			if name == "" {
				name = field.Name
			}
			for key := range fields {
				if strings.EqualFold(key, name) {
					delete(fields, key)
				}
			}
		}
	}
	data, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	err = json.Unmarshal(data, &fields)
	return fields, err
}

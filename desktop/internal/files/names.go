package files

import (
	"encoding/binary"
	"fmt"
	"os"
	"runtime"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"

	"flitkin/internal/i18n"
)

func ValidateName(name string, limit int) error {
	if name == "" {
		return i18n.Error("name.required")
	}
	if !utf8.ValidString(name) {
		return i18n.Error("name.encoding")
	}
	if len(name) > limit {
		return i18n.Error("name.limit", len(name), limit)
	}
	for _, r := range name {
		switch {
		case r == ':' && runtime.GOOS == "darwin":
			return i18n.Error("name.colon")
		case strings.ContainsRune("/\\:*?\"<>|", r):
			return i18n.Error("name.unsupported", r)
		case unicode.IsControl(r) || unicode.Is(unicode.Cf, r):
			return i18n.Error("name.control", r)
		}
	}
	if strings.HasPrefix(name, ".") || strings.HasSuffix(name, ".") {
		return i18n.Error("name.dot")
	}
	if name != strings.TrimSpace(name) {
		return i18n.Error("name.space")
	}
	return nil
}

const (
	MaxNameBytes = 220
	MaxFileBytes = 64 << 30
)

func NormalizeMetadata(name string, size int64) (string, error) {
	name = norm.NFC.String(name)
	if err := ValidateName(name, MaxNameBytes); err != nil {
		return "", err
	}
	if size < 0 || size > MaxFileBytes {
		return "", i18n.Error("file.tooLarge")
	}
	return name, nil
}

func Metadata(name string, size int64) ([]byte, error) {
	name, err := NormalizeMetadata(name, size)
	if err != nil {
		return nil, err
	}
	data := binary.BigEndian.AppendUint16(nil, uint16(len(name)))
	data = binary.BigEndian.AppendUint64(data, uint64(size))
	return append(data, name...), nil
}

func Shareable(info os.FileInfo) bool {
	return !platformHidden(info) && !reparsePoint(info) && (info.IsDir() || info.Mode().IsRegular()) &&
		ValidateName(info.Name(), MaxNameBytes) == nil && (info.IsDir() || info.Size() >= 0 && info.Size() <= MaxFileBytes)
}

func Regular(path string) bool {
	info, err := os.Lstat(path)
	return err == nil && info.Mode().IsRegular()
}

func FileSize(bytes int64) string {
	if bytes < 0 {
		return i18n.Text("file.unknownSize")
	}
	if bytes < 1000 {
		return fmt.Sprintf("%d B", bytes)
	}
	v := float64(bytes)
	for _, unit := range []string{"KB", "MB", "GB", "TB"} {
		v /= 1000
		if v < 999.95 || unit == "TB" {
			return strings.TrimSuffix(fmt.Sprintf("%.1f", v), ".0") + " " + unit
		}
	}
	return ""
}

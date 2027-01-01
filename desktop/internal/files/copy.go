package files

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"

	"flitkin/internal/i18n"
)

const (
	MaxCopyTextSize = 1 << 20
	CopyText        = "kind.text"
	CopyImage       = "kind.image"
)

func CopyKind(path string) string {
	if ImageConfigReader(path) != nil {
		return CopyImage
	}
	switch strings.ToLower(filepath.Ext(path)) {
	case ".md", ".markdown", ".mdx", ".txt", ".text", ".rst", ".tex", ".org", ".log", ".csv", ".tsv",
		".json", ".jsonl", ".yaml", ".yml", ".toml", ".ini", ".conf", ".cfg", ".xml", ".html", ".css",
		".js", ".ts", ".jsx", ".tsx", ".py", ".go", ".java", ".kt", ".swift", ".rs", ".sh",
		".c", ".cpp", ".h", ".cs", ".lua", ".rb", ".php", ".zsh", ".bash", ".sql", ".diff", ".patch", ".srt", ".vtt":
		return CopyText
	case "":
		switch strings.ToLower(filepath.Base(path)) {
		case "readme", "license", "changelog", "makefile", "dockerfile":
			return CopyText
		}
	}
	return ""
}

func readCopyFile(path string, expected os.FileInfo, limit int64, tooLarge string) ([]byte, error) {
	info, err := Snapshot(path)
	if err != nil || !info.Mode().IsRegular() {
		return nil, i18n.Error("copy.original")
	}
	if expected != nil && !SameSource(expected, info) {
		return nil, i18n.Error("copy.changed")
	}
	if info.Size() > limit {
		return nil, i18n.Error(tooLarge)
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, i18n.Error("copy.unreadable")
	}
	defer f.Close()
	changed := i18n.Error("copy.changed")
	if opened, err := SourceInfo(f); err != nil || !SameSource(info, opened) {
		return nil, changed
	}
	data := make([]byte, info.Size())
	if _, err := io.ReadFull(f, data); err != nil {
		return nil, i18n.Error("copy.failed")
	}
	if after, err := SourceInfo(f); err != nil || !SameSource(info, after) {
		return nil, changed
	}
	return data, nil
}

func ReadCopyText(path string, expected os.FileInfo) (string, error) {
	data, err := readCopyFile(path, expected, MaxCopyTextSize, "copy.large")
	if err != nil {
		return "", err
	}
	data = bytes.TrimPrefix(data, []byte{0xef, 0xbb, 0xbf})
	if !utf8.Valid(data) || bytes.IndexFunc(data, func(r rune) bool {
		return unicode.IsControl(r) && r != '\n' && r != '\r' && r != '\t'
	}) >= 0 {
		return "", i18n.Error("copy.encoding")
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return "", i18n.Error("copy.empty")
	}
	return string(data), nil
}

func ReadCopyImage(path string, expected os.FileInfo) ([]byte, error) {
	config := ImageConfigReader(path)
	invalid := i18n.Error("image.read")
	if config == nil {
		return nil, invalid
	}
	data, err := readCopyFile(path, expected, MaxClipboardImageSize, "image.large")
	if err != nil {
		return nil, err
	}
	return ClipboardPNG(data, config)
}

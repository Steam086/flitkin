package core

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"

	"flitkin/internal/api"
	"flitkin/internal/files"
	"flitkin/internal/i18n"
)

func notificationFile(r api.Transfer) (string, os.FileInfo) {
	if r.Direction != api.Received || r.Status != api.Confirmed || r.Temporary || r.Unsaved || r.Missing ||
		r.BatchID == "" || !filepath.IsAbs(r.Path) || r.Name != filepath.Base(r.Path) ||
		!strings.HasSuffix(r.ID, ".json") || filepath.Base(r.ID) != r.ID {
		return "", nil
	}
	info, err := os.Lstat(r.Path)
	if err != nil || !info.Mode().IsRegular() || info.Size() != r.Size {
		return "", nil
	}
	st := info.Sys().(*syscall.Stat_t)
	identity := fmt.Sprintf("%s\x00%s\x00%d:%d:%d:%d:%d", r.BatchID, r.Path, st.Dev, st.Ino, st.Birthtimespec.Nano(), info.ModTime().UnixNano(), r.Size)
	return fmt.Sprintf("%s:%x", r.ID, sha256.Sum256([]byte(identity))), info
}

func NotificationTarget(r api.Transfer) (string, bool) {
	key, _ := notificationFile(r)
	if key == "" || r.Size <= 0 {
		return key, false
	}
	switch files.CopyKind(r.Path) {
	case files.CopyText:
		return key, r.Size <= files.MaxCopyTextSize
	case files.CopyImage:
		return key, r.Size <= files.MaxClipboardImageSize
	}
	return key, false
}

func notificationDirectory(config string) (string, error) {
	data, err := files.ReadMetadata(filepath.Join(config, "identity.pem"), maxIdentity)
	if err != nil {
		return "", err
	}
	for len(data) > 0 {
		block, rest := pem.Decode(data)
		if block == nil {
			break
		}
		if block.Type == "CERTIFICATE" {
			return filepath.Join(config, fingerprint(block.Bytes)), nil
		}
		data = rest
	}
	return "", os.ErrInvalid
}

func notificationSource(dir, key string) (string, os.FileInfo, error) {
	unavailable := i18n.Error("copy.original")
	id, _, ok := strings.Cut(key, ":")
	if !ok || filepath.Base(id) != id || !strings.HasSuffix(id, ".json") {
		return "", nil, unavailable
	}
	data, err := files.ReadPrivateRecord(filepath.Join(dir, "history", id), maxHistoryRecord)
	var r transfer
	if err != nil || json.Unmarshal(data, &r) != nil {
		return "", nil, unavailable
	}
	r.id = id
	actual, info := notificationFile(r.public())
	if actual != key {
		return "", nil, unavailable
	}
	return r.Path, info, nil
}

// A notification click cannot authorize running a downloaded script.
func openDocument(path string, info os.FileInfo) bool {
	if info.Mode()&0111 != 0 {
		return false
	}
	if files.ImageConfigReader(path) != nil {
		return true
	}
	switch strings.ToLower(filepath.Ext(path)) {
	case ".txt", ".text", ".md", ".markdown", ".log", ".json", ".pdf", ".heic", ".heif", ".avif", ".tif", ".tiff",
		".mp4", ".mov", ".m4v", ".mkv", ".webm", ".mp3", ".wav", ".flac", ".m4a", ".aac", ".docx", ".xlsx", ".pptx":
		return true
	}
	return false
}

func RunNotificationAction(ctx context.Context, config, action string) error {
	return runNotificationAction(config, action, func(args ...string) error {
		return exec.CommandContext(ctx, "/usr/bin/open", args...).Run()
	}, func(data []byte, args ...string) error {
		return macClipboard(ctx, data, args...)
	})
}

func runNotificationAction(config, action string, open func(...string) error, write func([]byte, ...string) error) error {
	dir, err := notificationDirectory(config)
	if err != nil {
		return i18n.Error("copy.original")
	}
	op, key, _ := strings.Cut(action, ":")
	path, info, err := notificationSource(dir, key)
	if err != nil {
		return err
	}
	if op == "open" {
		args := []string{path}
		if !openDocument(path, info) {
			args = []string{"-R", path}
		}
		if open(args...) != nil {
			return i18n.Error("history.openFailed")
		}
		return nil
	}
	if op != "copy" {
		return os.ErrInvalid
	}
	switch files.CopyKind(path) {
	case files.CopyImage:
		data, err := files.ReadCopyImage(path, info)
		if err != nil {
			return err
		}
		if write(data, "--manual", "--png") == nil {
			return nil
		}
	case files.CopyText:
		text, err := files.ReadCopyText(path, info)
		if err != nil {
			return err
		}
		if write([]byte(text), "--manual") == nil {
			return nil
		}
	}
	return i18n.Error("copy.clipboard")
}

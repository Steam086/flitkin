package core

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"

	"flitkin/internal/api"
	"flitkin/internal/files"
	"flitkin/internal/i18n"
)

type downloadTree struct {
	root *os.Root
	dest string
	dirs map[string]os.FileInfo
}

func newDownloadTree(ctx context.Context, inbox string, plan *api.DownloadTree) (*downloadTree, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if plan == nil || len(plan.Directories) == 0 || plan.Bytes < 0 {
		return nil, errManifest
	}
	name := plan.Directories[0]
	if files.ValidateName(name, files.MaxNameBytes) != nil || !filepath.IsLocal(name) {
		return nil, errPath
	}
	if err := os.MkdirAll(inbox, 0700); err != nil {
		return nil, err
	}
	free, err := files.DiskAvailable(inbox)
	if err != nil || free < uint64(plan.Bytes)+(64<<20) {
		return nil, api.Fail("INSUFFICIENT_SPACE", i18n.Wire("download.noSpace"))
	}
	parent, err := os.OpenRoot(inbox)
	if err != nil {
		return nil, err
	}
	defer parent.Close()
	actual := name
	for i := 0; i < 10000; i++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if i > 0 {
			actual = numberedName(name, fmt.Sprintf(" (%d)", i))
		}
		err = parent.Mkdir(actual, 0700)
		if !errors.Is(err, os.ErrExist) {
			break
		}
	}
	if err != nil {
		return nil, err
	}
	top, err := parent.Lstat(actual)
	if err != nil || !top.IsDir() || !files.Shareable(top) {
		return nil, errManifest
	}
	root, err := parent.OpenRoot(actual)
	if err != nil {
		return nil, err
	}
	opened, err := root.Stat(".")
	if err != nil || !os.SameFile(top, opened) {
		root.Close()
		return nil, errManifest
	}
	t := &downloadTree{root: root, dest: filepath.Join(inbox, actual), dirs: map[string]os.FileInfo{name: top}}
	for _, dir := range plan.Directories[1:] {
		if err := t.mkdir(ctx, dir); err != nil {
			root.Close()
			return nil, err
		}
	}
	return t, nil
}

func (t *downloadTree) mkdir(ctx context.Context, dir string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	parent, err := t.open(path.Dir(dir))
	if err != nil {
		return err
	}
	defer parent.root.Close()
	name := path.Base(dir)
	if files.ValidateName(name, files.MaxNameBytes) != nil || !filepath.IsLocal(name) {
		return errPath
	}
	if err := parent.root.Mkdir(name, 0700); err != nil {
		if errors.Is(err, os.ErrExist) {
			return api.Fail("PATH_AMBIGUOUS", i18n.Wire("download.duplicate"))
		}
		return err
	}
	info, err := parent.root.Lstat(name)
	if err != nil || !info.IsDir() || !files.Shareable(info) {
		return errManifest
	}
	t.dirs[dir] = info
	return nil
}

func (t *downloadTree) open(dir string) (folderTarget, error) {
	expected, ok := t.dirs[dir]
	if !ok {
		return folderTarget{}, errPath
	}
	_, rel, _ := strings.Cut(dir, "/")
	if rel == "" {
		rel = "."
	}
	rel = filepath.FromSlash(rel)
	child, err := t.root.OpenRoot(rel)
	if err != nil {
		return folderTarget{}, err
	}
	now, err := child.Stat(".")
	target := folderTarget{root: child, dir: filepath.Join(t.dest, rel)}
	if err != nil || !os.SameFile(expected, now) || !target.sameDirectory() {
		child.Close()
		return folderTarget{}, api.Fail("INBOX_UNWRITABLE", i18n.Wire("download.folderMoved"))
	}
	return target, nil
}

func (t folderTarget) sameDirectory() bool { return t.checkDirectory(errPath) == nil }

func (t folderTarget) checkDirectory(public error) error {
	now, err := os.Lstat(t.dir)
	if err != nil {
		return transferProblem("directory_identity", "", public, err)
	}
	opened, err := t.root.Stat(".")
	if err != nil {
		return transferProblem("directory_identity", "", public, err)
	}
	if !now.IsDir() || !os.SameFile(now, opened) {
		return transferProblem("directory_identity", "identity_changed", public, nil)
	}
	return nil
}

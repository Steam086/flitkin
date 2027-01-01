package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"flitkin/internal/api"
	"flitkin/internal/diag"
	"flitkin/internal/files"
	"flitkin/internal/i18n"
)

func approval() error { return api.Fail("APPROVAL_REQUIRED", i18n.Text("cli.interactive")) }

func confirmationRequired() error {
	return api.Fail("APPROVAL_REQUIRED", i18n.Text("cli.confirmRequired"))
}

func (c *command) canConfirm() bool { return c.tty || c.has("yes") }

func (c *command) confirm(prompt string) bool {
	return (c.has("yes") || c.ask(c.ctx, prompt) == "yes") && c.ctx.Err() == nil
}

func (c *command) ask(ctx context.Context, prompt string) string {
	if !c.tty {
		return ""
	}
	fmt.Fprint(c.log, prompt)
	line := make(chan string, 1)
	go func() {
		defer diag.Catch()
		var s string
		if _, err := fmt.Fscanln(c.in, &s); err != nil {
			s = ""
		}
		line <- s
	}()
	select {
	case <-ctx.Done():
		return ""
	case s := <-line:
		return s
	}
}

func (c *command) send(d api.Device, paths []string) error {
	stream := slices.Contains(paths, "-")
	if stream != c.has("name") || stream && len(paths) != 1 || c.has("null") != c.has("files-from") {
		return usage()
	}
	if c.has("files-from") {
		if len(paths) != 0 || c.flags["files-from"] != "-" {
			return usage()
		}
		data, err := io.ReadAll(io.LimitReader(c.in, 8<<20+1))
		if err != nil {
			return err
		}
		if len(data) == 0 || len(data) > 8<<20 || data[len(data)-1] != 0 || bytes.Count(data, []byte{0}) > api.MaxBatchFiles {
			return usage()
		}
		paths = strings.Split(string(data[:len(data)-1]), "\x00")
	}
	if len(paths) == 0 || slices.Contains(paths, "") {
		return usage()
	}
	base, err := os.UserCacheDir()
	if err != nil {
		return err
	}
	session, err := files.NewPackSession(base)
	if err != nil {
		return err
	}
	defer os.RemoveAll(session)
	if stream {
		name := c.flags["name"]
		if err = files.ValidateName(name, files.MaxNameBytes); err != nil {
			return err
		}
		path := filepath.Join(session, name)
		if err = c.spool(path); err != nil {
			return err
		}
		paths = []string{path}
	}
	report := func(files.PackProgress) {}
	plan, err := files.ScanSelection(c.ctx, paths, false, false, report)
	if err != nil {
		return err
	}
	if c.has("dry-run") {
		c.out["approval_required"] = plan.Confirm()
		c.out["skipped"] = plan.Skipped
	}
	if plan.Confirm() && !c.has("dry-run") {
		n, size, _, large := plan.Totals(false)
		if !c.confirm(i18n.Text("cli.archive", d.Name, d.Pin, len(plan.Loose), n, files.FileSize(size), yesNo(large))) {
			return confirmationRequired()
		}
	}
	items, err := plan.Build(c.ctx, session, files.SmartZip, false, report)
	if err != nil {
		return err
	}
	if _, err = files.PendingPaths(items); err != nil {
		return api.Fail("FILE_CHANGED", err.Error())
	}
	b := api.Batch{Kind: api.Send}
	for _, f := range items {
		b.Files = append(b.Files, api.File{Path: f.Path, Temporary: stream || f.Packed != nil})
	}
	return c.submit(d, b)
}

func (c *command) spool(path string) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	buf := make([]byte, 256<<10)
	var size int64
	for {
		if err := c.ctx.Err(); err != nil {
			return err
		}
		n, readErr := c.in.Read(buf)
		size += int64(n)
		if size > files.MaxFileBytes {
			return errors.New(i18n.Text("cli.inputLimit"))
		}
		if n > 0 {
			free, err := files.DiskAvailable(filepath.Dir(path))
			if err != nil || free < uint64(n)+(64<<20) {
				return errors.New(i18n.Text("cache.full"))
			}
			if _, err = f.Write(buf[:n]); err != nil {
				return err
			}
		}
		if readErr == io.EOF {
			return f.Close()
		}
		if readErr != nil {
			return readErr
		}
	}
}

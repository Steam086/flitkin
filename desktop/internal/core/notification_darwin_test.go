package core

import (
	"bytes"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestNotificationActions(t *testing.T) {
	config := t.TempDir()
	d, err := loadDesktop(config)
	must(t, err)
	save := func(name string, data []byte) (transfer, string) {
		path := filepath.Join(d.dir, name)
		must(t, os.WriteFile(path, data, 0600))
		r := transfer{Direction: received, Status: confirmed, At: time.Now(), BatchID: "private-batch", Name: name, Path: path, Size: int64(len(data))}
		must(t, d.saveTransfer(&r))
		key, _ := NotificationTarget(r.public())
		if key == "" || strings.Contains(key, name) || strings.Contains(key, r.BatchID) {
			t.Fatal("missing or non-private target")
		}
		return r, key
	}
	var opened, flags []string
	var copied []byte
	run := func(action string) error {
		opened, flags, copied = nil, nil, nil
		return runNotificationAction(config, action, func(args ...string) error { opened = args; return nil }, func(data []byte, args ...string) error { copied = data; flags = args; return nil })
	}
	first, a := save("note.txt", []byte("\ufeffhello\r\n"))
	var picture bytes.Buffer
	must(t, png.Encode(&picture, image.NewNRGBA(image.Rect(0, 0, 13, 7))))
	second, b := save("screenshot (1).PNG", picture.Bytes())
	must(t, run("copy:"+a))
	if string(copied) != "hello\r\n" || !slices.Equal(flags, []string{"--manual"}) || opened != nil {
		t.Fatal("wrong text or clipboard scope")
	}
	must(t, run("copy:"+b))
	img, err := png.Decode(bytes.NewReader(copied))
	must(t, err)
	if img.Bounds().Size() != image.Pt(13, 7) || !slices.Equal(flags, []string{"--manual", "--png"}) || opened != nil {
		t.Fatal("wrong image or clipboard scope")
	}
	for key, file := range map[string]transfer{a: first, b: second} {
		must(t, run("open:"+key))
		if !slices.Equal(opened, []string{file.Path}) || copied != nil {
			t.Fatal("opened wrong receipt")
		}
	}
	script, c := save("unknown.command", []byte("data"))
	must(t, run("open:"+c))
	if !slices.Equal(opened, []string{"-R", script.Path}) {
		t.Fatal("unexpected launch")
	}
	_, bad := save("invalid.txt", []byte{0xff})
	for _, action := range []string{"copy:" + bad, "copy:" + c, "delete:" + a, "copy:../" + a, "open:" + b + "x"} {
		if run(action) == nil || opened != nil || copied != nil {
			t.Fatal("invalid action changed clipboard or opened a file")
		}
	}
	must(t, os.Rename(first.Path, first.Path+".original"))
	must(t, os.WriteFile(first.Path, []byte("\ufeffother\r\n"), 0600))
	must(t, d.deleteRecord(second))
	for _, key := range []string{a, b} {
		for _, op := range []string{"open:", "copy:"} {
			if run(op+key) == nil || opened != nil || copied != nil {
				t.Fatal("used replaced file or deleted record")
			}
		}
	}
	must(t, os.Remove(first.Path))
	must(t, os.Symlink(first.Path+".original", first.Path))
	if run("copy:"+a) == nil || copied != nil {
		t.Fatal("followed symlink")
	}
}

func TestNotificationActiveIdentity(t *testing.T) {
	config := t.TempDir()
	if _, err := notificationDirectory(config); err == nil {
		t.Fatal("missing identity accepted")
	}
	if entries, err := os.ReadDir(config); err != nil || len(entries) != 0 {
		t.Fatal("action created identity")
	}
	normal, err := loadDesktop(config)
	must(t, err)
	got, err := notificationDirectory(config)
	must(t, err)
	if got != normal.dir || got == config {
		t.Fatal("wrong notification history directory")
	}
}

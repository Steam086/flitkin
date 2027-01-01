package core

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestMetadataRowsBudgetAndLegacyEncoding(t *testing.T) {
	for _, data := range []string{"[]", "[{},{}]", "null"} {
		var rows folderGrants
		must(t, json.Unmarshal([]byte(data), &rows))
		if (rows == nil) != (data == "null") || len(rows) != strings.Count(data, "{") {
			t.Fatalf("lost empty or null grant list %q", data)
		}
	}
	for _, invalid := range []string{"", "[", "{}", "[1,", "[1}", "[1] 1", "null\t[]", "[1,]"} {
		if rows, err := metadataRows[int]([]byte(invalid), 5); err == nil || rows != nil {
			t.Errorf("accepted invalid list %q", invalid)
		}
	}
	data := []byte("[" + strings.Repeat("{},", maxGrants) + "{}]")
	var grants = make(folderGrants, 1)
	if err := json.Unmarshal(data, &grants); !errors.Is(err, errMetadataSize) || len(grants) != 1 {
		t.Fatal("excessive grant list partially replaced the previous value")
	}
	d, err := loadDesktop(t.TempDir())
	must(t, err)
	e := Engine{d: d}
	saved := preferences{Inbox: t.TempDir(), Favorites: make(favoritesList, maxFavorites)}
	must(t, e.savePreferences(saved))
	must(t, e.loadPreferences())
	data = []byte(`{"Inbox":"other","Favorites":[` + strings.Repeat("{},", maxFavorites) + "{}]}")
	must(t, os.WriteFile(filepath.Join(d.dir, "preferences"), data, 0600))
	if !errors.Is(e.loadPreferences(), errMetadataSize) || e.settings.Inbox != saved.Inbox ||
		d.inboxDir() != saved.Inbox || len(e.settings.Favorites) != maxFavorites {
		t.Fatal("corrupt preference file changed the active settings")
	}
	pin := strings.Repeat("a", 64)
	log := d.accessPath(pin)
	must(t, os.MkdirAll(filepath.Dir(log), 0700))
	data = []byte("[" + strings.Repeat("{},", maxAccessRows) + "{}]")
	must(t, os.WriteFile(log, data, 0600))
	d.noteAccess(pin, false, "read", "docs", "demo.txt")
	if rows, err := readAccess(log); rows != nil || !errors.Is(err, errMetadataSize) {
		t.Fatal("overwrote or accepted malformed access log")
	}
}

func TestMetadataBoundsAndWholeWrites(t *testing.T) {
	var dst bytes.Buffer
	w := &boundedWriter{dst: &dst, remaining: 4}
	if n, err := w.Write([]byte("abc")); n != 3 || err != nil {
		t.Fatal("first chunk")
	}
	if n, err := w.Write([]byte("xy")); n != 0 || !errors.Is(err, errMetadataSize) || dst.String() != "abc" {
		t.Fatal("writer leaked a partial block")
	}
	if n, err := w.Write([]byte("z")); n != 1 || err != nil || dst.String() != "abcz" {
		t.Fatal("writer rejected an exact fit")
	}
	dst.Reset()
	if !errors.Is(writeMetadata(&dst, "test", 6), errMetadataSize) || dst.Len() != 0 {
		t.Fatal("JSON trailing newline not included in the budget")
	}
	must(t, writeMetadata(&dst, "test", 7))
}

func TestOversizedStateCannotReplaceIdentityOrPreferences(t *testing.T) {
	root := t.TempDir()
	d, err := loadDesktop(root)
	must(t, err)
	e := Engine{d: d}
	saved := preferences{Inbox: t.TempDir()}
	must(t, e.savePreferences(saved))
	if !errors.Is(e.savePreferences(preferences{Inbox: strings.Repeat("x", maxPreferences)}), errMetadataSize) {
		t.Fatal("oversized preferences published")
	}
	reopened := Engine{d: d}
	must(t, reopened.loadPreferences())
	if reopened.settings.Inbox != saved.Inbox || e.settings.Inbox != saved.Inbox {
		t.Fatal("failed write replaced a working preference")
	}
	prefs := filepath.Join(d.dir, "preferences")
	must(t, os.Truncate(prefs, maxPreferences+1))
	if reopened.loadPreferences() == nil || reopened.settings.Inbox != saved.Inbox {
		t.Fatal("oversized preferences were loaded")
	}
	path := filepath.Join(root, "identity.pem")
	must(t, os.Truncate(path, maxIdentity+1))
	if _, err := loadDesktop(root); err == nil {
		t.Fatal("replaced a malformed identity")
	}
	fi, err := os.Stat(path)
	must(t, err)
	if fi.Size() != maxIdentity+1 {
		t.Fatal("overwrote an existing identity")
	}
}

func TestHistoryReadsBeyondOnePageAndIsolatesOversizedEntries(t *testing.T) {
	d, err := loadDesktop(t.TempDir())
	must(t, err)
	for n := range 260 {
		item := transfer{Direction: received, Name: fmt.Sprintf("file-%d", n), At: time.Unix(int64(n+1), 0), Path: d.dir}
		must(t, d.saveTransfer(&item))
	}
	bad := filepath.Join(d.dir, "history", "broken.json")
	must(t, os.WriteFile(bad, nil, 0600))
	must(t, os.Truncate(bad, maxHistoryRecord+1))
	rows, err := d.history()
	if err == nil || len(rows) != 260 || rows[0].Name != "file-259" || rows[259].Name != "file-0" {
		t.Fatal("failed to load the complete ordered history with a warning")
	}
}

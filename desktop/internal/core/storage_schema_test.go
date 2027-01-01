package core

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestUnknownPeerSchemaAndPolicyAreIsolated(t *testing.T) {
	dir := t.TempDir()
	d, err := loadDesktop(dir)
	must(t, err)
	good := device{Pin: fingerprint([]byte("trusted")), Name: "Trusted", IP: "192.0.2.9", Policy: "tail"}
	must(t, d.save(good))
	base, err := os.ReadFile(filepath.Join(d.dir, good.Pin+".json"))
	must(t, err)
	if !bytes.Contains(base, []byte(`"schemaVersion":1`)) {
		t.Error("missing schemaVersion")
	}
	records := map[string][]byte{}
	for _, field := range []string{`"Policy":"future"`, `"schemaVersion":2`, `"schemaVersion":null`, `"schemaVersion":9,"Folders":{}`} {
		pin := fingerprint([]byte(field))
		b := []byte(`{"Pin":"` + pin + `","IP":"192.0.2.10","Clipboard":true,` + field + `}`)
		records[pin] = b
		must(t, os.WriteFile(filepath.Join(d.dir, pin+".json"), b, 0600))
	}
	e, err := Start(t.Context(), dir, t.TempDir())
	must(t, err)
	defer e.Close()
	s, err := e.Snapshot()
	must(t, err)
	if len(s.Devices) != 1 || s.Devices[0].Pin != good.Pin {
		t.Fatal("wrong active set")
	}
	for pin, raw := range records {
		replacement := good
		replacement.Pin = pin
		if _, err := e.finishPair(replacement, nil); err == nil {
			t.Fatal("activated isolated peer after pairing")
		}
		if e.d.paired(pin) || e.d.clipboardAllowed(t.Context(), pin, false) || e.d.save(replacement) == nil || e.d.forget(pin) == nil {
			t.Fatal("isolated record changed or authorized")
		}
		b, err := os.ReadFile(filepath.Join(d.dir, pin+".json"))
		must(t, err)
		if !bytes.Equal(b, raw) {
			t.Fatal("changed opaque record")
		}
	}
}

func TestStorageBaseline(t *testing.T) {
	dir := t.TempDir()
	d, err := loadDesktop(dir)
	must(t, err)
	p := device{Pin: fingerprint([]byte("old")), IP: "192.0.2.1"}
	b, err := json.Marshal(p)
	must(t, err)
	must(t, os.WriteFile(filepath.Join(d.dir, p.Pin+".json"), b, 0600))
	if !d.paired(p.Pin) {
		t.Fatal("missing version must mean 1")
	}
	path := filepath.Join(d.dir, "preferences")
	must(t, os.WriteFile(path, []byte(`{"Aliases":{"desk":"test"}}`), 0600))
	e := &Engine{d: d}
	must(t, e.loadPreferences())
	must(t, e.savePreferences(e.settings))
	if !bytes.Contains([]byte(readText(path)), []byte(`"schemaVersion":1`)) {
		t.Error("missing preferences baseline")
	}
	future := `{"schemaVersion":2,"Inbox":"future"}`
	must(t, os.WriteFile(path, []byte(future), 0600))
	if e.loadPreferences() == nil || e.settings.Aliases["desk"] != "test" || e.savePreferences(preferences{}) == nil || readText(path) != future {
		t.Fatal("accepted or replaced future preferences")
	}
}

func TestUnsupportedPeerDoesNotMaskStartupFailures(t *testing.T) {
	for _, target := range []string{"identity", "directory", "preferences"} {
		t.Run(target, func(t *testing.T) {
			dir := t.TempDir()
			d, err := loadDesktop(dir)
			must(t, err)
			pin := fingerprint([]byte("future"))
			must(t, os.WriteFile(filepath.Join(d.dir, pin+".json"), []byte(`{"schemaVersion":2}`), 0600))
			switch target {
			case "identity":
				must(t, os.WriteFile(filepath.Join(dir, "identity.pem"), []byte("invalid"), 0600))
			case "directory":
				must(t, os.Rename(d.dir, d.dir+".bak"))
				must(t, os.WriteFile(d.dir, nil, 0600))
			case "preferences":
				must(t, os.WriteFile(filepath.Join(d.dir, "preferences"), []byte(`{"schemaVersion":2}`), 0600))
			}
			if e, err := Start(t.Context(), dir, t.TempDir()); err == nil {
				e.Close()
				t.Fatal("unexpected successful startup")
			}
		})
	}
}

func TestPreserveOptionalFields(t *testing.T) {
	d, err := loadDesktop(t.TempDir())
	must(t, err)
	e := &Engine{d: d}
	pin := fingerprint([]byte("peer"))
	for _, name := range []string{pin + ".json", "preferences"} {
		path := filepath.Join(d.dir, name)
		raw := `{"future":{"big":12345678901234567890123},"schemaVersion":1,`
		if name == "preferences" {
			must(t, os.WriteFile(path, []byte(raw+`"TailDiscoverable":true}`), 0600))
			must(t, e.loadPreferences())
			must(t, e.savePreferences(preferences{Inbox: "dir"}))
		} else {
			must(t, os.WriteFile(path, []byte(raw+`"Pin":"`+pin+`","IP":"192.0.2.1","Clipboard":true}`), 0600))
			p, err := d.readPair(pin)
			must(t, err)
			stale := p
			p.Clipboard = false
			p.Name = "Desk"
			must(t, d.save(p))
			stale.IP = "192.0.2.2"
			must(t, d.updateRoute(t.Context(), stale))
			saved, err := d.saveConfirmed(t.Context(), device{Pin: pin, IP: stale.IP}, true)
			must(t, err)
			if saved.Clipboard || saved.Name != "Desk" {
				t.Fatal("lost the most recent settings")
			}
		}
		data, err := os.ReadFile(path)
		must(t, err)
		var m map[string]json.RawMessage
		must(t, json.Unmarshal(data, &m))
		if string(m["future"]) != `{"big":12345678901234567890123}` || m["Clipboard"] != nil || m["TailDiscoverable"] != nil || name == "preferences" && string(m["Inbox"]) != `"dir"` || name != "preferences" && string(m["IP"]) != `"192.0.2.2"` {
			t.Error(string(data))
		}
	}
}

func TestDoNotReplaceMalformedPreferences(t *testing.T) {
	d, err := loadDesktop(t.TempDir())
	must(t, err)
	e := &Engine{d: d}
	path := filepath.Join(d.dir, "preferences")
	raw := `{"schemaVersion":1,"Inbox":false,"future":3}`
	must(t, os.WriteFile(path, []byte(raw), 0600))
	if e.savePreferences(preferences{}) == nil || readText(path) != raw {
		t.Fatal("replaced malformed settings")
	}
}

package core

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	fileops "flitkin/internal/files"
	"flitkin/internal/i18n"
)

func TestMetadataAndFileChecks(t *testing.T) {
	a := device{Pin: strings.Repeat("a", 64), Name: "Phone"}
	for _, name := range []string{"", ".secret", " a", "a.", "a/b", "a\\b", "\u202ea", "\x00", "\xff", strings.Repeat("图", 74)} {
		if _, err := fileops.Metadata(name, 0); err == nil {
			t.Errorf("accepted %q", name)
		}
	}
	for _, size := range []int64{-1, 64<<30 + 1} {
		if _, err := fileops.Metadata("a", size); err == nil {
			t.Errorf("accepted %d", size)
		}
	}
	h, err := fileops.Metadata("e\u0301", 64<<30)
	must(t, err)
	if binary.BigEndian.Uint16(h) != 2 || binary.BigEndian.Uint64(h[2:]) != 64<<30 || string(h[10:]) != "é" {
		t.Fatal("invalid header")
	}
	dir := t.TempDir()
	if _, err := (*desktop)(nil).send(t.Context(), a, dir, nil, nil, nil); err == nil {
		t.Fatal("accepted directory")
	}
	file := filepath.Join(dir, "f")
	must(t, os.WriteFile(file, nil, 0600))
	if os.Symlink(file, file+"-link") == nil {
		if _, err := (*desktop)(nil).send(t.Context(), a, file+"-link", nil, nil, nil); err == nil {
			t.Fatal("accepted link")
		}
	}
}

func TestInterruptedUploadAndReceipts(t *testing.T) {
	for _, scenario := range []string{"reject", "interrupt", "mutation", "same_length_mutation", "lost", "mismatch", "invalid", "truncated", "ok", "delayed"} {
		run := func(t *testing.T) {
			data := bytes.Repeat([]byte("x"), 300001)
			file, err := os.CreateTemp(t.TempDir(), "file")
			must(t, err)
			defer file.Close()
			_, err = file.Write(data)
			must(t, err)
			if scenario == "same_length_mutation" {
				past := time.Now().Add(-5 * time.Second).Truncate(time.Second)
				must(t, os.Chtimes(file.Name(), past, past))
			}
			_, err = file.Seek(0, 0)
			must(t, err)
			info, err := file.Stat()
			must(t, err)
			meta, err := fileops.Metadata("图.bin", info.Size())
			must(t, err)
			client, server := net.Pipe()
			done := make(chan struct{})
			go func() {
				defer close(done)
				defer server.Close()
				header := make([]byte, len(meta))
				if _, err := io.ReadFull(server, header); err != nil || !bytes.Equal(header, meta) {
					t.Error("header")
					return
				}
				if scenario == "reject" {
					server.Write([]byte{0})
					return
				}
				server.Write([]byte{1})
				if scenario == "interrupt" {
					server.Read(make([]byte, 256))
					return
				}
				if _, err := io.CopyN(io.Discard, server, info.Size()); err != nil {
					t.Error(err)
					return
				}
				digest := make([]byte, 32)
				_, err := io.ReadFull(server, digest)
				if scenario == "mutation" || scenario == "same_length_mutation" {
					if err == nil {
						t.Error("published modified file")
					}
					return
				}
				if err != nil {
					t.Error(err)
					return
				}
				if scenario == "lost" {
					return
				}
				if scenario == "mismatch" {
					digest[0] ^= 1
				}
				name := "图 (1).bin"
				if scenario == "invalid" {
					name = "../x"
				}
				reply := binary.BigEndian.AppendUint16(append([]byte{1}, digest...), uint16(len(name)))
				if scenario != "truncated" {
					reply = append(reply, name...)
				}
				if scenario == "delayed" {
					time.Sleep(3 * time.Millisecond)
				}
				server.Write(reply)
			}()
			r, err := upload(client, file, info, meta, func(sent, total int64) {
				if scenario == "delayed" && sent == total {
					time.Sleep(2 * time.Millisecond)
				}
				if scenario == "mutation" && sent == total {
					must(t, file.Truncate(1))
				}
				if scenario == "same_length_mutation" && sent == total {
					_, werr := file.WriteAt([]byte("Y"), 0)
					must(t, werr)
				}
			})
			client.Close()
			<-done
			switch scenario {
			case "ok", "delayed":
				must(t, err)
				if r.name != "图 (1).bin" || r.size != int64(len(data)) || r.digest != fingerprint(data) || r.recovered {
					t.Fatal("incorrect receipt")
				}
				var want time.Duration
				if scenario == "delayed" {
					want = 5 * time.Millisecond
				}
				if r.elapsed != want {
					t.Fatalf("receipt elapsed %v, want %v", r.elapsed, want)
				}
			case "reject", "interrupt", "mutation", "same_length_mutation":
				if err == nil || errors.Is(err, errReceipt) {
					t.Fatal("missing failure before publish")
				}
			default:
				if !errors.Is(err, errReceipt) {
					t.Fatal("missing ambiguous receipt warning")
				}
			}
		}
		t.Run(scenario, func(t *testing.T) { synctest.Test(t, run) })
	}
}

func TestNameDiagnostics(t *testing.T) {
	name := "Re: 项目回执 – 附件.pdf"
	_, err := fileops.Metadata(name, 0)
	if err == nil || !strings.Contains(i18n.Display(err.Error()), "「:」") || strings.Contains(i18n.Display(err.Error()), "220") {
		t.Fatal(err)
	}
	for _, ok := range []string{strings.Replace(name, ":", "-", 1), "会议：纪要（中文）.txt", strings.Repeat("图", 72) + ".png"} {
		h, err := fileops.Metadata(ok, 0)
		must(t, err)
		if string(h[10:]) != ok || binary.BigEndian.Uint64(h[2:]) != 0 {
			t.Fatal("altered filename or size")
		}
	}
	for bad, reason := range map[string]string{"a?.txt": "「?」", "a\u202E.txt": "U+202E", strings.Repeat("图", 72) + "a.png": "221 个 UTF-8 字节，超过 220 字节"} {
		if _, err := fileops.Metadata(bad, 1); err == nil || !strings.Contains(i18n.Display(err.Error()), reason) {
			t.Fatal(reason, err)
		}
	}
}

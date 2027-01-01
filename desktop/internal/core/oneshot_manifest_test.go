package core

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"flitkin/internal/api"
)

func TestOneShotManifestRoundTrip(t *testing.T) {
	nfd := strings.Repeat("e\u0301", 74)
	nfc := strings.Repeat("é", 74)
	empty := strings.Repeat("é", 110)
	dir := t.TempDir()
	src := filepath.Join(dir, nfd)
	zero := filepath.Join(dir, empty)
	data := []byte("FKT1")
	must(t, os.WriteFile(src, data, 0600))
	must(t, os.WriteFile(zero, nil, 0600))

	sender, err := startOneShotSend(t.Context(), newTestDesktop(t), loopbackNet(), nil,
		api.OneShotSendRequest{Paths: []string{src, zero}})
	must(t, err)
	defer sender.Close()
	if file := sender.files[0]; file.path != src || file.name != nfc {
		t.Fatalf("source path %q, offered name %q", file.path, file.name)
	}
	state, err := sender.Status()
	must(t, err)
	dest := newTestDesktop(t)
	recv, err := startOneShotReceive(t.Context(), dest, api.OneShotReceiveRequest{QR: state.QR})
	must(t, err)
	defer recv.Close()
	offer := waitRecvStage(t, recv, "offer")
	wantFiles := []api.OfferedFile{{Name: nfc, Size: int64(len(data))}, {Name: empty, Size: 0}}
	if offer.Stage != "offer" || !slices.Equal(offer.Files, wantFiles) || offer.Total != int64(len(data)) {
		t.Fatalf("unexpected offer: %+v", offer)
	}
	must(t, recv.Approve(offer.Prompt, true))
	if done := waitRecvStage(t, recv, "done"); done.Stage != "done" || done.Complete != 2 {
		t.Fatalf("receiver: %+v", done)
	}
	if done := waitSendDone(t, sender); done.Complete != 2 {
		t.Fatalf("sender: %+v", done)
	}
	for name, want := range map[string][]byte{nfc: data, empty: nil} {
		got, err := os.ReadFile(filepath.Join(dest.inboxDir(), name))
		must(t, err)
		if !bytes.Equal(got, want) {
			t.Fatalf("received %q: %q", name, got)
		}
	}
}

func TestOneShotManifestEntry(t *testing.T) {
	read := func(name string, size int64) (api.OfferedFile, error) {
		frame := binary.BigEndian.AppendUint16(nil, uint16(len(name)))
		frame = append(frame, name...)
		frame = binary.BigEndian.AppendUint64(frame, uint64(size))
		return readOneShotFile(bytes.NewReader(frame))
	}
	const limit = int64(64 << 30)
	boundary := strings.Repeat("é", 110)
	for _, test := range []struct {
		name, want string
		size       int64
	}{
		{"e\u0301", "é", 0},
		{"é", "é", 1},
		{"图", "图", limit - 1},
		{boundary, boundary, limit},
	} {
		got, err := read(test.name, test.size)
		if err != nil || got != (api.OfferedFile{Name: test.want, Size: test.size}) {
			t.Errorf("read %q (%d): %+v, %v", test.name, test.size, got, err)
		}
	}
	for _, name := range []string{"", ".hidden", "a/b", "a\u202e", "\xc3(", boundary + "a", strings.Repeat("b", 217) + "\u0958"} {
		if _, err := read(name, 0); err == nil {
			t.Errorf("accepted name %q", name)
		}
	}
	for _, size := range []int64{-1, limit + 1, 1 << 50} {
		if _, err := read("a", size); err == nil {
			t.Errorf("accepted size %d", size)
		}
	}
}

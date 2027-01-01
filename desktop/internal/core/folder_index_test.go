package core

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"flitkin/internal/api"
)

func sortedRequest(t *testing.T, d *desktop, p device, tail bool, id, token string, order byte, start int) (byte, string, []string, int, bool) {
	t.Helper()
	server, client := net.Pipe()
	defer client.Close()
	client.SetDeadline(time.Now().Add(5 * time.Second))
	go func() { defer server.Close(); d.browse(t.Context(), server, p, tail) }()
	if !expectStandby(client, frameAccept, tailBrowse) {
		t.Fatal("offer")
	}
	request := binary.BigEndian.AppendUint32(append([]byte{sortedList, byte(len(id))}, id...), uint32(start))
	request = append(request, order, byte(len(token)))
	_, err := client.Write(append(request, token...))
	must(t, err)
	reply := readBlock(t, client, 1)[0]
	if reply == 0 {
		return 255, "", nil, 0, false
	}
	if reply != sortedList {
		t.Fatal(reply)
	}
	status := readBlock(t, client, 1)[0]
	if status != 0 {
		return status, "", nil, 0, false
	}
	text := func() string { return string(readBlock(t, client, int(readBlock(t, client, 1)[0]))) }
	version := text()
	total := binary.BigEndian.Uint32(readBlock(t, client, 4))
	page := readBlock(t, client, 3)
	if page[0] != 2 || page[1] > pageSize {
		t.Fatal(page)
	}
	var names []string
	for range int(page[1]) {
		handle := text()
		names = append(names, text())
		size := int64(binary.BigEndian.Uint64(readBlock(t, client, 8)))
		readBlock(t, client, 8)
		if strings.HasPrefix(handle, thumbnailPrefix) != (size >= 0) {
			t.Fatal(handle)
		}
	}
	if _, err = client.Read(make([]byte, 1)); err != io.EOF {
		t.Fatal("trailing response", err)
	}
	return 0, version, names, int(total), page[2] == 1
}

func TestSortedDirectoryWire(t *testing.T) {
	e, p, _ := tailFixture(t)
	dir := t.TempDir()
	name := func(i int) string { return fmt.Sprintf("照片%d", i) }
	for i := 256; i >= 0; i-- {
		path := filepath.Join(dir, name(i))
		if i%5 == 0 {
			must(t, os.Mkdir(path, 0700))
		} else {
			must(t, os.WriteFile(path, make([]byte, i), 0600))
		}
		stamp := time.Unix(int64(1700000000+i), 0)
		must(t, os.Chtimes(path, stamp, stamp))
	}
	must(t, e.SetRoute(p.Pin, "auto"))
	must(t, e.GrantFolder(p.Pin, api.FolderGrant{Path: dir, Name: "目录", Tail: true}))
	roots, _ := visible(t, e.d, p, "quiet", "", 0)
	id := roots[0].id
	if !strings.HasPrefix(id, sortPrefix) {
		t.Fatal("capability")
	}
	var token string
	for flags := byte(0); flags < 16; flags++ {
		if flags&3 == 3 {
			continue
		}
		var dirs, files, all []string
		for i := 0; i <= 256; i++ {
			all = append(all, name(i))
			if i%5 == 0 {
				dirs = append(dirs, name(i))
			} else {
				files = append(files, name(i))
			}
		}
		if flags&4 != 0 {
			slices.Reverse(files)
			slices.Reverse(all)
			if flags&3 != 1 {
				slices.Reverse(dirs)
			}
		}
		if flags&8 != 0 {
			all = append(dirs, files...)
		} else if flags&3 == 1 {
			all = append(files, dirs...)
		}
		for _, start := range []int{0, 128, 256, 0} {
			status, version, names, total, more := sortedRequest(t, e.d, p, false, id, token, flags, start)
			if status != 0 || version == "" || total != 257 || more != (start < 256) ||
				!slices.Equal(names, all[start:min(start+128, 257)]) {
				t.Fatalf("flags=%d start=%d status=%d total=%d names=%v", flags, start, status, total, names)
			}
			if token == "" {
				token = version
				must(t, os.WriteFile(filepath.Join(dir, "new"), nil, 0600))
			} else if version != token {
				t.Fatal("changed snapshot")
			}
		}
	}
	if status, _, _, _, _ := sortedRequest(t, e.d, p, true, id, token, 0, 0); status != sortExpired {
		t.Fatal("cross-route token")
	}
	if _, fresh, _, total, _ := sortedRequest(t, e.d, p, false, id, "", 0, 0); fresh == token || total != 258 {
		t.Fatal("refresh")
	}
	e.d.pairs.Lock()
	e.d.browser.indices[token].last = time.Now().Add(-indexIdle)
	e.d.pairs.Unlock()
	if status, _, _, _, _ := sortedRequest(t, e.d, p, false, id, token, 0, 128); status != sortExpired {
		t.Fatal("expired")
	}
	must(t, e.RevokeFolder(p.Pin, id))
	if status, _, _, _, _ := sortedRequest(t, e.d, p, false, id, token, 0, 128); status != 255 {
		t.Fatal("revoked")
	}
	e.d.pairs.Lock()
	defer e.d.pairs.Unlock()
	if len(e.d.browser.indices) != 0 {
		t.Fatal("index survived revoke")
	}
}

func TestSortedQueryBoundsAndNaturalNames(t *testing.T) {
	for _, raw := range [][]byte{{3, 0}, {16, 0}, {0, 65}, {0, 1, '/'}, {8, 1}} {
		if _, err := readSortedQuery(bytes.NewReader(raw), 0); err == nil {
			t.Fatal(raw)
		}
	}
	for _, offset := range []uint32{1, 128, 10000} {
		if _, err := readSortedQuery(bytes.NewReader([]byte{0, 0}), offset); err == nil {
			t.Fatal(offset)
		}
	}
	for _, pair := range [][2]string{{"a2", "a02"}, {"照片9", "照片10"}, {strings.Repeat("9", 100), "1" + strings.Repeat("0", 100)}} {
		if naturalName(pair[0], pair[1]) >= 0 || naturalName(pair[1], pair[0]) <= 0 {
			t.Fatal(pair)
		}
	}
}

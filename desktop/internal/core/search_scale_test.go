package core

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"flitkin/internal/api"
	"github.com/junegunn/fzf/src/algo"
	"github.com/junegunn/fzf/src/util"
	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
)

func TestFzfReference(t *testing.T) {
	initFuzzy()
	seed := uint32(71)
	next := func(n int) int { seed = seed*1664525 + 1013904223; return int(seed>>8) % n }
	h := sha256.New()
	slab := util.MakeSlab(16<<10, 1024)
	fold := cases.Fold()
	for i := range 6000 {
		alphabet := []rune("aababc-_ 123")
		if i%2 == 0 {
			alphabet = []rune("ab年报ß💡É年11_-中文")
		}
		text := make([]rune, 1+next(55))
		for j := range text {
			text[j] = alphabet[next(len(alphabet))]
		}
		pattern := make([]rune, 1+next(7))
		for j := range pattern {
			pattern[j] = text[next(len(text))]
		}
		if i%3 == 0 {
			pattern = slices.Clone(text[:min(len(text), len(pattern))])
		}
		if i%100 == 0 {
			text = []rune(strings.Repeat("ab", 100))
			pattern = []rune(strings.Repeat("ba", 45))
		}
		chars := util.ToChars([]byte(fold.String(norm.NFC.String(string(text)))))
		q := []rune(fold.String(norm.NFC.String(string(pattern))))
		score, pos := algo.FuzzyMatchV2(true, false, true, &chars, q, true, slab)
		if score.Start < 0 {
			fmt.Fprintln(h, "-")
			continue
		}
		slices.Sort(*pos)
		fmt.Fprintf(h, "%d %v\n", score.Score, *pos)
	}
	if got := fmt.Sprintf("%x", h.Sum(nil)); got != "2ff20f1c6a7d4e9bae4d5239d0af4316bb92a379333d02252065b03658c56a2f" {
		t.Fatal(got)
	}
}

func TestSearchHighlight(t *testing.T) {
	for _, pair := range [][3]string{{"年度报告.pdf", "年报", "年报"}, {"FlitKin.apk", "fkapk", "FKapk"}, {"Maße", "ss", "ß"}, {"💡e\u0301", "💡é", "💡e\u0301"}, {"a abba", "aba", "aba"}} {
		var i searchIndex
		must(t, i.add(api.RemoteMatch{Path: "/" + pair[0]}, cases.Fold()))
		r := newRanking(pair[1])
		r.advance(&i, 1)
		var p api.FolderPage
		spans := r.page(&p, true)
		var marked string
		for _, span := range spans[0] {
			marked += pair[0][span[0]:span[1]]
		}
		if marked != pair[2] {
			t.Fatal(pair, marked, spans)
		}
	}
}

func treePacket(depth byte, name string, size int64) []byte {
	body := []byte{0, 1, depth, byte(len(name))}
	body = append(body, name...)
	body = binary.BigEndian.AppendUint64(body, uint64(size))
	body = binary.BigEndian.AppendUint64(body, 0)
	return append(binary.BigEndian.AppendUint16(nil, uint16(len(body))), body...)
}

func TestStreamFrameValidation(t *testing.T) {
	for _, wire := range [][]byte{{}, {0}, {255, 255}, {254, 255}, {0, 2, 0, 0}, treePacket(0, "x", 0), treePacket(0, "../x", 1), treePacket(0, "x", -2), treePacket(1, "child", 0), append(treePacket(0, "a", 0), treePacket(1, "b", 0)...), append(treePacket(0, "a", 0), treePacket(0, "a", 0)...)} {
		a, b := net.Pipe()
		go func() { defer b.Close(); b.Write(wire) }()
		err := readTree(a, func(api.RemoteMatch) error { return nil })
		a.Close()
		if err == nil {
			t.Fatal("invalid stream accepted", wire)
		}
	}
}

func TestStreamRealTraversal(t *testing.T) {
	dir := t.TempDir()
	for i := range 300 {
		child := filepath.Join(dir, fmt.Sprint(i))
		must(t, os.Mkdir(child, 0700))
		must(t, os.WriteFile(filepath.Join(child, "年报.pdf"), nil, 0600))
	}
	child := dir
	for range 40 {
		child = filepath.Join(child, "d")
		must(t, os.Mkdir(child, 0700))
	}
	must(t, os.Symlink(dir, filepath.Join(child, "loop")))
	root, err := os.OpenRoot(dir)
	must(t, err)
	defer root.Close()
	for _, cancel := range []bool{false, true} {
		a, b := net.Pipe()
		finished := make(chan error, 1)
		go func() { defer b.Close(); finished <- sendTree(t.Context(), b, root, "", &scanRequest{}) }()
		if !replyByte(a, streamTree) {
			t.Fatal("no stream")
		}
		n := 0
		if !cancel {
			must(t, readTree(a, func(m api.RemoteMatch) error { n++; return nil }))
			if n != 640 {
				t.Fatal(n)
			}
		}
		start := time.Now()
		a.Close()
		select {
		case err := <-finished:
			if !cancel {
				must(t, err)
			} else {
				t.Log("cancel to producer exit", time.Since(start))
			}
		case <-time.After(2 * time.Second):
			t.Fatal("producer not stopped")
		}
	}
}

func syntheticTree(w io.Writer, n int) (int, error) {
	count := 0
	frame := bytes.NewBuffer(make([]byte, 0, treeFrame+2))
	for first := 0; first < n; first += 128 {
		frame.Reset()
		frame.Write([]byte{0, 0, 0, byte(min(128, n-first))})
		for i := first; i < min(n, first+128); i++ {
			name := fmt.Sprintf("Project-%06d-年度报告💡.pdf", i+1)
			if i == n-1 {
				name = "年报.pdf"
			}
			frame.Write([]byte{0, byte(len(name))})
			frame.WriteString(name)
			frame.Write(make([]byte, 16))
		}
		binary.BigEndian.PutUint16(frame.Bytes(), uint16(frame.Len()-2))
		count += frame.Len()
		if _, err := w.Write(frame.Bytes()); err != nil {
			return count, err
		}
	}
	_, err := w.Write([]byte{0, 0})
	return count + 2, err
}

func TestSearchScale(t *testing.T) {
	sizes := []int{1000, 10000, 50000, 100000}
	if os.Getenv("FLITKIN_SEARCH_LARGE") == "1" {
		sizes = append(sizes, 500000)
	}
	for _, size := range sizes {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			runtime.GC()
			var mem runtime.MemStats
			runtime.ReadMemStats(&mem)
			base := mem.HeapAlloc
			peak := base
			var idx searchIndex
			fold := cases.Fold()
			r := newRanking("年报")
			a, b := net.Pipe()
			defer a.Close()
			sent := make(chan int, 1)
			start := time.Now()
			go func() { defer b.Close(); n, _ := syntheticTree(b, size); sent <- n }()
			var first time.Duration
			must(t, readTree(a, func(m api.RemoteMatch) error {
				if err := idx.add(m, fold); err != nil {
					return err
				}
				if idx.count%128 == 0 {
					r.advance(&idx, idx.count)
					if first == 0 && r.total > 0 {
						first = time.Since(start)
					}
				}
				if idx.count%4096 == 0 {
					runtime.ReadMemStats(&mem)
					peak = max(peak, mem.HeapAlloc)
				}
				return nil
			}))
			r.advance(&idx, idx.count)
			total := time.Since(start)
			var p api.FolderPage
			r.page(&p, true)
			if r.total != size || len(p.Matches) != 256 || p.Matches[0].Path != "/年报.pdf" || !p.More {
				t.Fatal("late winner lost")
			}
			runtime.ReadMemStats(&mem)
			peak = max(peak, mem.HeapAlloc)
			runtime.GC()
			runtime.ReadMemStats(&mem)
			live := mem.HeapAlloc
			bench := func(q string) time.Duration {
				times := make([]time.Duration, 7)
				for j := range times {
					begin := time.Now()
					var page api.FolderPage
					idx.match(q, true, &page)
					times[j] = time.Since(begin)
				}
				slices.Sort(times)
				return times[3]
			}
			t.Logf("rows=%d first=%v complete=%v bytes=%d heap=%.1fMiB sampledPeak=%.1fMiB rare=%v all=%v", size, first, total, <-sent, float64(live-base)/(1<<20), float64(peak-base)/(1<<20), bench("999999"), bench("年报"))
			for _, ordinal := range []int{2049, 10001, 65536, 499999} {
				if ordinal >= size {
					continue
				}
				q := fmt.Sprintf("%06d", ordinal)
				var page api.FolderPage
				idx.match(q, true, &page)
				if len(page.Matches) != 1 || !strings.Contains(page.Matches[0].Path, q) {
					t.Fatal(ordinal, page)
				}
			}
		})
	}
}

func TestLiveSearchEdits(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	queries := make(chan string, 1)
	edits := []string{"年", "年度", "", "年度报", "年度报告"}
	queries <- edits[0]
	release := make(chan struct{})
	scans := 0
	r := remoteResolver{cache: &searchCache{}, live: &liveSearch{ctx: ctx, queries: queries}, route: "LAN"}
	r.stream = func(id string, accept func(api.RemoteMatch) error) error {
		scans++
		for i := range 256 {
			if i == 128 {
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-release:
				}
			}
			if err := accept(api.RemoteMatch{Path: fmt.Sprintf("/年度报告%d", i)}); err != nil {
				return err
			}
		}
		return nil
	}
	at := 0
	r.live.emit = func(u api.SearchUpdate) error {
		if at == len(edits) {
			if u.Done && u.Total == 256 {
				cancel()
			}
			return nil
		}
		if u.Query != edits[at] || u.Scanned < 128 {
			return nil
		}
		if u.Query == "" && u.Total != 0 {
			t.Fatal("stale result")
		}
		at++
		if at < len(edits) {
			queries <- edits[at]
		} else {
			close(release)
		}
		return nil
	}
	r.pages = map[string]api.FolderPage{"": {Route: "LAN", Items: []api.FolderItem{{Name: "root", ID: "g", Size: -1}}}}
	_, err := r.resolve(api.RemoteRequest{Op: "search", Paths: []string{"/root"}})
	if err != context.Canceled || at != len(edits) || scans != 1 {
		t.Fatal(at, err, scans)
	}
}

func TestTreeCapabilitiesAndRevocation(t *testing.T) {
	for _, tc := range []struct {
		proto   uint64
		version int
	}{{testTree, 10}, {testMedia, 10}, {capBatch, 0}, {0, 0}} {
		ch := negotiatedConn{nil, tc.proto}
		if streamTreeWire(ch) != (tc.version == 10) || treeWire(ch) != (tc.version >= 9) {
			t.Fatal(tc)
		}
	}
	e, p, _ := tailFixture(t)
	dir := t.TempDir()
	for i := range 150 {
		must(t, os.WriteFile(filepath.Join(dir, fmt.Sprint(i)), nil, 0600))
	}
	must(t, e.GrantFolder(p.Pin, api.FolderGrant{Path: dir, Name: "资料", Tail: true}))
	roots, _ := visible(t, e.d, p, "tail", "", 0)
	id := roots[0].id
	server, client := net.Pipe()
	defer client.Close()
	client.SetDeadline(time.Now().Add(3 * time.Second))
	done := make(chan error, 1)
	go func() {
		defer server.Close()
		done <- e.d.browse(t.Context(), negotiatedConn{server, testTree}, p, true)
	}()
	if !expectStandby(client, frameAccept, tailBrowse) {
		t.Fatal("offer")
	}
	_, err := client.Write(binary.BigEndian.AppendUint32(append([]byte{streamTree, byte(len(id))}, id...), 0))
	must(t, err)
	if !replyByte(client, streamTree) {
		t.Fatal("accept")
	}
	start := time.Now()
	must(t, e.RevokeFolder(p.Pin, id))
	select {
	case <-done:
		t.Log("revocation", time.Since(start))
	case <-time.After(time.Second):
		t.Fatal("blocked writer survived revocation")
	}
	expectClosed(t, client)
}

func TestFzfTieOrdering(t *testing.T) {
	var index searchIndex
	fold := cases.Fold()
	for n := range 4096 {
		parent := []string{"💡", "资料", "\ue001", "a", "a-"}[n%5]
		name := []string{"年度报告", "年报", "年报表", "上半年报表", "年 报", "报告", "年报💡", "💡年度报告"}[(n*79+n/11)%8]
		must(t, index.add(api.RemoteMatch{Path: fmt.Sprintf("/%s/%d/%s", parent, n, name)}, fold))
	}
	var page api.FolderPage
	index.match("年报", true, &page)
	if !page.More || len(page.Matches) != 256 {
		t.Fatal("missing winners")
	}
	h := sha256.New()
	for _, m := range page.Matches {
		fmt.Fprintln(h, m.Path)
	}
	if got := fmt.Sprintf("%x", h.Sum(nil)); got != "3692686b7cca65059fedc3301553f138ba76ca5a274d20c522344a27ecf63d41" {
		t.Fatal(got)
	}
}

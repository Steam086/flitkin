package core

import (
	"bytes"
	"cmp"
	"encoding/binary"
	"fmt"
	"io"
	"net"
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

func TestProviderRankingEquivalence(t *testing.T) {
	fold := cases.Fold()
	var idx searchIndex
	var entries []api.RemoteMatch
	add := func(path, grant string) {
		m := api.RemoteMatch{Path: path, GrantID: grant, Size: int64(len(entries)) - 1, Modified: -123}
		must(t, idx.add(m, fold))
		entries = append(entries, m)
	}
	for _, path := range []string{"/Straße", "/STRASSE", "/资料/报告", "/项目/周报", "/Å", "/A\u030a", "/😀.jpg", "/a/ß", "/a/ß/ss", "/a/ss", "/a/ss/ß", "/z", "/ź"} {
		add(path, "one")
	}
	for n := range chunkSize + 3 {
		add(fmt.Sprintf("/资料/%02d/%s", n/32, providerFilename(n)), "two")
	}
	add("/资料/32/other", "three")
	add("/"+strings.Repeat("x", 4095), "three")
	if err := idx.add(api.RemoteMatch{Path: strings.Repeat("x", 4097)}, fold); err != errSearchLimit {
		t.Fatal("accepted an oversized path")
	}

	// Score every original basename without consulting the candidate masks or heap.
	for _, query := range []string{"ss", "Å", "项料", "报", "😀", "arp", "é", "0", "zzz", "xx", "ź", "missing"} {
		q := fold.String(norm.NFC.String(query))
		rank := newRanking(q)
		type match struct {
			m             api.RemoteMatch
			score, length int
		}
		var matches []match
		slab := util.MakeSlab(16<<10, 1024)
		for i, m := range entries {
			name := fold.String(norm.NFC.String(m.Path[strings.LastIndexByte(m.Path, '/')+1:]))
			if row := idx.row(i); row.match() != m || row.name != name || row.chars.ToString() != name {
				t.Fatalf("changed indexed row %d", i)
			}
			chars := util.ToChars([]byte(name))
			result, _ := algo.FuzzyMatchV2(true, false, true, &chars, []rune(q), false, slab)
			if result.Start >= 0 {
				matches = append(matches, match{m, result.Score, chars.Length()})
			}
		}
		slices.SortFunc(matches, func(a, b match) int {
			return cmp.Or(cmp.Compare(b.score, a.score), cmp.Compare(a.length, b.length), strings.Compare(a.m.Path, b.m.Path))
		})
		for rank.scanned < idx.count {
			rank.advance(&idx, min(idx.count, rank.scanned+79))
		}
		n := min(maxMatches, len(matches))
		var want bytes.Buffer
		want.Write([]byte{providerSearch, 1})
		write := func(v any) { must(t, binary.Write(&want, binary.BigEndian, v)) }
		write(uint32(len(entries)))
		write(uint32(len(matches)))
		write(uint16(n))
		for _, hit := range matches[:n] {
			write(uint16(len(hit.m.Path)))
			want.WriteString(hit.m.Path)
			write(hit.m.Size)
			write(hit.m.Modified)
		}
		if data := rank.encodeProviderReply(idx.count, 1); !bytes.Equal(data, want.Bytes()) {
			t.Fatalf("%q: provider reply differs from full ranking, got %d matches, want %d", q, rank.total, len(matches))
		}
	}
}

func TestRankingDefersScoringUntilCandidate(t *testing.T) {
	var idx searchIndex
	fold := cases.Fold()
	must(t, idx.add(api.RemoteMatch{Path: "/abc"}, fold))
	rank := newRanking("z")
	rank.advance(&idx, idx.count)
	if rank.slab != nil || rank.hits != nil || rank.scanned != 1 {
		t.Fatal("allocated scoring buffers for a definite miss")
	}
	must(t, idx.add(api.RemoteMatch{Path: "/Zebra"}, fold))
	rank.advance(&idx, idx.count)
	if rank.total != 1 || rank.hits[0].row.raw != "Zebra" {
		t.Fatal("missed candidate appended to a partial index")
	}
}

func TestProviderSearchSlowReader(t *testing.T) {
	var d desktop
	var key directoryKey
	idx := &searchIndex{until: time.Now().Add(time.Minute)}
	must(t, idx.add(api.RemoteMatch{Path: "/Report"}, cases.Fold()))
	d.browser.searches.entries = []providerIndex{{key: key, index: idx}}
	client, server := net.Pipe()
	defer client.Close()
	must(t, client.SetDeadline(time.Now().Add(5*time.Second)))
	done := make(chan error, 1)
	go func() {
		defer server.Close()
		done <- d.serveSearch(t.Context(), server, nil, key, searchRequest{needle: "rep"}, &scanRequest{stream: true})
	}()
	var first [1]byte
	_, err := io.ReadFull(client, first[:])
	must(t, err)
	// The remaining reply is blocked in Write. Both scan slots must be free.
	for range scanCapacity {
		holdScanSlot(t)
	}
	d.pairs.Lock()
	d.browser.searches.invalidate(nil)
	d.pairs.Unlock()
	rest, err := io.ReadAll(client)
	must(t, err)
	must(t, <-done)
	if first[0] != providerSearch || len(rest) != 36 || string(rest[13:20]) != "/Report" {
		t.Fatal("incomplete reply")
	}
}

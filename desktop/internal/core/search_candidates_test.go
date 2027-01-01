package core

import (
	"fmt"
	"os"
	"reflect"
	"testing"

	"flitkin/internal/api"
	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
)

func TestRankingEdits(t *testing.T) {
	var idx searchIndex
	fold := cases.Fold()
	for n := range 2*chunkSize + 3 {
		must(t, idx.add(api.RemoteMatch{Path: fmt.Sprintf("/资料/年度报告-%04d", n)}, fold))
	}
	must(t, idx.add(api.RemoteMatch{Path: "/资料/年度报告-09999-咖啡-Café"}, fold))
	rank := newRanking("")
	for _, edit := range []struct {
		query   string
		extends bool
	}{
		{"9", false}, {"99", true}, {"999", true}, {"9999", true},
		{"99", false}, {"19", false}, {"", false}, {"年", false}, {"年报", true},
		{"e", false}, {"e\u0301", false}, {"é", false},
	} {
		q := fold.String(norm.NFC.String(edit.query))
		wantScored := idx.count
		if edit.extends {
			wantScored = rank.total
		} else if q == "" {
			wantScored = 0
		}
		rank.reset(q)
		scored := 0
		for rank.scanned < idx.count {
			scored += rank.advance(&idx, min(rank.scanned+chunkSize, idx.count))
		}
		if scored != wantScored {
			t.Errorf("%q scored %d rows, want %d", edit.query, scored, wantScored)
		}
		if q == "9" {
			for _, h := range rank.hits {
				if h.row == idx.row(idx.count-1) {
					t.Fatal("fixture must keep the final winner outside the initial page")
				}
			}
		}
		if q == "9999" && (rank.total != 1 || rank.hits[0].row != idx.row(idx.count-1)) {
			t.Fatal("lost match outside the initial page")
		}
		checkRanking(t, &idx, rank, q, idx.count)
	}
}

func TestRankingPartialEdits(t *testing.T) {
	var idx searchIndex
	fold := cases.Fold()
	for n := range 131 {
		must(t, idx.add(api.RemoteMatch{Path: fmt.Sprintf("/folder/item-%03d", n)}, fold))
	}
	rank := newRanking("")
	rank.reset("z")
	rank.advance(&idx, 67)
	rank.reset("zz")
	if n := rank.advance(&idx, 63); n != 0 {
		t.Errorf("rescored %d rejected rows", n)
	}
	checkRanking(t, &idx, rank, "zz", 63)
	must(t, idx.add(api.RemoteMatch{Path: "/folder/zzz"}, fold))
	if n := rank.advance(&idx, idx.count); n != idx.count-67 {
		t.Errorf("scored %d rows, want %d unprocessed and new rows", n, idx.count-67)
	}
	checkRanking(t, &idx, rank, "zz", idx.count)
	rank.reset("zzz")
	if n := rank.advance(&idx, idx.count); n != 1 {
		t.Errorf("scored %d rows, want only the new candidate", n)
	}
	checkRanking(t, &idx, rank, "zzz", idx.count)
}

func checkRanking(t *testing.T, idx *searchIndex, rank *ranking, q string, end int) {
	t.Helper()
	full := newRanking(q)
	full.advance(idx, end)
	var got, want api.FolderPage
	gotSpans, wantSpans := rank.page(&got, true), full.page(&want, true)
	if rank.scanned != end || rank.total != full.total || !reflect.DeepEqual(got, want) || !reflect.DeepEqual(gotSpans, wantSpans) {
		t.Fatalf("%q after %d rows differs from full ranking: scanned %d, total %d, want %d", q, end, rank.scanned, rank.total, full.total)
	}
}

func BenchmarkRankingEdits(b *testing.B) {
	size := 100000
	if os.Getenv("FLITKIN_SEARCH_LARGE") == "1" {
		size = 500000
	}
	var idx searchIndex
	fold := cases.Fold()
	for n := 1; n <= size; n++ {
		name := fmt.Sprintf("/Project-%06d-年度报告💡.pdf", n)
		if err := idx.add(api.RemoteMatch{Path: name}, fold); err != nil {
			b.Fatal(err)
		}
	}
	for _, queries := range [][]string{{"9", "99", "999", "9999"}, {"年", "年报"}} {
		for _, mode := range []string{"full", "reuse"} {
			b.Run(queries[0]+"/"+mode, func(b *testing.B) {
				var scored int
				for b.Loop() {
					rank := newRanking("")
					for _, q := range queries {
						if mode == "full" {
							rank = newRanking(q)
						} else {
							rank.reset(q)
						}
						scored = rank.advance(&idx, idx.count)
					}
				}
				b.ReportMetric(float64(scored), "scored/last-edit")
			})
		}
	}
}

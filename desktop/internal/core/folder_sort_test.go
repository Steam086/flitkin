package core

import (
	"cmp"
	"fmt"
	"math/rand/v2"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"golang.org/x/text/unicode/norm"
)

// Frozen comparison rules from the original directory index, independent of sort keys.
func referenceNatural(a, b string) int {
	digits := func(s string) int {
		i := 0
		for i < len(s) && s[i] >= '0' && s[i] <= '9' {
			i++
		}
		return i
	}
	for len(a) > 0 && len(b) > 0 {
		i, j := digits(a), digits(b)
		if i > 0 && j > 0 {
			x, y := strings.TrimLeft(a[:i], "0"), strings.TrimLeft(b[:j], "0")
			if d := cmp.Compare(len(x), len(y)); d != 0 {
				return d
			}
			if d := strings.Compare(x, y); d != 0 {
				return d
			}
			if i != j {
				return cmp.Compare(i, j)
			}
			a, b = a[i:], b[j:]
		} else {
			if a[0] != b[0] {
				return cmp.Compare(a[0], b[0])
			}
			a, b = a[1:], b[1:]
		}
	}
	return cmp.Compare(len(a), len(b))
}

type referenceRow struct {
	directoryRow
	folded string
}

func referenceCompare(o listOrder, a, b referenceRow) int {
	if o&8 != 0 && a.info.IsDir() != b.info.IsDir() {
		if a.info.IsDir() {
			return -1
		}
		return 1
	}
	var d int
	switch o & 3 {
	case 0:
		d = referenceNatural(a.folded, b.folded)
	case 1:
		if a.info.IsDir() != b.info.IsDir() {
			if a.info.IsDir() {
				return 1
			}
			return -1
		}
		if !a.info.IsDir() {
			d = cmp.Compare(a.info.Size(), b.info.Size())
		}
	case 2:
		x, y := a.info.ModTime().UnixMilli(), b.info.ModTime().UnixMilli()
		if (x > 0) != (y > 0) {
			if x > 0 {
				return -1
			}
			return 1
		}
		if x > 0 {
			d = cmp.Compare(x, y)
		}
	}
	if d != 0 {
		if o&4 != 0 {
			return -d
		}
		return d
	}
	if o&3 != 0 {
		if d = referenceNatural(a.folded, b.folded); d != 0 {
			return d
		}
	}
	if d = strings.Compare(a.name, b.name); d != 0 {
		return d
	}
	return strings.Compare(a.info.Name(), b.info.Name())
}

func originalOrder(idx *folderIndex, o listOrder) []int32 {
	ids := make([]int32, idx.data.count)
	for i := range ids {
		ids[i] = int32(i)
	}
	slices.SortFunc(ids, func(i, j int32) int {
		return referenceCompare(o, referenceRow{idx.data.row(int(i)), idx.folded[i]}, referenceRow{idx.data.row(int(j)), idx.folded[j]})
	})
	return ids
}

type sortFixtureInfo struct {
	os.FileInfo
	raw            string
	dir            bool
	size, modified int64
}

func (f *sortFixtureInfo) Name() string       { return f.raw }
func (f *sortFixtureInfo) IsDir() bool        { return f.dir }
func (f *sortFixtureInfo) Size() int64        { return f.size }
func (f *sortFixtureInfo) ModTime() time.Time { return time.UnixMilli(f.modified) }

func sortFixture(n int, kind string) *directoryData {
	var data directoryData
	random := rand.New(rand.NewPCG(42, 7))
	special := []string{"É2", "é2", "e\u03012", "E\u03012", "X0", "x00", "X0001", "x01", "ı", "İ", "i", "Ⅰ", "①", "٢", "１", "😀", "文書", "한글", "かな", "a9", "a10", "a/", "a:", strings.Repeat("9", 219), "1" + strings.Repeat("0", 219)}
	prefix := []string{"Report", "照片", "テスト", "파일", "IMG", "🌏", "Résumé", "Ångström"}
	for _, k := range random.Perm(n) {
		name := fmt.Sprintf("%s%02d-X%d.txt", prefix[k%len(prefix)], k%91, k)
		switch kind {
		case "mixed":
			if k < len(special) {
				name = special[k]
			}
		case "numbers":
			name = fmt.Sprintf("%06d-%030d-%03d-%d", k%9, k%999, k%17, k)
		case "long":
			name = strings.Repeat("文", 70) + fmt.Sprintf("%010d", k)
		case "items":
			name = fmt.Sprintf("item%06d", k)
		}
		info := &sortFixtureInfo{raw: name}
		if kind != "items" && k >= len(special) {
			info.dir = k%7 == 0
			info.size = int64((k * 43) % 137)
			info.modified = int64((k*71)%503) - 10
		}
		data.append(directoryRow{info, norm.NFC.String(name)})
	}
	return &data
}

func sortFixtureIndex(data *directoryData) *folderIndex {
	idx := &folderIndex{data: data, orders: make(map[listOrder][]int32), folded: make([]string, data.count)}
	for i := range data.count {
		idx.folded[i] = naturalKey(strings.ToLower(data.row(i).name))
	}
	return idx
}

func originalIndex(data *directoryData) *folderIndex {
	idx := &folderIndex{data: data, orders: make(map[listOrder][]int32), folded: make([]string, data.count)}
	for i := range data.count {
		idx.folded[i] = strings.ToLower(data.row(i).name)
	}
	return idx
}

var folderOrders = []listOrder{0, 1, 2, 4, 5, 6, 8, 9, 10, 12, 13, 14}

func TestFolderNaturalKeys(t *testing.T) {
	var names []string
	for i := 1; i <= 220; i++ {
		names = append(names, strings.Repeat("0", i), strings.Repeat("9", i), strings.Repeat("0", i-1)+"9")
	}
	keys := make([]string, len(names))
	for i, name := range names {
		keys[i] = naturalKey(name)
	}
	for i, a := range names {
		for j, b := range names {
			if strings.Compare(keys[i], keys[j]) != referenceNatural(a, b) {
				t.Fatalf("incorrect digit order: %q, %q", a, b)
			}
		}
	}
}

func TestFolderSortOrders(t *testing.T) {
	for _, kind := range []string{"mixed", "numbers", "long", "items"} {
		for _, n := range []int{128, 1000, 5000, 10000, 100000} {
			if n == 100000 && (kind != "mixed" || testing.Short()) {
				continue
			}
			t.Run(fmt.Sprintf("%s/%d", kind, n), func(t *testing.T) {
				idx := sortFixtureIndex(sortFixture(n, kind))
				original := originalIndex(idx.data)
				for _, o := range folderOrders {
					want := originalOrder(original, o)
					checkFolderOrder(t, idx, o, want)
					if n <= directoryLimit && kind == "mixed" {
						for range 2 {
							var ordered directoryData
							for _, i := range want {
								ordered.append(idx.data.row(int(i)))
							}
							input := sortFixtureIndex(&ordered)
							checkFolderOrder(t, input, o, originalOrder(originalIndex(&ordered), o))
							slices.Reverse(want)
						}
					}
				}
			})
		}
	}
}

func checkFolderOrder(t *testing.T, idx *folderIndex, o listOrder, want []int32) {
	t.Helper()
	for _, reused := range []bool{false, true} {
		var scan scanRequest
		got := idx.sorted(o, &scan)
		if scan.reused != reused || scan.sorted == reused || !slices.Equal(got, want) {
			t.Fatalf("order=%d reused=%v: incorrect result or cache state", o, reused)
		}
	}
}

func TestFolderSortPeerIsolation(t *testing.T) {
	dir := t.TempDir()
	scanFiles(t, dir, 2)
	a := scanServer(t, dir)
	b := grantScan(t, a.e, dir)
	token := scanToken(t, a.call(t, a.request(sortedList, 0, "", 0)))
	if got := b.call(t, b.request(sortedList, 0, token, 1)); !slices.Equal(got, []byte{sortedList, sortExpired}) {
		t.Fatal("accepted another peer's token")
	}
	if scanToken(t, a.call(t, a.request(sortedList, 0, token, 1))) != token {
		t.Fatal("original token no longer usable")
	}
}

func TestFolderSortConcurrentEviction(t *testing.T) {
	d := &desktop{}
	defer d.browser.shutdown()
	idx := sortFixtureIndex(sortFixture(1000, "mixed"))
	idx.token, idx.bytes = "first", 6<<20
	d.retainIndex(idx)
	want := make(map[listOrder][]int32)
	original := originalIndex(idx.data)
	for _, o := range folderOrders {
		want[o] = originalOrder(original, o)
	}
	var wg sync.WaitGroup
	idx.mu.Lock()
	for range 2 {
		for _, o := range folderOrders {
			wg.Go(func() {
				if !slices.Equal(idx.sorted(o, new(scanRequest)), want[o]) {
					t.Errorf("order %d changed during eviction", o)
				}
			})
		}
	}
	for i := range 10 {
		d.retainIndex(&folderIndex{token: fmt.Sprint(i), bytes: 6 << 20, data: &directoryData{}})
	}
	idx.mu.Unlock()
	wg.Wait()
	if d.browser.indices[idx.token] != nil || d.browser.snapshots.Evicted != 1 || idx.data.refs != 0 {
		t.Fatal("expected oldest index to be evicted and unpinned")
	}
}

func TestFolderIndexRecencyWithinOneTick(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := &desktop{}
		defer d.browser.shutdown()
		retain := func(i int) {
			d.retainIndex(&folderIndex{token: fmt.Sprint(i), data: &directoryData{}})
		}
		for i := range 32 {
			retain(i)
		}
		d.retainIndex(d.browser.indices["0"])
		for i := 1; i <= 31; i++ {
			retain(31 + i)
			if d.browser.indices[fmt.Sprint(i)] != nil || d.browser.indices["0"] == nil {
				t.Fatalf("expected index %d to be evicted and refreshed index 0 to remain", i)
			}
		}
	})
}

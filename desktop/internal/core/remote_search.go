package core

import (
	"cmp"
	"context"
	"errors"
	"math/bits"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"flitkin/internal/api"
	"github.com/junegunn/fzf/src/algo"
	"github.com/junegunn/fzf/src/util"
	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
)

// algo.Init changes process-wide scoring tables.
var initFuzzy = sync.OnceFunc(func() { algo.Init("default") })

const searchTTL = api.SearchIndexLifetime

type searchParent struct {
	grant, parent string
}

type searchRow struct {
	*searchParent
	raw            string
	size, modified int64
	name           string
	chars          util.Chars
}

type searchChunk struct {
	masks [chunkSize]uint64
	rows  [chunkSize]searchRow
}

type searchIndex struct {
	pin, route, scope, grant string
	roots                    []api.FolderItem
	chunks                   []*searchChunk
	count                    int
	lastParent               *searchParent
	bytes                    int
	until                    time.Time
}

const chunkSize = 1024

func (i *searchIndex) add(m api.RemoteMatch, fold cases.Caser) error {
	at := strings.LastIndexByte(m.Path, '/') + 1
	return i.addName(m.GrantID, m.Path[:at], m.Path[at:], m.Size, m.Modified, fold)
}

func (i *searchIndex) addName(grant, parent, raw string, size, modified int64, fold cases.Caser) error {
	if len(parent)+len(raw) > 4096 {
		return errSearchLimit
	}
	if i.lastParent == nil || parent != i.lastParent.parent {
		i.lastParent = &searchParent{grant, strings.Clone(parent)}
		i.bytes += len(parent)
	} else if grant != i.lastParent.grant {
		i.lastParent = &searchParent{grant, i.lastParent.parent}
	}
	raw = strings.Clone(raw)
	name, chars := searchName(raw, fold)
	i.bytes += 208 + len(raw) + len(name) + 4*chars.Length()
	if i.bytes > searchBudget {
		return errSearchLimit
	}
	if i.count%chunkSize == 0 {
		i.chunks = append(i.chunks, new(searchChunk))
	}
	chunk, offset := i.chunks[i.count/chunkSize], i.count%chunkSize
	chunk.rows[offset] = searchRow{i.lastParent, raw, size, modified, name, chars}
	// Collisions only admit extra candidates. A missing bit rules out a subsequence.
	var mask uint64
	for _, c := range name {
		mask |= 1 << (c & 63)
	}
	chunk.masks[offset] = mask
	i.count++
	return nil
}

func searchName(raw string, fold cases.Caser) (string, util.Chars) {
	for i := 0; i < len(raw); i++ {
		if raw[i] >= utf8.RuneSelf {
			name := fold.String(norm.NFC.String(raw))
			return name, util.ToChars([]byte(name))
		}
	}
	b := []byte(raw)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + ('a' - 'A')
		}
	}
	chars := util.ToChars(b)
	return chars.ToString(), chars
}

func (i *searchIndex) row(n int) *searchRow { return &i.chunks[n/chunkSize].rows[n%chunkSize] }

func (x *searchRow) match() api.RemoteMatch {
	return api.RemoteMatch{GrantID: x.grant, Path: x.parent + x.raw, Size: x.size, Modified: x.modified}
}

type hit struct {
	row   *searchRow
	score int
}

func compareHit(a, b hit) int {
	if d := cmp.Compare(b.score, a.score); d != 0 {
		return d
	}
	x, y := a.row, b.row
	if d := cmp.Compare(x.chars.Length(), y.chars.Length()); d != 0 {
		return d
	}
	if x.parent == y.parent {
		return strings.Compare(x.raw, y.raw)
	}
	// Each non-empty parent ends in '/', which a basename cannot contain.
	if rest, ok := strings.CutPrefix(y.parent, x.parent); ok {
		return strings.Compare(x.raw, rest)
	}
	if rest, ok := strings.CutPrefix(x.parent, y.parent); ok {
		return strings.Compare(rest, y.raw)
	}
	return strings.Compare(x.parent, y.parent)
}

type ranking struct {
	pattern        []rune
	slab           *util.Slab
	hits           []hit
	misses         []uint64
	live           bool
	total, scanned int
}

func newRanking(needle string) *ranking {
	initFuzzy()
	return &ranking{pattern: []rune(needle)}
}

// A live ranking belongs to one append-only index. Extending a query cannot revive a miss.
func (r *ranking) reset(needle string) {
	next := []rune(needle)
	if len(r.pattern) == 0 || len(next) <= len(r.pattern) || !slices.Equal(r.pattern, next[:len(r.pattern)]) {
		clear(r.misses)
	}
	r.pattern = next
	r.live = true
	r.hits = r.hits[:0]
	r.total, r.scanned = 0, 0
}

func (r *ranking) advance(i *searchIndex, end int) int {
	if len(r.pattern) == 0 {
		r.scanned = end
		return 0
	}
	if extra := (end+63)/64 - len(r.misses); r.live && extra > 0 {
		r.misses = append(r.misses, make([]uint64, extra)...)
	}
	var required uint64
	for _, c := range r.pattern {
		required |= 1 << (c & 63)
	}
	scored := 0
	for r.scanned < end {
		n := r.scanned
		if r.live {
			word := r.misses[n/64] >> (n % 64)
			if word&1 != 0 {
				r.scanned = min(n+bits.TrailingZeros64(^word), end)
				continue
			}
		}
		r.scanned++
		scored++
		chunk, offset := i.chunks[n/chunkSize], n%chunkSize
		row := &chunk.rows[offset]
		result := algo.Result{Start: -1}
		if chunk.masks[offset]&required == required {
			if r.slab == nil {
				r.slab = util.MakeSlab(16<<10, 1024)
				r.hits = make([]hit, 0, maxMatches)
			}
			result, _ = algo.FuzzyMatchV2(true, false, true, &row.chars, r.pattern, false, r.slab)
		}
		if result.Start < 0 {
			if r.live {
				r.misses[n/64] |= uint64(1) << (n % 64)
			}
			continue
		}
		r.total++
		h := hit{row, result.Score}
		a := r.hits
		if len(a) < maxMatches {
			a = append(a, h)
			for j := len(a) - 1; j > 0; {
				parent := (j - 1) / 2
				if compareHit(a[j], a[parent]) <= 0 {
					break
				}
				a[j], a[parent] = a[parent], a[j]
				j = parent
			}
			r.hits = a
		} else if compareHit(h, a[0]) < 0 {
			a[0] = h
			for j := 0; 2*j+1 < len(a); {
				child := 2*j + 1
				if child+1 < len(a) && compareHit(a[child+1], a[child]) > 0 {
					child++
				}
				if compareHit(a[child], a[j]) <= 0 {
					break
				}
				a[j], a[child] = a[child], a[j]
				j = child
			}
		}
	}
	return scored
}

func highlight(raw string, positions []int) [][2]int {
	slices.Sort(positions)
	var spans [][2]int
	fold := cases.Fold()
	var it norm.Iter
	it.InitString(norm.NFC, raw)
	n := 0
	for !it.Done() && len(positions) > 0 {
		start := it.Pos()
		segment := it.Next()
		n += utf8.RuneCount(fold.Bytes(segment))
		if positions[0] < n {
			end := it.Pos()
			if len(spans) > 0 && spans[len(spans)-1][1] == start {
				spans[len(spans)-1][1] = end
			} else {
				spans = append(spans, [2]int{start, end})
			}
			for len(positions) > 0 && positions[0] < n {
				positions = positions[1:]
			}
		}
	}
	return spans
}

func (r *ranking) page(p *api.FolderPage, withPos bool) [][][2]int {
	ordered := slices.Clone(r.hits)
	slices.SortFunc(ordered, compareHit)
	p.More = r.total > maxMatches
	p.Matches = make([]api.RemoteMatch, 0, len(ordered))
	var spans [][][2]int
	for _, h := range ordered {
		p.Matches = append(p.Matches, h.row.match())
		if withPos {
			_, pos := algo.FuzzyMatchV2(true, false, true, &h.row.chars, r.pattern, true, r.slab)
			spans = append(spans, highlight(h.row.raw, *pos))
		}
	}
	return spans
}

func (i *searchIndex) match(needle string, fuzzy bool, p *api.FolderPage) {
	if fuzzy {
		r := newRanking(needle)
		r.advance(i, i.count)
		r.page(p, false)
		return
	}
	for n := range i.count {
		row := i.row(n)
		if strings.Contains(row.name, needle) {
			if len(p.Matches) == maxMatches {
				p.More = true
				break
			}
			p.Matches = append(p.Matches, row.match())
		}
	}
}

var errEnoughMatches = errors.New("search truncated")

func (r *remoteResolver) search(scope, grant string, trail []api.FolderItem, needle string, fuzzy bool) (resolved, error) {
	roots, err := r.list("")
	if err != nil {
		return resolved{}, err
	}
	key := searchIndex{pin: r.pin, route: r.route, scope: scope, grant: grant, roots: roots.Items}
	if r.live != nil {
		if r.live.previous != nil && !key.sameScope(r.live.previous) {
			return resolved{}, errAccess
		}
		r.ctx = r.live.ctx
	}
	if r.ctx == nil {
		r.ctx = context.Background()
	}
	if r.cache == nil {
		r.cache = &searchCache{}
		defer r.cache.close()
	}
	ctx := r.ctx
	needle = cases.Fold().String(norm.NFC.String(needle))
	literal := ""
	if r.live == nil && !fuzzy && r.stream == nil && r.bulk == nil {
		literal = needle
	}
	l, err := r.cache.acquire(r, key, trail, literal)
	if err != nil {
		return resolved{}, err
	}
	if r.live != nil {
		err := r.session(&key, l)
		r.cache.release(l)
		if err == errRefreshSearch && r.live.onDemand && l.expired {
			if wait := r.live.awaitQuery(r, &key); wait != nil {
				return resolved{}, wait
			}
		}
		return resolved{}, err
	}
	defer r.cache.release(l)
	select {
	case <-ctx.Done():
		return resolved{}, ctx.Err()
	case <-l.finished:
	}
	select {
	case <-l.stale:
		return resolved{}, errAccess
	default:
	}
	if l.err != nil && l.err != errEnoughMatches {
		return resolved{}, l.err
	}
	out := resolved{page: api.FolderPage{Trail: trail, Route: key.route}}
	l.view.match(needle, fuzzy, &out.page)
	return out, nil
}

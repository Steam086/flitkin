package files

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
)

// LocalFolder is a bookmark, not a grant. A path alone cannot restore it.
type LocalFolder struct{ Path, ID string }

type LocalItem struct {
	Root      LocalFolder
	Relative  string
	Directory bool
}

func SelectLocalFolder(path, private string) (LocalFolder, error) {
	var folder LocalFolder
	if !filepath.IsAbs(path) || !utf8.ValidString(path) {
		return folder, os.ErrInvalid
	}
	info, err := Snapshot(path)
	if err != nil || !info.IsDir() || reparsePoint(info) {
		return folder, os.ErrInvalid
	}
	path, err = filepath.EvalSymlinks(path)
	if err != nil || filepath.Dir(path) == path || Overlaps(path, private) {
		return folder, os.ErrPermission
	}
	f, err := os.Open(path)
	if err != nil {
		return folder, err
	}
	defer f.Close()
	actual, err := SourceInfo(f)
	if err != nil || !SameIdentity(info, actual) {
		return folder, os.ErrInvalid
	}
	id, err := DirectoryID(f)
	if err != nil {
		return folder, err
	}
	return LocalFolder{Path: path, ID: id}, nil
}

func (f LocalFolder) open(private string) (*os.Root, error) {
	if !filepath.IsAbs(f.Path) || filepath.Dir(f.Path) == f.Path || f.ID == "" || Overlaps(f.Path, private) {
		return nil, os.ErrPermission
	}
	info, err := Snapshot(f.Path)
	if err != nil || !info.IsDir() || reparsePoint(info) {
		return nil, os.ErrInvalid
	}
	root, err := os.OpenRoot(f.Path)
	if err != nil {
		return nil, err
	}
	dir, err := root.Open(".")
	if err == nil {
		defer dir.Close()
		id, e := DirectoryID(dir)
		if e == nil && id == f.ID {
			return root, nil
		}
	}
	root.Close()
	return nil, os.ErrInvalid
}

func visibleLocal(info os.FileInfo) bool {
	return (info.IsDir() || info.Mode().IsRegular()) && !reparsePoint(info) && !platformHidden(info) && utf8.ValidString(info.Name()) && !strings.HasPrefix(info.Name(), ".")
}

func checkLocal(root *os.Root, rel string, directory bool) error {
	if rel == "." {
		if !directory {
			return os.ErrInvalid
		}
		return nil
	}
	if !filepath.IsLocal(rel) || filepath.Clean(rel) != rel {
		return os.ErrInvalid
	}
	for name := rel; name != "."; name = filepath.Dir(name) {
		info, err := root.Lstat(name)
		if err != nil || !visibleLocal(info) || info.IsDir() != directory {
			return os.ErrInvalid
		}
		directory = true
	}
	return nil
}

func (f LocalFolder) Resolve(private, rel string, directory bool) (string, error) {
	root, err := f.open(private)
	if err != nil {
		return "", err
	}
	defer root.Close()
	if err := checkLocal(root, rel, directory); err != nil {
		return "", err
	}
	return filepath.Join(f.Path, rel), nil
}

const (
	localNameBudget = 48 << 20
	localDepthLimit = 128
)

type localName struct {
	name, folded string
	directory    bool
}

type localListing struct {
	id      string
	changed time.Time
	names   []localName
	bytes   int
}

// The immutable cache only contains names. Always re-open through the selected root.
func readLocal(ctx context.Context, root *os.Root, rel string, old localListing, budget int) (localListing, error) {
	var page localListing
	dir, err := root.Open(rel)
	if err != nil {
		return page, err
	}
	defer dir.Close()
	info, err := dir.Stat()
	if err != nil || !info.IsDir() {
		return page, os.ErrInvalid
	}
	page.id, err = DirectoryID(dir)
	if err != nil {
		return page, err
	}
	page.changed = info.ModTime()
	if old.id == page.id && !page.changed.IsZero() && old.changed.Equal(page.changed) && old.bytes <= budget {
		return old, nil
	}
	page.bytes = 128 + len(rel)
	fold := cases.Fold()
	for {
		if err := ctx.Err(); err != nil {
			return page, err
		}
		batch, err := dir.ReadDir(256)
		if err != nil && err != io.EOF {
			return page, err
		}
		for _, entry := range batch {
			if entry.Type()&os.ModeSymlink != 0 || strings.HasPrefix(entry.Name(), ".") {
				continue
			}
			child, e := entry.Info()
			if e != nil || !visibleLocal(child) {
				continue
			}
			name := child.Name()
			folded := fold.String(norm.NFC.String(name))
			page.bytes += 64 + len(name) + len(folded)
			if page.bytes > budget {
				return page, io.ErrShortBuffer
			}
			page.names = append(page.names, localName{name, folded, child.IsDir()})
		}
		if err == io.EOF {
			break
		}
	}
	slices.SortFunc(page.names, func(a, b localName) int {
		if a.directory != b.directory {
			if a.directory {
				return -1
			}
			return 1
		}
		if v := strings.Compare(a.folded, b.folded); v != 0 {
			return v
		}
		return strings.Compare(a.name, b.name)
	})
	return page, nil
}

func (f LocalFolder) List(ctx context.Context, private, rel string) ([]LocalItem, error) {
	root, err := f.open(private)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	if err := checkLocal(root, rel, true); err != nil {
		return nil, err
	}
	page, err := readLocal(ctx, root, rel, localListing{}, localNameBudget)
	if err != nil {
		return nil, err
	}
	items := make([]LocalItem, 0, len(page.names))
	for _, name := range page.names {
		items = append(items, LocalItem{f, filepath.Join(rel, name.name), name.directory})
	}
	return items, nil
}

type LocalIndex struct {
	Partial bool
	pages   map[LocalItem]localListing
	order   []LocalItem
}

func IndexLocal(ctx context.Context, private string, folders []LocalFolder, prior *LocalIndex) (*LocalIndex, error) {
	return indexLocal(ctx, private, folders, ".", prior)
}

func (item LocalItem) Index(ctx context.Context, private string, prior *LocalIndex) (*LocalIndex, error) {
	return indexLocal(ctx, private, []LocalFolder{item.Root}, item.Relative, prior)
}

func indexLocal(ctx context.Context, private string, folders []LocalFolder, start string, prior *LocalIndex) (*LocalIndex, error) {
	next := &LocalIndex{pages: make(map[LocalItem]localListing)}
	budget := localNameBudget
	for _, f := range folders {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		root, err := f.open(private)
		if err != nil {
			next.Partial = true
			continue
		}
		var visit func(string, int)
		visit = func(rel string, depth int) {
			if ctx.Err() != nil || budget <= 0 {
				return
			}
			if depth > localDepthLimit {
				next.Partial = true
				return
			}
			key := LocalItem{f, rel, true}
			var old localListing
			if prior != nil {
				old = prior.pages[key]
			}
			page, err := readLocal(ctx, root, rel, old, budget)
			if err != nil {
				next.Partial = true
				if err == io.ErrShortBuffer {
					budget = 0
				}
				return
			}
			budget -= page.bytes
			next.pages[key] = page
			next.order = append(next.order, key)
			for _, child := range page.names {
				if child.directory {
					name := filepath.Join(rel, child.name)
					if info, err := root.Lstat(name); err != nil || !info.IsDir() || !visibleLocal(info) {
						next.Partial = true
						continue
					}
					visit(name, depth+1)
				}
				if budget <= 0 || ctx.Err() != nil {
					break
				}
			}
		}
		if checkLocal(root, start, true) == nil {
			visit(start, 0)
		} else {
			next.Partial = true
		}
		root.Close()
		if budget <= 0 {
			next.Partial = true
			break
		}
	}
	return next, ctx.Err()
}

func (index *LocalIndex) Find(ctx context.Context, query string, limit int) ([]LocalItem, bool) {
	needle := cases.Fold().String(norm.NFC.String(strings.TrimSpace(query)))
	if needle == "" {
		return nil, false
	}
	var out []LocalItem
	for _, key := range index.order {
		for _, child := range index.pages[key].names {
			if ctx.Err() != nil {
				return nil, false
			}
			if strings.Contains(child.folded, needle) {
				if len(out) >= limit {
					return out, true
				}
				out = append(out, LocalItem{key.Root, filepath.Join(key.Relative, child.name), child.directory})
			}
		}
	}
	return out, false
}

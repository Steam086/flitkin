package files

import (
	"archive/zip"
	"compress/flate"
	"context"
	"fmt"
	"hash/crc32"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"

	"flitkin/internal/i18n"
)

const (
	ConfirmBytes = 512 << 20
	ConfirmFiles = 500
	MergeFiles   = 50
	maxZipBytes  = 64 << 30
)

type PackMode int

const (
	SmartZip PackMode = iota
	StoreZip
	SmallZip
)

type PackProgress struct {
	Current, Archive     string
	Done, Total, Skipped int
	Read, Size, Written  int64
	Elapsed              time.Duration
}

type zipSource struct {
	Path, Name string
	Info       os.FileInfo
}

type ArchiveSpec struct {
	root, Name     string
	entries        []zipSource
	Files          int
	Size, overhead int64
}

func (a *ArchiveSpec) add(e zipSource) {
	a.entries = append(a.entries, e)
	a.overhead += int64(192 + 2*len(e.Name))
	if !e.Info.IsDir() {
		a.Size += e.Info.Size()
		a.Files++
	}
}

func (a *ArchiveSpec) zip64() bool {
	return a.Size+a.overhead >= 1<<32 || len(a.entries) >= 65535
}

type PackPlan struct {
	Folders []ArchiveSpec
	Merged  *ArchiveSpec
	Loose   []PendingFile
	Skipped int
}

func (p *PackPlan) Totals(merge bool) (n int, size, estimate int64, large bool) {
	for i := range p.Folders {
		a := &p.Folders[i]
		n += a.Files
		size += a.Size
		estimate += a.Size + a.overhead
		large = large || a.zip64()
	}
	if merge && p.Merged != nil {
		a := p.Merged
		n += a.Files
		size += a.Size
		estimate += a.Size + a.overhead
		large = large || a.zip64()
	}
	return
}

func (p *PackPlan) Confirm() bool {
	n, size, _, large := p.Totals(false)
	return len(p.Loose) >= MergeFiles || n >= ConfirmFiles || size >= ConfirmBytes || large
}

func safePart(name string) bool {
	return name != "" && name != "." && name != ".." && utf8.ValidString(name) && !strings.ContainsAny(name, "/\\:\x00")
}

func uniqueName(name string, seen map[string]bool) string {
	ext := filepath.Ext(name)
	stem := strings.TrimSuffix(name, ext)
	for i := 2; seen[strings.ToLower(name)]; i++ {
		name = fmt.Sprintf("%s (%d)%s", stem, i, ext)
	}
	seen[strings.ToLower(name)] = true
	return name
}

func mergeSpec(files []PendingFile) ArchiveSpec {
	a := ArchiveSpec{Name: i18n.Text("archive.name")}
	seen := map[string]bool{}
	for _, f := range files {
		name := uniqueName(norm.NFC.String(filepath.Base(f.Path)), seen)
		a.add(zipSource{f.Path, name, f.Info})
	}
	return a
}

func ScanSelection(ctx context.Context, paths []string, share, hidden bool, report func(PackProgress)) (*PackPlan, error) {
	p := &PackPlan{}
	seen := map[string]bool{}
	var progress PackProgress
	for i, path := range paths {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		path, err := filepath.Abs(path)
		if err != nil {
			return nil, err
		}
		if seen[path] {
			continue
		}
		seen[path] = true
		info, err := Snapshot(path)
		if err != nil || reparsePoint(info) || (!info.Mode().IsRegular() && !info.IsDir()) {
			return nil, i18n.Error("archive.invalid", i+1)
		}
		name := filepath.Base(path)
		if !info.IsDir() {
			if share {
				err = ValidateName(name, 255)
			} else {
				_, err = Metadata(name, info.Size())
			}
			if err != nil {
				return nil, i18n.Error("archive.item", i+1, err)
			}
			p.Loose = append(p.Loose, PendingFile{Path: path, Info: info})
			continue
		}
		name = norm.NFC.String(name)
		if !safePart(name) || strings.HasPrefix(name, ".") || platformHidden(info) {
			return nil, i18n.Error("archive.hidden")
		}
		a := ArchiveSpec{root: path, Name: name + ".zip"}
		if err := ValidateName(a.Name, MaxNameBytes); err != nil {
			return nil, err
		}
		if err := a.scan(ctx, hidden, &progress, report); err != nil {
			return nil, err
		}
		p.Folders = append(p.Folders, a)
	}
	if len(p.Loose) >= MergeFiles {
		a := mergeSpec(p.Loose)
		p.Merged = &a
	}
	p.Skipped = progress.Skipped
	return p, nil
}

func (a *ArchiveSpec) scan(ctx context.Context, hidden bool, progress *PackProgress, report func(PackProgress)) error {
	root, err := os.OpenRoot(a.root)
	if err != nil {
		return err
	}
	defer root.Close()
	names := map[string]bool{}
	return fs.WalkDir(root.FS(), ".", func(rel string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		var info os.FileInfo
		if runtime.GOOS == "windows" {
			// Some directory enumerations omit the file ID.
			info, err = root.Lstat(filepath.FromSlash(rel))
		} else {
			info, err = d.Info()
		}
		if err != nil {
			return err
		}
		if rel != "." && ((!hidden && (strings.HasPrefix(d.Name(), ".") || platformHidden(info))) || reparsePoint(info) || (!info.IsDir() && !info.Mode().IsRegular())) {
			progress.Skipped++
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		name := strings.TrimSuffix(a.Name, ".zip")
		if rel != "." {
			if !safePart(d.Name()) {
				return i18n.Error("archive.unsafe", d.Name())
			}
			name += "/" + norm.NFC.String(rel)
		}
		key := strings.ToLower(name)
		if names[key] {
			return i18n.Error("archive.duplicate", name)
		}
		names[key] = true
		if info.IsDir() {
			name += "/"
		} else {
			progress.Done++
			progress.Read += info.Size()
		}
		a.add(zipSource{filepath.FromSlash(rel), name, info})
		progress.Current = name
		report(*progress)
		return nil
	})
}

func zipMethod(name string, mode PackMode) uint16 {
	if mode == StoreZip {
		return zip.Store
	}
	if mode == SmartZip {
		switch strings.ToLower(filepath.Ext(name)) {
		case ".jpg", ".jpeg", ".png", ".gif", ".webp", ".heic", ".avif", ".mp4", ".m4v", ".mov", ".mkv", ".webm", ".mp3", ".m4a", ".aac", ".flac", ".ogg", ".zip", ".gz", ".xz", ".bz2", ".zst", ".7z", ".rar", ".apk", ".jar", ".docx", ".pptx", ".xlsx":
			return zip.Store
		}
	}
	return zip.Deflate
}

type zipOutput struct {
	ctx      context.Context
	file     *os.File
	progress *PackProgress
}

func (w zipOutput) Write(data []byte) (int, error) {
	if err := w.ctx.Err(); err != nil {
		return 0, err
	}
	if w.progress.Written+int64(len(data)) > maxZipBytes {
		return 0, i18n.Error("archive.large")
	}
	n, err := w.file.Write(data)
	w.progress.Written += int64(n)
	return n, err
}

// One Build serializes its archives at the same compression level.
type packBuffers struct {
	data       []byte
	compressor *flate.Writer
}

func (a *ArchiveSpec) pack(ctx context.Context, session string, mode PackMode, buffers *packBuffers, report func(PackProgress)) (PendingFile, error) {
	var empty PendingFile
	if session == "" {
		return empty, i18n.Error("archive.tempFolder")
	}
	if err := ValidateName(a.Name, MaxNameBytes); err != nil {
		return empty, err
	}
	dir, err := os.MkdirTemp(session, "zip-")
	if err != nil {
		return empty, err
	}
	ok := false
	defer func() {
		if !ok {
			os.RemoveAll(dir)
		}
	}()
	var root *os.Root
	if a.root != "" {
		root, err = os.OpenRoot(a.root)
		if err != nil {
			return empty, err
		}
		defer root.Close()
	}
	path := filepath.Join(dir, a.Name)
	f, err := os.OpenFile(path+".part", os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return empty, err
	}
	defer f.Close()
	start := time.Now()
	p := PackProgress{Total: a.Files, Size: a.Size}
	z := zip.NewWriter(zipOutput{ctx, f, &p})
	level := flate.BestSpeed
	if mode == SmallZip {
		level = flate.BestCompression
	}
	z.RegisterCompressor(zip.Deflate, func(dst io.Writer) (io.WriteCloser, error) {
		if buffers.compressor != nil {
			buffers.compressor.Reset(dst)
			return buffers.compressor, nil
		}
		var e error
		buffers.compressor, e = flate.NewWriter(dst, level)
		return buffers.compressor, e
	})
	buf := buffers.data
	for _, e := range a.entries {
		if err := ctx.Err(); err != nil {
			return empty, err
		}
		p.Current = e.Name
		h := &zip.FileHeader{Name: e.Name, Modified: e.Info.ModTime(), Method: zipMethod(e.Name, mode)}
		if e.Info.IsDir() {
			h.Method = zip.Store
			h.SetMode(os.ModeDir | 0755)
		} else {
			h.SetMode(0644)
		}
		startRead := p.Read
		var processed int64
		progress := func(n int) {
			processed += int64(n)
			p.Read = startRead + processed
			if h.Method == zip.Store {
				p.Read = startRead + processed/2
			}
			p.Elapsed = time.Since(start)
			report(p)
		}
		if h.Method == zip.Store && !e.Info.IsDir() {
			err = e.store(ctx, root, z, h, buf, progress)
		} else {
			var dst io.Writer
			dst, err = z.CreateHeader(h)
			if err == nil && !e.Info.IsDir() {
				err = e.copy(ctx, root, dst, buf, progress)
			}
		}
		if err != nil {
			return empty, err
		}
		if e.Info.IsDir() {
			continue
		}
		p.Done++
		report(p)
	}
	if err = z.Close(); err != nil {
		return empty, err
	}
	if err = f.Close(); err != nil {
		return empty, err
	}
	if err = ctx.Err(); err != nil {
		return empty, err
	}
	if err = os.Rename(path+".part", path); err != nil {
		return empty, err
	}
	info, err := Snapshot(path)
	if err != nil {
		return empty, err
	}
	ok = true
	return PendingFile{Path: path, Info: info, Packed: &PackedZip{dir, a.root, a.Files, a.Size}}, nil
}

func (e zipSource) store(ctx context.Context, root *os.Root, z *zip.Writer, h *zip.FileHeader, buf []byte, progress func(int)) error {
	sum := crc32.NewIEEE()
	if err := e.copy(ctx, root, sum, buf, progress); err != nil {
		return err
	}
	h.SetModTime(e.Info.ModTime())
	h.Flags = 0x800
	h.ReaderVersion = 20
	h.CreatorVersion |= 20
	h.CRC32 = sum.Sum32()
	h.CompressedSize64 = uint64(e.Info.Size())
	h.UncompressedSize64 = h.CompressedSize64
	dst, err := z.CreateRaw(h)
	if err != nil {
		return err
	}
	sum.Reset()
	if err = e.copy(ctx, root, io.MultiWriter(dst, sum), buf, progress); err != nil {
		return err
	}
	if sum.Sum32() != h.CRC32 {
		return i18n.Error("archive.inconsistent", e.Name)
	}
	return nil
}

func (e zipSource) copy(ctx context.Context, root *os.Root, dst io.Writer, buf []byte, progress func(int)) error {
	changed := func() error { return i18n.Error("archive.changed", e.Name) }
	stat, open := Snapshot, os.Open
	if root != nil {
		stat, open = root.Lstat, root.Open
	}
	before, err := stat(e.Path)
	if err != nil || !SameSource(e.Info, before) {
		return changed()
	}
	f, err := open(e.Path)
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := SourceInfo(f)
	if err != nil || !SameSource(e.Info, info) {
		return changed()
	}
	for left := info.Size(); left > 0; {
		if err := ctx.Err(); err != nil {
			return err
		}
		n, err := io.ReadFull(f, buf[:min(left, int64(len(buf)))])
		if err != nil {
			return err
		}
		if _, err = dst.Write(buf[:n]); err != nil {
			return err
		}
		left -= int64(n)
		progress(n)
	}
	after, err := SourceInfo(f)
	if err != nil || !SameSource(e.Info, after) {
		return changed()
	}
	// An open descriptor can outlive a replacement or unlink at the selected path.
	now, err := stat(e.Path)
	if err != nil || !SameSource(e.Info, now) {
		return changed()
	}
	return nil
}

func SameSource(a, b os.FileInfo) bool {
	return b.Mode().IsRegular() && SameIdentity(a, b) && a.Size() == b.Size() && a.ModTime().Equal(b.ModTime())
}

func (p *PackPlan) Build(ctx context.Context, session string, mode PackMode, merge bool, report func(PackProgress)) ([]PendingFile, error) {
	specs := append([]ArchiveSpec(nil), p.Folders...)
	// Concurrent builds must not append archives into the shared selection.
	files := slices.Clip(p.Loose)
	if merge && p.Merged != nil {
		specs = append(specs, *p.Merged)
		files = nil
	}
	if len(specs) == 0 {
		return files, nil
	}
	if session == "" {
		return nil, i18n.Error("archive.tempAccess")
	}
	free, err := DiskAvailable(session)
	if err != nil {
		return nil, i18n.Error("archive.spaceCheck", err)
	}
	_, _, estimate, _ := p.Totals(merge)
	if uint64(estimate)+(16<<20) > free {
		return nil, i18n.Error("archive.space", FileSize(estimate+(16<<20)), FileSize(int64(free)))
	}
	names := map[string]bool{}
	for _, f := range files {
		names[strings.ToLower(filepath.Base(f.Path))] = true
	}
	buffers := packBuffers{data: make([]byte, 256<<10)}
	for i, a := range specs {
		a.Name = uniqueName(a.Name, names)
		title := fmt.Sprintf("%d / %d  ·  %s", i+1, len(specs), a.Name)
		progress := func(v PackProgress) {
			v.Archive = title
			report(v)
		}
		progress(PackProgress{Total: a.Files, Size: a.Size})
		f, err := a.pack(ctx, session, mode, &buffers, progress)
		if err != nil {
			ReleaseZips(files)
			return nil, i18n.Error("archive.failed", a.Name, err)
		}
		files = append(files, f)
	}
	return files, nil
}

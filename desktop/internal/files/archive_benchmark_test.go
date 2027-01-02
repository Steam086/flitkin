//go:build linux || darwin

package files

import (
	"archive/zip"
	"bufio"
	"compress/flate"
	"context"
	"errors"
	"fmt"
	"hash/crc32"
	"image"
	"image/jpeg"
	"image/png"
	"io"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"syscall"
	"testing"
	"time"
)

func archiveCPU(b *testing.B) time.Duration {
	var usage syscall.Rusage
	if err := syscall.Getrusage(syscall.RUSAGE_SELF, &usage); err != nil {
		b.Fatal(err)
	}
	return time.Duration(usage.Utime.Nano() + usage.Stime.Nano())
}

func archiveFixture(b *testing.B, kind string) []string {
	base := b.TempDir()
	free, err := DiskAvailable(base)
	if err != nil || free < 256<<20 {
		b.Skipf("need 256 MiB free: %d, %v", free, err)
	}
	check := func(err error) {
		if err != nil {
			b.Fatal(err)
		}
	}
	rng := rand.New(rand.NewSource(42))
	var dirs []string
	mkdir := func() string {
		dir := filepath.Join(base, fmt.Sprintf("sample-%03d", len(dirs)))
		check(os.Mkdir(dir, 0700))
		dirs = append(dirs, dir)
		return dir
	}
	dir := mkdir()
	create := func(name string) *os.File {
		f, err := os.Create(filepath.Join(dir, name))
		check(err)
		return f
	}
	if kind == "small" || kind == "empty" || kind == "mixed" || kind == "folders" {
		n := 10000
		if kind == "mixed" {
			n = 1000
		} else if kind == "folders" {
			n = 100
		}
		for i := range n {
			if kind == "folders" && i != 0 {
				dir = mkdir()
			}
			f := create(fmt.Sprintf("entry-%05d.txt", i))
			if kind != "empty" {
				_, err := fmt.Fprintf(f, "item %06d: %0256d\n", i, rng.Uint64())
				check(err)
			}
			check(f.Close())
		}
	}
	for _, item := range []struct{ kind, format string }{
		{"txt", "event %d: received sample from device %d at checkpoint %d\n"},
		{"json", "{\"id\":%d,\"device\":%d,\"state\":\"complete\",\"value\":%d}\n"},
		{"go", "func item%d(value int) int { return value * %d + %d }\n"},
	} {
		if kind != item.kind && kind != "mixed" {
			continue
		}
		f := create("data." + item.kind)
		w := bufio.NewWriter(f)
		for size, i := 0, 0; size < 8<<20; i++ {
			n, err := fmt.Fprintf(w, item.format, i, rng.Intn(50), rng.Intn(100000))
			check(err)
			size += n
		}
		check(w.Flush())
		check(f.Close())
	}
	if kind == "random" || kind == "mixed" {
		f := create("noise.bin")
		_, err := io.CopyN(f, rng, 16<<20)
		check(err)
		check(f.Close())
	}
	if kind == "media" || kind == "mixed" {
		img := image.NewRGBA(image.Rect(0, 0, 1536, 1024))
		_, err := rng.Read(img.Pix)
		check(err)
		f := create("photo.jpg")
		check(jpeg.Encode(f, img, nil))
		check(f.Close())
		f = create("image.png")
		check(png.Encode(f, img))
		check(f.Close())
		f = create("nested.zip")
		z := zip.NewWriter(f)
		w, err := z.Create("noise")
		check(err)
		_, err = io.CopyN(w, rng, 4<<20)
		check(err)
		check(z.Close())
		check(f.Close())
		if ffmpeg, err := exec.LookPath("ffmpeg"); err == nil {
			cmd := exec.CommandContext(b.Context(), ffmpeg, "-nostdin", "-loglevel", "error", "-f", "lavfi", "-i", "testsrc2=size=640x360:duration=4", "-threads", "1", "-c:v", "mpeg4", "-q:v", "3", filepath.Join(dir, "movie.mp4"))
			if log, err := cmd.CombinedOutput(); err != nil {
				b.Fatalf("ffmpeg: %v: %s", err, log)
			}
		} else {
			b.Log("ffmpeg unavailable: no MP4")
		}
	}
	return dirs
}

func BenchmarkArchiveBuild(b *testing.B) {
	for _, tc := range []struct {
		name, fixture string
		mode          PackMode
		jobs          int
	}{
		{"SmallFiles", "small", SmartZip, 1}, {"Folders", "folders", SmartZip, 1},
		{"Text", "txt", SmartZip, 1}, {"JSON", "json", SmartZip, 1}, {"Source", "go", SmartZip, 1},
		{"Random", "random", SmartZip, 1}, {"Media", "media", SmartZip, 1},
		{"Mixed", "mixed", SmartZip, 1}, {"Store", "random", StoreZip, 1}, {"StoreJSON", "json", StoreZip, 1},
		{"SmallZip", "json", SmallZip, 1}, {"Concurrent", "json", SmartZip, 4},
	} {
		b.Run(tc.name, func(b *testing.B) {
			paths := archiveFixture(b, tc.fixture)
			p, err := ScanSelection(b.Context(), paths, false, false, ignoreProgress)
			if err != nil {
				b.Fatal(err)
			}
			_, size, _, _ := p.Totals(false)
			b.SetBytes(size * int64(tc.jobs))
			b.ReportAllocs()
			session := b.TempDir()
			outputs := make([][]PendingFile, tc.jobs)
			build := func(i int) {
				var err error
				outputs[i], err = p.Build(b.Context(), session, tc.mode, false, ignoreProgress)
				if err != nil {
					b.Error(err)
				}
			}
			var written int64
			start := archiveCPU(b)
			for b.Loop() {
				if tc.jobs == 1 {
					build(0)
				} else {
					var wg sync.WaitGroup
					for i := range tc.jobs {
						wg.Go(func() { build(i) })
					}
					wg.Wait()
				}
				for _, out := range outputs {
					for _, f := range out {
						written += f.Info.Size()
					}
					ReleaseZips(out)
				}
			}
			b.ReportMetric((archiveCPU(b)-start).Seconds()*1000/float64(b.N), "cpu-ms/op")
			b.ReportMetric(100*float64(written)/float64(size)/float64(tc.jobs)/float64(b.N), "zip-%")
		})
	}
}

func BenchmarkArchiveStages(b *testing.B) {
	check := func(b *testing.B, err error) {
		if err != nil {
			b.Fatal(err)
		}
	}
	paths := archiveFixture(b, "empty")
	b.Run("Scan", func(b *testing.B) {
		for b.Loop() {
			_, err := ScanSelection(b.Context(), paths, false, false, ignoreProgress)
			check(b, err)
		}
	})
	p, err := ScanSelection(b.Context(), paths, false, false, ignoreProgress)
	check(b, err)
	entries := p.Folders[0].entries[1:]
	root, err := os.OpenRoot(paths[0])
	check(b, err)
	defer root.Close()
	buf := make([]byte, 256<<10)
	b.Run("VerifyEmpty", func(b *testing.B) {
		for b.Loop() {
			for _, e := range entries {
				check(b, e.copy(b.Context(), root, io.Discard, buf, func(int) {}))
			}
		}
	})
	b.Run("Headers", func(b *testing.B) {
		for b.Loop() {
			z := zip.NewWriter(io.Discard)
			for _, e := range entries {
				h := &zip.FileHeader{Name: e.Name, Flags: 0x800, ReaderVersion: 20}
				h.SetModTime(e.Info.ModTime())
				h.SetMode(0644)
				_, err := z.CreateRaw(h)
				check(b, err)
			}
			check(b, z.Close())
		}
	})
	b.Run("Progress", func(b *testing.B) {
		var last time.Time
		var current PackProgress
		report := func(p PackProgress) {
			if time.Since(last) >= 100*time.Millisecond {
				last, current = time.Now(), p
			}
		}
		start := time.Now()
		for b.Loop() {
			for i, e := range entries {
				report(PackProgress{Current: e.Name, Done: i, Elapsed: time.Since(start)})
			}
		}
		if current.Current == "" {
			b.Fatal("missing progress")
		}
	})
	paths = archiveFixture(b, "json")
	path := filepath.Join(paths[0], "data.json")
	data, err := os.ReadFile(path)
	check(b, err)
	for _, stage := range []string{"Read", "Write", "CRC32", "Deflate1", "Deflate9"} {
		b.Run(stage, func(b *testing.B) {
			b.SetBytes(int64(len(data)))
			var f *os.File
			var w *flate.Writer
			switch stage {
			case "Read":
				f, err = os.Open(path)
			case "Write":
				f, err = os.CreateTemp(b.TempDir(), "output")
			case "Deflate1":
				w, err = flate.NewWriter(io.Discard, flate.BestSpeed)
			case "Deflate9":
				w, err = flate.NewWriter(io.Discard, flate.BestCompression)
			}
			check(b, err)
			if f != nil {
				defer f.Close()
			}
			for b.Loop() {
				switch stage {
				case "CRC32":
					crc32.ChecksumIEEE(data)
				case "Deflate1", "Deflate9":
					w.Reset(io.Discard)
					_, err := w.Write(data)
					check(b, err)
					check(b, w.Close())
				default:
					for off := 0; off < len(data); off += len(buf) {
						n := min(len(buf), len(data)-off)
						if stage == "Read" {
							_, err = f.ReadAt(buf[:n], int64(off))
						} else {
							_, err = f.WriteAt(data[off:off+n], int64(off))
						}
						check(b, err)
					}
				}
			}
		})
	}
	p, err = ScanSelection(b.Context(), paths, false, false, ignoreProgress)
	check(b, err)
	b.Run("StoreFirstPass", func(b *testing.B) {
		root, err := os.OpenRoot(paths[0])
		check(b, err)
		defer root.Close()
		e := p.Folders[0].entries[1]
		b.SetBytes(e.Info.Size())
		for b.Loop() {
			check(b, e.copy(b.Context(), root, crc32.NewIEEE(), buf, func(int) {}))
		}
	})
	for _, stage := range []string{"Cancel", "CancelAsync"} {
		b.Run(stage, func(b *testing.B) {
			session := b.TempDir()
			var latency time.Duration
			for b.Loop() {
				ctx, cancel := context.WithCancel(b.Context())
				started := make(chan time.Time, 1)
				stop := func() {
					started <- time.Now()
					cancel()
				}
				armed := false
				_, err := p.Build(ctx, session, SmartZip, false, func(v PackProgress) {
					if v.Read < 1<<20 || armed {
						return
					}
					armed = true
					if stage == "CancelAsync" {
						time.AfterFunc(100*time.Microsecond, stop)
					} else {
						stop()
					}
				})
				end := time.Now()
				cancel()
				if !errors.Is(err, context.Canceled) {
					b.Fatal(err)
				}
				select {
				case start := <-started:
					latency += end.Sub(start)
				default:
					b.Fatal("unexpected cancellation")
				}
				files, err := os.ReadDir(session)
				if err != nil || len(files) != 0 {
					b.Fatal("rollback failed", err)
				}
			}
			b.ReportMetric(float64(latency.Microseconds())/float64(b.N), "cancel-us/op")
		})
	}
}

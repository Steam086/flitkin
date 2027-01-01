package core

import (
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

const hintEvents = unix.IN_CREATE | unix.IN_DELETE | unix.IN_MOVED_FROM | unix.IN_MOVED_TO | unix.IN_ATTRIB | unix.IN_MODIFY | unix.IN_CLOSE_WRITE | unix.IN_DELETE_SELF | unix.IN_MOVE_SELF | unix.IN_ONLYDIR

type directoryHints struct {
	cache *directoryCache
	fds   map[metadataKey]int
}

func (h *directoryHints) add(key metadataKey, f *os.File) error {
	if _, ok := h.fds[key]; ok {
		return nil
	}
	if len(h.fds) >= 4 {
		return unix.ENOSPC
	}
	var fs unix.Statfs_t
	if err := unix.Fstatfs(int(f.Fd()), &fs); err != nil {
		return err
	}
	if fs.Type != unix.XFS_SUPER_MAGIC && fs.Type != unix.EXT4_SUPER_MAGIC {
		return unix.ENOTSUP
	}
	fd, err := unix.InotifyInit1(unix.IN_NONBLOCK | unix.IN_CLOEXEC)
	if err != nil {
		return err
	}
	if _, err = unix.InotifyAddWatch(fd, fmt.Sprintf("/proc/self/fd/%d", f.Fd()), hintEvents); err != nil {
		unix.Close(fd)
		return err
	}
	h.fds[key] = fd
	return nil
}

func (h *directoryHints) remove(key metadataKey) {
	if fd, ok := h.fds[key]; ok {
		unix.Close(fd)
		delete(h.fds, key)
	}
}

func (h *directoryHints) close() {
	for k := range h.fds {
		h.remove(k)
	}
}

func (h *directoryHints) sample(k metadataKey) (int, uint32) {
	fd, ok := h.fds[k]
	if !ok {
		return 0, 0
	}
	var b [16384]byte
	var flags uint32
	events := 0
	for range 512 {
		n, err := unix.Read(fd, b[:])
		if errors.Is(err, unix.EAGAIN) {
			break
		}
		if err != nil || n < unix.SizeofInotifyEvent {
			flags |= unix.IN_IGNORED
			break
		}
		for off := 0; off < n; {
			if n-off < 16 {
				flags |= unix.IN_IGNORED
				break
			}
			p := b[off:n]
			size := 16 + int(binary.NativeEndian.Uint32(p[12:]))
			if size < 16 || size > len(p) {
				flags |= unix.IN_IGNORED
				break
			}
			flags |= binary.NativeEndian.Uint32(p[4:])
			events++
			off += size
		}
	}
	h.apply(k, flags)
	return events, flags
}

func (h *directoryHints) apply(k metadataKey, flags uint32) {
	if flags == 0 {
		return
	}
	if flags&(unix.IN_Q_OVERFLOW|unix.IN_UNMOUNT|unix.IN_IGNORED|unix.IN_DELETE_SELF|unix.IN_MOVE_SELF) != 0 {
		h.cache.invalidate(k.contains)
		h.remove(k)
	} else {
		h.cache.invalidate(func(x metadataKey) bool { return k == x })
	}
}

func (h *directoryHints) reap() {
	for k := range h.fds {
		h.cache.mu.Lock()
		needed := h.cache.loads[k] != nil || h.cache.entries[k] != nil
		h.cache.mu.Unlock()
		if !needed {
			h.remove(k)
		}
	}
}

func bindHint(t testing.TB, s scanPeer, dir string, h *directoryHints) metadataKey {
	t.Helper()
	f, err := os.Open(dir)
	scanCheck(t, err)
	defer f.Close()
	p, err := s.e.d.readPair(s.p.Pin)
	scanCheck(t, err)
	g := p.shared()[0]
	key := metadataKey{rootID: g.Directory, rootPath: g.Path}
	if err := h.add(key, f); errors.Is(err, unix.ENOTSUP) {
		t.Skip("probe requires XFS or ext4")
	} else {
		scanCheck(t, err)
	}
	return key
}

func TestDirectoryWatchFence(t *testing.T) {
	for _, reason := range []string{"create", "overflow", "unmount", "ignored", "self", "read", "expired", "revoke", "eviction", "shutdown"} {
		t.Run(reason, func(t *testing.T) {
			dir := t.TempDir()
			scanFiles(t, dir, 8)
			s := scanServer(t, dir)
			cache := &s.e.d.browser.cache
			h := directoryHints{cache, map[metadataKey]int{}}
			defer h.close()
			k := bindHint(t, s, dir, &h)
			peer := grantScan(t, s.e, dir)
			if k != bindHint(t, peer, dir, &h) || len(h.fds) != 1 {
				t.Fatal("duplicate watch")
			}
			other := t.TempDir()
			scanFiles(t, other, 8)
			grantScan(t, s.e, other).stream(t, 8, 0)
			r := s.beginRead(t, dir)
			scanCheck(t, r.enumerate(t.Context(), 0, false, func(directoryRow) error { return nil }))
			switch reason {
			case "create":
				scanCheck(t, os.WriteFile(filepath.Join(dir, "added"), nil, 0600))
				h.sample(k)
			case "overflow":
				h.apply(k, unix.IN_Q_OVERFLOW)
			case "unmount":
				h.apply(k, unix.IN_UNMOUNT)
			case "ignored":
				h.apply(k, unix.IN_IGNORED)
			case "self":
				scanCheck(t, os.Rename(dir, filepath.Join(t.TempDir(), "moved")))
				h.sample(k)
			case "read":
				unix.Close(h.fds[k])
				h.fds[k] = -1
				h.sample(k)
			default:
				r.finish(t.Context())
				switch reason {
				case "expired":
					cache.mu.Lock()
					cache.entries[k].until = time.Time{}
					cache.timer.Stop()
					cache.mu.Unlock()
					cache.expire()
				case "revoke":
					scanCheck(t, s.e.RevokeFolder(s.p.Pin, s.id))
				case "shutdown":
					cache.close()
				case "eviction":
					cache.mu.Lock()
					cache.budget = 1
					cache.trim()
					cache.mu.Unlock()
				}
				h.reap()
				if len(h.fds) != 0 {
					t.Fatal("retained watch")
				}
				return
			}
			r.finish(t.Context())
			if st := cache.stats(); st.Stale != 1 || st.Active != 0 || st.Directories != 1 {
				t.Fatal(st)
			}
			h.reap()
			if len(h.fds) != 0 {
				t.Fatal("watch survived ticket")
			}
		})
	}
}

func TestDirectoryWatchCoverage(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "row")
	alias := filepath.Join(t.TempDir(), "alias")
	scanCheck(t, os.WriteFile(path, []byte("abcd"), 0600))
	scanCheck(t, os.Link(path, alias))
	s := scanServer(t, dir)
	h := directoryHints{&s.e.d.browser.cache, map[metadataKey]int{}}
	defer h.close()
	k := bindHint(t, s, dir, &h)
	s.stream(t, 1, 0)
	report := func(label string) { n, f := h.sample(k); t.Logf("%s events=%d flags=%x", label, n, f) }
	scanCheck(t, os.WriteFile(alias, []byte("outside"), 0600))
	report("external-link")
	s.stream(t, 1, 0)
	page, _ := visible(t, s.e.d, s.p, "quiet", s.id, 0)
	if len(page) != 1 || page[0].size != 7 {
		t.Fatal("alias stale")
	}
	file, err := os.OpenFile(path, os.O_RDWR, 0)
	scanCheck(t, err)
	defer file.Close()
	data, err := unix.Mmap(int(file.Fd()), 0, 7, unix.PROT_WRITE|unix.PROT_READ, unix.MAP_SHARED)
	scanCheck(t, err)
	data[0] = 'y'
	scanCheck(t, unix.Msync(data, unix.MS_SYNC))
	scanCheck(t, unix.Munmap(data))
	report("mmap-before-close")
	s.stream(t, 1, 0)
	scanCheck(t, file.Close())
	report("close")
	scanCheck(t, os.Chmod(path, 0640))
	report("attr")
	scanCheck(t, os.WriteFile(path, []byte("written"), 0600))
	report("write")
	for range 64 {
		scanCheck(t, os.Rename(path, path+"2"))
		scanCheck(t, os.Rename(path+"2", path))
	}
	report("rename")
	scanCheck(t, os.Remove(path))
	report("unlink")
	s.stream(t, 0, 0)
	scanCheck(t, os.Remove(dir))
	n, flags := h.sample(k)
	t.Logf("self-delete events=%d flags=%x", n, flags)
	if len(h.fds) != 0 {
		t.Fatal("self watch not removed")
	}
}

func TestDirectoryWatchQuotaAndReuse(t *testing.T) {
	cache := &directoryCache{}
	h := directoryHints{cache, map[metadataKey]int{}}
	defer h.close()
	for i := range 5 {
		d := t.TempDir()
		f, err := os.Open(d)
		scanCheck(t, err)
		defer f.Close()
		k := metadataKey{rootPath: d}
		err = h.add(k, f)
		if errors.Is(err, unix.ENOTSUP) {
			t.Skip("mount unsupported")
		}
		if i == 4 {
			if !errors.Is(err, unix.ENOSPC) {
				t.Fatal(err)
			}
			s := scanServer(t, d)
			s.stream(t, 0, 0)
			break
		}
		scanCheck(t, err)
		scanCheck(t, os.WriteFile(filepath.Join(d, "new"), nil, 0600))
		h.remove(k)
		scanCheck(t, h.add(k, f))
		if n, _ := h.sample(k); n != 0 {
			t.Fatal("event from retired watch")
		}
	}
}

func TestDirectoryWatchOverflow(t *testing.T) {
	if os.Getenv("FLITKIN_WATCH_STORM") != "1" {
		t.Skip("opt-in kernel queue overflow")
	}
	dir := t.TempDir()
	s := scanServer(t, dir)
	h := directoryHints{&s.e.d.browser.cache, map[metadataKey]int{}}
	defer h.close()
	k := bindHint(t, s, dir, &h)
	scanFiles(t, dir, 1)
	a, b := filepath.Join(dir, "item000000"), filepath.Join(dir, "other")
	for range 10000 {
		scanCheck(t, os.Rename(a, b))
		a, b = b, a
	}
	n, flags := h.sample(k)
	t.Logf("storm events=%d flags=%x", n, flags)
	if flags&unix.IN_Q_OVERFLOW == 0 {
		t.Skip("no kernel overflow observed")
	}
	if len(h.fds) != 0 {
		t.Fatal("overflow retained watch")
	}
	s.stream(t, 1, 0)
}

func BenchmarkDirectoryWatchHint(b *testing.B) {
	dir := b.TempDir()
	scanFiles(b, dir, 10000)
	for _, watch := range []bool{false, true} {
		b.Run(fmt.Sprint(watch), func(b *testing.B) {
			s := scanServer(b, dir)
			h := directoryHints{&s.e.d.browser.cache, map[metadataKey]int{}}
			defer h.close()
			var k metadataKey
			if watch {
				k = bindHint(b, s, dir, &h)
			}
			s.stream(b, 10000, 0)
			s.measure(b, func() {
				if watch {
					h.sample(k)
				}
				s.stream(b, 10000, 0)
			})
		})
	}
}

func TestDirectoryWatchUnsupported(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "flitkin-probe-")
	scanCheck(t, err)
	defer os.RemoveAll(dir)
	f, err := os.Open(dir)
	scanCheck(t, err)
	defer f.Close()
	var fs unix.Statfs_t
	scanCheck(t, unix.Fstatfs(int(f.Fd()), &fs))
	if fs.Type != unix.TMPFS_MAGIC {
		t.Skip("/tmp is not tmpfs")
	}
	h := directoryHints{&directoryCache{}, map[metadataKey]int{}}
	defer h.close()
	if !errors.Is(h.add(metadataKey{}, f), unix.ENOTSUP) {
		t.Fatal("unexpected hint backend")
	}
	scanFiles(t, dir, 8)
	s := scanServer(t, dir)
	s.stream(t, 8, 0)
	s.stream(t, 8, 0)
	if st := s.stats(t).Operations["stream_tree"]; st.StatAt != 0 || st.Lstats-st.CheckLstats != 16 || st.CacheHits != 0 {
		t.Fatal(st)
	}
}

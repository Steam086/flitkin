package diag

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/bits"
	"os"
	"regexp"
	"runtime"
	"slices"
	"time"

	"flitkin/internal/i18n"
	"flitkin/internal/privatefile"
)

const (
	directory   = "Diagnostics-v1"
	limit       = 256 << 10
	generations = 3
	maxLine     = 4096
	recent      = 7 * 24 * time.Hour
)

type storage struct {
	dir  string
	role Role
}

func rootFor(dir string) (*os.Root, error) {
	if dir == "" {
		return nil, os.ErrInvalid
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	if info, err := os.Lstat(dir); err != nil || !info.IsDir() {
		return nil, os.ErrPermission
	}
	parent, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer parent.Close()
	if err = makeLogDir(parent); err != nil && !errors.Is(err, os.ErrExist) {
		return nil, err
	}
	info, err := parent.Lstat(directory)
	if err != nil || !info.IsDir() {
		return nil, os.ErrPermission
	}
	root, err := parent.OpenRoot(directory)
	if err != nil {
		return nil, err
	}
	dirFile, err := root.Open(".")
	if err != nil {
		root.Close()
		return nil, err
	}
	defer dirFile.Close()
	opened, err := dirFile.Stat()
	if err != nil || !os.SameFile(info, opened) || privatefile.Check(dirFile) != nil {
		root.Close()
		return nil, os.ErrPermission
	}
	return root, nil
}

func regular(root *os.Root, name string, flags int) (*os.File, int64, error) {
	info, err := root.Lstat(name)
	if errors.Is(err, os.ErrNotExist) && flags != os.O_RDONLY {
		flags |= os.O_CREATE | os.O_EXCL
	} else if err != nil {
		return nil, 0, err
	} else if !info.Mode().IsRegular() {
		return nil, 0, os.ErrPermission
	} else if info.Size() > limit {
		// Windows append-only handles cannot truncate a corrupt log.
		flags &^= os.O_APPEND
	}
	f, err := root.OpenFile(name, flags, 0600)
	if err != nil {
		return nil, 0, err
	}
	opened, err := f.Stat()
	if err != nil || !opened.Mode().IsRegular() || info != nil && !os.SameFile(info, opened) || privatefile.Check(f) != nil {
		f.Close()
		return nil, 0, os.ErrPermission
	}
	return f, opened.Size(), nil
}

func filename(role Role, generation int) string {
	if generation < 0 {
		return string(role) + "-last-crash.jsonl"
	}
	return fmt.Sprintf("%s-%d.jsonl", role, generation)
}
func (s *storage) append(v record) error {
	_, err := s.appendBatch([]record{v}, nil)
	return err
}
func (s *storage) line(v record) ([]byte, error) {
	if !v.valid(s.role) {
		return nil, os.ErrInvalid
	}
	data, err := json.Marshal(v)
	if err != nil || len(data) >= maxLine {
		return nil, os.ErrInvalid
	}
	return append(data, '\n'), nil
}
func (s *storage) crash(v record) error {
	data, err := s.line(v)
	if err != nil {
		return err
	}
	root, err := rootFor(s.dir)
	if err != nil {
		return err
	}
	defer root.Close()
	name := filename(s.role, -1)
	if err = root.Remove(name); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	f, _, err := regular(root, name, os.O_RDWR|os.O_CREATE|os.O_EXCL)
	if err != nil {
		return err
	}
	defer f.Close()
	if _, err = f.Write(data); err != nil {
		return err
	}
	return f.Sync()
}

// One lock and one append per bounded batch. Keep each generation self-describing.
func (s *storage) appendBatch(batch []record, env *environment) (int, error) {
	if len(batch) == 0 || len(batch) > 16 {
		return 0, os.ErrInvalid
	}
	var data []byte
	for _, v := range batch {
		line, err := s.line(v)
		if err != nil {
			return 0, err
		}
		data = append(data, line...)
	}
	root, err := rootFor(s.dir)
	if err != nil {
		return 0, err
	}
	defer root.Close()
	if err = s.appendData(root, batch[0], env, data); err != nil {
		return 0, err
	}
	return len(batch), nil
}
func (s *storage) appendData(root *os.Root, first record, env *environment, data []byte) error {
	guard, _, err := regular(root, string(s.role)+".lock", os.O_RDWR)
	if err != nil {
		return err
	}
	defer guard.Close()
	// Retry only before writing: a short append must never be replayed.
	err = lock(guard)
	for delay := 2 * time.Millisecond; lockBusy(err) && delay <= 16*time.Millisecond; delay *= 2 {
		time.Sleep(delay)
		err = lock(guard)
	}
	if err != nil {
		return err
	}
	name := filename(s.role, 0)
	f, size, err := regular(root, name, os.O_RDWR|os.O_APPEND)
	if err != nil {
		return err
	}
	if (size == 0 || size > limit-int64(len(data))) && env != nil && first.Environment == nil {
		first.Environment = env
		line, e := s.line(first)
		if e != nil {
			f.Close()
			return e
		}
		data = append(line, data[bytes.IndexByte(data, '\n')+1:]...)
	}
	if size > limit {
		if err = f.Truncate(0); err != nil {
			f.Close()
			return err
		}
	} else if size > limit-int64(len(data)) {
		f.Close()
		for i := generations - 1; i > 0; i-- {
			if err = root.Rename(filename(s.role, i-1), filename(s.role, i)); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
		f, _, err = regular(root, name, os.O_RDWR|os.O_APPEND)
		if err != nil {
			return err
		}
	}
	_, err = f.Write(data)
	closeErr := f.Close()
	if err != nil {
		return err
	}
	return closeErr
}

var versionPattern = regexp.MustCompile(`^[0-9]{1,4}\.[0-9]{1,4}\.[0-9]{1,4}$`)

func (v record) valid(role Role) bool {
	if v.Event == peerEnv {
		if role != Service || v.PeerRef == 0 || v.PeerRef > maxPeerRefs || !validPeerOS(v.PeerOS) {
			return false
		}
	} else if v.PeerOS != "" {
		return false
	}
	if bits.OnesCount64(v.SizeBucket) > 1 || !validField(v.Reason) || (v.Route != "" && v.Route != "lan" && v.Route != "tail" && v.Route != "tailscale" && v.Route != "LAN" && v.Route != "Tailscale") ||
		(v.HTTPStatus != 0 && (v.HTTPStatus < 100 || v.HTTPStatus > 599)) || v.OfferCode < 0 || v.OfferCode > 255 ||
		!v.validLAN() || v.Schema != 1 || v.Role != role || !slices.Contains(roles[:], role) || !slices.Contains(events[:], v.Event) ||
		(v.Level != "INFO" && v.Level != "WARN" && v.Level != "ERROR") ||
		(v.Status != "begin" && v.Status != "ok" && v.Status != "warning" && v.Status != "failed" && v.Status != "cancelled" && v.Status != "denied" && v.Status != "expired" && v.Status != "partial" && v.Status != "retry") ||
		len(v.Cause) > 9 || len(v.Frames) > 16 || v.UTC.IsZero() {
		return false
	}
	for _, code := range v.Cause {
		if !validCause(code) {
			return false
		}
	}
	for _, site := range v.Frames {
		if !framePattern.MatchString(site) {
			return false
		}
	}
	if e := v.Environment; e != nil {
		if (e.Runtime != "" && !runtimePattern.MatchString(e.Runtime)) || (e.Commit != "" && !commitPattern.MatchString(e.Commit)) || !versionPattern.MatchString(e.App) || e.Protocol != 1 || e.SystemMajor < 0 || e.SystemMajor > 9999 || e.OS != runtime.GOOS || e.Arch != runtime.GOARCH || (e.Language != i18n.English && e.Language != i18n.Chinese) {
			return false
		}
	}
	return true
}

// ErrPartial means the valid records were saved, but the capture has gaps.
var ErrPartial = errors.New("partial diagnostic export")

// Checkpoint drains the daemon writer before a different process reads its files.
func Checkpoint() error {
	r := active.Load()
	if r == nil {
		return os.ErrInvalid
	}
	before := r.health()
	r.emit(record{Event: Snapshot, Level: "INFO", Status: "ok", Environment: r.current.Load(), terminal: true}, nil)
	if !r.flush() || r.health().WriteFailures != before.WriteFailures || r.health().QueueDropped != before.QueueDropped {
		return ErrPartial
	}
	return nil
}

func Export(dir string) error { return ExportWithCheckpoint(dir, nil) }

func ExportWithCheckpoint(dir string, checkpoint error) (err error) {
	r := active.Load()
	if dir == "" || r == nil || !r.flush() && !r.writerFailed.Load() {
		return os.ErrInvalid
	}
	f, err := privatefile.CreateTemp(dir, "FlitKin-Diagnostics-*.jsonl")
	if err != nil {
		return err
	}
	defer func() {
		if err != nil && err != ErrPartial {
			_ = os.Remove(f.Name())
		}
	}()
	writer := bufio.NewWriter(f)
	err = writeRecords(r.dir, writer, time.Now(), checkpoint)
	incomplete := err == ErrPartial
	if err == nil || incomplete {
		err = writer.Flush()
	}
	closeErr := f.Close()
	if err == nil {
		err = closeErr
	}
	if err == nil && incomplete {
		return ErrPartial
	}
	return err
}

func exportTo(dir string, dst io.Writer, now time.Time) error {
	return writeRecords(dir, dst, now, nil)
}

func writeRecords(dir string, dst io.Writer, now time.Time, checkpoint error) error {
	root, err := rootFor(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	enc := json.NewEncoder(dst)
	count := 0
	partial := false
	current := active.Load()
	for _, role := range roles {
		h := health{CheckpointFailed: role == Service && checkpoint != nil}
		sessions := map[uint32]health{}
		var oldest time.Time
		var session uint32
		var env *environment
		if current != nil && current.dir == dir && current.role == role {
			session, env = current.session, current.current.Load()
			sessions[session] = current.health()
		}
		snapshots := make(map[uint32]*environment)
		for n := generations - 1; n >= -1; n-- {
			f, size, err := regular(root, filename(role, n), os.O_RDONLY)
			if err != nil {
				if !errors.Is(err, os.ErrNotExist) {
					h.SkippedFiles++
				}
				continue
			}
			if size > limit || n < 0 && size > maxLine {
				f.Close()
				h.SkippedFiles++
				continue
			}
			if n > 0 {
				h.Rotated = true
			}
			reader := bufio.NewReaderSize(io.LimitReader(f, size), maxLine)
			for {
				line, err := reader.ReadSlice('\n')
				if errors.Is(err, bufio.ErrBufferFull) {
					h.InvalidLines++
					for errors.Is(err, bufio.ErrBufferFull) {
						_, err = reader.ReadSlice('\n')
					}
					if err == nil {
						continue
					}
					line = nil
				}
				if err != nil {
					if len(line) != 0 {
						h.InvalidLines++
					}
					if err != io.EOF {
						h.SkippedFiles++
					}
					break
				}
				var v record
				decoder := json.NewDecoder(bytes.NewReader(line))
				decoder.DisallowUnknownFields()
				if decoder.Decode(&v) != nil || decoder.Decode(new(any)) != io.EOF || !v.valid(role) || v.UTC.After(now.Add(time.Minute)) {
					h.InvalidLines++
					continue
				}
				if now.Sub(v.UTC) > recent {
					if v.Environment != nil {
						snapshots[v.Session] = v.Environment
					}
					continue
				}
				if v.Health != nil && (env == nil || session != v.Session) {
					sessions[v.Session] = *v.Health
				}
				if v.Environment == nil {
					v.Environment = snapshots[v.Session]
				}
				delete(snapshots, v.Session)
				if oldest.IsZero() || oldest.After(v.UTC) {
					oldest = v.UTC
				}
				v.UTC = v.UTC.UTC().Truncate(time.Second)
				if v.Bytes > 0 && v.Event != Clipboard {
					v.SizeBucket = uint64(1) << bits.Len64(uint64(v.Bytes-1))
				}
				v.Bytes = 0
				if v.Event == Clipboard || v.Event == ClipChannel {
					v.SizeBucket, v.Count = 0, 0
				}
				if err = enc.Encode(v); err != nil {
					f.Close()
					return err
				}
				h.Exported++
				count++
			}
			f.Close()
		}
		for _, stats := range sessions {
			h.QueueDropped += stats.QueueDropped
			h.RateLimited += stats.RateLimited
			h.LockBusy += stats.LockBusy
			h.WriteFailures += stats.WriteFailures
			h.InvalidRecords += stats.InvalidRecords
			h.WriterFailed = h.WriterFailed || stats.WriterFailed
		}
		if h.Exported > 0 || env != nil || h.partial() {
			if !oldest.IsZero() {
				h.CoverageHours = int(now.Sub(oldest).Hours())
			}
			v := record{Schema: 1, UTC: now.UTC().Truncate(time.Second), Role: role, Session: session, Event: Health, Level: "INFO", Status: "ok", Health: &h, Environment: env}
			if h.CheckpointFailed {
				v.Cause = causes(checkpoint)
			}
			if h.partial() {
				v.Status, v.Level = "partial", "WARN"
				partial = true
			}
			if err = enc.Encode(v); err != nil {
				return err
			}
		}
	}
	if count == 0 {
		return os.ErrNotExist
	}
	if partial {
		return ErrPartial
	}
	return nil
}

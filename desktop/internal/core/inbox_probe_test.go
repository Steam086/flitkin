package core

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"testing/synctest"
	"time"

	"flitkin/internal/api"
	"flitkin/internal/files"
	"flitkin/internal/i18n"
)

func unsupportedLinks(t *testing.T, dir string) func(*os.Root, string, string) error {
	t.Helper()
	want, err := os.Stat(dir)
	must(t, err)
	return func(root *os.Root, tmp, alias string) error {
		opened, err := root.Stat(".")
		if err != nil || !os.SameFile(want, opened) {
			t.Error("probed the wrong directory")
		}
		info, err := root.Lstat(tmp)
		if err != nil || !info.Mode().IsRegular() || info.Size() != 0 || tmp == alias {
			t.Error("probe did not use a new empty file")
		}
		return errors.ErrUnsupported
	}
}

func TestInboxPublicationSettings(t *testing.T) {
	e := &Engine{ctx: t.Context(), d: newTestDesktop(t)}
	good, bad := t.TempDir(), t.TempDir()
	must(t, e.SetInbox(good))
	original := e.d.inboxDir()
	prefs := filepath.Join(e.d.dir, "preferences")
	before := readText(prefs)
	fail := unsupportedLinks(t, bad)
	e.d.preparation.probeLink = func(root *os.Root, tmp, alias string) error {
		if !e.mu.TryLock() {
			t.Error("checking a destination under the engine lock")
		} else {
			e.mu.Unlock()
		}
		return fail(root, tmp, alias)
	}
	if err := e.SetInbox(bad); api.Code(err) != "INBOX_UNWRITABLE" {
		t.Fatal("accepted destination without hard links", err)
	}
	if e.d.inboxDir() != original || e.settings.Inbox != original || before == "" || readText(prefs) != before {
		t.Fatal("failed probe changed the previous preference")
	}
	for _, dir := range []string{good, bad} {
		entries, err := os.ReadDir(dir)
		must(t, err)
		if len(entries) != 0 {
			t.Fatal("probe left behind", entries)
		}
	}
}

func expectNoBodyAck(t *testing.T, c net.Conn, done <-chan error) {
	t.Helper()
	defer c.Close()
	if n, err := c.Read(make([]byte, 9)); n != 0 || err == nil {
		t.Fatalf("authorized body before checking publication: n=%d err=%v", n, err)
	}
	if err := <-done; api.Code(err) != "INBOX_UNWRITABLE" {
		t.Fatalf("wrong destination error: %v", err)
	}
}

func TestInboxPublicationBeforeBody(t *testing.T) {
	for _, mode := range []string{"normal", "resume"} {
		t.Run(mode, func(t *testing.T) {
			f := newBatchFixture(t)
			e := &Engine{ctx: t.Context(), d: f.d}
			must(t, e.SetInbox(f.dir))
			f.dir = ""
			inbox := f.d.inboxDir()
			const name = "report.txt"
			size := int64(4)
			if mode == "resume" {
				size = api.ResumeMin
				f.partial(t, name, []byte("private checkpoint"))
			}
			original := filepath.Join(inbox, name)
			must(t, os.WriteFile(original, []byte("keep"), 0600))
			f.d.preparation.probeLink = unsupportedLinks(t, inbox)
			c, done := f.connect(mode == "resume")
			head, err := files.Metadata(name, size)
			must(t, err)
			if mode == "resume" {
				head = append(head, make([]byte, 16)...)
			}
			_, err = c.Write(fileOffer(head))
			must(t, err)
			expectNoBodyAck(t, c, done)
			entries, err := os.ReadDir(inbox)
			must(t, err)
			if len(entries) != 1 || readText(original) != "keep" {
				t.Fatal("changed a file or leaked a probe", entries)
			}
			if mode == "resume" {
				parts, err := os.ReadDir(f.d.partsDir())
				must(t, err)
				if len(parts) != 1 || readText(filepath.Join(f.d.partsDir(), parts[0].Name())) != "private checkpoint" {
					t.Fatal("probe changed private resume data")
				}
			}
		})
	}
}

func TestFolderPublicationBeforeBody(t *testing.T) {
	for _, mode := range []string{"upload", "download"} {
		t.Run(mode, func(t *testing.T) {
			e, peer, _ := tailFixture(t)
			dir := t.TempDir()
			e.d.preparation.probeLink = unsupportedLinks(t, dir)
			item := api.FolderItem{Name: "report.txt", Size: api.ResumeMin}
			head, err := files.Metadata(item.Name, item.Size)
			must(t, err)
			if mode == "upload" {
				must(t, e.GrantFolder(peer.Pin, api.FolderGrant{Path: dir, Name: "drop", Access: api.DropOnly, Tail: true}))
				grants, err := e.Folders(peer.Pin)
				must(t, err)
				c, done := openPut(t, e.d, peer, grants[0].ID, head)
				expectNoBodyAck(t, c, done)
			} else {
				server, c := net.Pipe()
				defer c.Close()
				must(t, c.SetDeadline(time.Now().Add(5*time.Second)))
				done := make(chan error, 1)
				go func() {
					defer server.Close()
					_, err := e.d.receiveFolder(t.Context(), server, peer, folderTarget{dir: dir}, "Tailscale", &item, nil)
					done <- err
				}()
				if !accepted(c) {
					t.Fatal("missing metadata acknowledgement")
				}
				_, err = c.Write(fileOffer(head))
				must(t, err)
				expectNoBodyAck(t, c, done)
			}
			entries, err := os.ReadDir(dir)
			must(t, err)
			if len(entries) != 0 {
				t.Fatal("probe left behind", entries)
			}
			if _, err := os.Stat(e.d.partsDir()); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("opened private resume storage before checking the destination")
			}
		})
	}
}

func TestInboxPublicationProbeOwnership(t *testing.T) {
	for _, mode := range []string{"collision", "replaced link", "replaced source", "swapped before link"} {
		t.Run(mode, func(t *testing.T) {
			d := newTestDesktop(t)
			dir := t.TempDir()
			var other string
			d.preparation.probeLink = func(root *os.Root, tmp, alias string) error {
				other = alias
				if mode == "collision" {
					if err := root.WriteFile(alias, []byte("keep"), 0600); err != nil {
						return err
					}
					return root.Link(tmp, alias)
				}
				if mode == "swapped before link" {
					other = tmp
					if err := root.Remove(tmp); err != nil {
						return err
					}
					if err := root.WriteFile(tmp, []byte("keep"), 0600); err != nil {
						return err
					}
					return root.Link(tmp, alias)
				}
				if err := root.Link(tmp, alias); err != nil {
					return err
				}
				if mode == "replaced source" {
					other = tmp
				}
				if err := root.Remove(other); err != nil {
					return err
				}
				return root.WriteFile(other, []byte("keep"), 0600)
			}
			_, err := d.prepareDownload(t.Context(), folderTarget{dir: dir}, api.OfferedFile{Name: "report.txt"}, "", "", 0)
			var failure *transferFailure
			if api.Code(err) != "INBOX_UNWRITABLE" || !errors.As(err, &failure) {
				t.Fatal("accepted a substituted stage", err)
			}
			if mode == "collision" {
				if failure.detail.Stage != "probe_link" || !errors.Is(err, os.ErrExist) {
					t.Fatal("missing link failure", failure.detail)
				}
			} else if failure.detail.Reason != "identity_changed" || failure.detail.Published {
				t.Fatal("missing identity failure", failure.detail)
			}
			entries, err := os.ReadDir(dir)
			must(t, err)
			if len(entries) != 1 || readText(filepath.Join(dir, other)) != "keep" {
				t.Fatal("deleted another file or leaked a probe", entries)
			}
		})
	}
}

func TestInboxPublicationProbeTimeout(t *testing.T) {
	for _, mode := range []string{"timeout", "cancel borrowed root"} {
		t.Run(mode, func(t *testing.T) {
			d := newTestDesktop(t)
			target := folderTarget{dir: t.TempDir()}
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				if mode != "timeout" {
					root, err := os.OpenRoot(target.dir)
					must(t, err)
					target.root = root
				}
				block := make(chan struct{})
				d.preparation.probeLink = func(root *os.Root, tmp, alias string) error {
					<-block
					return root.Link(tmp, alias)
				}
				done := make(chan error, 1)
				go func() {
					_, err := d.prepareDownload(ctx, target, api.OfferedFile{Name: "report.txt"}, "", "", 0)
					done <- err
				}()
				synctest.Wait()
				start := time.Now()
				if target.root != nil {
					cancel()
					if err := <-done; !errors.Is(err, context.Canceled) || !time.Now().Equal(start) {
						t.Error("cancellation waited for probe", err)
					}
					must(t, target.root.Close())
				} else {
					err := <-done
					var failure *transferFailure
					if !errors.Is(err, errInboxTimeout) || time.Since(start) != 8*time.Second || !errors.As(err, &failure) || failure.detail.Stage != "probe_link" || failure.detail.TimeoutMS != 8000 {
						t.Error("unbounded or unattributed probe", err)
					}
				}
				close(block)
				synctest.Wait()
				entries, err := os.ReadDir(target.dir)
				must(t, err)
				if len(entries) != 0 || len(d.preparation.busy) != 0 {
					t.Fatal("late probe was not cleaned up", entries)
				}
			})
		})
	}
}

func TestOneShotPublicationChecks(t *testing.T) {
	for _, mode := range []string{"unsupported", "moved during sender confirmation", "moved during body", "replaced stage"} {
		t.Run(mode, func(t *testing.T) {
			if mode != "unsupported" && runtime.GOOS == "windows" {
				t.Skip("renaming an open directory requires delete sharing")
			}
			d := newTestDesktop(t)
			base := t.TempDir()
			dir, moved := filepath.Join(base, "inbox"), filepath.Join(base, "moved")
			must(t, os.Mkdir(dir, 0700))
			d.inbox.Store(&dir)
			if mode == "unsupported" {
				d.preparation.probeLink = unsupportedLinks(t, dir)
			}
			r := &oneShotReceiver{d: d, cancel: func() {}}
			server, c := net.Pipe()
			defer c.Close()
			must(t, c.SetDeadline(time.Now().Add(5*time.Second)))
			done := make(chan struct{})
			go func() {
				defer close(done)
				defer server.Close()
				r.receiveTransfer(t.Context(), server)
			}()
			head := binary.BigEndian.AppendUint32([]byte{0, 0}, 1)
			head = append(head, 0, 1, 'a')
			_, err := c.Write(binary.BigEndian.AppendUint64(head, 1))
			must(t, err)
			offer := waitRecvStage(t, r, "offer")
			must(t, r.Approve(offer.Prompt, true))
			dirs := []string{dir}
			var received int64
			var replacement string
			if mode == "unsupported" {
				if !replyByte(c, 2) {
					t.Fatal("authorized one-shot body on an unsupported destination")
				}
			} else {
				if !accepted(c) {
					t.Fatal("did not accept a valid destination")
				}
				if mode != "moved during sender confirmation" {
					_, err = c.Write([]byte{1, 'b'})
					must(t, err)
					received = 1
				}
				if mode == "replaced stage" {
					entries, err := os.ReadDir(dir)
					must(t, err)
					if len(entries) != 1 {
						t.Fatal(entries)
					}
					replacement = filepath.Join(dir, entries[0].Name())
					must(t, os.Remove(replacement))
					must(t, os.WriteFile(replacement, []byte("keep"), 0600))
				} else {
					must(t, os.Rename(dir, moved))
					must(t, os.Mkdir(dir, 0700))
					dirs = append(dirs, moved)
				}
				if received == 0 {
					_, err = c.Write([]byte{1})
					must(t, err)
				} else {
					digest := sha256.Sum256([]byte{'b'})
					_, err = c.Write(digest[:])
					must(t, err)
					if !replyByte(c, 0) {
						t.Fatal("expected publication failure")
					}
				}
			}
			c.Close()
			<-done
			state, _ := r.Status()
			history, err := d.history()
			must(t, err)
			if state.Error != i18n.Wire("inbox.folder") || state.Received != received || state.Complete != 0 || len(history) != 0 {
				t.Fatal(state, history)
			}
			if replacement != "" {
				if readText(replacement) != "keep" {
					t.Fatal("removed a replacement")
				}
				must(t, os.Remove(replacement))
			}
			for _, path := range dirs {
				entries, err := os.ReadDir(path)
				must(t, err)
				if len(entries) != 0 {
					t.Fatal("left behind a probe or a file", entries)
				}
			}
		})
	}
}

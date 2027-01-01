package core

import (
	"crypto/sha256"
	"encoding/binary"
	"net"
	"runtime"
	"testing"
	"testing/synctest"
	"time"

	"flitkin/internal/api"
	"flitkin/internal/files"
	"flitkin/internal/stream"
)

func TestUpdateWaitsForPlayback(t *testing.T) {
	f := newBatchFixture(t)
	e := &Engine{ctx: t.Context(), d: f.d, playback: &playback{session: &stream.Session{}}}
	checkUpdateIdle(t, e, false)
	e.playback.session = nil
	e.playback.state.Problem = "ended"
	checkUpdateIdle(t, e, true)
}

func checkUpdateIdle(t *testing.T, e *Engine, want bool) {
	t.Helper()
	called := false
	e.WhileIdle(func() { called = true })
	if called != want {
		t.Fatalf("update ran = %t, want %t", called, want)
	}
}

func updateBatch(t *testing.T, count int) *outgoing {
	t.Helper()
	job := newOutgoing(count)
	for i, name := range []string{"one.txt", "two.txt"}[:count] {
		header, err := files.Metadata(name, 0)
		must(t, err)
		job.headers[i] = header
	}
	return job
}

func finishEmptyFile(t *testing.T, c net.Conn) {
	t.Helper()
	digest := sha256.Sum256(nil)
	_, err := c.Write(digest[:])
	must(t, err)
	_, err = readReceipt(c, digest[:], receipt{}, time.Now())
	must(t, err)
}

func TestUpdateAcrossConnections(t *testing.T) {
	for _, mode := range []string{"complete", "failed", "expired", "single"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := newBatchFixture(t)
				e := &Engine{ctx: t.Context(), d: f.d}
				count := 2
				if mode == "single" {
					count = 1
				}
				job := updateBatch(t, count)
				send := func(index int, interrupt bool) {
					t.Helper()
					c, done := f.connect(false)
					defer c.Close()
					job.index = index
					header, err := job.encode(job.headers[index])
					must(t, err)
					_, err = c.Write(header)
					must(t, err)
					if !accepted(c) {
						t.Fatal("file not accepted")
					}
					checkUpdateIdle(t, e, false)
					if interrupt {
						c.Close()
						if <-done == nil {
							t.Fatal("accepted file without digest")
						}
						return
					}
					finishEmptyFile(t, c)
					must(t, <-done)
				}
				send(0, false)
				if count > 1 {
					checkUpdateIdle(t, e, false)
					time.Sleep(time.Minute - time.Nanosecond)
					checkUpdateIdle(t, e, false)
					if mode == "expired" {
						time.Sleep(time.Nanosecond)
					} else {
						send(1, mode == "failed")
					}
				}
				checkUpdateIdle(t, e, true)
			})
		})
	}
}

func TestUpdateGrantExpiryAndRevocation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e, p, _ := tailFixture(t)
		temporary := device{Pin: "temporary", Expires: time.Now().Add(5 * time.Second).UnixMilli()}
		e.d.requests.advance(t.Context(), temporary, &manifest{count: 2})
		checkUpdateIdle(t, e, false)
		e.d.requests.advance(t.Context(), p, &manifest{count: 2})
		time.Sleep(5 * time.Second)
		checkUpdateIdle(t, e, false)
		must(t, e.Forget(p.Pin))
		checkUpdateIdle(t, e, true)
	})
}

func TestUpdateReceiveLeaseAcrossBatch(t *testing.T) {
	for _, mode := range []string{"inbox", "folder"} {
		t.Run(mode, func(t *testing.T) {
			e, p, _ := tailFixture(t)
			dir := t.TempDir()
			var id string
			ack := byte(1)
			if mode == "folder" {
				must(t, e.GrantFolder(p.Pin, api.FolderGrant{Path: dir, Name: "target", Tail: true, Access: api.AddFiles}))
				roots, err := e.Folders(p.Pin)
				must(t, err)
				id, ack = roots[0].ID, browseOffer
			}
			server, phone := net.Pipe()
			defer phone.Close()
			must(t, phone.SetDeadline(time.Now().Add(5*time.Second)))
			done := make(chan error, 1)
			go func() {
				defer server.Close()
				c := negotiatedConn{server, capBatch}
				if mode == "folder" {
					done <- e.d.browse(t.Context(), c, p, true)
				} else {
					done <- e.d.receiveVia(t.Context(), c, p, dir, "Tailscale", nil)
				}
			}()
			if !expectStandby(phone, frameAccept, ack) {
				t.Fatal("offer not accepted")
			}

			entered, released := make(chan struct{}), make(chan struct{})
			go func() {
				e.d.receiving.Lock()
				close(entered)
				e.d.receiving.Unlock()
				close(released)
			}()
			for deadline := time.Now().Add(2 * time.Second); e.d.receiving.TryRLock(); {
				e.d.receiving.RUnlock()
				if time.Now().After(deadline) {
					t.Fatal("writer did not queue")
				}
				runtime.Gosched()
			}
			job := updateBatch(t, 2)
			for i, header := range job.headers {
				if mode == "folder" {
					header = fileOffer(header)
					op := putFile
					if i == 0 {
						op |= 0x80
					}
					_, err := phone.Write(binary.BigEndian.AppendUint32(append([]byte{op, byte(len(id))}, id...), 0))
					must(t, err)
					if !replyByte(phone, putFile) {
						t.Fatal("upload rejected")
					}
				} else {
					job.index = i
					var err error
					header, err = job.encode(header)
					must(t, err)
				}
				token := [16]byte{byte(i + 1)}
				_, err := phone.Write(append(header, token[:]...))
				must(t, err)
				if !accepted(phone) {
					t.Fatal("file rejected")
				}
				if mode == "folder" {
					readBlock(t, phone, 8)
				}
				select {
				case <-entered:
					t.Fatal("receive lease dropped before final receipt")
				default:
				}
				finishEmptyFile(t, phone)
				if i == 0 {
					checkUpdateIdle(t, e, false)
				}
			}
			must(t, <-done)
			select {
			case <-released:
			case <-time.After(2 * time.Second):
				t.Fatal("lease retained after final receipt")
			}
			checkUpdateIdle(t, e, true)
		})
	}
}

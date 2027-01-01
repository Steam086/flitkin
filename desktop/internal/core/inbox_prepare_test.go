package core

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"testing"
	"testing/synctest"
	"time"

	"flitkin/internal/api"
	"flitkin/internal/files"
	"flitkin/internal/i18n"
)

func TestInboxPermissionWait(t *testing.T) {
	for _, mode := range []string{"timeout", "refresh", "shutdown"} {
		t.Run(mode, func(t *testing.T) {
			f := newBatchFixture(t)
			other := t.TempDir()
			synctest.Test(t, func(t *testing.T) {
				d := f.d
				block := make(chan struct{})
				resume := func() {
					select {
					case <-block:
					default:
						close(block)
					}
				}
				defer resume()
				opens := 0
				d.preparation.openRoot = func(dir string) (*os.Root, error) {
					if dir == f.dir {
						opens++
						<-block
					}
					return os.OpenRoot(dir)
				}
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				refresh := make(chan struct{}, 1)
				retired := make(chan error, 1)
				restarted := make(chan struct{})
				stopped := make(chan struct{})
				server, phone := net.Pipe()
				defer phone.Close()
				go func() {
					defer close(stopped)
					first := true
					new(networkMonitor).watch(ctx, refresh, func([]*net.IPNet) bool { return true }, func(network context.Context) {
						if first {
							first = false
							err := d.quietOffer(network, server, f.peer, f.dir, func(transfer) { t.Error("late publication") })
							server.Close()
							retired <- err
						} else {
							close(restarted)
						}
						<-network.Done()
					})
				}()
				_, err := phone.Write(standbyBytes(frameOffer, tailUpload))
				must(t, err)
				if !expectStandby(phone, frameAccept, tailUpload) {
					t.Fatal("standby failed to accept the offer")
				}
				header, err := files.Metadata("blocked.bin", 1)
				must(t, err)
				_, err = phone.Write(fileOffer(header))
				must(t, err)
				synctest.Wait()
				if opens != 1 || d.receivingLAN(f.peer.Pin) {
					t.Fatal("blocked preparation should not suppress a verified reconnect")
				}
				start := time.Now()
				switch mode {
				case "refresh":
					refresh <- struct{}{}
					<-restarted
				case "shutdown":
					cancel()
					<-stopped
				}
				err = <-retired
				if mode == "timeout" {
					if !errors.Is(err, errInboxTimeout) || time.Since(start) != 8*time.Second {
						t.Fatalf("bad preparation deadline: %v after %v", err, time.Since(start))
					}
				} else if !errors.Is(err, context.Canceled) || !time.Now().Equal(start) {
					t.Fatal("cancel waited for disk or timeout", err)
				}
				cancel()
				<-stopped
				if n, err := phone.Read(make([]byte, 1)); n != 0 || err != io.EOF {
					t.Fatal("acknowledged a file without a writable destination")
				}
				active, recent := d.arrivals.snapshot()
				if active != nil || len(recent) != 1 || recent[0].Saved != 0 || recent[0].Problem == "" {
					t.Fatal("stale progress or false success", active, recent)
				}
				if mode == "timeout" && recent[0].Problem != i18n.Wire("inbox.timeout") {
					t.Fatal("destination failure reported as a network failure")
				}
				if !d.receiving.TryLock() {
					t.Fatal("blocked worker prevents daemon update")
				}
				d.receiving.Unlock()
				file := api.OfferedFile{Name: "next.bin", Size: 1}
				next, err := d.prepareDownload(t.Context(), folderTarget{dir: other}, file, "", "", 0)
				must(t, err)
				next.close(d)
				if _, err = d.prepareDownload(t.Context(), folderTarget{dir: f.dir}, file, "", "", 0); !errors.Is(err, errInboxTimeout) || opens != 1 {
					t.Fatal("duplicate blocked open", opens, err)
				}
				resume()
				synctest.Wait()
				rows, err := d.history()
				must(t, err)
				entries, err := os.ReadDir(f.dir)
				must(t, err)
				if len(rows) != 0 || len(entries) != 0 || len(d.preparation.busy) != 0 {
					t.Fatal("late permission left files, history or a busy directory")
				}
				next, err = d.prepareDownload(t.Context(), folderTarget{dir: f.dir}, file, "", "", 0)
				must(t, err)
				next.close(d)
			})
		})
	}
}

func TestInboxPreparationBound(t *testing.T) {
	d := &desktop{}
	dirs := []string{t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir()}
	synctest.Test(t, func(t *testing.T) {
		block := make(chan struct{})
		defer close(block)
		d.preparation.openRoot = func(dir string) (*os.Root, error) {
			<-block
			return os.OpenRoot(dir)
		}
		start := time.Now()
		for i, dir := range dirs {
			_, err := d.prepareDownload(t.Context(), folderTarget{dir: dir}, api.OfferedFile{}, "", "", 0)
			if !errors.Is(err, errInboxTimeout) || time.Since(start) != time.Duration(min(i+1, 4))*8*time.Second {
				t.Fatal("unbounded blocked workers", i, err, time.Since(start))
			}
		}
	})
}

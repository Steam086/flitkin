package core

import (
	"crypto/tls"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"

	"flitkin/internal/diag"
	"flitkin/internal/i18n"
)

type oneShotReceiptConn struct {
	net.Conn
	writes, failAt int
}

func (c *oneShotReceiptConn) Write(p []byte) (int, error) {
	c.writes++
	if c.writes != c.failAt {
		return c.Conn.Write(p)
	}
	n, err := c.Conn.Write(p[:len(p)-1])
	if err == nil {
		err = io.ErrClosedPipe
	}
	return n, err
}

func TestOneShotPublishedFileReceipt(t *testing.T) {
	files := []struct{ name, saved, data string }{
		{"first.txt", "first.txt", "first"},
		{"note.txt", "note (1).txt", "new content"},
		{"last.txt", "last.txt", "last"},
	}
	for _, tc := range []struct {
		name                        string
		failAt, saved, acknowledged int
	}{
		{"second header", 4, 2, 1},
		{"second name", 5, 2, 1},
		{"all receipts", 0, 3, 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := &oneShotSender{d: newTestDesktop(t), cancel: func() {}, stopAdv: func() {}}
			r := &oneShotReceiver{d: newTestDesktop(t), cancel: func() {}}
			src, inbox := t.TempDir(), t.TempDir()
			r.d.inbox.Store(&inbox)
			original := filepath.Join(inbox, "note.txt")
			must(t, os.WriteFile(original, []byte("keep"), 0600))
			for _, f := range files {
				path := filepath.Join(src, f.name)
				must(t, os.WriteFile(path, []byte(f.data), 0600))
				info, err := os.Stat(path)
				must(t, err)
				s.files = append(s.files, oneShotFile{path: path, name: f.name, size: info.Size(), info: info})
			}

			a, b := net.Pipe()
			defer a.Close()
			defer b.Close()
			server := tls.Server(a, &tls.Config{Certificates: []tls.Certificate{s.d.cert}})
			client := tls.Client(b, &tls.Config{InsecureSkipVerify: true})
			conn := &oneShotReceiptConn{Conn: client, failAt: tc.failAt}
			logs := oneShotLog(t, func() {
				s.task = diag.Begin(diag.OneShotSend, len(files), 0)
				r.task = diag.Begin(diag.OneShotReceive, 0, 0)
				var wg sync.WaitGroup
				wg.Go(func() {
					defer a.Close()
					s.serveTransfer(t.Context(), server, "127.0.0.1")
				})
				wg.Go(func() {
					defer b.Close()
					r.receiveTransfer(t.Context(), conn)
				})
				offer := waitRecvStage(t, r, "offer")
				must(t, r.Approve(offer.Prompt, true))
				wg.Wait()
			})
			if tc.failAt != 0 {
				if len(logs) != 4 {
					t.Fatalf("missing receipt outcomes: %+v", logs)
				}
				for _, row := range logs[2:] {
					published := row.Event == string(diag.OneShotReceive)
					want := tc.acknowledged
					if published {
						want = tc.saved
					}
					if row.Status != "failed" || row.Stage != "receipt" || row.Reason != "receipt_uncertain" || row.Published != published || row.Completed != want {
						t.Fatalf("receipt uncertainty lost: %+v", row)
					}
				}
			}

			recv, _ := r.Status()
			send, _ := s.Status()
			if tc.failAt != 0 {
				if conn.writes != tc.failAt || recv.Stage != "error" || recv.Error != i18n.Wire("oneshot.receiptFailed") || send.Result != i18n.Wire("transfer.noReceipt") {
					t.Fatalf("writes = %d, receiver = %+v, sender = %+v", conn.writes, recv, send)
				}
			} else if recv.Stage != "done" || recv.Error != "" || send.Result != i18n.Wire("share.done") {
				t.Fatalf("receiver = %+v, sender = %+v", recv, send)
			}
			rows, err := r.d.history()
			must(t, err)
			sentRows, err := s.d.history()
			must(t, err)
			entries, err := os.ReadDir(inbox)
			must(t, err)
			if len(entries) != tc.saved+1 || readText(original) != "keep" || len(rows) != tc.saved || len(sentRows) != tc.acknowledged {
				t.Fatalf("inbox = %v, receiver history = %+v, sender history = %+v", entries, rows, sentRows)
			}
			var size int64
			for _, f := range files[:tc.saved] {
				i := slices.IndexFunc(rows, func(row transfer) bool { return row.Name == f.saved })
				if i < 0 {
					t.Fatalf("missing %q in %+v", f.saved, rows)
				}
				row := rows[i]
				if row.Direction != received || !row.OneShot || row.Pin != "" || row.Status != confirmed || row.BatchID == "" || row.BatchID != rows[0].BatchID ||
					row.Path != filepath.Join(inbox, f.saved) || row.Size != int64(len(f.data)) || readText(row.Path) != f.data {
					t.Fatalf("wrong publication: %+v", row)
				}
				size += row.Size
			}
			if recv.Complete != tc.saved || recv.Received != size || send.Complete != tc.acknowledged || send.Sent != size {
				t.Fatalf("receiver = %+v, sender = %+v", recv, send)
			}
		})
	}
}

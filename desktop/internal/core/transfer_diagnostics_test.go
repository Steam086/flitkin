package core

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"flitkin/internal/api"
	"flitkin/internal/diag"
	"flitkin/internal/files"
	"flitkin/internal/i18n"
)

type transferLog struct {
	Event                        diag.Event
	Stage, Reason, Level, Status string
	Task, PeerRef                uint32
	PeerOS                       string
	Trace                        uint64
	ItemIndex                    int
	OfferCode, Completed         int
	Published                    bool
	Cause                        []string
}

func transferLogs(t *testing.T, run func()) []transferLog {
	t.Helper()
	dir := t.TempDir()
	diag.Run(dir, diag.Service, func() int { run(); return 0 })
	data, err := os.ReadFile(filepath.Join(dir, "Diagnostics-v1", "service-0.jsonl"))
	must(t, err)
	if bytes.Contains(data, []byte("privateMarker")) {
		t.Fatal("logged private data")
	}
	var out []transferLog
	dec := json.NewDecoder(bytes.NewReader(data))
	for dec.More() {
		var v transferLog
		must(t, dec.Decode(&v))
		out = append(out, v)
	}
	return out
}

func TestTransferDiagnosticsDestination(t *testing.T) {
	e := &Engine{ctx: t.Context(), d: newTestDesktop(t)}
	dir := t.TempDir()
	e.d.preparation.probeLink = func(*os.Root, string, string) error {
		return &os.LinkError{Op: "link", Old: "privateMarker", New: "privateMarker", Err: syscall.ENOSPC}
	}
	logs := transferLogs(t, func() {
		err := e.SetInbox(dir)
		if !errors.Is(err, syscall.ENOSPC) || !errors.Is(err, errInboxUnwritable) || api.Code(err) != "INBOX_UNWRITABLE" || err.Error() != i18n.Wire("inbox.folder") {
			t.Error("probe lost its cause or changed public error", err)
		}
	})
	if !slices.ContainsFunc(logs, func(v transferLog) bool {
		return v.Stage == "probe_link" && slices.Contains(v.Cause, "disk_full") && !v.Published
	}) {
		t.Error(logs)
	}
}

func TestTransferDiagnosticsOffer(t *testing.T) {
	for _, test := range []struct {
		code            byte
		reason, message string
	}{
		{3, "declined", "transfer.declined"}, {4, "approval_timeout", "transfer.timeout"}, {5, "receiver_busy", "transfer.busy"},
	} {
		t.Run(test.reason, func(t *testing.T) {
			logs := transferLogs(t, func() {
				a, b := net.Pipe()
				defer a.Close()
				go func() {
					defer b.Close()
					if accepted(b) {
						b.Write([]byte{test.code})
					}
				}()
				task := diag.Begin(diag.Send, 1, 0)
				_, err := upload(a, nil, nil, []byte{1}, nil)
				task.End(err)
				if err == nil || err.Error() != i18n.Wire(test.message) || errors.Is(err, errReceipt) || api.Code(err) != "REQUEST_FAILED" {
					t.Fatal(err)
				}
			})
			if !slices.ContainsFunc(logs, func(v transferLog) bool {
				return v.Event == diag.Send && v.Stage == "approval" && v.Reason == test.reason && v.OfferCode == int(test.code) && (test.code == 3 && v.Status == "denied" || test.code != 3 && v.Level == "WARN")
			}) {
				t.Error(logs)
			}
		})
	}
}

func TestTransferDiagnosticsReceipt(t *testing.T) {
	for _, test := range []struct {
		reply  []byte
		reason string
	}{
		{nil, "receipt_lost"}, {[]byte{0}, "receipt_rejected"}, {[]byte{99}, "receipt_invalid"},
		{append([]byte{1, 1}, make([]byte, 33)...), "digest_mismatch"},
	} {
		t.Run(test.reason, func(t *testing.T) {
			logs := transferLogs(t, func() {
				a, b := net.Pipe()
				defer a.Close()
				go func() {
					defer b.Close()
					if test.reply != nil {
						b.Write(test.reply)
					}
				}()
				task := diag.Begin(diag.Send, 1, 0)
				_, err := readReceipt(a, make([]byte, 32), receipt{}, time.Now())
				task.End(err)
				if !errors.Is(err, errReceipt) || err.Error() != errReceipt.Error() || errors.Is(err, io.EOF) != (test.reply == nil) {
					t.Error(err)
				}
			})
			if !slices.ContainsFunc(logs, func(v transferLog) bool { return v.Event == diag.Send && v.Reason == test.reason && !v.Published }) {
				t.Error(logs)
			}
		})
	}
}

func TestTransferDiagnosticsAfterPublication(t *testing.T) {
	f := newBatchFixture(t)
	logs := transferLogs(t, func() {
		c, done := f.connect(false)
		head, err := files.Metadata("privateMarker", 0)
		must(t, err)
		_, err = c.Write(fileOffer(head))
		must(t, err)
		if !accepted(c) {
			t.Fatal("refused")
		}
		digest := sha256.Sum256(nil)
		_, err = c.Write(digest[:])
		must(t, err)
		c.Close()
		if <-done == nil {
			t.Fatal("delivered receipt to closed peer")
		}
	})
	if !slices.ContainsFunc(logs, func(v transferLog) bool {
		return v.Event == diag.Inbox && v.Published && v.Stage == "receipt_write" && v.Reason == "receipt_lost"
	}) {
		t.Error(logs)
	}
	_, err := os.Stat(filepath.Join(f.dir, "privateMarker"))
	must(t, err)
}

func TestTransferDiagnosticsPairConfirmation(t *testing.T) {
	for _, allow := range []bool{false, true} {
		f := newBatchFixture(t)
		i, err := f.d.invite(&net.IPNet{IP: net.IPv4(127, 0, 0, 1), Mask: net.CIDRMask(8, 32)})
		must(t, err)
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		logs := transferLogs(t, func() {
			done := make(chan error, 1)
			go func() {
				_, err := f.d.pair(ctx, i, func(context.Context, string, string) api.PairDecision { return api.PairDecision{Allow: allow} })
				done <- err
			}()
			c, err := tls.Dial("tcp", i.Addr().String(), &tls.Config{InsecureSkipVerify: true, Certificates: []tls.Certificate{f.sender}})
			must(t, err)
			_, err = c.Write(append(i.token[:], 1, 'A'))
			must(t, err)
			_, err = io.ReadFull(c, make([]byte, 6))
			must(t, err)
			c.Close()
			err = <-done
			diag.Begin(diag.Pair, 0, 0).End(err)
			if err == nil || err.Error() != errPairCanceled.Error() || errors.Is(err, io.EOF) != allow || !allow && !errors.Is(err, errPairCanceled) {
				t.Error(err)
			}
		})
		if !slices.ContainsFunc(logs, func(v transferLog) bool {
			return v.Event == diag.Pair && v.Stage == "confirm" && (allow && v.Status == "failed" && slices.Contains(v.Cause, "eof") || !allow && v.Status == "cancelled")
		}) {
			t.Error(logs)
		}
	}
}

func TestTransferDiagnosticsJobRecovery(t *testing.T) {
	e, p, phone := tailFixture(t)
	file := api.File{Path: filepath.Join(t.TempDir(), "privateMarker")}
	must(t, os.WriteFile(file.Path, nil, 0600))
	const trace = 987654
	logs := transferLogs(t, func() {
		deadline := time.Now().Add(5 * time.Second)
		open := func() *tls.Conn {
			t.Helper()
			server, client := net.Pipe()
			t.Cleanup(func() { client.Close() })
			go e.serveTail(server)
			c := tls.Client(client, &tls.Config{Certificates: []tls.Certificate{phone}, NextProtos: []string{phoneDataALPN}, InsecureSkipVerify: true})
			must(t, c.SetDeadline(deadline))
			_, err := c.Write(controlFrame{typ: frameOpen, code: tailStandby, caps: capBatch | requiredCaps(tailStandby)}.encode())
			must(t, err)
			if !testReady(c) || !expectStandby(c, frameOffer, tailUpload) {
				t.Fatal("missing standby or transfer offer")
			}
			_, err = c.Write(standbyBytes(frameAccept, tailUpload))
			must(t, err)
			return c
		}
		id, err := e.SubmitBatch(p.Pin, api.Batch{Kind: api.Send, Files: []api.File{file, file}, DiagnosticTrace: trace})
		must(t, err)
		var token [16]byte
		var digest [32]byte
		for i := range 2 {
			c := open()
			header, err := readOfferKind(c)
			must(t, err)
			m, err := readManifest(c, header)
			must(t, err)
			if m.index != i {
				t.Fatal("payload replayed")
			}
			_, err = io.ReadFull(c, token[:])
			must(t, err)
			if i == 1 {
				_, err = c.Write([]byte{receiverBusy})
				must(t, err)
				break
			}
			_, err = c.Write([]byte{1})
			must(t, err)
			_, err = io.ReadFull(c, digest[:])
			must(t, err)
			c.NetConn().Close()
			query := open()
			var lookup [51]byte
			_, err = io.ReadFull(query, lookup[:])
			must(t, err)
			if !bytes.Equal(lookup[:3], []byte{offerReceipt, 0, 0}) || !bytes.Equal(lookup[3:19], token[:]) || !bytes.Equal(lookup[19:], digest[:]) {
				t.Fatal("incorrect recovery query")
			}
			var receipts savedReceipts
			must(t, receipts.confirm(query, p.Pin, nil, digest, "privateMarker"))
		}
		for {
			job, err := e.Job(id, 0)
			must(t, err)
			if job.Done {
				if job.ErrorCode != "TRANSFER_FAILED" || len(job.Results) != 2 || job.Results[0].Status != confirmed || job.Results[1].Status != failed {
					t.Fatal(job.ErrorCode)
				}
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("job stuck")
			}
			time.Sleep(time.Millisecond)
		}
		e.Close()
	})
	var task, peer uint32
	var lost, recovered, terminal bool
	for _, row := range logs {
		if row.Event == "peer.environment" {
			if peer != 0 || row.PeerOS != "android" || row.PeerRef == 0 {
				t.Fatal("missing or duplicate peer environment", logs)
			}
			peer = row.PeerRef
		}
		if row.Event != diag.Send && row.Event != diag.Receipt {
			continue
		}
		if task == 0 {
			task = row.Task
		}
		if task == 0 || row.Task != task || row.Trace != trace || peer == 0 || row.PeerRef != peer || row.PeerOS != "" {
			t.Fatal("unrelated receipt events", logs)
		}
		switch row.Reason {
		case "receipt_lost":
			lost = row.Event == diag.Receipt
		case "recovered":
			recovered = row.Event == diag.Receipt && row.Published
		case "receiver_busy":
			terminal = row.Event == diag.Send && row.Completed == 1 && row.ItemIndex == 2 && row.OfferCode == 5
		}
	}
	if !lost || !recovered || !terminal {
		t.Fatal(logs)
	}
}

func TestTransferDiagnosticsManualConfirmation(t *testing.T) {
	for _, test := range []struct {
		reason string
		cause  error
	}{
		{"transport", io.EOF}, {"timeout", context.DeadlineExceeded}, {"cancelled", context.Canceled},
	} {
		t.Run(test.reason, func(t *testing.T) {
			a, b := net.Pipe()
			defer a.Close()
			defer b.Close()
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			switch test.cause {
			case io.EOF:
				b.Close()
			case context.Canceled:
				cancel()
			case context.DeadlineExceeded:
				var stop context.CancelFunc
				ctx, stop = context.WithDeadline(ctx, time.Now().Add(-time.Second))
				defer stop()
			}
			err := approveManual(ctx, a, &device{}, "", func(wait context.Context, _, _ string) api.PairDecision {
				<-wait.Done()
				return api.PairDecision{}
			})
			var failure *transferFailure
			if !errors.Is(err, test.cause) || !errors.Is(err, errPairCanceled) || !errors.As(err, &failure) || failure.detail.Reason != test.reason {
				t.Fatal(err)
			}
		})
	}
}

func TestInvalidPairReplyIsNotUserCancellation(t *testing.T) {
	for _, reply := range []byte{0, 255} {
		a, b := net.Pipe()
		go func() { defer b.Close(); _, _ = b.Write([]byte{reply}) }()
		logs := transferLogs(t, func() {
			defer a.Close()
			diag.Begin(diag.Pair, 0, 0).End(readPairApproval(t.Context(), a))
		})
		if !slices.ContainsFunc(logs, func(v transferLog) bool {
			return v.Event == diag.Pair && v.Stage == "confirm" && v.Status == "failed" && v.Reason == "protocol_mismatch"
		}) {
			t.Error("incorrect response diagnosis", logs)
		}
	}
}

func TestClipHandshakePreservesEOFAndCapabilityMismatch(t *testing.T) {
	logs := transferLogs(t, func() {
		for _, data := range [][]byte{nil, controlFrame{typ: frameReady}.encode()} {
			c := &channel{}
			err := c.readReady(bytes.NewReader(data), controlFrame{typ: frameOpen, code: 0x43, caps: capClip, required: capClip}, linkALPN)
			if err == nil {
				t.Fatal("accepted missing clipboard capability")
			}
			clipOpenFailure(t.Context(), "privateMarker", false, &clipHandshakeError{err})
		}
	})
	for _, test := range []struct{ cause, reason string }{{"eof", ""}, {"", "protocol_mismatch"}} {
		if !slices.ContainsFunc(logs, func(v transferLog) bool {
			return v.Event == diag.ClipChannel && v.Stage == "handshake" && v.Reason == test.reason && (test.cause == "" || slices.Contains(v.Cause, test.cause))
		}) {
			t.Error("ambiguous clipboard failure", logs)
		}
	}
}

func TestMissingLANPairRecordKeepsStorageFailure(t *testing.T) {
	pin := strings.Repeat("a", 64)
	c := &controller{ctx: t.Context(), phone: device{Pin: pin, Port: 8080}}
	e := &Engine{d: newTestDesktop(t), phones: map[string]*controller{pin: c}}
	logs := transferLogs(t, func() {
		if !errors.Is(e.saveLANLocked(c, c.phone, c.phone), errUnknown) {
			t.Fatal("unexpected public error")
		}
	})
	if !slices.ContainsFunc(logs, func(v transferLog) bool {
		return v.Event == diag.Listener && v.Stage == "persist_endpoint" && slices.Contains(v.Cause, "not_found")
	}) {
		t.Fatal("lost LAN endpoint cause")
	}
}

func TestPeerEnvironmentNeedsActivity(t *testing.T) {
	d := newTestDesktop(t)
	p := device{Pin: fingerprint([]byte("guest")), Name: "privateMarker", Computer: true}
	must(t, d.save(p))
	ctx := t.Context()
	e := &Engine{d: d, ctx: ctx, phones: map[string]*controller{p.Pin: {phone: p, ctx: ctx}}}
	logs := transferLogs(t, func() {
		_, err := e.Snapshot()
		must(t, err)
		e.rememberComputerOS(ctx, p.Pin, "windows")
		p.diagnosticPeer()
		e.rememberComputerOS(ctx, p.Pin, "windows")
		e.rememberComputerOS(ctx, p.Pin, "macos")
	})
	var platforms []string
	for _, row := range logs {
		if row.Event == "peer.environment" {
			platforms = append(platforms, row.PeerOS)
		}
	}
	if !slices.Equal(platforms, []string{"windows", "macos"}) {
		t.Fatal(platforms)
	}
}

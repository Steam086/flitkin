package core

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"flitkin/internal/api"
	"flitkin/internal/diag"
	fileops "flitkin/internal/files"
	"flitkin/internal/i18n"
)

func (d *desktop) quietInbox(ctx context.Context, p device, target route, kind byte, focus <-chan struct{}, health *inboxHealth, ready func(), saved func(transfer)) error {
	if health.adaptive {
		d.standbys.Store(p.Pin, health)
		defer d.standbys.CompareAndDelete(p.Pin, health)
	}
	var spare browseStandby
	defer spare.close()
	for ctx.Err() == nil && d.paired(p.Pin) {
		c, err := d.open(ctx, p.Pin, target, kind)
		if err != nil {
			return err
		}
		if !health.accept(c) {
			c.Close()
			return errors.New(i18n.Wire("inbox.unconfirmed"))
		}
		select {
		case <-focus:
		default:
		}
		ready()
		d.allowConcurrentBrowsing(ctx, ctx, c, p, saved, &spare)
		err = d.readOffer(ctx, c, p, "", saved, focus, ready, health)
		c.Close()
		if err != nil {
			return err
		}
	}
	return ctx.Err()
}

func (d *desktop) quietOffer(ctx context.Context, c net.Conn, p device, dir string, saved func(transfer)) error {
	return d.focusedOffer(ctx, c, p, dir, saved, nil, nil)
}

const (
	idleCheckInterval = time.Minute
	awakeInterval     = 30 * time.Second
)

type inboxHealth struct {
	adaptive, asleep, screen bool
	transfers                atomic.Int32
	lastTraffic              atomic.Pointer[time.Time]
}

func (h *inboxHealth) next(now time.Time) time.Duration {
	if !h.adaptive || h.asleep {
		return idleCheckInterval
	}
	if h.transfers.Load() > 0 {
		return awakeInterval
	}
	if t := h.lastTraffic.Load(); t != nil && now.Sub(*t) < awakeInterval {
		return awakeInterval - now.Sub(*t)
	}
	return 0
}

func (d *desktop) lanSend(pin string) func(bool) {
	h, ok := d.standbys.Load(pin)
	if !ok {
		return func(bool) {}
	}
	owner := h.(*inboxHealth)
	owner.transfers.Add(1)
	return func(success bool) {
		if success {
			now := time.Now()
			owner.lastTraffic.Store(&now)
		}
		owner.transfers.Add(-1)
	}
}

var errReceiveChecksum = errors.New(i18n.Wire("file.checksum"))

var errReceiveSpace = errors.New(i18n.Wire("inbox.noSpace"))

func waitInboxFrame(c net.Conn, read <-chan error, focus <-chan struct{}, deadline *time.Time, health *inboxHealth) error {
	if focus == nil || !deadline.IsZero() {
		return <-read
	}
	var tick <-chan time.Time
	interval := idleCheckInterval
	if health.adaptive && !health.asleep {
		interval = awakeInterval
	}
	for {
		if !health.screen || !health.asleep {
			tick = time.After(interval)
		}
		select {
		case err := <-read:
			return err
		case <-focus:
		case <-tick:
			if health.adaptive && !health.asleep {
				if interval = health.next(time.Now()); interval > 0 {
					continue
				}
			}
		}
		break
	}
	select {
	case err := <-read:
		return err
	default:
	}
	*deadline = time.Now().Add(focusTimeout)
	if err := c.SetDeadline(*deadline); err != nil {
		return err
	}
	if err := writeStandby(c, framePing, 0); err != nil {
		return err
	}
	return <-read
}

func (d *desktop) focusedOffer(ctx context.Context, c net.Conn, p device, dir string, saved func(transfer), focus <-chan struct{}, verified func()) error {
	return d.readOffer(ctx, c, p, dir, saved, focus, verified, &inboxHealth{})
}

func (d *desktop) readOffer(ctx context.Context, c net.Conn, p device, dir string, saved func(transfer), focus <-chan struct{}, verified func(), health *inboxHealth) error {
	if err := c.SetDeadline(time.Time{}); err != nil {
		return err
	}
	var offer standbyFrame
	read := make(chan error, 1)
	var deadline time.Time
	var reportedDuringPing bool
	for {
		go func() {
			defer diag.Catch()
			var err error
			offer, err = readStandby(c)
			read <- err
		}()
		if err := waitInboxFrame(c, read, focus, &deadline, health); err != nil {
			return err
		}
		if health.screen && offer.typ == frameScreen {
			health.asleep = offer.code == screenSleep
			reportedDuringPing = !deadline.IsZero()
			if !health.asleep {
				if deadline.IsZero() {
					c.SetWriteDeadline(time.Now().Add(focusTimeout))
				}
				if err := writeStandby(c, frameScreenAck, screenActive); err != nil {
					return err
				}
				c.SetWriteDeadline(deadline)
			}
			if verified != nil {
				verified()
			}
			continue
		}
		if !deadline.IsZero() && offer.typ == frameStatus && health.adaptive {
			if !reportedDuringPing {
				health.asleep = offer.state&stateAsleep != 0
			}
			continue
		}
		if !deadline.IsZero() && offer.typ == framePong {
			reportedDuringPing = false
			if err := c.SetDeadline(time.Time{}); err != nil {
				return err
			}
			deadline = time.Time{}
			select {
			case <-focus:
			default:
			}
			if verified != nil {
				verified()
			}
			continue
		}
		if offer.typ == frameOffer {
			break
		}
		if offer.typ != framePing {
			return errUnknown
		}
		if deadline.IsZero() {
			c.SetWriteDeadline(time.Now().Add(2 * time.Second))
		}
		if err := writeStandby(c, framePong, 0); err != nil {
			return err
		}
		c.SetWriteDeadline(deadline)
		if deadline.IsZero() && verified != nil {
			verified()
		}
	}
	if err := c.SetDeadline(time.Time{}); err != nil {
		return err
	}
	if offer.code == browseOffer {
		return d.browse(ctx, c, p, false)
	}
	if offer.code != tailUpload {
		return errors.New(i18n.Wire("inbox.standbyLost"))
	}
	return d.receive(ctx, c, p, dir, saved)
}

func (d *desktop) watchInbox(ctx, network context.Context, p device, routes <-chan inboxTarget, saved func(transfer)) {
	for ctx.Err() == nil {
		var target inboxTarget
		select {
		case <-ctx.Done():
			return
		case target = <-routes:
		}
		d.serveInboxTarget(network, target, p, saved)
		if !d.paired(p.Pin) {
			return
		}
	}
}

func (d *desktop) serveInboxTarget(ctx context.Context, target inboxTarget, p device, saved func(transfer)) {
	var spare browseStandby
	defer spare.close()
	for target.idle.Err() == nil {
		opened, err := d.inboxAttempt(ctx, target, p, saved, &spare)
		if !opened {
			break
		}
		if err != nil {
			select {
			case <-target.idle.Done():
			case <-time.After(2 * time.Second):
			}
		}
		if !d.paired(p.Pin) {
			return
		}
	}
}

// The receiver owns one extra slot across successive offers. A claimed request
// keeps its grant and deadline even after a new primary takes over standby duty.
type browseStandby struct {
	cancel  context.CancelFunc
	slot    chan struct{}
	workers sync.WaitGroup
}

func (s *browseStandby) retire() {
	if s.cancel != nil {
		s.cancel()
		s.cancel = nil
	}
}

func (s *browseStandby) close() {
	s.retire()
	s.workers.Wait()
}

const downloadStandbyDelay = 250 * time.Millisecond

func (d *desktop) allowConcurrentBrowsing(ctx, routeCtx context.Context, c *channel, p device, saved func(transfer), spare *browseStandby) {
	spare.retire()
	c.onTransfer = func(request context.Context, op byte) {
		if spare.cancel != nil {
			return
		}
		if spare.slot == nil {
			spare.slot = make(chan struct{}, 1)
		}
		lifetime := request
		if op == streamFile {
			lifetime = routeCtx
		}
		idle, cancel := context.WithCancel(lifetime)
		spare.cancel = cancel
		target := inboxTarget{route: c.route, idle: idle, supplemental: true}
		spare.workers.Go(func() {
			defer diag.Catch()
			if op != streamFile {
				select {
				case <-idle.Done():
					return
				case <-time.After(downloadStandbyDelay):
				}
			}
			select {
			case <-idle.Done():
				return
			case spare.slot <- struct{}{}:
				defer func() { <-spare.slot }()
				d.serveInboxTarget(ctx, target, p, saved)
			}
		})
	}
}

func (d *desktop) inboxAttempt(ctx context.Context, target inboxTarget, p device, saved func(transfer), spare *browseStandby) (bool, error) {
	attempt, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(target.idle, cancel)
	defer stop()
	c, err := d.open(attempt, p.Pin, target.route, tailStandby)
	if err != nil {
		return false, err
	}
	defer c.Close()
	if !target.supplemental {
		d.allowConcurrentBrowsing(ctx, target.idle, c, p, saved, spare)
	}
	return true, d.acceptOffer(attempt, c, p, "", saved, stop)
}

func (d *desktop) acceptOffer(ctx context.Context, c net.Conn, p device, dir string, saved func(transfer), claim func() bool) error {
	for {
		c.SetReadDeadline(time.Now().Add(30 * time.Second))
		offer, err := readStandby(c)
		if errors.Is(err, os.ErrDeadlineExceeded) {
			c.SetWriteDeadline(time.Now().Add(6 * time.Second))
			if err = writeStandby(c, framePing, 0); err != nil {
				return err
			}
			continue
		}
		if err != nil {
			return err
		}
		if offer.typ == framePong {
			continue
		}
		if offer.typ != frameOffer {
			return errUnknown
		}
		if claim != nil && !claim() {
			return context.Canceled
		}
		if offer.code == browseOffer {
			return d.browse(ctx, c, p, false)
		}
		if offer.code != tailUpload {
			return errors.New(i18n.Wire("job.invalid"))
		}
		return d.receive(ctx, c, p, dir, saved)
	}
}

func publishDownload(target folderTarget, temp, name string, verified os.FileInfo) (string, error) {
	if err := target.checkDirectory(errPath); err != nil {
		return "", err
	}
	if !filepath.IsLocal(name) || fileops.ValidateName(name, fileops.MaxNameBytes) != nil {
		return "", errPath
	}
	staged, err := target.root.Lstat(temp)
	if err != nil || !fileops.SameSource(verified, staged) {
		return "", transferProblem("publish_identity", "identity_changed", errManifest, err)
	}
	for n := 0; n < 10000; n++ {
		actual := name
		if n > 0 {
			actual = numberedName(name, fmt.Sprintf(" (%d)", n))
		}
		err := target.root.Link(temp, actual)
		if !errors.Is(err, os.ErrExist) {
			return filepath.Join(target.dir, actual), atStage("publish_link", err)
		}
	}
	return "", errors.New(i18n.Wire("file.collisions"))
}

func (d *desktop) receive(ctx context.Context, c net.Conn, p device, dir string, saved func(transfer)) error {
	return d.receiveVia(ctx, c, p, dir, i18n.Wire("route.lan"), saved)
}

type incomingFile struct {
	pin, via  string
	remaining atomic.Int64
}

// Include reservations made during the disk query, even if already completed.
type diskBudget struct {
	free, pending, admitted uint64
}

func (d *desktop) downloadBudget() diskBudget {
	d.reserveMu.Lock()
	defer d.reserveMu.Unlock()
	b := diskBudget{admitted: d.admitted}
	d.incoming.Range(func(key, _ any) bool {
		b.pending += uint64(key.(*incomingFile).remaining.Load())
		return true
	})
	return b
}

func (d *desktop) reserveDownload(b diskBudget, file *incomingFile, size int64) error {
	d.reserveMu.Lock()
	defer d.reserveMu.Unlock()
	if b.free < uint64(size)+(64<<20)+b.pending+(d.admitted-b.admitted) {
		return errReceiveSpace
	}
	d.admitted += uint64(size)
	file.remaining.Store(size)
	d.incoming.Store(file, struct{}{})
	return nil
}

type payloadReader struct{ net.Conn }

func (r payloadReader) Read(b []byte) (int, error) {
	if err := r.SetReadDeadline(time.Now().Add(transferStall)); err != nil {
		return 0, err
	}
	return r.Conn.Read(b)
}

func (d *desktop) receiveVia(ctx context.Context, c net.Conn, p device, dir, via string, saved func(transfer)) (result error) {
	task := diag.BeginPeerContext(ctx, diag.Inbox, 0, 0, p.diagnosticPeer())
	ctx = diag.WithTask(ctx, task)
	var received int
	var size int64
	defer func() {
		var code string
		var failure *transferFailure
		switch {
		case errors.As(result, &failure) && failure.detail.Published:
			code = "RECEIPT_UNCERTAIN"
			task.Warn(diag.Receipt, result, diag.Detail{Completed: received})
		case inboxUnavailable(result):
			code = "INBOX_UNWRITABLE"
		case errors.Is(result, errReceiveSpace):
			code = "INSUFFICIENT_SPACE"
		case errors.Is(result, errReceiveChecksum):
			code = "CHECKSUM_MISMATCH"
		case errors.Is(result, context.Canceled):
			code = "CANCELLED"
		}
		task.Finish(result, code, received, size)
	}()
	onSaved := func(item transfer) {
		received++
		size += item.Size
		if saved != nil {
			saved(item)
		}
	}
	if dir == "" {
		dir = d.inboxDir()
	}
	d.receiving.RLock()
	defer d.receiving.RUnlock()
	var batch incomingBatch
	for {
		err := d.receiveOne(ctx, c, p, dir, via, nil, onSaved, nil, nil, &batch)
		if err != nil || !batch.more {
			d.arrivals.end(&batch, err)
			return err
		}
	}
}

type incomingBatch struct {
	run  *inboxRun
	more bool
	id   [16]byte
	next int
}

func (d *desktop) receiveSelected(ctx context.Context, c net.Conn, p device, dir, via string, selected *api.FolderItem, saved func(transfer), update progress, root *os.Root) error {
	d.receiving.RLock()
	defer d.receiving.RUnlock()
	return d.receiveOne(ctx, c, p, dir, via, selected, saved, update, root, nil)
}

func (d *desktop) receiveOne(ctx context.Context, c net.Conn, p device, dir, via string, selected *api.FolderItem, saved func(transfer), update progress, root *os.Root, batch *incomingBatch) error {
	renew := func() { c.SetDeadline(time.Now().Add(transferStall)) }
	renew()
	extended := batch != nil && batchWire(c)
	continuation := extended && batch.more
	if !continuation {
		var err error
		if selected != nil {
			_, err = c.Write([]byte{1})
		} else {
			err = offerReply(c, tailUpload)
		}
		if err != nil {
			return atStage("offer_write", err)
		}
	}
	kind, err := readOfferKind(c)
	if err != nil {
		return atStage("offer_read", err)
	}
	if continuation && kind != offerBatch || selected != nil && kind != offerFile {
		return errManifest
	}
	if extended && kind == offerReceipt {
		if ctx.Err() != nil || p.expired() || !d.paired(p.Pin) {
			return errUnknown
		}
		return d.receipts.answer(ctx, c, p.Pin)
	}
	if kind == offerText || kind == offerPNG {
		var size uint32
		if err := binary.Read(c, binary.BigEndian, &size); err != nil {
			return err
		}
		return d.receiveClipboard(ctx, c, p, int64(size), kind == offerPNG)
	}
	m, err := readManifest(c, kind)
	if err != nil {
		return atStage("offer_read", err)
	}
	if selected != nil && (m.items[0].Name != selected.Name || m.items[0].Size != selected.Size) {
		return errManifest
	}
	var token *[16]byte
	if extended {
		if continuation && (m.id != batch.id || m.index != batch.next) {
			return errManifest
		}
		token = new([16]byte)
		if _, err = io.ReadFull(c, token[:]); err != nil {
			return atStage("offer_read", err)
		}
		batch.id, batch.next, batch.more = m.id, m.index+1, m.index+1 < m.count
	}
	current, err := d.readPair(p.Pin)
	if err != nil || current.Expires != p.Expires {
		return errUnknown
	}
	c.SetDeadline(time.Now().Add(fileOfferWait + approvalGrace))
	code := d.requests.authorize(ctx, current, m)
	asked := code == needsApproval
	if asked {
		code, err = d.requests.ask(ctx, c, current, m.items)
		if err != nil {
			return atStage("approval_read", err)
		}
	}
	if code != 1 {
		failure := approvalFailure(code, errors.New(i18n.Wire("inbox.declined")))
		if ctx.Err() != nil {
			failure.detail.Reason = "cancelled"
		} else if !asked {
			failure.detail.Reason = "offer_invalid"
		}
		task := diag.FromContext(ctx)
		permission := "ACCESS_DENIED"
		switch code {
		case receiverBusy:
			permission = "BUSY"
		case timedOut:
			permission = "OFFER_EXPIRED"
		}
		task.Warn(diag.Permission, api.Fail(permission, ""), failure.detail)
		if _, err := c.Write([]byte{code}); err != nil {
			task.Warn(diag.Permission, err, diag.Detail{Stage: "approval_write", OfferCode: int(code)})
		}
		return failure
	}
	renew()
	if ctx.Err() != nil || current.expired() {
		return errUnknown
	}
	name, size := m.items[m.index].Name, m.items[m.index].Size
	var batchID string
	if batch != nil {
		run := d.arrivals.start(m, current.Name, batch)
		batch.run = run
		batchID = run.info.ID
		update = run.progress
		record := saved
		saved = func(r transfer) {
			d.arrivals.saved(run, r)
			record(r)
		}
	}
	inbox := root == nil
	target := folderTarget{root: root, dir: dir}
	resume := extended && size >= api.ResumeMin
	if resume && current.Expires == 0 {
		_, err = d.receivePart(ctx, c, p, target, via, m.items[m.index], p.Pin+"-inbox", dir, token, batchID, update, func(r transfer) {
			saved(r)
			d.requests.advance(ctx, current, m)
		})
		return err
	}
	prepared, err := d.prepareDownload(ctx, target, m.items[m.index], "", "", 0)
	if err != nil {
		return err
	}
	defer prepared.close(d)
	target = prepared.target
	tmp, f := prepared.tmp, prepared.file
	activity := &incomingFile{pin: p.Pin, via: via}
	if err := d.reserveDownload(prepared.budget, activity, size); err != nil {
		return err
	}
	defer d.incoming.Delete(activity)
	started := time.Now()
	ready := []byte{1}
	if resume {
		ready = binary.BigEndian.AppendUint64(ready, 0)
	}
	if _, err = c.Write(ready); err != nil {
		return atStage("approval_write", err)
	}
	hash := sha256.New()
	_, _, err = readBody(c, f, hash, size, false, func(left int64) {
		activity.remaining.Store(left)
		if update != nil {
			update(size-left, size)
		}
	})
	if err != nil {
		return err
	}
	renew()
	var digest [32]byte
	if _, err = io.ReadFull(c, digest[:]); err != nil {
		return atStage("digest_read", err)
	}
	if !bytes.Equal(digest[:], hash.Sum(nil)) {
		return transferProblem("verify", "digest_mismatch", errReceiveChecksum, nil)
	}
	if err = f.Sync(); err != nil {
		return atStage("stage_sync", err)
	}
	verified, err := f.Stat()
	if err != nil {
		return atStage("stage_stat", err)
	}
	if verified.Size() != size {
		return errManifest
	}
	prepared.file = nil
	if err = f.Close(); err != nil {
		return atStage("stage_close", err)
	}
	var path string
	if inbox {
		path, err = d.publish(ctx, p, target, tmp, name, verified)
	} else {
		err = d.commitFolder(ctx, p, target, via == "Tailscale", func() error {
			if !filepath.IsLocal(name) {
				return errPath
			}
			now, err := root.Lstat(tmp)
			if err != nil || !fileops.SameSource(verified, now) {
				return transferProblem("publish_identity", "identity_changed", errManifest, err)
			}
			return atStage("publish_link", root.Link(tmp, name))
		})
		path = filepath.Join(dir, name)
	}
	if err != nil {
		return atStage("publish", err)
	}
	r := transfer{BatchID: batchID, Route: via, Direction: received, At: time.Now(), Path: path, Name: filepath.Base(path), Peer: d.latest(p).Name, Pin: p.Pin, Size: size, Status: confirmed,
		ElapsedMillis: time.Since(started).Milliseconds()}
	r.saveErr = d.saveTransfer(&r)
	saved(r)
	d.requests.advance(ctx, current, m)
	return d.receipts.confirm(c, p.Pin, token, digest, r.Name)
}

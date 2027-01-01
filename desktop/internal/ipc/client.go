package ipc

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"sync"
	"time"

	"flitkin/internal/api"
	"flitkin/internal/diag"
	"flitkin/internal/i18n"
)

type Client struct{ path string }

var _ api.Service = (*Client)(nil)

func New(dir string) (*Client, error) {
	path, err := endpoint(dir)
	if err != nil {
		return nil, err
	}
	return &Client{path}, nil
}

type connection struct {
	net.Conn
	decoder *json.Decoder
	stop    func() bool
	request diag.Task
	detail  diag.Detail
}

func (c *connection) Close() error { c.stop(); return c.Conn.Close() }

func (c *connection) read() (response, error) {
	var r response
	err := c.decoder.Decode(&r)
	if err == nil && r.Error != "" {
		if r.ErrorCode == "" {
			r.ErrorCode = "REQUEST_FAILED"
		}
		err = api.Fail(r.ErrorCode, r.Error)
	}
	if err == nil && r.State != nil {
		// The server releases the snapshot session before closing. A restart or
		// update issued as soon as the JSON arrives can otherwise see BUSY.
		_, err = io.Copy(io.Discard, c.Conn)
	}
	if c.request.Trace() != 0 {
		c.request.FinishDetail(err, "", c.detail)
		c.request = diag.Task{}
	}
	return r, err
}

func (cl *Client) open(ctx context.Context, q request) (*connection, error) {
	var task diag.Task
	var detail diag.Detail
	if stage := q.stage(); stage != "" {
		task = diag.BeginContext(ctx, diag.IPC, 0, 0)
		q.Trace = task.Trace()
		detail = diag.Detail{Stage: stage, PeerRef: diag.Peer(q.Pin)}
	}
	d := net.Dialer{Timeout: time.Second}
	raw, err := d.DialContext(ctx, "unix", cl.path)
	if err != nil {
		task.FinishDetail(err, "", diag.Detail{Stage: "dial", TimeoutMS: 1000})
		return nil, err
	}
	c := &connection{request: task, detail: detail, Conn: raw, decoder: json.NewDecoder(raw), stop: context.AfterFunc(ctx, func() { raw.Close() })}
	timeout := 10 * time.Second
	if q.Op == "clip-action" {
		timeout = 15 * time.Second
	}
	c.SetDeadline(time.Now().Add(timeout))
	if err = json.NewEncoder(c).Encode(q); err != nil {
		task.FinishDetail(err, "", diag.Detail{Stage: "write"})
		c.Close()
		return nil, err
	}
	return c, nil
}

func (cl *Client) call(q request) (response, error) {
	return cl.callContext(context.Background(), q)
}

func (cl *Client) callContext(ctx context.Context, q request) (response, error) {
	c, err := cl.open(ctx, q)
	if err != nil {
		return response{}, err
	}
	defer c.Close()
	return c.read()
}

func (cl *Client) CheckpointDiagnostics() error {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	c, err := cl.open(ctx, request{Op: "diagnostics-checkpoint"})
	if err != nil {
		return err
	}
	defer c.Close()
	_, err = c.read()
	return err
}

func (cl *Client) SetInbox(path string) error {
	_, err := cl.call(request{Op: "set-inbox", Text: path})
	return err
}

func (cl *Client) SetAlias(name, pin string) error {
	_, err := cl.call(request{Op: "alias", Name: name, Pin: pin})
	return err
}

func (cl *Client) Snapshot() (api.Snapshot, error) {
	return cl.SnapshotContext(context.Background())
}

func (cl *Client) SnapshotContext(ctx context.Context) (api.Snapshot, error) {
	r, err := cl.callContext(ctx, request{Op: "snapshot"})
	if ctx.Err() != nil {
		return api.Snapshot{}, ctx.Err()
	}
	if err != nil {
		return api.Snapshot{}, err
	}
	if r.State == nil {
		return api.Snapshot{}, i18n.Error("daemon.invalid")
	}
	return *r.State, nil
}

func (cl *Client) RestartDaemon(ctx context.Context, instance string) (api.Snapshot, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	c, err := cl.open(ctx, request{Op: api.RestartDaemon, ID: instance})
	if err != nil {
		return api.Snapshot{}, err
	}
	_, err = c.read()
	c.Close()
	var failure *api.Failure
	if errors.As(err, &failure) {
		return api.Snapshot{}, err
	}
	// A successful exec closes the socket. Only a fresh snapshot proves success.
	for {
		select {
		case <-ctx.Done():
			return api.Snapshot{}, ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
		st, err := cl.SnapshotContext(ctx)
		if err == nil && st.DaemonInstance != "" && st.DaemonInstance != instance {
			return st, nil
		}
	}
}

func (cl *Client) RefreshLAN(selected string) error {
	return cl.RefreshLANContext(context.Background(), selected)
}

func (cl *Client) RefreshLANContext(ctx context.Context, selected string) error {
	_, err := cl.callContext(ctx, request{Op: "refresh-lan", Pin: selected})
	return err
}

func (cl *Client) Probe(ctx context.Context, pin string) error {
	c, err := cl.open(ctx, request{Op: "probe", Pin: pin})
	if err != nil {
		return err
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(30 * time.Second))
	_, err = c.read()
	return err
}

func (cl *Client) Diagnose(ctx context.Context, pin string, tail bool) (api.Diagnostic, error) {
	c, err := cl.open(ctx, request{Op: "diagnose", Pin: pin, Tail: tail})
	if err != nil {
		return api.Diagnostic{}, err
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(15 * time.Second))
	r, err := c.read()
	if err != nil {
		return api.Diagnostic{}, err
	}
	if r.Diagnostic == nil {
		return api.Diagnostic{}, i18n.Error("daemon.updateFlitKin")
	}
	return *r.Diagnostic, nil
}

func (cl *Client) SetComputerTailIP(ctx context.Context, pin, ip string) error {
	return cl.setComputerAddress(ctx, "computer-tail-ip", pin, ip)
}

func (cl *Client) SetComputerLAN(ctx context.Context, pin, endpoint string) error {
	return cl.setComputerAddress(ctx, "computer-lan", pin, endpoint)
}

func (cl *Client) setComputerAddress(ctx context.Context, op, pin, ip string) error {
	c, err := cl.open(ctx, request{Op: op, Pin: pin, IP: ip})
	if err != nil {
		return err
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(15 * time.Second))
	_, err = c.read()
	return err
}

func (cl *Client) SetRoute(pin, mode string) error {
	_, e := cl.call(request{Op: "route", Pin: pin, Policy: mode})
	return e
}

func (cl *Client) SetTrusted(pin string, trusted bool) error {
	_, err := cl.call(request{Op: "trust", Pin: pin, Allow: trusted})
	return err
}
func (cl *Client) Decide(id string, allow bool) error {
	_, err := cl.call(request{Op: "decide", ID: id, Allow: allow})
	return err
}

func (cl *Client) FolderActivity(pin string, clear bool) ([]api.FolderAccess, error) {
	r, err := cl.call(request{Op: "folder-activity", Pin: pin, Allow: clear})
	return r.Activity, err
}

func (cl *Client) Favorites(ctx context.Context, q api.FavoriteRequest) ([]api.Favorite, error) {
	c, err := cl.open(ctx, request{Op: "favorites", Favorite: &q})
	if err != nil {
		return nil, err
	}
	defer c.Close()
	c.SetReadDeadline(time.Time{})
	r, err := c.read()
	return r.Favorites, err
}

func (cl *Client) Remote(ctx context.Context, pin string, q api.RemoteRequest) (api.FolderPage, error) {
	op := "remote"
	if treeRequest(q) {
		op = "remote-tree"
	}
	c, err := cl.open(ctx, request{Op: op, Pin: pin, Remote: &q})
	if err != nil {
		return api.FolderPage{}, err
	}
	defer c.Close()
	c.SetReadDeadline(time.Time{})
	r, err := c.read()
	if err != nil {
		return api.FolderPage{}, err
	}
	if r.Page == nil {
		return api.FolderPage{}, api.Fail("UNSUPPORTED_CAPABILITY", i18n.Wire("daemon.update"))
	}
	return *r.Page, nil
}

func (cl *Client) StartPlayback(pin string, item api.FolderItem) (api.PlaybackStart, error) {
	r, err := cl.call(request{Op: "playback-start", Pin: pin, Video: &item})
	if err != nil {
		return api.PlaybackStart{}, err
	}
	if r.Playback == nil || r.Playback.Playback.ID == "" || r.Playback.URL == "" {
		return api.PlaybackStart{}, api.Fail("UNSUPPORTED_CAPABILITY", i18n.Wire("daemon.update"))
	}
	return *r.Playback, nil
}

func (cl *Client) StopPlayback(id string) error {
	_, err := cl.call(request{Op: "playback-stop", ID: id})
	return err
}

func (cl *Client) InboxThumbnails(ctx context.Context, id string) ([][]byte, error) {
	r, err := cl.callContext(ctx, request{Op: api.InboxThumbnails, ID: id})
	return r.Thumbnails, err
}

func (cl *Client) Artwork(ctx context.Context, pin string, q api.ArtworkRequest) ([]api.Artwork, error) {
	c, err := cl.open(ctx, request{Op: api.FolderMedia, Pin: pin, Artwork: &q})
	if err != nil {
		return nil, err
	}
	defer c.Close()
	c.SetReadDeadline(time.Now().Add(20 * time.Second))
	r, err := c.read()
	if err != nil {
		return nil, err
	}
	if len(r.Artwork) != len(q.Items) {
		return nil, api.Fail("UNSUPPORTED_CAPABILITY", i18n.Wire("daemon.update"))
	}
	return r.Artwork, nil
}

func (cl *Client) Browse(ctx context.Context, pin string, q api.BrowseRequest) (api.FolderPage, error) {
	c, err := cl.open(ctx, request{Op: "browse", Pin: pin, Browse: &q})
	if err != nil {
		return api.FolderPage{}, err
	}
	defer c.Close()
	c.SetReadDeadline(time.Time{})
	r, err := c.read()
	if err != nil {
		return api.FolderPage{}, err
	}
	if r.Page == nil || (q.Mkdir != "" || q.Upload != "") && r.Page.Saved == "" {
		return api.FolderPage{}, i18n.Error("daemon.updateFlitKin")
	}
	return *r.Page, nil
}

func (cl *Client) Folders(pin string) ([]api.FolderGrant, error) {
	r, err := cl.call(request{Op: "folders", Pin: pin})
	return r.Folders, err
}
func (cl *Client) GrantFolder(pin string, folder api.FolderGrant) error {
	op := "grant-folder"
	if folder.Access != "" {
		op = "grant-folder-write"
	}
	_, err := cl.call(request{Op: op, Pin: pin, Folder: folder})
	return err
}
func (cl *Client) UpdateFolder(pin string, before, after api.FolderGrant) error {
	_, err := cl.call(request{Op: "update-folder", Pin: pin, PreviousFolder: &before, Folder: after})
	if api.Code(err) == "UNSUPPORTED_CAPABILITY" {
		return api.Fail("UNSUPPORTED_CAPABILITY", i18n.Wire("daemon.restart"))
	}
	return err
}
func (cl *Client) RevokeFolder(pin, id string) error {
	_, err := cl.call(request{Op: "revoke-folder", Pin: pin, ID: id})
	return err
}

func (cl *Client) SetImageClipboard(pin string, allow bool) error {
	_, err := cl.call(request{Op: "image-clipboard", Pin: pin, Allow: allow})
	return err
}

func (cl *Client) SetClipboard(pin string, allow bool) error {
	_, err := cl.call(request{Op: "clipboard", Pin: pin, Allow: allow})
	return err
}

func (cl *Client) SendClipboard(ctx context.Context, pin, text string) error {
	c, err := cl.open(ctx, request{Op: "send-clipboard", Pin: pin, Text: text})
	if err != nil {
		return i18n.Error("daemon.unreachable")
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(30 * time.Second))
	r, err := c.read()
	if api.Code(err) == "UNKNOWN_OPERATION" {
		return i18n.Error("daemon.text")
	}
	if err != nil && r.Error == "" {
		return i18n.Error("clipboard.unconfirmed")
	}
	return err
}

func (cl *Client) Rename(pin, name string) error {
	return cl.updateDisplay(request{Op: "rename", Pin: pin, Name: name})
}

func (cl *Client) SetDeviceDisplay(pin, name string, icon api.DeviceIcon) error {
	return cl.updateDisplay(request{Op: "rename-icon", Pin: pin, Name: name, Icon: icon})
}

func (cl *Client) updateDisplay(q request) error {
	_, err := cl.call(q)
	if err != nil && api.Code(err) == "UNKNOWN_OPERATION" {
		return i18n.Error("daemon.rename")
	}
	return err
}

func (cl *Client) Reconnect(pin string) error {
	_, e := cl.call(request{Op: "reconnect", Pin: pin})
	return e
}

func (cl *Client) Forget(pin string) error {
	_, e := cl.call(request{Op: "forget", Pin: pin})
	return e
}

func (cl *Client) Delete(ids []string) (map[string]bool, error) {
	r, e := cl.call(request{Op: "delete", IDs: ids})
	return r.Removed, e
}

func (cl *Client) Submit(pin string, files []api.File, wait bool) (string, error) {
	return cl.submit(request{Op: "submit", Pin: pin, Files: files, Wait: wait})
}

func (cl *Client) Jobs() ([]api.Job, error) {
	r, err := cl.call(request{Op: "jobs"})
	return r.Jobs, err
}
func (cl *Client) SubmitBatch(pin string, b api.Batch) (string, error) {
	op := "submit-batch"
	if treeBatch(b) {
		op = "submit-tree"
	}
	return cl.submit(request{Op: op, Pin: pin, Batch: &b})
}

func (cl *Client) submit(q request) (string, error) {
	r, err := cl.call(q)
	if r.Error == "" && (err != nil || r.ID == "") {
		return "", api.Fail("SUBMISSION_UNKNOWN", i18n.Wire("daemon.jobID"))
	}
	return r.ID, err
}

func (cl *Client) Job(id string, offset int) (api.Job, error) {
	return cl.JobContext(context.Background(), id, offset)
}

func (cl *Client) JobContext(ctx context.Context, id string, offset int) (api.Job, error) {
	r, err := cl.callContext(ctx, request{Op: "job", ID: id, Offset: offset})
	if ctx.Err() != nil {
		return api.Job{}, ctx.Err()
	}
	if err != nil {
		return api.Job{}, err
	}
	if r.Job == nil {
		return api.Job{}, i18n.Error("daemon.job")
	}
	return *r.Job, nil
}

func (cl *Client) Cancel(id string) error {
	_, err := cl.call(request{Op: "cancel", ID: id})
	return err
}

func (cl *Client) Rediscover(ctx context.Context, pin string, show func(api.Nearby)) (api.Device, error) {
	c, err := cl.open(ctx, request{Op: "rediscover", Pin: pin})
	if err != nil {
		return api.Device{}, err
	}
	defer c.Close()
	v, err := c.read()
	if err != nil {
		return api.Device{}, err
	}
	if v.Nearby == nil {
		return api.Device{}, i18n.Error("daemon.updateFlitKin")
	}
	c.SetDeadline(v.Nearby.Until.Add(2 * time.Second))
	if pin == "" && v.Nearby.ReplyID != "" {
		v.Nearby.Reply = func(packet []byte) {
			if len(packet) == api.NearbyReplySize {
				_ = json.NewEncoder(c).Encode(packet)
			}
		}
	}
	show(*v.Nearby)
	r, err := c.read()
	if err != nil {
		return api.Device{}, err
	}
	if r.Device == nil {
		return api.Device{}, i18n.Error("daemon.reconnect")
	}
	return *r.Device, nil
}

func (cl *Client) Pair(ctx context.Context, req api.PairRequest, show func(api.Invite), confirm api.ConfirmPair) (api.Device, error) {
	op := "pair-trust"
	if req.Discover {
		op = "pair-local"
	}
	return cl.pair(ctx, request{Op: op, IP: req.IP, Dual: req.Dual, Bluetooth: req.Discover && req.Bluetooth, Phones: req.Discover && req.PhoneRequests != nil}, req.PhoneRequests, show, confirm)
}

func (cl *Client) Join(ctx context.Context, req api.JoinRequest, confirm api.ConfirmPair) (api.Device, error) {
	op := "join-trust"
	if req.LocalID != "" {
		op = "join-local"
	}
	return cl.pair(ctx, request{Op: op, Join: &req}, nil, nil, confirm)
}

func (cl *Client) pair(ctx context.Context, q request, phones <-chan string, show func(api.Invite), confirm api.ConfirmPair) (api.Device, error) {
	c, err := cl.open(ctx, q)
	if err != nil {
		return api.Device{}, err
	}
	defer c.Close()
	var stopRequests func()
	if q.Phones {
		done, stopped := make(chan struct{}), make(chan struct{})
		stopRequests = sync.OnceFunc(func() { close(done); <-stopped })
		defer stopRequests()
		go func() {
			defer close(stopped)
			defer diag.Catch()
			for {
				select {
				case <-done:
					return
				case id, ok := <-phones:
					if !ok {
						return
					}
					if json.NewEncoder(c).Encode(request{Op: "invite-phone", ID: id}) != nil {
						c.Close()
						return
					}
				}
			}
		}()
	}
	deadline := time.Now().Add(120 * time.Second)
	if show != nil {
		r, err := c.read()
		if err != nil {
			if q.Op == "pair-local" && api.Code(err) == "UNKNOWN_OPERATION" {
				return api.Device{}, i18n.Error("daemon.nearby")
			}
			return api.Device{}, err
		}
		if r.Invite == nil {
			return api.Device{}, i18n.Error("daemon.invite")
		}
		deadline = r.Invite.Until
		show(*r.Invite)
	}
	c.SetDeadline(deadline.Add(time.Second))
	prompt, err := c.read()
	for err == nil && q.Op == "pair-local" && prompt.Invite != nil {
		show(*prompt.Invite)
		prompt, err = c.read()
	}
	if err != nil {
		if q.Join != nil && api.Code(err) == "UNKNOWN_OPERATION" {
			return api.Device{}, i18n.Error("daemon.code")
		}
		return api.Device{}, err
	}
	if stopRequests != nil {
		stopRequests()
	}
	if prompt.Code == "" || confirm == nil {
		return api.Device{}, i18n.Error("daemon.pairReply")
	}

	wait, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	var result response
	var readErr error
	done := make(chan struct{})
	go func() {
		defer diag.Catch()
		result, readErr = c.read()
		cancel()
		close(done)
	}()
	ok := confirm(wait, prompt.Name, prompt.Code)
	if wait.Err() == nil {
		err = json.NewEncoder(c).Encode(request{Op: "confirm", ID: prompt.Code, Allow: ok.Allow, Trusted: ok.Trusted})
		if err != nil {
			c.Close()
		}
	}
	<-done
	if readErr != nil {
		return api.Device{}, readErr
	}
	if err != nil {
		return api.Device{}, err
	}
	if result.Device == nil || !ok.Allow {
		return api.Device{}, i18n.Error("daemon.pair")
	}
	return *result.Device, nil
}

type remoteShare struct{ *connection }

func (cl *Client) Share(ctx context.Context, q api.ShareRequest) (api.ShareSession, error) {
	c, e := cl.open(ctx, request{Op: "share", Share: &q})
	if e != nil {
		return nil, e
	}
	if _, e = c.read(); e != nil {
		c.Close()
		return nil, e
	}
	return &remoteShare{c}, nil
}

func (s *remoteShare) exchange(q request) (api.ShareState, error) {
	s.SetDeadline(time.Now().Add(2 * time.Second))
	if err := json.NewEncoder(s).Encode(q); err != nil {
		return api.ShareState{}, err
	}
	r, err := s.read()
	if r.Share == nil {
		return api.ShareState{}, err
	}
	return *r.Share, err
}

func (s *remoteShare) Status() (api.ShareState, error) { return s.exchange(request{Op: "status"}) }

func (s *remoteShare) Approve(prompt uint64, allow bool) error {
	_, err := s.exchange(request{Op: "approve", Prompt: prompt, Allow: allow})
	return err
}

func (s *remoteShare) Close() error {
	defer s.connection.Close()
	_, err := s.exchange(request{Op: "close"})
	return err
}

func (cl *Client) Search(ctx context.Context, pin string, q api.RemoteRequest, queries <-chan string, emit func(api.SearchUpdate) error) error {
	c, err := cl.open(ctx, request{Op: api.LiveSearch, Pin: pin, Remote: &q})
	if err != nil {
		return err
	}
	if !c.stop() {
		c.Close()
		return ctx.Err()
	}
	c.SetDeadline(time.Time{})
	ctx, cancel := context.WithCancel(ctx)
	c.stop = context.AfterFunc(ctx, func() {
		c.SetReadDeadline(time.Now().Add(time.Second))
		if err := c.Conn.(*net.UnixConn).CloseWrite(); err != nil {
			c.Conn.Close()
		}
	})
	writerDone := make(chan struct{})
	defer func() {
		cancel()
		c.Close()
		<-writerDone
	}()
	go func() {
		defer diag.Catch()
		defer close(writerDone)
		enc := json.NewEncoder(c)
		for {
			select {
			case <-ctx.Done():
				return
			case query, ok := <-queries:
				if !ok {
					cancel()
					return
				}
				c.SetWriteDeadline(time.Now().Add(10 * time.Second))
				if enc.Encode(query) != nil {
					if ctx.Err() == nil {
						c.Close()
					}
					return
				}
			}
		}
	}()
	var emitErr error
	for {
		r, err := c.read()
		if ctx.Err() != nil {
			if err == nil && r.Update != nil {
				continue
			}
			if emitErr != nil {
				return emitErr
			}
			return ctx.Err()
		}
		if err != nil {
			return err
		}
		if r.Update == nil {
			return api.Fail("UNSUPPORTED_CAPABILITY", i18n.Wire("daemon.updateFlitKin"))
		}
		if emitErr = emit(*r.Update); emitErr != nil {
			cancel()
		}
	}
}

func (cl *Client) Stats() (api.ServerStats, error) {
	r, err := cl.call(request{Op: api.ScanStats})
	if err != nil {
		return api.ServerStats{}, err
	}
	if r.Stats == nil {
		return api.ServerStats{}, api.Fail("UNSUPPORTED_CAPABILITY", i18n.Wire("daemon.upgradeCapability", api.ScanStats))
	}
	return *r.Stats, nil
}

var _ api.OneShotService = (*Client)(nil)

type remoteOneShotSend struct {
	*connection
	mu      sync.Mutex
	initial api.OneShotSendState
	ready   bool
}

func (cl *Client) OneShotSend(ctx context.Context, req api.OneShotSendRequest) (api.OneShotSendSession, error) {
	c, err := cl.open(ctx, request{Op: "oneshot-send", OneShotSend: &req})
	if err != nil {
		return nil, err
	}
	r, err := c.read()
	if err != nil || r.OneShotSend == nil {
		c.Close()
		if err == nil {
			err = api.Fail("UNSUPPORTED_CAPABILITY", i18n.Wire("daemon.upgradeCapability", api.OneShotTransfer))
		}
		return nil, err
	}
	return &remoteOneShotSend{connection: c, initial: *r.OneShotSend, ready: true}, nil
}

func (s *remoteOneShotSend) exchange(q request) (api.OneShotSendState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if q.Op == "status" && s.ready {
		s.ready = false
		return s.initial, nil
	}
	s.SetDeadline(time.Now().Add(2 * time.Second))
	if err := json.NewEncoder(s).Encode(q); err != nil {
		return api.OneShotSendState{}, err
	}
	r, err := s.read()
	if r.OneShotSend == nil {
		return api.OneShotSendState{}, err
	}
	return *r.OneShotSend, err
}

func (s *remoteOneShotSend) Status() (api.OneShotSendState, error) {
	return s.exchange(request{Op: "status"})
}

func (s *remoteOneShotSend) Approve(prompt uint64, allow bool) error {
	_, err := s.exchange(request{Op: "approve", Prompt: prompt, Allow: allow})
	return err
}

func (s *remoteOneShotSend) Close() error {
	defer s.connection.Close()
	_, err := s.exchange(request{Op: "close"})
	return err
}

func (cl *Client) OneShotBrowse(ctx context.Context, show func([]api.OneShotCandidate)) error {
	c, err := cl.open(ctx, request{Op: "oneshot-browse"})
	if err != nil {
		return err
	}
	defer c.Close()
	c.SetDeadline(time.Time{})
	for {
		r, err := c.read()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		show(r.OneShotCandidates)
	}
}

type remoteOneShotReceive struct {
	*connection
	mu      sync.Mutex
	initial api.OneShotReceiveState
	ready   bool
}

func (cl *Client) OneShotReceive(ctx context.Context, req api.OneShotReceiveRequest) (api.OneShotReceiveSession, error) {
	c, err := cl.open(ctx, request{Op: "oneshot-receive", OneShotReceive: &req})
	if err != nil {
		return nil, err
	}
	r, err := c.read()
	if err != nil || r.OneShotReceive == nil {
		c.Close()
		if err == nil {
			err = api.Fail("UNSUPPORTED_CAPABILITY", i18n.Wire("daemon.upgradeCapability", api.OneShotTransfer))
		}
		return nil, err
	}
	return &remoteOneShotReceive{connection: c, initial: *r.OneShotReceive, ready: true}, nil
}

func (s *remoteOneShotReceive) exchange(q request) (api.OneShotReceiveState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if q.Op == "status" && s.ready {
		s.ready = false
		return s.initial, nil
	}
	s.SetDeadline(time.Now().Add(2 * time.Second))
	if err := json.NewEncoder(s).Encode(q); err != nil {
		return api.OneShotReceiveState{}, err
	}
	r, err := s.read()
	if r.OneShotReceive == nil {
		return api.OneShotReceiveState{}, err
	}
	return *r.OneShotReceive, err
}

func (s *remoteOneShotReceive) Status() (api.OneShotReceiveState, error) {
	return s.exchange(request{Op: "status"})
}

func (s *remoteOneShotReceive) Approve(prompt uint64, allow bool) error {
	_, err := s.exchange(request{Op: "approve", Prompt: prompt, Allow: allow})
	return err
}

func (s *remoteOneShotReceive) Close() error {
	defer s.connection.Close()
	_, err := s.exchange(request{Op: "close"})
	return err
}

var _ api.TailPairService = (*Client)(nil)

func (cl *Client) TailscaleDiscover(ctx context.Context) (api.TailscaleDiscovery, error) {
	c, err := cl.open(ctx, request{Op: "tail-discover"})
	if err != nil {
		return api.TailscaleDiscovery{}, err
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(20 * time.Second))
	r, err := c.read()
	if err != nil {
		return api.TailscaleDiscovery{}, err
	}
	if r.TailDiscovery == nil {
		return api.TailscaleDiscovery{}, api.Fail("UNSUPPORTED_CAPABILITY", i18n.Wire("daemon.upgradeCapability", api.TailPair))
	}
	return *r.TailDiscovery, nil
}

func (cl *Client) SetTailscaleDiscoverable(enabled bool) error {
	_, err := cl.call(request{Op: "tail-discoverable", Allow: enabled})
	return err
}

func (cl *Client) DecideTailPair(id, code string, allow bool) error {
	_, err := cl.call(request{Op: "tail-pair-decide", ID: id, Text: code, Allow: allow})
	return err
}

func (cl *Client) TailscaleListen(ctx context.Context, show func(api.TailscaleDiscovery), confirm func(context.Context, api.TailPairRequest) bool) (api.Device, error) {
	return cl.tailPair(ctx, request{Op: "tail-listen"}, show, confirm)
}

func (cl *Client) TailscaleJoin(ctx context.Context, target string, confirm func(context.Context, api.TailPairRequest) bool) (api.Device, error) {
	return cl.tailPair(ctx, request{Op: "tail-join", Text: target}, nil, confirm)
}

func (cl *Client) tailPair(ctx context.Context, q request, show func(api.TailscaleDiscovery), confirm func(context.Context, api.TailPairRequest) bool) (api.Device, error) {
	c, err := cl.open(ctx, q)
	if err != nil {
		return api.Device{}, err
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(tailPairTimeout(q.Op)))
	prompt, err := c.read()
	for err == nil && q.Op == "tail-listen" && prompt.TailDiscovery != nil {
		if !prompt.TailDiscovery.DiscoverableUntil.IsZero() {
			c.SetDeadline(prompt.TailDiscovery.DiscoverableUntil.Add(15 * time.Second))
		}
		if show != nil {
			show(*prompt.TailDiscovery)
		}
		prompt, err = c.read()
	}
	if err != nil {
		return api.Device{}, err
	}
	if prompt.TailPairRequest == nil || prompt.TailPairRequest.Code == "" || confirm == nil {
		return api.Device{}, i18n.Error("daemon.pairReply")
	}
	req := *prompt.TailPairRequest
	if !req.Until.IsZero() {
		c.SetDeadline(req.Until.Add(5 * time.Second))
	}
	wait, cancel := context.WithDeadline(ctx, req.Until)
	defer cancel()
	var result response
	var readErr error
	done := make(chan struct{})
	go func() {
		defer diag.Catch()
		result, readErr = c.read()
		cancel()
		close(done)
	}()
	ok := confirm(wait, req)
	if wait.Err() == nil {
		err = json.NewEncoder(c).Encode(request{Op: "confirm", ID: req.Code, Allow: ok})
		if err != nil {
			c.Close()
		}
	}
	<-done
	if readErr != nil {
		return api.Device{}, readErr
	}
	if err != nil {
		return api.Device{}, err
	}
	if result.Device == nil || !ok {
		return api.Device{}, i18n.Error("daemon.pair")
	}
	return *result.Device, nil
}

func (cl *Client) SetClipSync(pin string, field int, allow bool) error {
	_, err := cl.call(request{Op: "clip-sync", Pin: pin, Offset: field, Allow: allow})
	return err
}
func (cl *Client) ClipAction(pin, action, token string) error {
	_, err := cl.call(request{Op: "clip-action", Pin: pin, Policy: action, ID: token})
	return err
}

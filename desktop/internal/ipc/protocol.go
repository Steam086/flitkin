package ipc

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"slices"
	"sync"
	"time"

	"flitkin/internal/api"
	"flitkin/internal/diag"
	"flitkin/internal/i18n"
)

// Distinct operations prevent old daemons from silently ignoring new safeguards.
func treeRequest(q api.RemoteRequest) bool {
	return q.Recursive || q.GrantID != "" || q.Op == "search" || q.Op == "locate"
}

func treeBatch(b api.Batch) bool {
	return b.Recursive || b.GrantID != "" || b.TreeHash != ""
}

type request struct {
	RequiredCaps   []string             `json:",omitempty"`
	Trace          uint64               `json:",omitempty"`
	Video          *api.FolderItem      `json:",omitempty"`
	Artwork        *api.ArtworkRequest  `json:",omitempty"`
	StreamHistory  bool                 `json:",omitempty"`
	Favorite       *api.FavoriteRequest `json:",omitempty"`
	Remote         *api.RemoteRequest   `json:",omitempty"`
	Batch          *api.Batch           `json:",omitempty"`
	Tail           bool
	Policy         string
	Text           string         `json:",omitempty"`
	Name           string         `json:",omitempty"`
	Icon           api.DeviceIcon `json:",omitempty"`
	Wait           bool
	Op             string
	Pin, ID, IP    string
	Bluetooth      bool `json:",omitempty"`
	Phones         bool `json:",omitempty"`
	Dual           bool `json:",omitempty"`
	Offset         int
	IDs            []string
	Files          []api.File
	Join           *api.JoinRequest   `json:",omitempty"`
	Browse         *api.BrowseRequest `json:",omitempty"`
	PreviousFolder *api.FolderGrant   `json:",omitempty"`
	Folder         api.FolderGrant    `json:",omitzero"`
	Share          *api.ShareRequest
	OneShotSend    *api.OneShotSendRequest    `json:",omitempty"`
	OneShotReceive *api.OneShotReceiveRequest `json:",omitempty"`
	Prompt         uint64
	Allow, Trusted bool
}

// Trace user operations, not polling, status replies or untrusted operation names.
func (q request) stage() string {
	switch q.Op {
	case "submit", "submit-batch", "submit-tree":
		return "submit"
	case "pair-trust", "pair-local", "tail-listen":
		return "pair"
	case "join-trust", "join-local", "tail-join":
		return "join"
	case "oneshot-send", "oneshot-receive":
		return "oneshot"
	case "share":
		return "share"
	case "playback-start":
		return "playback"
	case "send-clipboard":
		return "clipboard"
	case "browse", "remote", "remote-tree":
		return "browse"
	case "diagnose", "probe", "rediscover":
		return "probe"
	}
	return ""
}

// Leave room for setup and a confirmation that starts at the end of discovery.
func tailPairTimeout(op string) time.Duration {
	if op == "tail-listen" {
		return 7*time.Minute + 15*time.Second
	}
	return 2*time.Minute + 15*time.Second
}

type response struct {
	Playback          *api.PlaybackStart `json:",omitempty"`
	Artwork           []api.Artwork      `json:",omitempty"`
	Thumbnails        [][]byte           `json:",omitempty"`
	MoreHistory       bool               `json:",omitempty"`
	Stats             *api.ServerStats   `json:",omitempty"`
	Update            *api.SearchUpdate  `json:",omitempty"`
	Favorites         []api.Favorite     `json:",omitempty"`
	Jobs              []api.Job          `json:",omitempty"`
	ErrorCode         string             `json:",omitempty"`
	Diagnostic        *api.Diagnostic    `json:",omitempty"`
	Error             string             `json:",omitempty"`
	State             *api.Snapshot      `json:",omitempty"`
	Job               *api.Job           `json:",omitempty"`
	Page              *api.FolderPage    `json:",omitempty"`
	Activity          []api.FolderAccess `json:",omitempty"`
	Folders           []api.FolderGrant  `json:",omitempty"`
	Records           []api.Transfer     `json:",omitempty"`
	Removed           map[string]bool    `json:",omitempty"`
	ID, Name, Code    string
	Device            *api.Device              `json:",omitempty"`
	Nearby            *api.Nearby              `json:",omitempty"`
	Invite            *api.Invite              `json:",omitempty"`
	Share             *api.ShareState          `json:",omitempty"`
	OneShotSend       *api.OneShotSendState    `json:",omitempty"`
	OneShotReceive    *api.OneShotReceiveState `json:",omitempty"`
	OneShotCandidates []api.OneShotCandidate   `json:",omitempty"`
	TailDiscovery     *api.TailscaleDiscovery  `json:",omitempty"`
	TailPairRequest   *api.TailPairRequest     `json:",omitempty"`
}

func write(c net.Conn, r response, err error) error {
	if err != nil {
		r.Error = err.Error()
		r.ErrorCode = api.Code(err)
	}
	c.SetWriteDeadline(time.Now().Add(10 * time.Second))
	failure := json.NewEncoder(c).Encode(r)
	if failure != nil && !errors.Is(failure, net.ErrClosed) {
		diag.Warn(diag.Reply, failure)
	}
	return failure
}

func (l *Listener) snapshot(s api.Service, required []string) (*api.Snapshot, error) {
	st, err := s.Snapshot()
	if err != nil {
		return nil, err
	}
	if l.restart != nil {
		st.DaemonInstance = l.instance
		st.Capabilities = append(slices.Clip(st.Capabilities), api.RestartDaemon)
		if _, ok := s.(idleService); ok {
			st.Capabilities = append(st.Capabilities, prepareUpdate)
		}
	}
	for _, cap := range required {
		if !slices.Contains(st.Capabilities, cap) {
			return nil, api.Fail("UNSUPPORTED_CAPABILITY", i18n.Wire("daemon.upgradeCapability", cap))
		}
	}
	return &st, nil
}

func invalidRequest() error { return api.Fail("INVALID_REQUEST", i18n.Wire("daemon.badRequest")) }
func unknownOperation(op string) error {
	if op == "" {
		return invalidRequest()
	}
	return api.Fail("UNKNOWN_OPERATION", i18n.Wire("daemon.unknown"))
}

func (l *Listener) serve(parent context.Context, c net.Conn, s api.Service) {
	defer c.Close()
	stop := context.AfterFunc(parent, func() { c.Close() })
	defer stop()
	ctx, cancelCause := context.WithCancelCause(parent)
	cancel := func() { cancelCause(nil) }
	defer cancel()
	c.SetReadDeadline(time.Now().Add(5 * time.Second))
	dec := json.NewDecoder(io.LimitReader(c, 16<<20))
	var q request
	l.sessions.RLock()
	if parent.Err() != nil {
		l.sessions.RUnlock()
		return
	}
	if err := dec.Decode(&q); err != nil {
		l.sessions.RUnlock()
		if _, ok := errors.AsType[*json.UnmarshalTypeError](err); ok {
			write(c, response{}, invalidRequest())
		} else if err != io.EOF {
			diag.Warn(diag.BadRequest, err)
		}
		return
	}
	var snapshot *api.Snapshot
	if len(q.RequiredCaps) != 0 {
		var err error
		snapshot, err = l.snapshot(s, q.RequiredCaps)
		if err != nil {
			l.sessions.RUnlock()
			write(c, response{}, err)
			return
		}
	}
	decodeNext := func(v any) bool {
		err := dec.Decode(v)
		if _, ok := errors.AsType[*json.UnmarshalTypeError](err); ok {
			cancelCause(invalidRequest())
		}
		return err == nil
	}
	readNext := func(next *request) bool {
		if !decodeNext(next) {
			return false
		}
		if len(next.RequiredCaps) != 0 {
			if _, err := l.snapshot(s, next.RequiredCaps); err != nil {
				cancelCause(err)
				return false
			}
		}
		return true
	}
	// Only the dispatch goroutine writes replies, including failed confirmations.
	replyRejection := func() bool {
		if cause := context.Cause(ctx); cause != nil && cause != context.Canceled {
			write(c, response{}, cause)
			return true
		}
		return false
	}
	if q.Trace >= 1<<53 || q.stage() == "" {
		q.Trace = 0
	}
	ctx = diag.WithTrace(ctx, q.Trace)
	// The JSON terminator can arrive in a separate read when the buffer fills exactly.
	watchClient := func() {
		defer diag.Catch()
		defer cancel()
		_ = dec.Decode(&struct{}{})
	}
	if q.Op == prepareUpdate {
		l.sessions.RUnlock()
		l.prepareUpdate(ctx, c, s, q.ID)
		return
	}
	if q.Op == api.RestartDaemon {
		l.sessions.RUnlock()
		if l.restart == nil || q.ID != l.instance {
			write(c, response{}, api.Fail("UNSUPPORTED_CAPABILITY", i18n.Wire("daemon.upgradeCapability", api.RestartDaemon)))
			return
		}
		c.SetReadDeadline(time.Time{})
		go watchClient()
		write(c, response{}, l.restart(ctx))
		return
	}
	defer l.sessions.RUnlock()
	var r response
	var err error
	switch q.Op {
	case "playback-start", "playback-stop":
		service, ok := s.(api.PlaybackService)
		if !ok {
			err = api.Fail("UNSUPPORTED_CAPABILITY", i18n.Wire("daemon.upgradeCapability", api.VideoPlayback))
		} else if q.Op == "playback-stop" {
			err = service.StopPlayback(q.ID)
		} else if q.Video != nil {
			var start api.PlaybackStart
			if traced, ok := service.(interface {
				StartPlaybackContext(context.Context, string, api.FolderItem) (api.PlaybackStart, error)
			}); ok {
				start, err = traced.StartPlaybackContext(ctx, q.Pin, *q.Video)
			} else {
				start, err = service.StartPlayback(q.Pin, *q.Video)
			}
			if err == nil {
				if write(c, response{Playback: &start}, nil) != nil {
					service.StopPlayback(start.Playback.ID)
				}
				return
			}
		} else {
			err = invalidRequest()
		}
	case api.HistoryThumbnails:
		service, ok := s.(api.HistoryThumbnailService)
		if !ok {
			err = api.Fail("UNSUPPORTED_CAPABILITY", i18n.Wire("daemon.upgradeCapability", api.HistoryThumbnails))
			break
		}
		if len(q.IDs) == 0 || len(q.IDs) > api.HistoryThumbnailLimit {
			err = invalidRequest()
			break
		}
		c.SetReadDeadline(time.Time{})
		go watchClient()
		r.Thumbnails, err = service.HistoryThumbnails(ctx, q.IDs)
	case api.InboxThumbnails:
		service, ok := s.(api.InboxThumbnailService)
		if !ok {
			err = api.Fail("UNSUPPORTED_CAPABILITY", i18n.Wire("daemon.upgradeCapability", api.InboxThumbnails))
			break
		}
		if q.ID == "" {
			err = invalidRequest()
			break
		}
		c.SetReadDeadline(time.Time{})
		go watchClient()
		r.Thumbnails, err = service.InboxThumbnails(ctx, q.ID)
	case api.FolderMedia:
		service, ok := s.(api.ArtworkService)
		if !ok {
			err = api.Fail("UNSUPPORTED_CAPABILITY", i18n.Wire("daemon.upgradeCapability", api.FolderMedia))
			break
		}
		if q.Artwork == nil {
			err = invalidRequest()
			break
		}
		c.SetReadDeadline(time.Time{})
		go watchClient()
		r.Artwork, err = service.Artwork(ctx, q.Pin, *q.Artwork)
	case api.ScanStats:
		service, ok := s.(api.StatsService)
		if !ok {
			err = api.Fail("UNSUPPORTED_CAPABILITY", i18n.Wire("daemon.upgradeCapability", api.ScanStats))
			break
		}
		stats, e := service.Stats()
		r.Stats, err = &stats, e
	case api.LiveSearch:
		service, ok := s.(api.SearchService)
		if !ok {
			err = api.Fail("UNSUPPORTED_CAPABILITY", i18n.Wire("daemon.upgradeCapability", api.LiveSearch))
			break
		}
		if q.Remote == nil {
			err = invalidRequest()
			break
		}
		c.SetReadDeadline(time.Time{})
		queries := make(chan string, 1)
		go func() {
			defer diag.Catch()
			defer cancel()
			for {
				var query string
				if !decodeNext(&query) {
					return
				}
				if len(query) > api.MaxSearchQueryBytes {
					cancelCause(invalidRequest())
					return
				}
				select {
				case queries <- query:
				case <-ctx.Done():
					return
				}
			}
		}()
		err = service.Search(ctx, q.Pin, *q.Remote, queries, func(update api.SearchUpdate) error {
			return write(c, response{Update: &update}, nil)
		})
		if replyRejection() {
			return
		}
	case "set-inbox":
		err = s.SetInbox(q.Text)
	case "alias":
		err = s.SetAlias(q.Name, q.Pin)
	case "diagnostics-checkpoint":
		err = diag.Checkpoint()
	case "snapshot":
		if snapshot == nil {
			snapshot, err = l.snapshot(s, nil)
		}
		r.State = snapshot
	case "refresh-lan":
		err = s.RefreshLAN(q.Pin)
	case "probe", "diagnose", "send-clipboard", "computer-tail-ip", "computer-lan":
		c.SetReadDeadline(time.Now().Add(30 * time.Second))
		go watchClient()
		if q.Op == "computer-lan" {
			err = s.SetComputerLAN(ctx, q.Pin, q.IP)
		} else if q.Op == "computer-tail-ip" {
			err = s.SetComputerTailIP(ctx, q.Pin, q.IP)
		} else if q.Op == "send-clipboard" {
			err = s.SendClipboard(ctx, q.Pin, q.Text)
		} else if q.Op == "diagnose" {
			var sample api.Diagnostic
			sample, err = s.Diagnose(ctx, q.Pin, q.Tail)
			r.Diagnostic = &sample
		} else {
			err = s.Probe(ctx, q.Pin)
		}
	case "route":
		err = s.SetRoute(q.Pin, q.Policy)
	case "trust":
		err = s.SetTrusted(q.Pin, q.Allow)
	case "decide":
		err = s.Decide(q.ID, q.Allow)
	case "folder-activity":
		r.Activity, err = s.FolderActivity(q.Pin, q.Allow)
	case "browse", "remote", "remote-tree", "favorites":
		c.SetReadDeadline(time.Time{})
		go watchClient()
		var page api.FolderPage
		switch q.Op {
		case "favorites":
			if q.Favorite == nil {
				err = invalidRequest()
				break
			}
			r.Favorites, err = s.Favorites(ctx, *q.Favorite)
		case "browse":
			if q.Browse == nil {
				err = invalidRequest()
				break
			}
			page, err = s.Browse(ctx, q.Pin, *q.Browse)
			r.Page = &page
		default:
			if q.Remote == nil || (q.Op == "remote-tree") != treeRequest(*q.Remote) {
				err = invalidRequest()
				break
			}
			page, err = s.Remote(ctx, q.Pin, *q.Remote)
			r.Page = &page
		}
	case "folders":
		r.Folders, err = s.Folders(q.Pin)
	case "grant-folder", "grant-folder-write":
		if (q.Op == "grant-folder-write") != (q.Folder.Access != "") {
			err = invalidRequest()
			break
		}
		err = s.GrantFolder(q.Pin, q.Folder)
	case "update-folder":
		if q.PreviousFolder == nil {
			err = invalidRequest()
			break
		}
		err = s.UpdateFolder(q.Pin, *q.PreviousFolder, q.Folder)
	case "revoke-folder":
		err = s.RevokeFolder(q.Pin, q.ID)
	case "clip-sync":
		err = s.SetClipSync(q.Pin, q.Offset, q.Allow)
	case "clip-action":
		err = s.ClipAction(q.Pin, q.Policy, q.ID)
	case "image-clipboard":
		err = s.SetImageClipboard(q.Pin, q.Allow)
	case "clipboard":
		err = s.SetClipboard(q.Pin, q.Allow)
	case "rename":
		err = s.Rename(q.Pin, q.Name)
	case "rename-icon":
		err = s.SetDeviceDisplay(q.Pin, q.Name, q.Icon)
	case "reconnect":
		err = s.Reconnect(q.Pin)
	case "forget":
		err = s.Forget(q.Pin)
	case "jobs":
		r.Jobs, err = s.Jobs()
	case "submit-batch", "submit-tree":
		if q.Batch == nil || (q.Op == "submit-tree") != treeBatch(*q.Batch) {
			err = invalidRequest()
			break
		}
		q.Batch.DiagnosticTrace = q.Trace
		r.ID, err = s.SubmitBatch(q.Pin, *q.Batch)
	case "submit":
		if q.Trace != 0 {
			b := api.FileSendBatch(q.Files, q.Wait)
			b.DiagnosticTrace = q.Trace
			r.ID, err = s.SubmitBatch(q.Pin, b)
		} else {
			r.ID, err = s.Submit(q.Pin, q.Files, q.Wait)
		}
	case "job":
		j, e := s.Job(q.ID, q.Offset)
		r.Job, err = &j, e
	case "cancel":
		err = s.Cancel(q.ID)
	case "history":
		if source, ok := s.(api.HistorySource); ok && q.StreamHistory {
			c.SetReadDeadline(time.Time{})
			go watchClient()
			var connected bool
			r.Records, err, connected = sendHistory(ctx, c, source)
			if !connected {
				return
			}
		} else {
			r.Records, err = s.History()
		}
	case "delete":
		r.Removed, err = s.Delete(q.IDs)
	case "rediscover":
		c.SetReadDeadline(time.Now().Add(125 * time.Second))
		phone, e := s.Rediscover(ctx, q.Pin, func(n api.Nearby) {
			if write(c, response{Nearby: &n}, nil) != nil {
				cancel()
				return
			}
			go func() {
				defer diag.Catch()
				defer cancel()
				for {
					var packet []byte
					if !decodeNext(&packet) {
						return
					}
					if n.Reply == nil || len(packet) != api.NearbyReplySize {
						cancelCause(invalidRequest())
						return
					}
					n.Reply(packet)
				}
			}()
		})
		if replyRejection() {
			return
		}
		r.Device, err = &phone, e
	case "tail-discover":
		service, ok := s.(api.TailPairService)
		if !ok {
			err = api.Fail("UNSUPPORTED_CAPABILITY", i18n.Wire("daemon.upgradeCapability", api.TailPair))
			break
		}
		c.SetReadDeadline(time.Now().Add(20 * time.Second))
		go watchClient()
		var d api.TailscaleDiscovery
		d, err = service.TailscaleDiscover(ctx)
		r.TailDiscovery = &d
	case "tail-discoverable":
		service, ok := s.(api.TailPairService)
		if !ok {
			err = api.Fail("UNSUPPORTED_CAPABILITY", i18n.Wire("daemon.upgradeCapability", api.TailPair))
			break
		}
		err = service.SetTailscaleDiscoverable(q.Allow)
	case "tail-pair-decide":
		service, ok := s.(api.TailPairService)
		if !ok {
			err = api.Fail("UNSUPPORTED_CAPABILITY", i18n.Wire("daemon.upgradeCapability", api.TailPair))
			break
		}
		err = service.DecideTailPair(q.ID, q.Text, q.Allow)
	case "tail-listen", "tail-join":
		service, ok := s.(api.TailPairService)
		if !ok {
			err = api.Fail("UNSUPPORTED_CAPABILITY", i18n.Wire("daemon.upgradeCapability", api.TailPair))
			break
		}
		c.SetReadDeadline(time.Now().Add(tailPairTimeout(q.Op)))
		answer := make(chan request, 1)
		go func() {
			defer diag.Catch()
			defer cancel()
			var v request
			if readNext(&v) {
				answer <- v
				dec.Decode(&v)
			}
		}()
		confirm := func(wait context.Context, req api.TailPairRequest) bool {
			if !req.Until.IsZero() {
				c.SetReadDeadline(req.Until.Add(5 * time.Second))
			}
			if write(c, response{TailPairRequest: &req}, nil) != nil {
				return false
			}
			select {
			case v := <-answer:
				if v.Op != "confirm" {
					cancelCause(unknownOperation(v.Op))
					return false
				}
				if v.ID != req.Code {
					cancelCause(invalidRequest())
					return false
				}
				return v.Allow
			case <-wait.Done():
				return false
			}
		}
		var p api.Device
		if q.Op == "tail-listen" {
			p, err = service.TailscaleListen(ctx, func(d api.TailscaleDiscovery) {
				if write(c, response{TailDiscovery: &d}, nil) != nil {
					cancel()
				}
			}, confirm)
		} else {
			p, err = service.TailscaleJoin(ctx, q.Text, confirm)
		}
		if replyRejection() {
			return
		}
		r.Device = &p
	case "pair-trust", "join-trust", "pair-local", "join-local":
		c.SetReadDeadline(time.Now().Add(125 * time.Second))
		var phones chan string
		if q.Op == "pair-local" && q.Phones {
			phones = make(chan string, 16)
		}
		answer := make(chan request, 1)
		go func() {
			defer diag.Catch()
			defer cancel()
			var v request
			for readNext(&v) {
				if phones != nil && v.Op == "invite-phone" {
					select {
					case phones <- v.ID:
					case <-ctx.Done():
						return
					}
					v = request{}
					continue
				}
				answer <- v
				dec.Decode(&v)
				return
			}
		}()
		confirm := func(wait context.Context, name, code string) api.PairDecision {
			if write(c, response{Name: name, Code: code}, nil) != nil {
				return api.PairDecision{}
			}
			select {
			case v := <-answer:
				if v.Op != "confirm" {
					cancelCause(unknownOperation(v.Op))
					return api.PairDecision{}
				}
				if v.ID != code {
					cancelCause(invalidRequest())
					return api.PairDecision{}
				}
				return api.PairDecision{Allow: v.Allow, Trusted: v.Trusted}
			case <-wait.Done():
				return api.PairDecision{}
			}
		}
		var p api.Device
		if q.Op == "pair-trust" || q.Op == "pair-local" {
			p, err = s.Pair(ctx, api.PairRequest{IP: q.IP, Dual: q.Dual, PhoneRequests: phones, Discover: q.Op == "pair-local", Bluetooth: q.Op == "pair-local" && q.Bluetooth}, func(i api.Invite) {
				if write(c, response{Invite: &i}, nil) != nil {
					cancel()
				}
			}, confirm)
		} else if q.Join != nil && (q.Op == "join-local") == (q.Join.LocalID != "") {
			p, err = s.Join(ctx, *q.Join, confirm)
		} else {
			err = api.Fail("INVALID_REQUEST", i18n.Wire("daemon.pairMissing"))
		}
		if replyRejection() {
			return
		}
		r.Device = &p
	case "share":
		if q.Share == nil {
			err = invalidRequest()
			break
		}
		session, e := s.Share(ctx, *q.Share)
		if e != nil {
			diag.FromContext(ctx).Warn(diag.WebShare, e, diag.Detail{Stage: "share"})
			write(c, r, e)
			return
		}
		closeSession := sync.OnceValue(session.Close)
		defer closeSession()
		sendStatus := func() bool {
			state, err := session.Status()
			if err != nil {
				diag.FromContext(ctx).Warn(diag.WebShare, err, diag.Detail{Stage: "share"})
			}
			return write(c, response{Share: &state}, err) == nil && err == nil
		}
		if !sendStatus() {
			return
		}
		c.SetReadDeadline(time.Time{})
		for {
			var next request
			if !readNext(&next) {
				replyRejection()
				return
			}
			switch next.Op {
			case "status":
			case "approve":
				if e := session.Approve(next.Prompt, next.Allow); e != nil {
					diag.Warn(diag.Permission, e)
					if write(c, response{}, e) != nil || api.Code(e) != api.ShareRequestExpired {
						return
					}
					continue
				}
			case "close":
				write(c, response{}, closeSession())
				return
			default:
				write(c, response{}, unknownOperation(next.Op))
				return
			}
			if !sendStatus() {
				return
			}
		}
	case "oneshot-send":
		service, ok := s.(api.OneShotService)
		if !ok {
			err = api.Fail("UNSUPPORTED_CAPABILITY", i18n.Wire("daemon.upgradeCapability", api.OneShotTransfer))
			break
		}
		if q.OneShotSend == nil {
			err = invalidRequest()
			break
		}
		session, e := service.OneShotSend(ctx, *q.OneShotSend)
		if e != nil {
			diag.FromContext(ctx).Warn(diag.IPC, e, diag.Detail{Stage: "oneshot"})
			write(c, r, e)
			return
		}
		defer session.Close()
		for {
			state, err := session.Status()
			if write(c, response{OneShotSend: &state}, err) != nil || err != nil {
				return
			}
			c.SetReadDeadline(time.Time{})
			var next request
			if !readNext(&next) {
				replyRejection()
				return
			}
			switch next.Op {
			case "status":
			case "approve":
				if e := session.Approve(next.Prompt, next.Allow); e != nil {
					write(c, response{}, e)
					return
				}
			case "close":
				session.Close()
				write(c, response{}, nil)
				return
			default:
				write(c, response{}, unknownOperation(next.Op))
				return
			}
		}
	case "oneshot-browse":
		service, ok := s.(api.OneShotService)
		if !ok {
			err = api.Fail("UNSUPPORTED_CAPABILITY", i18n.Wire("daemon.upgradeCapability", api.OneShotTransfer))
			break
		}
		c.SetReadDeadline(time.Time{})
		go watchClient()
		err = service.OneShotBrowse(ctx, func(list []api.OneShotCandidate) {
			if write(c, response{OneShotCandidates: list}, nil) != nil {
				cancel()
			}
		})
	case "oneshot-receive":
		service, ok := s.(api.OneShotService)
		if !ok {
			err = api.Fail("UNSUPPORTED_CAPABILITY", i18n.Wire("daemon.upgradeCapability", api.OneShotTransfer))
			break
		}
		if q.OneShotReceive == nil {
			err = invalidRequest()
			break
		}
		session, e := service.OneShotReceive(ctx, *q.OneShotReceive)
		if e != nil {
			diag.FromContext(ctx).Warn(diag.IPC, e, diag.Detail{Stage: "oneshot"})
			write(c, r, e)
			return
		}
		defer session.Close()
		for {
			state, err := session.Status()
			if write(c, response{OneShotReceive: &state}, err) != nil || err != nil {
				return
			}
			c.SetReadDeadline(time.Time{})
			var next request
			if !readNext(&next) {
				replyRejection()
				return
			}
			switch next.Op {
			case "status":
			case "approve":
				if e := session.Approve(next.Prompt, next.Allow); e != nil {
					write(c, response{}, e)
					return
				}
			case "close":
				session.Close()
				write(c, response{}, nil)
				return
			default:
				write(c, response{}, unknownOperation(next.Op))
				return
			}
		}
	default:
		err = unknownOperation(q.Op)
	}
	if err != nil {
		switch q.Op {
		case "submit", "submit-batch", "submit-tree", "job", "jobs", "cancel":
			diag.FromContext(ctx).Warn(diag.Submit, err, diag.Detail{Stage: "submit", PeerRef: diag.Peer(q.Pin)})
		case "history", "delete":
			diag.Warn(diag.History, err)
		case "route", "trust", "alias", "rename", "set-inbox", "computer-tail-ip", "computer-lan", "clipboard":
			diag.Warn(diag.Preferences, err)
		case "browse", "remote", "remote-tree", "favorites", "folder-activity", "folders", api.LiveSearch, api.ScanStats:
			diag.FromContext(ctx).Warn(diag.Browse, err, diag.Detail{Stage: "browse", PeerRef: diag.Peer(q.Pin)})
		case "decide", "grant-folder", "grant-folder-write", "revoke-folder", "update-folder":
			diag.Warn(diag.Permission, err)
		default:
			diag.FromContext(ctx).Warn(diag.Reply, err, diag.Detail{Stage: q.stage()})
		}
	}
	write(c, r, err)
}

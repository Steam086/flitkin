package gui

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"time"

	"flitkin/internal/api"
	"flitkin/internal/diag"
	"flitkin/internal/files"
	"flitkin/internal/i18n"
)

type shareFile struct {
	path string
	Name string
}

func shareList(items []files.PendingFile) []shareFile {
	out := make([]shareFile, len(items))
	for i, f := range items {
		out[i] = shareFile{f.Path, filepath.Base(f.Path)}
	}
	return out
}

type webShare struct {
	session                 api.ShareSession
	files                   []shareFile
	copyUntil               time.Time
	copyFailed              bool
	campus, confirm, zoomed bool
	url                     string

	rpc    sync.Mutex
	closed bool

	state               api.ShareState
	nextCheck           time.Time
	checking, answering bool
	decision            uint64
}

func openShare(ctx context.Context, d api.Service, ip string, items []shareFile, campus, confirm bool) (*webShare, error) {
	req := api.ShareRequest{IP: ip, Campus: campus, Confirm: confirm}
	for _, f := range items {
		req.Paths = append(req.Paths, f.path)
	}
	session, err := d.Share(ctx, req)
	if err != nil {
		shareFailure(err)
		return nil, err
	}
	st, err := session.Status()
	if err != nil {
		shareFailure(err)
		shareFailure(session.Close())
		return nil, err
	}
	return &webShare{session: session, files: items, campus: campus, confirm: confirm, url: st.Link, state: st, nextCheck: nextSharePoll(st)}, nil
}

func shareFailure(err error) {
	if err != nil && !errors.Is(err, context.Canceled) {
		diag.Warn(diag.WebShare, err)
	}
}

func (sh *webShare) link() string { return sh.url }

func (sh *webShare) stop() {
	sh.rpc.Lock()
	defer sh.rpc.Unlock()
	sh.closeLocked()
}

func (sh *webShare) closeLocked() {
	if !sh.closed {
		sh.closed = true
		shareFailure(sh.session.Close())
	}
}

func (sh *webShare) snapshot() api.ShareState {
	sh.rpc.Lock()
	defer sh.rpc.Unlock()
	if !sh.closed {
		if st, err := sh.session.Status(); err == nil {
			return st
		} else {
			shareFailure(err)
		}
		sh.closeLocked()
	}
	return api.ShareState{Result: i18n.Wire("share.interrupted")}
}

func (sh *webShare) approve(st api.ShareState, allow bool) {
	sh.rpc.Lock()
	defer sh.rpc.Unlock()
	if !sh.closed {
		if err := sh.session.Approve(st.Prompt, allow); err != nil &&
			api.Code(err) != api.ShareRequestExpired && err.Error() != i18n.Wire("share.requestExpired") {
			shareFailure(err)
			sh.closeLocked()
		}
	}
}

func nextSharePoll(st api.ShareState) time.Time {
	if st.Peer != "" {
		return time.Now().Add(250 * time.Millisecond)
	}
	return time.Now().Add(time.Second)
}

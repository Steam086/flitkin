package cli

import (
	"context"
	"fmt"
	"path/filepath"
	"time"

	"flitkin/internal/api"
	"flitkin/internal/files"
	"flitkin/internal/i18n"
	"github.com/skip2/go-qrcode"
)

func (c *command) share() error {
	a := c.args
	if len(a) < 2 {
		return usage()
	}
	switch a[1] {
	case "receive":
		if !c.valid(2, 2) {
			return usage()
		}
	case "web", "send":
		if !c.valid(3, api.MaxBatchFiles+2, "ip") || !c.has("ip") {
			return usage()
		}
	default:
		return usage()
	}
	if !c.tty {
		return approval()
	}
	var svc api.OneShotService
	if a[1] != "web" {
		if err := c.require(api.OneShotTransfer); err != nil {
			return err
		}
		var ok bool
		svc, ok = c.Service.(api.OneShotService)
		if !ok {
			return api.Fail("UNSUPPORTED_CAPABILITY", i18n.Text("cli.upgrade"))
		}
	}
	if a[1] == "receive" {
		qr := c.askLine(c.ctx, i18n.Text("oneshot.pasteQR")+": ")
		if qr == "" {
			return approval()
		}
		session, err := svc.OneShotReceive(c.ctx, api.OneShotReceiveRequest{QR: qr})
		if err != nil {
			return err
		}
		defer session.Close()
		return c.followShare(session.Approve, func() (shareProgress, error) {
			s, err := session.Status()
			p := shareProgress{complete: s.Complete, result: s.Result, problem: s.Error}
			if s.Stage == "offer" {
				p.pending, p.prompt, p.files = s.Peer, s.Prompt, s.Files
			}
			return p, err
		})
	}
	sources := make([]files.PendingFile, 0, len(a)-2)
	for _, raw := range a[2:] {
		path, err := filepath.Abs(raw)
		if err != nil {
			return err
		}
		info, err := files.Snapshot(path)
		if err != nil || !info.Mode().IsRegular() {
			return api.Fail("FILE_CHANGED", i18n.Text("folder.regularFile"))
		}
		fmt.Fprintf(c.log, "%q (%d B)\n", path, info.Size())
		sources = append(sources, files.PendingFile{Path: path, Info: info})
	}
	ip := c.flags["ip"]
	prompt := "cli.shareSend"
	if a[1] == "web" {
		prompt = "cli.shareWeb"
	}
	if c.ask(c.ctx, i18n.Text(prompt, ip)) != "yes" {
		return approval()
	}
	paths, err := files.PendingPaths(sources)
	if err != nil {
		return api.Fail("FILE_CHANGED", err.Error())
	}
	shown := false
	if a[1] == "web" {
		session, err := c.Share(c.ctx, api.ShareRequest{IP: ip, Paths: paths, Confirm: true})
		if err != nil {
			return err
		}
		defer session.Close()
		return c.followShare(session.Approve, func() (shareProgress, error) {
			s, err := session.Status()
			if err == nil && !shown {
				fmt.Fprintln(c.log, s.Link)
				shown = true
			}
			return shareProgress{complete: s.Complete, result: s.Result, pending: s.Pending, prompt: s.Prompt}, err
		})
	}
	session, err := svc.OneShotSend(c.ctx, api.OneShotSendRequest{IP: ip, Paths: paths, Confirm: true})
	if err != nil {
		return err
	}
	defer session.Close()
	return c.followShare(session.Approve, func() (shareProgress, error) {
		s, err := session.Status()
		if err == nil && !shown {
			fmt.Fprintln(c.log, i18n.Text("oneshot.sessionID", s.ShortID), s.Code)
			fmt.Fprintln(c.log, s.QR)
			if qr, e := qrcode.New(s.QR, qrcode.Medium); e == nil {
				fmt.Fprintln(c.log, qr.ToSmallString(false))
			}
			shown = true
		}
		return shareProgress{complete: s.Complete, result: s.Result, problem: s.Error, pending: s.Pending, prompt: s.Prompt}, err
	})
}

type shareProgress struct {
	complete                 int
	result, problem, pending string
	prompt                   uint64
	files                    []api.OfferedFile
}

func (c *command) followShare(decide func(uint64, bool) error, read func() (shareProgress, error)) error {
	var answered uint64
	for {
		p, err := read()
		if err != nil {
			return err
		}
		c.out["count"] = p.complete
		if p.result != "" {
			if p.result == i18n.Wire("share.done") && p.problem == "" {
				if c.args[1] == "receive" {
					fmt.Fprintln(c.log, i18n.Text("cli.shareReceived"))
				} else {
					fmt.Fprintln(c.log, i18n.Display(p.result))
				}
				return nil
			}
			if p.result == i18n.Wire("transfer.noReceipt") || p.problem == i18n.Wire("oneshot.receiptFailed") {
				return api.Fail("RECEIPT_UNCERTAIN", p.result)
			}
			if p.problem != "" {
				return api.Fail("TRANSFER_FAILED", p.problem)
			}
			return api.Fail("TRANSFER_FAILED", p.result)
		}
		if p.prompt != 0 && p.prompt != answered && (p.pending != "" || len(p.files) > 0) {
			for _, f := range p.files {
				fmt.Fprintf(c.log, "%q (%d B)\n", f.Name, f.Size)
			}
			ctx, cancel := context.WithTimeout(c.ctx, 45*time.Second)
			allow := c.ask(ctx, i18n.Text("cli.shareApprove", p.pending)) == "yes" && ctx.Err() == nil
			cancel()
			if err := decide(p.prompt, allow); err != nil {
				return err
			}
			if !allow {
				return approval()
			}
			answered = p.prompt
		}
		select {
		case <-c.ctx.Done():
			return api.Fail("CANCELLED", i18n.Text("share.stopped"))
		case <-time.After(250 * time.Millisecond):
		}
	}
}

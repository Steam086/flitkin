package core

import (
	"context"
	"crypto/rand"
	"errors"
	"io"
	"net"
	"os"
	"sync"
	"time"

	"flitkin/internal/api"
	"flitkin/internal/diag"
	"flitkin/internal/i18n"
)

func (p device) expired() bool {
	return p.Expires != 0 && time.Now().UnixMilli() >= p.Expires
}

func (p *device) setTrust(trusted bool) {
	if trusted {
		p.Expires = 0
	} else {
		p.Expires = time.Now().Add(24 * time.Hour).UnixMilli()
		p.ClipSync = 0
		p.Policy, p.Clipboard, p.ImageClipboard, p.TailIP, p.TailHint = "", false, false, "", ""
		p.Folders, p.Deposits, p.FrozenFolders = nil, nil, nil
	}
}

func (e *Engine) SetTrusted(pin string, trusted bool) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	c := e.phones[pin]
	if c == nil || c.phone.expired() {
		return errUnknown
	}
	if (c.phone.Expires == 0) == trusted {
		return nil
	}
	if j := e.active(); trusted && j != nil && j.pin == pin {
		return errors.New(i18n.Wire("route.waitSend"))
	}
	e.d.pairs.Lock()
	defer e.d.pairs.Unlock()
	p, err := e.d.readPair(pin)
	if err != nil || p.expired() {
		return errUnknown
	}
	p.setTrust(trusted)
	if err = e.d.save(p); err != nil {
		return err
	}
	if j := e.active(); j != nil && j.pin == pin {
		j.revoke()
	}
	e.monitor(p)
	return nil
}

func (e *Engine) expire(c *controller, p device) {
	for {
		delay := time.Until(time.UnixMilli(p.Expires))
		select {
		case <-c.ctx.Done():
			return
		case <-time.After(min(time.Minute, max(delay, 0))):
		}
		e.mu.Lock()
		if e.phones[p.Pin] != c {
			e.mu.Unlock()
			return
		}
		if p.expired() {
			e.forget(p.Pin)
			e.mu.Unlock()
			return
		}
		e.mu.Unlock()
	}
}

type requests struct {
	sync.Mutex
	notify  func(context.Context)
	pending *api.Offer
	answer  chan bool
	next    map[string]*manifest
}

func (r *requests) snapshot() *api.Offer {
	r.Lock()
	defer r.Unlock()
	return r.pending
}

func (r *requests) clear(pin string) {
	r.Lock()
	defer r.Unlock()
	delete(r.next, pin)
	if r.pending != nil && r.pending.Pin == pin {
		r.answer <- false
		r.pending = nil
	}
}

func (e *Engine) Decide(id string, allow bool) error {
	r := &e.d.requests
	r.Lock()
	defer r.Unlock()
	if r.pending == nil || r.pending.ID != id || !time.Now().Before(r.pending.Until) {
		return api.Fail("OFFER_EXPIRED", i18n.Wire("inbox.requestExpired"))
	}
	r.answer <- allow
	r.pending = nil
	return nil
}

func (r *requests) ask(ctx context.Context, c net.Conn, p device, files []api.OfferedFile) (byte, error) {
	until := time.Now().Add(fileOfferWait)
	req := &api.Offer{ID: rand.Text(), Pin: p.Pin, Name: p.Name, Files: files, Until: until}
	answer := make(chan bool, 1)
	r.Lock()
	if r.pending != nil {
		r.Unlock()
		return receiverBusy, nil
	}
	if ctx.Err() != nil {
		r.Unlock()
		return declined, nil
	}
	notify := r.notify
	r.pending, r.answer = req, answer
	r.Unlock()
	wait, cancel := context.WithDeadline(ctx, until)
	defer cancel()
	defer func() {
		r.Lock()
		if r.pending == req {
			r.pending = nil
		}
		r.Unlock()
	}()
	if notify != nil {
		go diag.Invoke(notify, wait)
	}

	read := make(chan error, 1)
	go func() {
		defer diag.Catch()
		defer close(read)
		var b [1]byte
		_, err := io.ReadFull(c, b[:])
		if err == nil {
			err = errManifest
		}
		read <- err
	}()
	code := declined
	select {
	case err := <-read:
		return declined, err
	case ok := <-answer:
		if ok && wait.Err() == nil && time.Now().Before(until) {
			code = 1
		}
	case <-wait.Done():
		code = timedOut
	}

	if err := c.SetReadDeadline(time.Now()); err != nil {
		c.Close()
		<-read
		return declined, err
	}
	if err := <-read; !errors.Is(err, os.ErrDeadlineExceeded) {
		return declined, err
	}
	return code, nil
}

func (e *Engine) OnOffer(notify func(context.Context)) {
	r := &e.d.requests
	r.Lock()
	defer r.Unlock()
	r.notify = notify
}

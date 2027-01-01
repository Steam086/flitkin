package core

import (
	"context"
	"errors"
	"net"
	"sync"
	"time"

	"flitkin/internal/api"
	"flitkin/internal/diag"
	"flitkin/internal/i18n"
)

const quickConnectWindow = 8 * time.Second

func directPhoneSend(req api.Batch, p device) bool {
	return req.Kind == api.Send && !p.isComputer() && p.Policy == "" && p.Expires == 0
}

func (b *batch) snapshot() api.Job {
	j := b.Job
	if j.Waiting {
		j.ConnectRemaining = max(0, int((time.Until(b.connectUntil)+time.Second-1)/time.Second))
	}
	return j
}

func connectionIssue(err error) string {
	var handshake *phoneHandshakeError
	var timeout net.Error
	switch {
	case errors.Is(err, errNoPhoneLAN):
		return "no_lan"
	case errors.Is(err, errPhoneNotFound):
		return "not_found"
	case errors.As(err, &timeout) && timeout.Timeout():
		return "timeout"
	case errors.As(err, &handshake):
		return "handshake"
	default:
		return "unreachable"
	}
}

func (e *Engine) connectBatch(ctx context.Context, b *batch, p device, req api.Batch) (*channel, error) {
	wait, cancel := context.WithDeadline(ctx, b.connectUntil)
	var notifications sync.WaitGroup
	if !p.isComputer() && p.Expires == 0 && p.Policy != "tail" && p.Discovery != "" {
		notifications.Go(func() {
			defer diag.Catch()
			transferNotices(wait, func(wide bool) { e.notifyWaitingPhone(wait, p, wide) })
		})
	}
	defer func() {
		cancel()
		notifications.Wait()
		e.mu.Lock()
		if r := e.recovery; r != nil && r.batch == b {
			r.cancel()
		}
		b.Waiting = false
		e.mu.Unlock()
	}()

	direct := directPhoneSend(req, p)
	var winner *channel
	revoked := api.Fail("ACCESS_REVOKED", i18n.Wire("job.revoked"))
	probe := func(attempt context.Context) error {
		e.mu.Lock()
		b.ConnectAttempts++
		e.mu.Unlock()
		var err error
		if direct {
			current, readErr := e.d.readPair(p.Pin)
			if readErr != nil || !directPhoneSend(req, current) {
				return revoked
			}
			dial, stop := context.WithTimeout(attempt, 5*time.Second)
			winner, err = e.d.findPhone(dial, current, nil)
			stop()
		} else {
			err = e.d.probe(attempt, p)
		}
		if err != nil && attempt.Err() == nil {
			e.mu.Lock()
			b.ConnectIssue = connectionIssue(err)
			e.mu.Unlock()
		}
		return err
	}
	for {
		err := waitForPhone(wait, b.ready, probe)
		if err != nil && api.Code(err) == "ACCESS_REVOKED" {
			return nil, err
		}
		if err != nil || wait.Err() != nil {
			if winner != nil {
				winner.Close()
			}
			return nil, api.Fail("OFFLINE_TIMEOUT", i18n.Wire("job.timeout"))
		}
		if !direct || winner != nil {
			break
		}
	}
	e.mu.Lock()
	b.ConnectIssue = ""
	e.mu.Unlock()
	if winner != nil {
		current, err := e.d.readPair(p.Pin)
		if err != nil || !directPhoneSend(req, current) {
			winner.Close()
			return nil, revoked
		}
	}
	return winner, nil
}

func waitForPhone(ctx context.Context, ready <-chan struct{}, probe func(context.Context) error) error {
	wait, stop := context.WithCancel(ctx)
	defer stop()
	if ready != nil {
		go func() {
			defer diag.Catch()
			select {
			case <-ready:
				stop()
			case <-wait.Done():
			}
		}()
	}
	pause := 250 * time.Millisecond
	for wait.Err() == nil {
		err := probe(wait)
		if err == nil {
			break
		}
		if api.Code(err) == "ACCESS_REVOKED" {
			return err
		}
		select {
		case <-wait.Done():
		case <-time.After(pause):
			pause = min(2*time.Second, pause*3)
		}
	}
	return ctx.Err()
}

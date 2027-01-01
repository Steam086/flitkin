//go:build darwin || windows || linux

package main

import (
	"context"
	"time"

	"flitkin/internal/api"
	"flitkin/internal/i18n"
	"flitkin/internal/notices"
)

type systemNotice struct {
	Title, Body, Copy, Target string
	OfferUntil                int64
}

type noticeSource interface {
	OnArrival(func(api.InboxNotice))
	OnOffer(func(context.Context))
	OnTailPairRequest(func(api.TailPairRequest))
}

func watchNotices(dir string, engine noticeSource, post func(systemNotice)) {
	preferences := func() notices.Preferences {
		p := notices.Load(dir)
		if desktopBusNotifications && !p.LinuxNotifications {
			p.MuteArrivals, p.MuteOffers = true, true
		}
		return p
	}
	engine.OnArrival(func(n api.InboxNotice) {
		if !preferences().MuteArrivals {
			post(arrivalNotice(i18n.Load(dir), n))
		}
	})
	engine.OnOffer(func(wait context.Context) {
		until, ok := wait.Deadline()
		if !ok || wait.Err() != nil || !until.After(time.Now()) || preferences().MuteOffers {
			return
		}
		locale := i18n.Load(dir)
		post(systemNotice{Title: locale.Text("notice.temporary"), Body: locale.Text("notice.offer"), OfferUntil: until.Unix()})
	})
	engine.OnTailPairRequest(func(req api.TailPairRequest) {
		if !req.Until.After(time.Now()) || preferences().MuteOffers {
			return
		}
		locale := i18n.Load(dir)
		body := locale.Text("notice.tailPairPrivate")
		if !desktopBusNotifications {
			peer := req.PeerNode
			if peer == "" {
				peer = req.Name
			}
			body = locale.Text("notice.tailPairBody", peer, req.Code)
		}
		post(systemNotice{
			Title:      locale.Text("notice.tailPairTitle"),
			Body:       body,
			OfferUntil: req.Until.Unix(),
		})
	})
}

func arrivalSummary(locale i18n.Locale, n api.InboxNotice) systemNotice {
	m := systemNotice{Title: locale.Text("app.name"), Body: locale.Text("inbox.received", n.Saved)}
	if n.Problem != "" {
		m.Body = locale.Text("inbox.partial", n.Saved, n.Count)
	}
	return m
}

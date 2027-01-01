package gui

import (
	"errors"
	"testing"
	"time"

	"flitkin/internal/api"
	"flitkin/internal/i18n"
)

func TestForegroundChecksEveryPageWithoutSelectingAPhone(t *testing.T) {
	for _, page := range []int{pageDevices, pageFolders, pageShare, pageHistory} {
		s := newPanel(t.Context(), testBackend(t))
		s.page = page
		s.list = []device{{Pin: "selected"}, {Pin: "other"}, {Pin: "desktop", Manual: true}, {Pin: "tail", Policy: "tail"}}
		s.states["desktop"] = presence{offline: true}
		s.states["tail"] = presence{offline: true}
		now := time.Now()
		s.checkVisiblePhones(now, true)
		s.states["other"] = presence{online: true, standby: true, at: now}
		s.checkVisiblePhones(now.Add(14*time.Second), true)
		s.checkVisiblePhones(now.Add(15*time.Second), false)
		if len(s.focus) != 0 {
			t.Fatal("unnecessary background, fresh, or non-LAN check", page)
		}
		s.checkVisiblePhones(now.Add(15*time.Second), true)
		if len(s.focus) != 1 || <-s.focus != "" {
			t.Fatal("missed unselected standby", page)
		}
		s.states["other"] = presence{offline: true}
		s.checkVisiblePhones(now.Add(29*time.Second), true)
		if len(s.focus) != 0 {
			t.Fatal("queued redundant refresh")
		}
		s.checkVisiblePhones(now.Add(30*time.Second), true)
		if len(s.focus) != 1 || <-s.focus != "" {
			t.Fatal("did not interrupt offline backoff", page)
		}
	}
}

func TestFolderStandbyDelayedPollNoFlicker(t *testing.T) {
	s, v, _ := workspacePanel(t)
	s.focus = make(chan string, 1)
	s.prefs.ReducedMotion = true
	s.list[1].Name = "平板"
	a, b := s.list[0], s.list[1]
	v.SetSize(windowWidth, 620)
	v.Frame()
	must(t, v.Click("打开共享文件夹"))
	v.Move(0, 0)
	now := time.Now()
	snap := func(st api.Presence) api.Snapshot {
		return api.Snapshot{Devices: s.list, States: map[string]api.Presence{a.Pin: {Online: true}, b.Pin: st}}
	}
	standby := snap(api.Presence{Online: true, Standby: true, At: now.Add(-time.Minute)})
	s.finishPoll(now, 0, standby, nil, true)
	v.Advance(500 * time.Millisecond)
	if len(s.focus) != 1 || <-s.focus != "" || s.page != pageFolders {
		t.Fatal("folder view did not request an all-phone check")
	}
	row, ok := v.Find(i18n.Text("format.deviceID", a.Name, a.Pin))
	if !ok {
		t.Fatal("missing unaffected sibling", v.Texts())
	}
	before := cloneRGBA(v.Image())
	var q queuedAsyncTasks
	s.taskRunner = q.runner
	deliver := func(offset int, st api.Snapshot) {
		s.fileTask(func(update func(func())) {
			update(func() { s.finishPoll(now.Add(time.Duration(offset)*time.Second), 0, st, nil, true) })
		})
	}
	check := func(online bool) {
		t.Helper()
		v.Advance(16 * time.Millisecond)
		if s.page != pageFolders || s.states[b.Pin].online != online || s.states[b.Pin].offline == online {
			t.Fatal("standby regressed", v.Texts())
		}
		assertRectPixelsEqual(t, "unrelated folder peer", before, v.Image(), row)
	}
	offline := snap(api.Presence{Offline: true, LostAt: now.Add(-4 * time.Second)})
	deliver(3, offline)
	check(true)
	s.finishPoll(now.Add(time.Second), 0, standby, nil, true)
	check(true)
	q.flushOne()
	check(false)
	s.finishPoll(now.Add(2*time.Second), 0, standby, nil, true)
	check(false)
	deliver(6, snap(api.Presence{Online: true, Standby: true, At: now.Add(6 * time.Second)}))
	check(false)
	q.flushOne()
	check(true)
	s.finishPoll(now.Add(5*time.Second), 0, offline, errors.New("late IPC failure"), true)
	check(true)
}

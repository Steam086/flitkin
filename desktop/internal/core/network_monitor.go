package core

import (
	"bytes"
	"net"
	"slices"
	"sync"
	"time"

	"flitkin/internal/diag"
	"flitkin/internal/files"
)

// Only background monitors use these immutable samples. Dials, binds and explicit
// refreshes still enumerate the live interfaces.
type networkSnapshot struct {
	lan     []*net.IPNet
	id      string
	tails   []string
	changed chan struct{}
	next    chan struct{}
}

type networkMonitor struct {
	mu      sync.Mutex
	current networkSnapshot
}

func (m *networkMonitor) snapshot() networkSnapshot {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.current.next == nil {
		m.current.next = make(chan struct{})
		m.current.changed = make(chan struct{})
	}
	return m.current
}

func (e *Engine) monitorNetworks() {
	defer diag.Catch()
	previous := e.networks.snapshot().tails
	ticker := time.NewTicker(3 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-e.ctx.Done():
			return
		case <-ticker.C:
			tails := e.networks.poll(true)
			if len(tails) != 0 && !slices.Equal(previous, tails) {
				e.mu.Lock()
				e.wakeComputerTails()
				e.mu.Unlock()
			}
			previous = tails
		}
	}
}

func (m *networkMonitor) poll(tail bool) []string {
	links, _ := net.Interfaces()
	lan, tails := monitorAddresses(links, monitorLookup(), tail)
	m.publish(lan, tails)
	return tails
}

func monitorAddresses(links []net.Interface, addresses func(*net.Interface) ([]net.Addr, error), tail bool) ([]*net.IPNet, []string) {
	if !tail {
		return files.LANAddresses(links, addresses), nil
	}
	// A tunnel may also qualify for LAN enumeration on some platforms.
	seen := make(map[int][]net.Addr)
	tails := tailAddresses(links, func(l *net.Interface) ([]net.Addr, error) {
		addrs, err := addresses(l)
		seen[l.Index] = addrs
		return addrs, err
	})
	lan := files.LANAddresses(links, func(l *net.Interface) ([]net.Addr, error) {
		if addrs, ok := seen[l.Index]; ok {
			return addrs, nil
		}
		return addresses(l)
	})
	return lan, tails
}

func (m *networkMonitor) publish(lan []*net.IPNet, tails []string) {
	// Only the periodic scanner publishes. Close broadcasts to every watcher,
	// including those still finishing a previous change, without waiting for them.
	s := m.snapshot()
	old := s.next
	s.next = make(chan struct{})
	s.tails = tails
	if !slices.EqualFunc(s.lan, lan, func(a, b *net.IPNet) bool {
		return a.IP.Equal(b.IP) && bytes.Equal(a.Mask, b.Mask)
	}) {
		s.lan, s.id = lan, networkID(lan)
	}
	m.mu.Lock()
	if s.id != m.current.id {
		close(s.changed)
		s.changed = make(chan struct{})
	}
	m.current = s
	close(old)
	m.mu.Unlock()
}

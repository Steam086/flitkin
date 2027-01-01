package diag

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestPeerEnvironmentExport(t *testing.T) {
	dir := t.TempDir()
	for range 2 {
		Run(dir, Service, func() int {
			id := Peer(privateSample)
			PeerWithOS(privateSample, privateSample)
			PeerWithOS(privateSample, "unknown")
			var wg sync.WaitGroup
			for range 16 {
				wg.Go(func() {
					if PeerWithOS(privateSample, "linux") != id {
						t.Error("peer reference changed")
					}
				})
			}
			wg.Wait()
			ReportPeerOS(privateSample, "windows")
			PeerWithOS(privateSample, "linux")
			ReportPeerOS(privateSample, "unknown")
			ReportPeerOS(privateSample, privateSample)
			for i := range 5 {
				PeerWithOS(fmt.Sprint(privateSample, i), "android")
			}
			return 0
		})
	}
	Run(dir, CLI, func() int { PeerWithOS(privateSample, "macos"); return 0 })
	data := exported(t, dir)
	if strings.Contains(data, privateSample) {
		t.Fatal("identity or invalid OS exported")
	}
	var platforms []string
	dec := json.NewDecoder(strings.NewReader(data))
	for dec.More() {
		var v record
		if err := dec.Decode(&v); err != nil {
			t.Fatal(err)
		}
		if v.Event == peerEnv {
			if v.Role != Service {
				t.Fatal("unexpected peer environment outside the service")
			}
			platforms = append(platforms, fmt.Sprintf("%d:%s", v.PeerRef, v.PeerOS))
		}
	}
	want := []string{"1:unknown", "1:linux", "1:windows", "2:android", "3:android", "4:android", "5:android", "6:android"}
	if !slices.Equal(platforms, slices.Concat(want, want)) {
		t.Fatal(platforms)
	}
}

func TestPeerEnvironmentValidation(t *testing.T) {
	v := recordAt(time.Now())
	v.PeerOS, v.PeerRef = "macos", 1
	if v.valid(Service) {
		t.Fatal("platform accepted on unrelated event")
	}
	v.Event = peerEnv
	if !v.valid(Service) {
		t.Fatal("valid peer environment rejected")
	}
	for _, os := range []string{"", "MacBook", "MACOS", privateSample} {
		v.PeerOS = os
		if v.valid(Service) {
			t.Fatal("unrestricted platform accepted")
		}
	}
	v.PeerOS, v.PeerRef = "macos", 0
	if v.valid(Service) {
		t.Fatal("unscoped peer environment")
	}
}

func TestPeerEnvironmentRetriesAfterFullQueue(t *testing.T) {
	r := &recorder{role: Service, queue: make(chan entry, 1)}
	active.Store(r)
	defer active.Store(nil)
	PeerWithOS("a", "macos")
	PeerWithOS("b", "linux")
	if len(r.queue) != 1 {
		t.Fatal("missing initial peer environment")
	}
	<-r.queue
	PeerWithOS("b", "linux")
	if len(r.queue) != 1 || (<-r.queue).PeerOS != "linux" || r.queueDropped.Load() != 1 {
		t.Fatal("dropped metadata suppressed future updates")
	}
}

package core

import (
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"net"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"flitkin/internal/api"
)

func TestProviderSearch(t *testing.T) {
	dir := t.TempDir()
	must(t, os.Mkdir(filepath.Join(dir, "Reports"), 0700))
	must(t, os.WriteFile(filepath.Join(dir, "Reports", "Annual Report.pdf"), []byte("hello"), 0600))
	must(t, os.WriteFile(filepath.Join(dir, ".another"), nil, 0600))
	s := scanServer(t, dir)
	request := func(protocol uint64, refresh byte, q string) []byte {
		t.Helper()
		client, server := net.Pipe()
		defer client.Close()
		client.SetDeadline(time.Now().Add(3 * time.Second))
		go func() {
			defer server.Close()
			s.e.d.browse(t.Context(), negotiatedConn{server, protocol}, s.p, false)
		}()
		if !expectStandby(client, frameAccept, tailBrowse) {
			t.Fatal("no offer")
		}
		data := append(s.request(providerSearch, 0, "", 0), refresh, byte(len(q)))
		_, err := client.Write(append(data, q...))
		if err != nil && err != io.ErrClosedPipe {
			t.Fatal(err)
		}
		b, err := io.ReadAll(client)
		must(t, err)
		return b
	}
	for _, p := range []uint64{testScreen, testMedia, testTree, 0} {
		if data := request(p, 0, "arp"); len(data) != 0 {
			t.Fatal("accepted without negotiation", data)
		}
	}
	for _, q := range []string{"", "  ", "\xff"} {
		if data := request(testSearch, 0, q); len(data) != 0 {
			t.Fatal("accepted invalid query", data)
		}
	}
	first := request(testSearch|capScreen, 0, "ARP")
	if len(first) < 30 || !bytes.Equal(first[:12], []byte{13, 0, 0, 0, 0, 2, 0, 0, 0, 1, 0, 1}) || string(first[14:len(first)-16]) != "/Reports/Annual Report.pdf" || binary.BigEndian.Uint64(first[len(first)-16:]) != 5 {
		t.Fatalf("unexpected search: %x", first)
	}
	if next := request(testSearch, 0, "aRp"); !bytes.Equal(first, next) {
		t.Fatalf("warm result: %x", next)
	}
	if got := s.stats(t).Operations["provider_search"].Scans; got != 1 {
		t.Fatalf("scans=%d", got)
	}
	must(t, os.WriteFile(filepath.Join(dir, "arp"), nil, 0600))
	if next := request(testSearch, 1, "arp"); len(next) < 18 || next[9] != 2 || string(next[14:18]) != "/arp" {
		t.Fatalf("refresh: %x", next)
	}
	rows, err := s.e.FolderActivity(s.p.Pin, false)
	must(t, err)
	for _, r := range rows {
		if r.Name != "fixture" {
			t.Fatalf("unexpected access record: %q", r.Name)
		}
	}
	must(t, s.e.RevokeFolder(s.p.Pin, s.id))
	if next := request(testSearch, 0, "arp"); !bytes.Equal(next, []byte{0}) {
		t.Fatal("revoked", next)
	}
}

func TestSearchWaitsForInputAndChecksIdleResults(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var cache searchCache
		defer cache.close()
		q := make(chan string, 1)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		var scans, checks atomic.Int32
		r := searchFixture(&cache, "phone", func(_ string, emit func(api.RemoteMatch) error) error {
			scans.Add(1)
			return emit(api.RemoteMatch{Path: "/file"})
		})
		r.roots = func(context.Context) (api.FolderPage, error) { checks.Add(1); return r.pages[""], nil }
		live := &liveSearch{ctx: ctx, queries: q, onDemand: true, emit: func(api.SearchUpdate) error { return nil }}
		r.live = live
		done := make(chan error, 1)
		go func() {
			if err := live.awaitQuery(nil, nil); err != nil {
				done <- err
				return
			}
			_, err := r.resolve(api.RemoteRequest{Op: "search", Paths: []string{"/Docs"}})
			done <- err
		}()
		q <- " ? "
		time.Sleep(time.Second)
		q <- "f"
		time.Sleep(200 * time.Millisecond)
		synctest.Wait()
		if scans.Load() != 0 {
			t.Fatal("eager scan")
		}
		q <- "fi"
		time.Sleep(searchTTL + time.Second)
		synctest.Wait()
		before := checks.Load()
		time.Sleep(6 * time.Second)
		synctest.Wait()
		if scans.Load() != 1 || len(done) > 0 || checks.Load() == before {
			t.Fatal(scans.Load(), len(done), checks.Load(), before)
		}
		q <- "file"
		if err := <-done; err != errRefreshSearch {
			t.Fatal(err)
		}
	})
}

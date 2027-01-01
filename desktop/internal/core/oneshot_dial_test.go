package core

import (
	"bytes"
	"context"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"runtime/pprof"
	"testing"
	"time"

	"flitkin/internal/api"
)

func TestOneShotFallbackReleasesDialers(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
	defer cancel()
	path := filepath.Join(t.TempDir(), "draft.txt")
	must(t, os.WriteFile(path, []byte("hello"), 0600))
	s, err := startOneShotSend(ctx, newTestDesktop(t), loopbackNet(), nil, api.OneShotSendRequest{Paths: []string{path}})
	must(t, err)
	defer s.Close()
	state, err := s.Status()
	must(t, err)
	qr, err := parseOneShotQR(state.QR, time.Now())
	must(t, err)
	unused, err := net.Listen("tcp4", "127.0.0.1:0")
	must(t, err)
	closed := netip.MustParseAddrPort(unused.Addr().String())
	must(t, unused.Close())
	request := api.OneShotReceiveRequest{QR: formatOneShotQR(closed, &qr.Endpoints[0], qr.Pin, qr.Token, qr.Expires)}
	var r api.OneShotReceiveSession
	d := newTestDesktop(t)
	pprof.Do(ctx, pprof.Labels("receiver", t.Name()), func(ctx context.Context) {
		r, err = startOneShotReceive(ctx, d, request)
	})
	must(t, err)
	defer r.Close()
	offer := waitRecvStage(t, r, "offer")
	must(t, r.Approve(offer.Prompt, true))
	if waitRecvStage(t, r, "done").Complete != 1 || waitSendDone(t, s).Complete != 1 {
		t.Fatal("backup address not usable")
	}
	r.Close()
	waitComputer(t, ctx, func() bool {
		var stacks bytes.Buffer
		must(t, pprof.Lookup("goroutine").WriteTo(&stacks, 1))
		return !bytes.Contains(stacks.Bytes(), []byte(`"receiver":"`+t.Name()+`"`))
	})
}

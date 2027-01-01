package cli

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"flitkin/internal/api"
	"flitkin/internal/i18n"
)

type shareStub struct {
	*managementStub
	api.OneShotService
	path, qr         string
	prompt           uint64
	approved, closed bool
}

func (s *shareStub) Approve(id uint64, allow bool) error {
	s.prompt, s.approved = id, allow
	return nil
}
func (s *shareStub) Close() error { s.closed = true; return nil }
func (s *shareStub) Share(_ context.Context, q api.ShareRequest) (api.ShareSession, error) {
	if !q.Confirm || q.Campus || q.IP != "192.0.2.1" || len(q.Paths) != 1 {
		return nil, context.Canceled
	}
	s.path = q.Paths[0]
	return s, nil
}
func (s *shareStub) Status() (api.ShareState, error) {
	if s.approved {
		return api.ShareState{Result: i18n.Wire("share.done"), Complete: 1}, nil
	}
	return api.ShareState{Link: "http://example.invalid/private", Pending: "192.0.2.2", Prompt: 12}, nil
}

type sendStub struct{ *shareStub }

func (s sendStub) Status() (api.OneShotSendState, error) {
	if s.approved {
		return api.OneShotSendState{Result: i18n.Wire("transfer.noReceipt")}, nil
	}
	return api.OneShotSendState{QR: "fixture", Pending: "192.0.2.2", Prompt: 13}, nil
}
func (s *shareStub) OneShotSend(_ context.Context, q api.OneShotSendRequest) (api.OneShotSendSession, error) {
	if !q.Confirm || q.IP != "192.0.2.1" || len(q.Paths) != 1 {
		return nil, context.Canceled
	}
	s.path = q.Paths[0]
	return sendStub{s}, nil
}

type receiveStub struct{ *shareStub }

func (s receiveStub) Status() (api.OneShotReceiveState, error) {
	if s.approved {
		return api.OneShotReceiveState{Stage: "done", Result: i18n.Wire("share.done"), Complete: 1}, nil
	}
	return api.OneShotReceiveState{Stage: "offer", Prompt: 14, Files: []api.OfferedFile{{Name: "fixture.txt", Size: 10}}}, nil
}
func (s *shareStub) OneShotReceive(_ context.Context, q api.OneShotReceiveRequest) (api.OneShotReceiveSession, error) {
	s.qr = q.QR
	return receiveStub{s}, nil
}

func TestTemporaryShareSessions(t *testing.T) {
	path := filepath.Join(t.TempDir(), "demo file")
	if err := os.WriteFile(path, []byte("example"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		op, input string
		prompt    uint64
		approved  bool
		code      int
	}{
		{"web", "yes\nyes\n", 12, true, 0}, {"web", "yes\nno\n", 12, false, 1},
		{"send", "yes\nyes\n", 13, true, 1}, {"receive", "fixture\nyes\n", 14, true, 0},
	} {
		t.Run(tc.op, func(t *testing.T) {
			svc := &shareStub{managementStub: managementFixture()}
			args := []string{"share", tc.op}
			if tc.op != "receive" {
				args = append(args, "--ip", "192.0.2.1", "--", path)
			}
			code, out, log := runTailCLI(t, svc, args, tc.input, true)
			if code != tc.code || svc.prompt != tc.prompt || svc.approved != tc.approved || !svc.closed || strings.Contains(out, "private") {
				t.Fatal("unexpected share decision or session lifetime")
			}
			if tc.op == "receive" {
				if svc.qr != "fixture" || !strings.Contains(log, "fixture.txt") {
					t.Fatal("offer not shown")
				}
			} else if svc.path != path {
				t.Fatal("incorrect path")
			}
		})
	}
}

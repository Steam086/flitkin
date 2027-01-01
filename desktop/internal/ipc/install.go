package ipc

import (
	"context"
	"encoding/hex"
	"net"
	"slices"
	"time"

	"flitkin/internal/api"
	"flitkin/internal/i18n"
)

const prepareUpdate = "prepare-update"

type idleService interface{ WhileIdle(func()) }

func (l *Listener) prepareUpdate(ctx context.Context, c net.Conn, s api.Service, instance string) {
	engine, ok := s.(idleService)
	if !ok || instance == "" || instance != l.instance {
		write(c, response{}, api.Fail("UNSUPPORTED_CAPABILITY", i18n.Wire("daemon.upgradeCapability", prepareUpdate)))
		return
	}
	ready := false
	l.WhileIdle(func() {
		engine.WhileIdle(func() {
			ready = true
			if ctx.Err() != nil || write(c, response{ID: instance}, nil) != nil {
				return
			}
			// Keep both gates closed until the service manager signals us. A failed installer must release them.
			select {
			case <-ctx.Done():
			case <-time.After(5 * time.Second):
			}
		})
	})
	if !ready {
		write(c, response{}, api.Fail("BUSY", i18n.Wire("service.restartBusy")))
	}
}

func (cl *Client) CheckService(ctx context.Context, pid int, prepare bool) (api.Snapshot, error) {
	st, err := cl.SnapshotContext(ctx)
	if err != nil {
		return api.Snapshot{}, err
	}
	pin, err := hex.DecodeString(st.LocalPin)
	if pid <= 0 || st.PID != pid || st.IPCVersion != 1 || st.Version == "" || err != nil || len(pin) != 32 || st.States == nil {
		return api.Snapshot{}, i18n.Error("daemon.invalid")
	}
	if !prepare {
		return st, nil
	}
	busy := st.Running != "" || st.Offer != nil || st.Receiving != nil || len(st.TailPairRequests) != 0
	for _, state := range st.States {
		busy = busy || state.Receiving != "" || state.Sending != ""
	}
	if busy {
		return api.Snapshot{}, api.Fail("BUSY", i18n.Wire("service.restartBusy"))
	}
	if st.DaemonInstance == "" || !slices.Contains(st.Capabilities, prepareUpdate) {
		return api.Snapshot{}, i18n.Error("daemon.invalid")
	}
	reply, err := cl.callContext(ctx, request{Op: prepareUpdate, ID: st.DaemonInstance})
	if err != nil {
		return api.Snapshot{}, err
	}
	if reply.ID != st.DaemonInstance {
		return api.Snapshot{}, i18n.Error("daemon.invalid")
	}
	return st, nil
}

package ipc

import (
	"context"
	"encoding/json"
	"net"
	"testing"
	"testing/synctest"
	"time"

	"flitkin/internal/api"
)

type lateTailPair struct{ tailPairStub }

func (s *lateTailPair) TailscaleListen(ctx context.Context, show func(api.TailscaleDiscovery), confirm func(context.Context, api.TailPairRequest) bool) (api.Device, error) {
	show(api.TailscaleDiscovery{DiscoverableUntil: time.Now().Add(5 * time.Minute)})
	time.Sleep(299 * time.Second)
	return s.prompt(ctx, confirm)
}

func (s *lateTailPair) TailscaleJoin(ctx context.Context, _ string, confirm func(context.Context, api.TailPairRequest) bool) (api.Device, error) {
	time.Sleep(15 * time.Second)
	return s.prompt(ctx, confirm)
}

func (s *lateTailPair) prompt(ctx context.Context, confirm func(context.Context, api.TailPairRequest) bool) (api.Device, error) {
	if ctx.Err() != nil || !confirm(ctx, api.TailPairRequest{Code: "123456", Until: time.Now().Add(2 * time.Minute)}) {
		return api.Device{}, context.Canceled
	}
	return api.Device{Name: "Guest"}, nil
}

func TestTailPairIPCAllowsFullConfirmationAfterSetup(t *testing.T) {
	for _, op := range []string{"tail-listen", "tail-join"} {
		t.Run(op, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				server, client := net.Pipe()
				defer client.Close()
				go new(Listener).serve(t.Context(), server, &lateTailPair{})
				enc, dec := json.NewEncoder(client), json.NewDecoder(client)
				if err := enc.Encode(request{Op: op}); err != nil {
					t.Fatal(err)
				}
				if op == "tail-listen" {
					var first response
					if err := dec.Decode(&first); err != nil || first.TailDiscovery == nil {
						t.Fatal("missing readiness", err)
					}
				}
				var prompt, final response
				if err := dec.Decode(&prompt); err != nil || prompt.TailPairRequest == nil {
					t.Fatal("lost confirmation prompt", err, prompt.Error)
				}
				time.Sleep(time.Until(prompt.TailPairRequest.Until) - time.Second)
				if err := enc.Encode(request{Op: "confirm", ID: prompt.TailPairRequest.Code, Allow: true}); err != nil {
					t.Fatal("confirmation window ended early", err)
				}
				if err := dec.Decode(&final); err != nil || final.Error != "" || final.Device == nil || final.Device.Name != "Guest" {
					t.Fatal("lost final response", err, final.Error)
				}
			})
		})
	}
}

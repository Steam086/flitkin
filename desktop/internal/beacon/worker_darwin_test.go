package beacon

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"testing"
	"time"

	"flitkin/internal/api"
)

func workerTicket() api.Nearby {
	return api.Nearby{Service: "464b4201-0123-4567-89ab-0123456789ab", ReplyID: "464b4202-0123-4567-89ab-0123456789ab", Until: time.Now().Add(time.Minute), Records: map[string][]byte{"test": {1, 2, 3}}}
}

func TestWorkerPipe(t *testing.T) {
	input, send := io.Pipe()
	output, reply := io.Pipe()
	defer input.Close()
	defer send.Close()
	defer output.Close()
	defer reply.Close()
	n := workerTicket()
	want := bytes.Repeat([]byte{7}, api.NearbyReplySize)
	got := make(chan []byte, 1)
	n.Reply = func(data []byte) { got <- data }
	done := make(chan error, 2)
	go func() { done <- relay(send, output, n) }()
	go func() {
		defer reply.Close()
		done <- serve(input, reply, func(ctx context.Context, packet api.Nearby, ready func(), background bool) error {
			if !background || packet.Service != n.Service || packet.Reply == nil || !packet.Until.Equal(n.Until) {
				t.Error("unexpected worker payload")
				return io.ErrUnexpectedEOF
			}
			ready()
			packet.Reply(want)
			<-ctx.Done()
			return nil
		})
	}()
	select {
	case data := <-got:
		if !bytes.Equal(data, want) {
			t.Fatal("reply changed")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("missing reply")
	}
	send.Close()
	for range 2 {
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("worker did not stop on EOF")
		}
	}
}

func TestWorkerRejectsInvalidTicket(t *testing.T) {
	for _, change := range []func(*api.Nearby){
		func(n *api.Nearby) { n.Until = time.Now().Add(-time.Second) },
		func(n *api.Nearby) { n.Until = time.Now().Add(time.Hour) },
		func(n *api.Nearby) { n.Records["second"] = []byte{2} },
		func(n *api.Nearby) { n.Service = "" },
		func(n *api.Nearby) { n.ReplyID = "" },
		func(n *api.Nearby) { n.Code = "QR" },
	} {
		n := workerTicket()
		change(&n)
		data, _ := json.Marshal(n)
		if serve(bytes.NewReader(data), io.Discard, nil) == nil {
			t.Fatal("invalid ticket accepted")
		}
	}
}

package beacon

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"flitkin/internal/api"
	"flitkin/internal/diag"
)

const workerArg = "--reconnect-beacon"

func IsWorker(args []string) bool {
	return len(args) == 2 && args[1] == workerArg
}

func Worker() error {
	return serve(os.Stdin, os.Stdout, Advertise)
}

func serve(input io.Reader, output io.Writer, advertise func(context.Context, api.Nearby, func(), bool) error) error {
	var n api.Nearby
	decoder := json.NewDecoder(io.LimitReader(input, 4096))
	if err := decoder.Decode(&n); err != nil {
		return err
	}
	if len(n.Records) != 1 || n.Code != "" || len(n.Service) != 36 || !strings.HasPrefix(n.Service, "464b4201-") ||
		n.ReplyID != "464b4202"+n.Service[8:] || !time.Now().Before(n.Until) || time.Until(n.Until) > 2*time.Minute {
		return errors.New("invalid reconnect beacon")
	}
	ctx, cancel := context.WithDeadline(context.Background(), n.Until)
	defer cancel()
	go func() {
		defer diag.CatchWorker("beacon")
		defer cancel()
		var end any
		_ = decoder.Decode(&end)
	}()
	write := func(data []byte) {
		if _, err := output.Write(data); err != nil {
			cancel()
		}
	}
	n.Reply = write
	return advertise(ctx, n, func() { write([]byte{1}) }, true)
}

func Background() func(context.Context, api.Nearby) error {
	exe, err := os.Executable()
	app := filepath.Dir(filepath.Dir(filepath.Dir(exe)))
	if err != nil || filepath.Ext(app) != ".app" || exe != filepath.Join(app, "Contents/MacOS/flitkind") {
		return nil
	}
	path := filepath.Join(filepath.Dir(exe), "FlitKin")
	return func(ctx context.Context, n api.Nearby) error {
		cmd := exec.CommandContext(ctx, path, workerArg)
		input, err := cmd.StdinPipe()
		if err != nil {
			return err
		}
		defer input.Close()
		output, err := cmd.StdoutPipe()
		if err != nil {
			return err
		}
		defer output.Close()
		cmd.Cancel = input.Close
		cmd.WaitDelay = time.Second
		if err = cmd.Start(); err != nil {
			return err
		}
		pipeErr := relay(input, output, n)
		input.Close()
		if err := cmd.Wait(); err != nil {
			return err
		}
		return pipeErr
	}
}

func relay(input io.Writer, output io.Reader, n api.Nearby) error {
	if err := json.NewEncoder(input).Encode(n); err != nil {
		return err
	}
	var ready [1]byte
	if _, err := io.ReadFull(output, ready[:]); err != nil {
		return err
	}
	if ready[0] != 1 {
		return errors.New("unexpected beacon status")
	}
	diag.Info(diag.LANBluetooth)
	for {
		var packet [api.NearbyReplySize]byte
		if _, err := io.ReadFull(output, packet[:]); err != nil {
			if err == io.EOF {
				return nil
			}
			return err
		}
		n.Reply(packet[:])
	}
}

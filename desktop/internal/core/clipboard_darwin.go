package core

import (
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"

	cs "flitkin/internal/clipsync"
	"flitkin/internal/diag"
	"golang.org/x/sys/unix"
)

const macPNGInput = 3

func systemClipboard(ctx context.Context, body []byte) error {
	return macClipboard(ctx, body)
}

func systemImageClipboard(ctx context.Context, body []byte) error {
	return macClipboard(ctx, body, "--png")
}

func macClipboard(ctx context.Context, body []byte, args ...string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, filepath.Join(filepath.Dir(exe), "FlitKinClipboard"), args...)
	cmd.Stdin = bytes.NewReader(body)
	return cmd.Run()
}

func clipClock() int64 {
	var ts unix.Timespec
	if unix.ClockGettime(unix.CLOCK_MONOTONIC_RAW, &ts) != nil {
		panic("continuous clock unavailable")
	}
	return ts.Nano() / 1e6
}
func clipPipe(ctx context.Context, send func(clipEvent), args ...string) {
	report := func(stage string, err error) {
		if ctx.Err() == nil {
			diag.Note(diag.Helper, err, diag.Detail{Stage: stage, Reason: "clipboard"})
		}
	}
	exe, err := os.Executable()
	if err != nil {
		report("inspect", err)
		return
	}
	// Request raw candidates only on the pipe that validates them before delivery.
	cmd := exec.CommandContext(ctx, filepath.Join(filepath.Dir(exe), "FlitKinClipboard"), append([]string{"--validate-png"}, args...)...)
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		report("helper_pipe", err)
		return
	}
	if err = cmd.Start(); err != nil {
		report("helper_start", err)
		return
	}
	eof := false
	defer func() {
		if !eof {
			_ = cmd.Process.Kill()
		}
		if err := cmd.Wait(); err != nil {
			report("helper_exit", err)
		}
	}()
	for {
		var b [13]byte
		if _, err = io.ReadFull(pipe, b[:]); err != nil {
			eof = err == io.EOF
			if err != io.EOF || len(args) == 0 || args[0] != "--read" {
				report("read_header", err)
			}
			return
		}
		n := binary.BigEndian.Uint32(b[9:])
		if n > cs.Limit {
			report("frame_limit", os.ErrInvalid)
			return
		}
		body := make([]byte, n)
		if _, err = io.ReadFull(pipe, body); err != nil {
			report("read_body", err)
			return
		}
		if b[8] == macPNGInput {
			if png, _ := reusableClipboardPNG(body, false); png == nil || ctx.Err() != nil {
				continue
			}
			b[8] = cs.Image
		}
		send(clipEvent{binary.BigEndian.Uint64(b[:]), b[8], body, b[8] == 255})
	}
}
func watchClip(ctx context.Context, mask byte, send func(clipEvent)) {
	clipPipe(ctx, send, "--watch", strconv.Itoa(int(mask)))
}
func readClip(ctx context.Context) (ev clipEvent) {
	clipPipe(ctx, func(e clipEvent) { ev = e }, "--read")
	return
}
func commitClip(ctx context.Context, kind byte, body []byte, expected uint64) error {
	var args []string
	if kind == cs.Image {
		args = append(args, "--png")
	}
	if expected != 0 {
		args = append(args, "--expect", strconv.FormatUint(expected, 10))
	}
	return macClipboard(ctx, body, args...)
}

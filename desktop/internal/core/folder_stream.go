package core

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"os"
	"syscall"
	"time"

	"flitkin/internal/diag"
	"flitkin/internal/files"
	"flitkin/internal/stream"
)

const streamFile byte = 6
const streamBlock = stream.Block

func serveStream(ctx context.Context, c net.Conn, file *os.File, source os.FileInfo, lanVideo bool) error {
	task := diag.FromContext(ctx)
	task.Checkpoint("open")
	var header [17]byte
	header[0] = streamFile
	binary.BigEndian.PutUint64(header[1:], uint64(source.Size()))
	binary.BigEndian.PutUint64(header[9:], uint64(source.ModTime().UnixMilli()))
	if _, err := c.Write(header[:]); err != nil {
		return err
	}
	if phone, ok := c.(*channel); ok && lanVideo && phone.onTransfer != nil {
		phone.onTransfer(ctx, streamFile)
	}
	var request [12]byte
	var buf []byte
	for {
		if err := c.SetReadDeadline(time.Now().Add(6 * time.Minute)); err != nil {
			return err
		}
		if read, err := io.ReadFull(c, request[:]); err != nil {
			if errors.Is(err, io.EOF) || lanVideo && buf != nil && read == 0 && ctx.Err() == nil && errors.Is(err, syscall.ECONNRESET) {
				return nil
			}
			return err
		}
		off := int64(binary.BigEndian.Uint64(request[:]))
		n := int(binary.BigEndian.Uint32(request[8:]))
		if off < 0 || n <= 0 || n > streamBlock || off > source.Size()-int64(n) || ctx.Err() != nil {
			return errUnknown
		}
		first := buf == nil
		if len(buf) < 4+n {
			size := streamBlock
			if first && n <= 64<<10 {
				size = n
			}
			buf = make([]byte, 4+size)
		}
		if _, err := file.ReadAt(buf[4:4+n], off); err != nil {
			return err
		}
		info, err := file.Stat()
		if err != nil || !files.SameSource(source, info) || ctx.Err() != nil {
			return errUnknown
		}
		binary.BigEndian.PutUint32(buf, uint32(n))
		if err := c.SetWriteDeadline(time.Now().Add(20 * time.Second)); err != nil {
			return err
		}
		if _, err := c.Write(buf[:4+n]); err != nil {
			// Switching files can close the reader while this authorized range is in flight.
			if lanVideo && ctx.Err() == nil && (errors.Is(err, syscall.EPIPE) || errors.Is(err, syscall.ECONNRESET)) {
				return nil
			}
			return err
		}
		if first {
			task.Checkpoint("write")
		}
	}
}

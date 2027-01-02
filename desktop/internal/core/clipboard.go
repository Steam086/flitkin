package core

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"time"
	"unicode/utf8"

	"flitkin/internal/api"
	"flitkin/internal/diag"
	"flitkin/internal/files"
	"flitkin/internal/i18n"
)

var (
	errClipboardDenied     = errors.New(i18n.Wire("clipboard.denied"))
	errClipboardRevoked    = errors.New(i18n.Wire("clipboard.revoked"))
	errClipboardNotGranted = errors.New(i18n.Wire("clipboard.allow"))
)

func declineClipboard(c net.Conn, reason error) error {
	if _, err := c.Write([]byte{2}); err != nil {
		return err
	}
	return reason
}

func (e *Engine) SetClipboard(pin string, allow bool) error {
	return e.setClipboardGrant(pin, allow, false)
}

func (e *Engine) SetImageClipboard(pin string, allow bool) error {
	return e.setClipboardGrant(pin, allow, true)
}

func (e *Engine) setClipboardGrant(pin string, allow, picture bool) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	c := e.phones[pin]
	if c == nil {
		return errUnknown
	}
	e.d.pairs.Lock()
	defer e.d.pairs.Unlock()
	p, err := e.d.readPair(pin)
	if err != nil || p.Expires != 0 || (picture && p.isComputer()) {
		return errUnknown
	}
	if picture {
		p.ImageClipboard = allow
	} else {
		p.Clipboard = allow
	}
	if err := e.d.save(p); err != nil {
		return errors.New(i18n.Wire("clipboard.permissionSave"))
	}
	c.phone.Clipboard, c.phone.ImageClipboard = p.Clipboard, p.ImageClipboard
	return nil
}

func (d *desktop) clipboardAllowed(ctx context.Context, pin string, picture bool) bool {
	p, err := d.readPair(pin)
	if ctx.Err() != nil || err != nil || p.Expires != 0 {
		return false
	}
	if picture {
		return !p.isComputer() && p.ImageClipboard && d.writeImage != nil
	}
	return p.Clipboard && d.writeClipboard != nil
}

func (d *desktop) receiveClipboard(ctx context.Context, c net.Conn, p device, size int64, picture bool) (result error) {
	defer diag.BeginContext(ctx, diag.Clipboard, 0, 0).Complete(&result)

	limit := int64(api.ClipboardLimit)
	if picture {
		limit = files.MaxClipboardImageSize
	}
	if size <= 0 || size > limit {
		return errors.New(i18n.Wire("clipboard.invalid"))
	}
	if !d.clipboardAllowed(ctx, p.Pin, picture) {
		return declineClipboard(c, errClipboardDenied)
	}
	if picture {
		if !d.imageWrite.TryLock() {
			c.Write([]byte{4})
			return errors.New(i18n.Wire("clipboard.imageBusy"))
		}
		defer d.imageWrite.Unlock()
	}
	if _, err := c.Write([]byte{1}); err != nil {
		return err
	}
	body := make([]byte, size)
	if _, err := io.ReadFull(payloadReader{c}, body); err != nil {
		return err
	}
	var digest [sha256.Size]byte
	if _, err := io.ReadFull(payloadReader{c}, digest[:]); err != nil {
		return err
	}
	if digest != sha256.Sum256(body) || (!picture && (!utf8.Valid(body) || len(bytes.TrimSpace(body)) == 0)) {
		if picture {
			return errors.New(i18n.Wire("clipboard.invalidImage"))
		}
		return errors.New(i18n.Wire("clipboard.invalidText"))
	}
	write := d.writeClipboard
	if picture {
		png, err := normalizeClipboardPNG(body, false)
		if err != nil {
			c.Write([]byte{3})
			return err
		}
		body, write = png, d.writeImage
	}
	// Serialize the final clipboard write with revocation, outside network I/O.
	d.pairs.Lock()
	allowed := d.clipboardAllowed(ctx, p.Pin, picture)
	var err error
	if allowed {
		writeCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		err = write(writeCtx, body)
		cancel()
	}
	d.pairs.Unlock()
	if !allowed {
		return declineClipboard(c, errClipboardRevoked)
	}
	if err != nil {
		c.Write([]byte{0})
		return err
	}
	_, err = c.Write(append([]byte{1}, digest[:]...))
	return err
}

func (e *Engine) SendClipboard(parent context.Context, pin, text string) (result error) {
	defer diag.BeginContext(parent, diag.Clipboard, 0, 0).Complete(&result)
	if len(text) > api.ClipboardLimit {
		return errors.New(i18n.Wire("clipboard.large"))
	}
	body := []byte(text)
	if !utf8.Valid(body) || len(bytes.TrimSpace(body)) == 0 {
		return errors.New(i18n.Wire("clipboard.empty"))
	}
	e.mu.Lock()
	ctrl := e.phones[pin]
	if ctrl == nil || !ctrl.phone.isComputer() || ctrl.phone.Expires != 0 {
		e.mu.Unlock()
		return errors.New(i18n.Wire("clipboard.trusted"))
	}
	p := ctrl.phone
	e.mu.Unlock()
	ctx, cancel := context.WithTimeout(parent, 25*time.Second)
	defer cancel()
	stop := context.AfterFunc(ctrl.ctx, cancel)
	defer stop()
	c, err := e.d.fileChannel(ctx, p)
	if err != nil {
		return err
	}
	defer c.Close()
	result = uploadClipboard(c, body)
	if c.reverse != nil && errors.Is(result, errClipboardNotGranted) {
		c.reverse.deniedAt.Store(time.Now().UnixNano())
	}
	return result
}

func uploadClipboard(c net.Conn, body []byte) error {
	c.SetDeadline(time.Now().Add(12 * time.Second))
	unconfirmed := errors.New(i18n.Wire("clipboard.unconfirmed"))
	var reply [1]byte
	if _, err := c.Write(binary.BigEndian.AppendUint32([]byte{offerText, 0, 0}, uint32(len(body)))); err != nil {
		return errors.New(i18n.Wire("clipboard.request"))
	}
	if _, err := io.ReadFull(c, reply[:]); err != nil || reply[0] != 1 {
		if reply[0] == 2 {
			return errClipboardNotGranted
		}
		return errors.New(i18n.Wire("clipboard.rejected"))
	}
	digest := sha256.Sum256(body)
	if _, err := c.Write(body); err != nil {
		return errors.New(i18n.Wire("clipboard.interrupted"))
	}
	if _, err := c.Write(digest[:]); err != nil {
		return unconfirmed
	}
	if _, err := io.ReadFull(c, reply[:]); err != nil {
		return unconfirmed
	}
	switch reply[0] {
	case 0:
		return errors.New(i18n.Wire("clipboard.unavailable"))
	case 2:
		return errClipboardNotGranted
	case 1:
		var ack [sha256.Size]byte
		if _, err := io.ReadFull(c, ack[:]); err == nil && ack == digest {
			return nil
		}
	}
	return unconfirmed
}

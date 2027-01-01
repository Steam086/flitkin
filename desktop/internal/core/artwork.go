package core

import (
	"bytes"
	"context"
	"encoding/binary"
	"image/jpeg"
	"io"
	"net"
	"time"

	"flitkin/internal/api"
	"flitkin/internal/files"
	"flitkin/internal/i18n"
)

func folderHandle(id string) bool {
	if len(id) == 0 || len(id) > 64 {
		return false
	}
	for _, c := range id {
		if !(c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9') {
			return false
		}
	}
	return true
}

func validArtwork(q api.ArtworkRequest) bool {
	if !folderHandle(q.Parent) || q.Size > api.Detail || len(q.Items) < 1 || len(q.Items) > mediaVariant(q.Size).limit().count {
		return false
	}
	seen := make(map[string]bool, len(q.Items))
	for _, item := range q.Items {
		if !folderHandle(item.ID) || seen[item.ID] || !item.HasArtwork() || files.ValidateName(item.Name, files.MaxNameBytes) != nil || q.Size == api.Detail && item.Video() {
			return false
		}
		seen[item.ID] = true
	}
	return true
}

// Background reads must stay on the route that supplied the listing.
func (d *desktop) artworkChannel(ctx context.Context, p device, tail bool) (*channel, error) {
	if tail && p.Policy == "" || !tail && p.Policy == "tail" {
		return nil, errAccess
	}
	if p.isComputer() && !p.isInviter() {
		if tail {
			return d.openLink(ctx, d.latest(p), tailBrowse, true)
		}
		return d.openLink(ctx, d.latest(p), tailBrowse, false)
	}
	if !p.isComputer() && !tail {
		return d.connect(ctx, p, tailBrowse)
	}
	peer := d.link(p.Pin)
	if tail {
		peer = d.tail(p.Pin)
	}
	if peer == nil {
		return nil, errUnknown
	}
	return peer.claim(ctx, browseOffer)
}

func (e *Engine) Artwork(parent context.Context, pin string, q api.ArtworkRequest) ([]api.Artwork, error) {
	if !validArtwork(q) {
		return nil, errManifest
	}
	e.mu.Lock()
	ctrl := e.phones[pin]
	if ctrl == nil || ctrl.phone.Expires != 0 {
		e.mu.Unlock()
		return nil, errUnknown
	}
	p := ctrl.phone
	e.mu.Unlock()
	ctx, cancel := context.WithTimeout(parent, 15*time.Second)
	defer cancel()
	stop := context.AfterFunc(ctrl.ctx, cancel)
	defer stop()
	c, err := e.d.artworkChannel(ctx, p, q.Tail)
	if err != nil {
		return nil, err
	}
	defer c.Close()
	if c.overlay != q.Tail || ctrl.ctx.Err() != nil {
		return nil, errAccess
	}
	return requestArtwork(ctx, c, q)
}

func requestArtwork(ctx context.Context, c net.Conn, q api.ArtworkRequest) ([]api.Artwork, error) {
	op := thumbnailBatch
	if mediaWire(c) {
		op = mediaBatch
	} else if q.Size != api.Thumbnail {
		return nil, api.Fail("UNSUPPORTED_CAPABILITY", i18n.Wire("preview.unavailable"))
	}
	stop := context.AfterFunc(ctx, func() { c.Close() })
	defer stop()
	c.SetDeadline(time.Now().Add(13 * time.Second))
	msg := binary.BigEndian.AppendUint32(append([]byte{op, byte(len(q.Parent))}, q.Parent...), 0)
	if op == mediaBatch {
		msg = append(msg, byte(q.Size))
	}
	msg = append(msg, byte(len(q.Items)))
	for _, item := range q.Items {
		msg = append(append(msg, byte(len(item.ID))), item.ID...)
	}
	if _, err := c.Write(msg); err != nil {
		return nil, err
	}
	var h [1]byte
	if _, err := io.ReadFull(c, h[:]); err != nil {
		return nil, err
	}
	if h[0] == 0 {
		return nil, api.Fail("ACCESS_LOST", i18n.Wire("folder.unavailable"))
	}
	if h[0] != op || !replyByte(c, byte(len(q.Items))) {
		return nil, errManifest
	}
	result := make([]api.Artwork, len(q.Items))
	for i, item := range q.Items {
		a, err := readArtwork(c, op, mediaVariant(q.Size), item.Video())
		if err != nil {
			return nil, err
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		result[i] = a
	}
	return result, nil
}

func readArtwork(r io.Reader, op byte, variant mediaVariant, video bool) (api.Artwork, error) {
	var raw [23]byte
	header := raw[:]
	if op == thumbnailBatch {
		header = header[19:]
	}
	if _, err := io.ReadFull(r, header); err != nil {
		return api.Artwork{}, err
	}
	be := binary.BigEndian
	n := int(be.Uint32(raw[19:]))
	limit := variant.limit()
	if n > limit.bytes || n < 0 {
		return api.Artwork{}, errManifest
	}
	var a api.Artwork
	w, h := int(be.Uint16(raw[6:])), int(be.Uint16(raw[8:]))
	if op == mediaBatch {
		kind, pixels := mediaImage, 128_000_000
		if video {
			kind, pixels = mediaVideo, 36_000_000
		}
		a.Width, a.Height = int(be.Uint16(raw[2:])), int(be.Uint16(raw[4:]))
		a.Duration = int64(be.Uint64(raw[10:]))
		if raw[1] != kind || a.Width > 32768 || a.Height > 32768 ||
			(a.Width == 0) != (a.Height == 0) || a.Width*a.Height > pixels ||
			a.Duration < 0 || a.Duration > 1<<53 || !video && a.Duration != 0 {
			return api.Artwork{}, errManifest
		}
		if raw[0] != mediaOK {
			if raw[18] != 0 || n != 0 || w != 0 || h != 0 {
				return api.Artwork{}, errManifest
			}
			a.Busy, a.Stale = raw[0] == mediaBusy, raw[0] == mediaStale
			return a, nil
		}
		if raw[18] != mediaJPEG {
			return api.Artwork{}, errManifest
		}
	} else if n == 0 {
		return a, nil
	}
	if n < 4 {
		return api.Artwork{}, errManifest
	}
	a.JPEG = make([]byte, n)
	if _, err := io.ReadFull(r, a.JPEG); err != nil {
		return api.Artwork{}, err
	}
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(a.JPEG))
	if err != nil || cfg.Width < 1 || cfg.Height < 1 || cfg.Width > limit.edge || cfg.Height > limit.edge ||
		op == mediaBatch && (cfg.Width != w || cfg.Height != h) {
		return api.Artwork{}, errManifest
	}
	return a, nil
}

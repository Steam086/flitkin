//go:build !linux

package core

import "context"

func newDesktopClipHub(ctx context.Context, _ *desktop) *clipHub {
	return newClipHub(ctx)
}

func (h *clipHub) initClipboard() {
	h.watchClip, h.write = watchClip, commitClip
}

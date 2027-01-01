//go:build !linux

package core

import "context"

func (d *thumbnailDecoder) videoFrame(context.Context, thumbnailSource, string) {
	d.result.status = mediaUnsupported
}

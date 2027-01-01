//go:build !darwin

package core

import "context"

func nativeThumbnails(context.Context, []thumbnailSource, mediaVariant) *thumbnailDecoder { return nil }

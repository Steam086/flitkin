package core

import (
	"context"
	"image"
)

const movieBlankLimit = 45

// Reject small placeholders and blank covers before spending the remaining budget on seeks.
func (d *thumbnailDecoder) useMovieCover(ctx context.Context, img *image.RGBA) bool {
	if img == nil || ctx.Err() != nil {
		return false
	}
	w, h := img.Rect.Dx(), img.Rect.Dy()
	minimum := 128
	if d.variant == mediaPreview {
		minimum = 640
	}
	if source := int(max(d.result.width, d.result.height)); source > 0 {
		minimum = min(minimum, source)
	}
	if min(w, h) < 32 || max(w, h) < minimum || movieBlankScore(img) >= movieBlankLimit {
		return false
	}
	d.encode(ctx, img)
	return d.result.status == mediaOK
}

func selectMovieFrame(ctx context.Context, duration uint64, decode func(ms uint64) *image.RGBA) *image.RGBA {
	times := []uint64{duration / 4, duration / 2, duration * 3 / 4, duration / 10}
	switch {
	case duration == 0:
		times = []uint64{2000, 10000, 500}
	case duration < 100:
		times = []uint64{0}
	case duration > 20_000:
		times = append(times, 2000)
	}
	var best image.RGBA
	bestScore := 101
	for i, ms := range times {
		if ctx.Err() != nil {
			break
		}
		frame := decode(ms)
		if frame == nil && i == 0 && ms != 0 && ctx.Err() == nil {
			frame = decode(0)
			if frame == nil {
				return nil
			}
		}
		if frame == nil {
			continue
		}
		score := movieBlankScore(frame)
		if score < bestScore {
			if score < movieBlankLimit || i == len(times)-1 {
				return frame
			}
			// Both decoders reuse their RGBA storage for the next seek.
			best.Pix = append(best.Pix[:0], frame.Pix...)
			best.Rect, best.Stride = frame.Rect, frame.Stride
			bestScore = score
		}
	}
	if best.Pix == nil {
		return nil
	}
	return &best
}

// Measure distance to black and white in all channels so saturated colors still count as content.
func movieBlankScore(img *image.RGBA) int {
	w, h := img.Rect.Dx(), img.Rect.Dy()
	dx, dy := max(1, w/64), max(1, h/64)
	var blank, total int
	for y := dy / 2; y < h; y += dy {
		row := img.Pix[y*img.Stride:]
		for x := dx / 2; x < w; x += dx {
			i := 4 * x
			r, g, b := row[i], row[i+1], row[i+2]
			distance := min(max(r, g, b), 255-min(r, g, b))
			if distance <= 40 {
				blank += 255 - int(distance)
			}
			total++
		}
	}
	return blank * 100 / (255 * total)
}

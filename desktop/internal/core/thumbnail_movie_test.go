package core

import (
	"context"
	"image"
	"image/color"
	"image/draw"
	"slices"
	"testing"
)

func TestMovieFrameSelection(t *testing.T) {
	frame := image.NewRGBA(image.Rect(0, 0, 100, 1))
	for _, tc := range []struct {
		name     string
		duration uint64
		dark     []int
		want     int
	}{
		{"letterbox", 60000, []int{25}, 25},
		{"small logo", 60000, []int{96, 20}, 20},
		{"all dark", 60000, []int{100, 60, 90, 80, -1}, 60},
		{"black", 8000, []int{100, 100, 100, 100}, 100},
		{"single frame", 40, []int{100}, 100},
		{"missing duration", 0, []int{100, 20}, 20},
		{"failed seek", 0, []int{-1, 10}, 10},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var seeks []uint64
			got := selectMovieFrame(t.Context(), tc.duration, func(ms uint64) *image.RGBA {
				if len(seeks) >= len(tc.dark) || slices.Contains(seeks, ms) || tc.duration > 0 && ms >= tc.duration {
					t.Fatalf("unexpected seek to %d after %v", ms, seeks)
				}
				dark := tc.dark[len(seeks)]
				seeks = append(seeks, ms)
				draw.Draw(frame, frame.Bounds(), image.Black, image.Point{}, draw.Src)
				if dark < 0 {
					return nil
				}
				draw.Draw(frame, image.Rect(dark, 0, 100, 1), image.NewUniform(color.Gray{128}), image.Point{}, draw.Src)
				return frame
			})
			if got == nil || len(seeks) != len(tc.dark) || tc.dark[0] < 0 && seeks[1] != 0 {
				t.Fatalf("missing frame or wrong seeks: %v", seeks)
			}
			for x := range 100 {
				if (got.RGBAAt(x, 0).R == 0) != (x < tc.want) {
					t.Fatalf("wrong fallback at pixel %d after %v", x, seeks)
				}
			}
		})
	}
}

func TestMovieFrameSkipsWhiteTitleCardButKeepsBrightColors(t *testing.T) {
	frame := image.NewRGBA(image.Rect(0, 0, 10, 10))
	yellow := color.RGBA{255, 255, 0, 255}
	calls := 0
	got := selectMovieFrame(t.Context(), 30000, func(uint64) *image.RGBA {
		calls++
		if calls == 1 {
			draw.Draw(frame, frame.Bounds(), image.NewUniform(color.Gray{245}), image.Point{}, draw.Src)
			draw.Draw(frame, image.Rect(0, 0, 10, 1), image.Black, image.Point{}, draw.Src)
		} else {
			draw.Draw(frame, frame.Bounds(), image.NewUniform(yellow), image.Point{}, draw.Src)
		}
		return frame
	})
	if calls != 2 || got == nil || got.RGBAAt(5, 5) != yellow {
		t.Fatal("expected yellow scene after white title card", calls)
	}
}

func TestMovieFrameStopsOnCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	calls := 0
	selectMovieFrame(ctx, 60000, func(uint64) *image.RGBA {
		calls++
		cancel()
		return nil
	})
	if calls != 1 {
		t.Fatal("retried a cancelled movie", calls)
	}
}

package core

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"image"
	"image/gif"
	"image/jpeg"
	"image/png"
	"io"
	"os/exec"
	"strconv"

	"golang.org/x/image/draw"
	"golang.org/x/image/webp"
)

const (
	imageSourceBytes    = 32 << 20
	portableImagePixels = 36_000_000
	imageHeaderBytes    = 1 << 20
)

type thumbnailDecoder struct {
	variant mediaVariant
	result  mediaResult
	cmd     *exec.Cmd
	pixels  io.ReadCloser
	seeks   io.WriteCloser
	rgba    image.RGBA
	jpeg    bytes.Buffer
}

func startThumbnails(ctx context.Context, helper string, sources []thumbnailSource, variant mediaVariant) *thumbnailDecoder {
	cmd := exec.CommandContext(ctx, helper, strconv.Itoa(variant.limit().edge))
	cmd.Dir = "/"
	cmd.Env = []string{}
	for _, src := range sources {
		if src.file != nil {
			cmd.ExtraFiles = append(cmd.ExtraFiles, src.file)
			cmd.Args = append(cmd.Args, src.ext)
		}
	}
	if len(cmd.ExtraFiles) == 0 {
		return nil
	}
	r, err := cmd.StdoutPipe()
	if err != nil {
		return nil
	}
	seeks, err := cmd.StdinPipe()
	if err != nil {
		r.Close()
		return nil
	}
	if cmd.Start() != nil {
		r.Close()
		seeks.Close()
		return nil
	}
	return &thumbnailDecoder{variant: variant, cmd: cmd, pixels: r, seeks: seeks}
}

func (d *thumbnailDecoder) close() {
	if d.cmd != nil {
		d.seeks.Close()
		d.pixels.Close()
		d.cmd.Process.Kill()
		d.cmd.Wait()
	}
}

func (d *thumbnailDecoder) next(ctx context.Context, allowSeek bool) *image.RGBA {
	var header [28]byte
	if _, err := io.ReadFull(d.pixels, header[:]); err != nil {
		return nil
	}
	be := binary.BigEndian
	w, h := be.Uint32(header[:]), be.Uint32(header[4:])
	sw, sh := be.Uint32(header[8:]), be.Uint32(header[12:])
	ms, status := be.Uint64(header[16:]), be.Uint32(header[24:])
	edge := d.variant.limit().edge
	if sw > 24576 || sh > 24576 || (sw == 0) != (sh == 0) || sw*sh > 64_000_000 || ms > 1<<53 {
		d.pixels.Close()
		return nil
	}
	// Only the initial movie header may invite seeks on the same verified descriptor.
	const movieReady, movieWithCovers = 255, 254
	if allowSeek && d.seeks != nil && (status == movieReady || status == movieWithCovers) && w == 0 && h == 0 && sw*sh <= 36_000_000 {
		defer fmt.Fprintln(d.seeks, -1)
		request := func(at int64) *image.RGBA {
			if ctx.Err() != nil {
				return nil
			}
			if _, err := fmt.Fprintln(d.seeks, at); err != nil {
				d.pixels.Close()
				return nil
			}
			return d.next(ctx, false)
		}
		if status == movieWithCovers {
			const embedded, system = -2, -3
			if d.useMovieCover(ctx, request(embedded)) || d.useMovieCover(ctx, request(system)) {
				return nil // Already encoded within the variant budget.
			}
		}
		return selectMovieFrame(ctx, ms, func(at uint64) *image.RGBA { return request(int64(at)) })
	}
	if status != 0 && status != uint32(mediaTooLarge) && status != uint32(mediaDecodeFailed) {
		d.pixels.Close()
		return nil
	}
	d.result.mediaInfo = mediaInfo{uint16(sw), uint16(sh), ms}
	if w == 0 && h == 0 && status != 0 {
		d.result.status = byte(status)
		return nil
	}
	if status != 0 || w == 0 || h == 0 || w > uint32(edge) || h > uint32(edge) {
		d.pixels.Close()
		return nil
	}
	if d.rgba.Pix == nil {
		d.rgba.Pix = make([]byte, 4*edge*edge)
	}
	d.rgba.Pix = d.rgba.Pix[:4*w*h]
	d.rgba.Stride = 4 * int(w)
	d.rgba.Rect = image.Rect(0, 0, int(w), int(h))
	if _, err := io.ReadFull(d.pixels, d.rgba.Pix); err != nil {
		return nil
	}
	return &d.rgba
}

func (d *thumbnailDecoder) extract(ctx context.Context, src thumbnailSource) mediaResult {
	d.result = mediaResult{status: mediaDecodeFailed}
	if src.file == nil || ctx.Err() != nil {
		return d.result
	}
	var img *image.RGBA
	if d.pixels != nil {
		movie := movieFormat(src.ext) != ""
		img = d.next(ctx, movie)
		if !movie {
			d.result.duration = 0
		} else if uint32(d.result.width)*uint32(d.result.height) > 36_000_000 {
			return mediaResult{status: mediaTooLarge}
		}
	} else if format := movieFormat(src.ext); format != "" {
		d.videoFrame(ctx, src, format)
		return d.result
	} else {
		img = d.portableThumbnail(ctx, src)
	}
	d.encode(ctx, img)
	return d.result
}

func (d *thumbnailDecoder) encode(ctx context.Context, img *image.RGBA) {
	if img == nil || ctx.Err() != nil {
		return
	}
	qualities := []int{78, 60}
	if d.variant != mediaThumb {
		qualities = []int{87, 75, 55}
	}
	for _, quality := range qualities {
		d.jpeg.Reset()
		if jpeg.Encode(&d.jpeg, img, &jpeg.Options{Quality: quality}) == nil && d.jpeg.Len() <= d.variant.limit().bytes && ctx.Err() == nil {
			d.result.status = mediaOK
			d.result.w, d.result.h = uint16(img.Rect.Dx()), uint16(img.Rect.Dy())
			d.result.jpeg = d.jpeg.Bytes()
			return
		}
	}
	d.result.status = mediaTooLarge
}

func portableImageDecoder(ext string) (func(io.Reader) (image.Config, error), func(io.Reader) (image.Image, error)) {
	switch ext {
	case "jpg", "jpeg":
		return jpeg.DecodeConfig, jpeg.Decode
	case "png":
		return png.DecodeConfig, png.Decode
	case "gif":
		return gif.DecodeConfig, gif.Decode
	case "webp":
		return webp.DecodeConfig, webp.Decode
	}
	return nil, nil
}

func (d *thumbnailDecoder) portableThumbnail(ctx context.Context, src thumbnailSource) *image.RGBA {
	config, decode := portableImageDecoder(src.ext)
	if config == nil {
		d.result.status = mediaUnsupported
		return nil
	}
	fi, err := src.file.Stat()
	if err != nil || fi.Size() <= 0 || ctx.Err() != nil {
		return nil
	}
	if fi.Size() > imageSourceBytes {
		d.result.status = mediaTooLarge
		return nil
	}
	file := io.NewSectionReader(src.file, 0, fi.Size())
	var header bytes.Buffer
	r := bufio.NewReader(io.TeeReader(io.LimitReader(file, imageHeaderBytes), &header))
	cfg, err := config(r)
	w, h := cfg.Width, cfg.Height
	if err != nil || w < 1 || h < 1 || ctx.Err() != nil {
		return nil
	}
	if w > 16384 || h > 16384 || w*h > portableImagePixels {
		d.result.status = mediaTooLarge
		return nil
	}
	orientation := 1
	if src.ext == "jpg" || src.ext == "jpeg" {
		orientation = jpegOrientation(header.Bytes())
		if orientation >= 5 {
			w, h = h, w
		}
	}
	d.result.width, d.result.height = uint16(w), uint16(h)
	// Rewind using the checked prefix: a concurrent rewrite must not replace the dimensions.
	r.Reset(io.MultiReader(&header, file))
	img, err := decode(r)
	if err != nil || ctx.Err() != nil {
		return nil
	}
	return orientThumbnail(scaledThumbnail(img, d.variant.limit().edge), orientation)
}

func scaledThumbnail(img image.Image, limit int) *image.RGBA {
	return scaleThumbnailWith(img, limit, draw.BiLinear)
}

func scaleThumbnailWith(img image.Image, limit int, scaler draw.Scaler) *image.RGBA {
	w, h := img.Bounds().Dx(), img.Bounds().Dy()
	if edge := max(w, h); edge > limit {
		w, h = max(1, w*limit/edge), max(1, h*limit/edge)
	}
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(dst, dst.Bounds(), image.White, image.Point{}, draw.Src)
	scaler.Scale(dst, dst.Bounds(), img, img.Bounds(), draw.Over, nil)
	return dst
}

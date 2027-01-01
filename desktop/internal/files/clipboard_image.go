package files

import (
	"bytes"
	"image"
	"image/gif"
	"image/jpeg"
	"image/png"
	"io"
	"path/filepath"
	"strings"

	"github.com/disintegration/imaging"
	"golang.org/x/image/bmp"
	"golang.org/x/image/webp"

	"flitkin/internal/i18n"
)

const MaxClipboardImageSize = 32 << 20

func ImageConfigReader(path string) func(io.Reader) (image.Config, error) {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".jpg", ".jpeg", ".jfif":
		return jpeg.DecodeConfig
	case ".png":
		return png.DecodeConfig
	case ".gif":
		return gif.DecodeConfig
	case ".webp":
		return webp.DecodeConfig
	case ".bmp":
		return bmp.DecodeConfig
	}
	return nil
}

func ClipboardPNG(data []byte, config func(io.Reader) (image.Config, error)) ([]byte, error) {
	invalid := i18n.Error("image.read")
	if len(data) == 0 || len(data) > MaxClipboardImageSize {
		return nil, invalid
	}
	if config == nil {
		config = func(r io.Reader) (image.Config, error) {
			cfg, format, err := image.DecodeConfig(r)
			switch format {
			case "png", "jpeg", "gif", "webp", "bmp":
				return cfg, err
			}
			return image.Config{}, invalid
		}
	}
	cfg, err := config(bytes.NewReader(data))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 {
		return nil, invalid
	}
	if cfg.Width > 16384 || cfg.Height > 16384 || cfg.Width*cfg.Height > 40_000_000 {
		return nil, i18n.Error("image.dimensions")
	}
	img, err := imaging.Decode(bytes.NewReader(data), imaging.AutoOrientation(true))
	if err != nil {
		return nil, invalid
	}
	var out bytes.Buffer
	encoder := png.Encoder{CompressionLevel: png.BestSpeed}
	if err := encoder.Encode(&out, img); err != nil {
		return nil, i18n.Error("image.convert")
	}
	return out.Bytes(), nil
}

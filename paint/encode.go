package paint

import (
	"bytes"
	"image"
	"image/jpeg"
	"image/png"
	"io"
	"strings"

	_ "golang.org/x/image/bmp"

	"github.com/adrianliechti/scout/internal/codec/animation"
	"github.com/adrianliechti/scout/internal/codec/avif"
	"github.com/adrianliechti/scout/internal/codec/ico"
)

// Encode writes an image as PNG or JPEG (format "jpeg"/"jpg"; quality
// 1-100, 0 for the default 80). PNG uses fast compression.
func Encode(w io.Writer, img image.Image, format string, quality int) error {
	switch strings.ToLower(format) {
	case "jpeg", "jpg":
		if quality <= 0 || quality > 100 {
			quality = 80
		}
		return jpeg.Encode(w, opaque(img), &jpeg.Options{Quality: quality})
	}
	enc := png.Encoder{CompressionLevel: png.BestSpeed}
	return enc.Encode(w, img)
}

// EncodeBytes is Encode into a byte slice.
func EncodeBytes(img image.Image, format string, quality int) ([]byte, error) {
	var buf bytes.Buffer
	if err := Encode(&buf, img, format, quality); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// opaque returns img; JPEG has no alpha, so RGBA images are flattened over
// white.
func opaque(img image.Image) image.Image {
	rgba, ok := img.(*image.RGBA)
	if !ok || rgba.Opaque() {
		return img
	}
	out := image.NewRGBA(rgba.Bounds())
	for i := 0; i < len(rgba.Pix); i += 4 {
		a := 255 - uint32(rgba.Pix[i+3])
		out.Pix[i] = uint8(uint32(rgba.Pix[i]) + a)
		out.Pix[i+1] = uint8(uint32(rgba.Pix[i+1]) + a)
		out.Pix[i+2] = uint8(uint32(rgba.Pix[i+2]) + a)
		out.Pix[i+3] = 255
	}
	return out
}

// Decode decodes a PNG, JPEG, GIF, WebP, AVIF, ICO or BMP image.
// Animated images present their first frame until sampled by the browser.
func Decode(data []byte) (image.Image, error) {
	if ico.IsIcon(data) {
		return ico.Decode(data, 0)
	}
	if im, err := animation.Decode(data); im != nil || err != nil {
		return im, err
	}
	if len(data) >= 12 && string(data[4:8]) == "ftyp" {
		return avif.Decode(data)
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	return img, err
}

// DecodeConfig returns the dimensions of an encoded image.
func DecodeConfig(data []byte) (image.Config, error) {
	if ico.IsIcon(data) {
		return ico.DecodeConfig(data)
	}
	if len(data) >= 12 && string(data[4:8]) == "ftyp" {
		return avif.DecodeConfig(data)
	}
	c, _, err := image.DecodeConfig(bytes.NewReader(data))
	return c, err
}

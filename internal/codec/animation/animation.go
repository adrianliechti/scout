// Package animation decodes animated GIF, WebP and PNG images. Frames are
// composited once, before publication, so concurrent paint workers always
// see a consistent image even when the display skips a frame.
package animation

import (
	"bytes"
	"errors"
	"image"
	"image/draw"
	"sort"
	"time"
)

// Image presents its first frame to ordinary image consumers.
type Image struct {
	image.Image
	frames   []*image.RGBA
	ends     []time.Duration
	duration time.Duration
	plays    uint32 // 0 repeats forever
}

// Frame returns the displayed image and its index at elapsed playback time.
// A finite animation holds the final frame after the last play.
func (a *Image) Frame(elapsed time.Duration) (*image.RGBA, int) {
	elapsed = max(elapsed, 0)
	i := len(a.frames) - 1
	if a.plays == 0 || elapsed/a.duration < time.Duration(a.plays) {
		t := elapsed % a.duration
		i = sort.Search(len(a.ends), func(i int) bool { return t < a.ends[i] })
	}
	return a.frames[i], i
}

const (
	maxFrames = 1024
	maxPixels = 32 << 20 // 128 MiB of RGBA per animation
)

var errInvalid = errors.New("animation: invalid frame data")

// Decode handles the animated containers. A nil result with no error
// leaves an ordinary still image to the caller's decoder.
func Decode(data []byte) (image.Image, error) {
	switch {
	case bytes.HasPrefix(data, []byte("GIF8")):
		return decodeGIF(data)
	case bytes.HasPrefix(data, []byte(pngMagic)) && bytes.Contains(data, []byte("acTL")):
		return decodePNG(data)
	case len(data) >= 30 && string(data[:4]) == "RIFF" && string(data[8:16]) == "WEBPVP8X" && data[20]&2 != 0:
		return decodeWebP(data)
	}
	return nil, nil
}

func capacity(w, h int) int {
	if w < 1 || h < 1 {
		return 0
	}
	return min(maxFrames, maxPixels/w/h)
}

const (
	keep = iota
	background
	previous
)

type builder struct {
	Image
	bounds image.Rectangle
	base   *image.RGBA
}

func (b *builder) add(src image.Image, rect image.Rectangle, delay time.Duration, op draw.Op, disposal int) {
	// Tiny frame delays in web images conventionally mean 100ms.
	if delay < 11*time.Millisecond {
		delay = 100 * time.Millisecond
	}
	dst := image.NewRGBA(b.bounds)
	if b.base != nil && !(op == draw.Src && rect == b.bounds) {
		copy(dst.Pix, b.base.Pix)
	}
	draw.Draw(dst, rect, src, src.Bounds().Min, op)
	b.frames = append(b.frames, dst)
	b.duration += delay
	b.ends = append(b.ends, b.duration)
	switch disposal {
	case previous: // the old canvas is already the next starting point
	case background:
		if rect == b.bounds {
			b.base = nil
		} else {
			b.base = image.NewRGBA(b.bounds)
			copy(b.base.Pix, dst.Pix)
			draw.Draw(b.base, rect, image.Transparent, image.Point{}, draw.Src)
		}
	default:
		b.base = dst
	}
}

func (b *builder) result() (image.Image, error) {
	switch len(b.frames) {
	case 0:
		return nil, errInvalid
	case 1:
		return b.frames[0], nil
	}
	b.Image.Image = b.frames[0]
	return &b.Image, nil
}

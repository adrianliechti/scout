// Package ico reads Windows icon directories containing PNG or DIB images.
package ico

import (
	"bytes"
	"encoding/binary"
	"errors"
	"image"
	"image/color"
	"image/png"
	"sort"
)

var (
	le      = binary.LittleEndian
	invalid = errors.New("ico: invalid or unsupported icon")
)

// IsIcon identifies an ICONDIR header. Cursors have a different type.
func IsIcon(data []byte) bool { return len(data) >= 6 && string(data[:4]) == "\x00\x00\x01\x00" }

type entry struct {
	w, h, bits int
	png        bool
	data       []byte
}

// Pick the smallest representation at least as large as requested,
// otherwise the largest available. Prefer greater bit depth on ties.
func entries(data []byte, size int) []entry {
	if !IsIcon(data) {
		return nil
	}
	n := int(le.Uint16(data[4:]))
	if n == 0 || n > 256 || len(data) < 6+n*16 {
		return nil
	}
	var out []entry
	for i := range n {
		d := data[6+16*i:]
		w, h := int(d[0]), int(d[1])
		if w == 0 {
			w = 256
		}
		if h == 0 {
			h = 256
		}
		offset, length := uint64(le.Uint32(d[12:])), uint64(le.Uint32(d[8:]))
		if offset < uint64(6+n*16) || offset+length > uint64(len(data)) || length < 16 {
			continue
		}
		e := entry{w: w, h: h, bits: int(le.Uint16(d[6:])), data: data[offset : offset+length]}
		if string(e.data[:8]) == "\x89PNG\r\n\x1a\n" {
			// Check IHDR directly before passing any compressed data to image/png.
			if length < 33 || string(e.data[12:16]) != "IHDR" || binary.BigEndian.Uint32(e.data[16:]) != uint32(w) || binary.BigEndian.Uint32(e.data[20:]) != uint32(h) {
				continue
			}
			e.png = true
			if e.bits == 0 {
				e.bits = 32
			}
		} else {
			if length < 40 || le.Uint32(e.data[4:]) != uint32(w) || le.Uint32(e.data[8:]) != uint32(2*h) || le.Uint16(e.data[12:]) != 1 || le.Uint32(e.data[16:]) != 0 {
				continue
			}
			e.bits = int(le.Uint16(e.data[14:]))
			switch e.bits {
			case 1, 4, 8, 16, 24, 32:
			default:
				continue
			}
		}
		out = append(out, e)
	}
	rank := func(e entry) int {
		side := min(e.w, e.h)
		if size > 0 && side >= size {
			return side
		}
		return 512 - side
	}
	sort.SliceStable(out, func(i, j int) bool {
		if a, b := rank(out[i]), rank(out[j]); a != b {
			return a < b
		}
		return out[i].bits > out[j].bits
	})
	return out
}

// DecodeConfig returns the natural dimensions of the largest icon.
func DecodeConfig(data []byte) (image.Config, error) {
	es := entries(data, 0)
	if len(es) == 0 {
		return image.Config{}, invalid
	}
	return image.Config{ColorModel: color.NRGBAModel, Width: es[0].w, Height: es[0].h}, nil
}

// Decode reads an icon for a size in device pixels (zero for natural size).
func Decode(data []byte, size int) (image.Image, error) {
	for _, e := range entries(data, size) {
		if e.png {
			if im, err := png.Decode(bytes.NewReader(e.data)); err == nil {
				return im, nil
			}
		} else if im := e.bitmap(); im != nil {
			return im, nil
		}
	}
	return nil, invalid
}

// A BI_RGB icon stores bottom-up, DWORD-aligned XOR rows followed by
// a 1-bit AND mask. The DIB header's height counts both planes.
func (e entry) bitmap() *image.NRGBA {
	d := e.data
	header := int(le.Uint32(d))
	switch header {
	case 40, 52, 56, 108, 124:
	default:
		return nil
	}
	if header > len(d) {
		return nil
	}
	colors := int(le.Uint32(d[32:]))
	if e.bits <= 8 && colors == 0 {
		colors = 1 << e.bits
	}
	if colors < 0 || colors > 256 || header+4*colors > len(d) {
		return nil
	}
	palette := d[header : header+colors*4]
	data := d[header+colors*4:]
	stride := (e.w*e.bits + 31) / 32 * 4
	maskStride := (e.w + 31) / 32 * 4
	if len(data) < stride*e.h {
		return nil
	}
	mask := data[stride*e.h:]
	if len(mask) < maskStride*e.h && (e.bits != 32 || len(mask) != 0) {
		return nil
	}
	im := image.NewNRGBA(image.Rect(0, 0, e.w, e.h))
	hasAlpha := false
	for y := range e.h {
		row := data[(e.h-1-y)*stride:]
		for x := range e.w {
			var c color.NRGBA
			switch e.bits {
			case 1, 4, 8:
				bit := x * e.bits
				index := int(row[bit/8]>>(8-e.bits-bit%8)) & ((1 << e.bits) - 1)
				if index >= colors {
					return nil
				}
				px := palette[4*index:]
				c = color.NRGBA{R: px[2], G: px[1], B: px[0], A: 255}
			case 16:
				v := le.Uint16(row[2*x:])
				expand := func(q uint16) byte { return byte((q & 31) * 255 / 31) }
				c = color.NRGBA{R: expand(v >> 10), G: expand(v >> 5), B: expand(v), A: 255}
			case 24, 32:
				px := row[x*(e.bits/8):]
				c = color.NRGBA{R: px[2], G: px[1], B: px[0], A: 255}
				if e.bits == 32 {
					c.A = px[3]
					hasAlpha = hasAlpha || c.A != 0
				}
			}
			im.SetNRGBA(x, y, c)
		}
	}
	// Older 32-bit icons leave the fourth byte zero throughout. Only
	// those and the lower depths use the AND mask for transparency.
	if !hasAlpha {
		for y := range e.h {
			for x := range e.w {
				a := byte(255)
				if len(mask) > 0 && mask[(e.h-1-y)*maskStride+x/8]&(0x80>>(x%8)) != 0 {
					a = 0
				}
				im.Pix[y*im.Stride+4*x+3] = a
			}
		}
	}
	return im
}

package browser

// Color spaces and color types of 2D canvases: the pixels of a surface or
// image source in a color space, 8-bit or float, the conversions between
// them, and the ICC profiles canvases are encoded with.

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"hash/crc32"
	"image"
	"image/draw"
	"image/jpeg"
	"image/png"
	"math"
)

// cvPix is premultiplied RGBA pixels in a color space: 8-bit (img) or
// float (f, as float16 canvases keep them, with extended range). Neither
// set means transparent black.
type cvPix struct {
	w, h int
	img  *image.RGBA
	f    []float32
	cs   *colorSpace // nil: srgb
	glow bool        // see cvSurface
	// tainted pixels show an image of another origin, which scripts may
	// draw but not read (readableImage)
	tainted bool
}

func (p *cvPix) empty() bool { return p.img == nil && p.f == nil }

func (p *cvPix) at(x, y int) [4]float32 {
	if p.f != nil {
		i := (y*p.w + x) * 4
		return [4]float32{p.f[i], p.f[i+1], p.f[i+2], p.f[i+3]}
	}
	if p.img == nil {
		return [4]float32{}
	}
	i := p.img.PixOffset(x, y)
	q := p.img.Pix[i : i+4]
	return [4]float32{float32(q[0]) / 255, float32(q[1]) / 255, float32(q[2]) / 255, float32(q[3]) / 255}
}

func sameSpace(a, b *colorSpace) bool { return a.orSRGB() == b.orSRGB() }

// in returns the pixels in color space cs (float when float, or when they
// are float already): p itself when nothing changes.
func (p cvPix) in(cs *colorSpace, float bool) cvPix {
	if p.empty() || (sameSpace(p.cs, cs) && (p.f != nil || !float)) {
		return p
	}
	x := newColorXform(p.cs, cs)
	out := cvPix{w: p.w, h: p.h, cs: cs, glow: p.glow, tainted: p.tainted}
	if float || p.f != nil {
		out.f = make([]float32, p.w*p.h*4)
		for y := 0; y < p.h; y++ {
			for xx := 0; xx < p.w; xx++ {
				c := convertPremul(x, p.at(xx, y))
				copy(out.f[(y*p.w+xx)*4:], c[:])
			}
		}
		return out
	}
	out.img = image.NewRGBA(image.Rect(0, 0, p.w, p.h))
	memo := map[uint32]uint32{}
	src, dst := p.img.Pix, out.img.Pix
	for y := 0; y < p.h; y++ {
		so, do := p.img.PixOffset(0, y), y*out.img.Stride
		for i := 0; i < p.w*4; i += 4 {
			q := src[so+i : so+i+4]
			if q[3] == 0 {
				continue
			}
			key := binary.LittleEndian.Uint32(q)
			v, ok := memo[key]
			if !ok {
				c := convertPremul(x, [4]float32{float32(q[0]) / 255, float32(q[1]) / 255, float32(q[2]) / 255, float32(q[3]) / 255})
				v = uint32(min(to8(c[0]), q[3])) | uint32(min(to8(c[1]), q[3]))<<8 | uint32(min(to8(c[2]), q[3]))<<16 | uint32(q[3])<<24
				if len(memo) < 1<<16 {
					memo[key] = v
				}
			}
			binary.LittleEndian.PutUint32(dst[do+i:], v)
		}
	}
	return out
}

// convertPremul converts a premultiplied color; out of the destination's
// gamut, components fall outside 0-1.
func convertPremul(x *colorXform, c [4]float32) [4]float32 {
	a := c[3]
	if a <= 0 || x.same {
		return c
	}
	v := x.apply([3]float64{float64(c[0] / a), float64(c[1] / a), float64(c[2] / a)})
	return [4]float32{float32(v[0]) * a, float32(v[1]) * a, float32(v[2]) * a, a}
}

// floatTo8 quantizes float pixels to 8-bit, clamped to 0-1.
func floatTo8(f []float32, w, h int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for i, v := range f[:w*h*4] {
		img.Pix[i] = to8(v)
	}
	// Premultiplied components stay within alpha.
	for i := 0; i < len(img.Pix); i += 4 {
		a := img.Pix[i+3]
		img.Pix[i] = min(img.Pix[i], a)
		img.Pix[i+1] = min(img.Pix[i+1], a)
		img.Pix[i+2] = min(img.Pix[i+2], a)
	}
	return img
}

// ---------------------------------------------------------------------------
// Half floats

func halfToFloat(h uint16) float32 {
	sign := uint32(h>>15) << 31
	exp := int(h>>10) & 0x1f
	man := uint32(h & 0x3ff)
	switch exp {
	case 0:
		v := float32(man) / 1024 / 16384 // subnormal: man × 2^-24
		if sign != 0 {
			return -v
		}
		return v
	case 31:
		if man != 0 {
			return float32(math.NaN())
		}
		return math.Float32frombits(sign | 0x7f800000)
	}
	return math.Float32frombits(sign | uint32(exp-15+127)<<23 | man<<13)
}

func floatToHalf(f float32) uint16 {
	b := math.Float32bits(f)
	sign := uint16(b>>16) & 0x8000
	if f != f {
		return 0x7e00
	}
	a := math.Abs(float64(f))
	if a >= 65520 {
		return sign | 0x7c00
	}
	if a < 6.103515625e-05 { // subnormal
		return sign | uint16(math.RoundToEven(a*(1<<24)))
	}
	frac, e := math.Frexp(a) // a = frac × 2^e, frac in [0.5, 1)
	exp := float64(e - 1)
	m := math.RoundToEven((frac*2 - 1) * 1024)
	if m == 1024 {
		m = 0
		exp++
	}
	if exp > 15 {
		return sign | 0x7c00
	}
	return sign | uint16(exp+15)<<10 | uint16(m)
}

// ---------------------------------------------------------------------------
// ICC profiles of canvas color spaces

// iccProfile writes a matrix/TRC ICC profile (version 4) for a color space.
func iccProfile(cs *colorSpace) []byte {
	type tag struct {
		sig  string
		data []byte
	}
	be32 := func(v uint32) []byte { return binary.BigEndian.AppendUint32(nil, v) }
	s15 := func(v float64) []byte { return be32(uint32(int32(math.Round(v * 65536)))) }
	xyz := func(v [3]float64) []byte {
		b := append([]byte("XYZ \x00\x00\x00\x00"), s15(v[0])...)
		return append(append(b, s15(v[1])...), s15(v[2])...)
	}
	para := func(t trc) []byte {
		b := []byte("para\x00\x00\x00\x00\x00\x03\x00\x00") // y = (ax+b)^g for x ≥ d, cx below
		if t.kind == 2 {
			b = []byte("para\x00\x00\x00\x00\x00\x00\x00\x00")
			return append(b, s15(1)...)
		}
		for _, v := range []float64{t.g, t.a, t.b, t.c, t.d} {
			b = append(b, s15(v)...)
		}
		return b
	}
	desc := func(s string) []byte {
		b := append([]byte("mluc\x00\x00\x00\x00"), be32(1)...)
		b = append(b, be32(12)...)
		b = append(b, []byte("enUS")...)
		b = append(b, be32(uint32(len(s)*2))...)
		b = append(b, be32(28)...)
		for _, r := range s {
			b = append(b, byte(r>>8), byte(r))
		}
		return b
	}
	m := d65ToD50.mul(cs.toXYZ)
	wp := [3]float64{0.9642, 1, 0.8249}
	tags := []tag{
		{"desc", desc(cs.name)},
		{"cprt", desc("No copyright, use freely")},
		{"wtpt", xyz(wp)},
		{"rXYZ", xyz([3]float64{m[0], m[3], m[6]})},
		{"gXYZ", xyz([3]float64{m[1], m[4], m[7]})},
		{"bXYZ", xyz([3]float64{m[2], m[5], m[8]})},
		{"rTRC", para(cs.trc[0])},
		{"gTRC", para(cs.trc[1])},
		{"bTRC", para(cs.trc[2])},
	}
	off := 128 + 4 + len(tags)*12
	var table, data []byte
	table = append(table, be32(uint32(len(tags)))...)
	for _, t := range tags {
		for len(data)%4 != 0 {
			data = append(data, 0)
		}
		table = append(table, t.sig...)
		table = append(table, be32(uint32(off+len(data)))...)
		table = append(table, be32(uint32(len(t.data)))...)
		data = append(data, t.data...)
	}
	for len(data)%4 != 0 {
		data = append(data, 0)
	}
	size := 128 + len(table) + len(data)
	h := make([]byte, 128)
	binary.BigEndian.PutUint32(h[0:], uint32(size))
	copy(h[8:], []byte{4, 0x30, 0, 0}) // version 4.3
	copy(h[12:], "mntr")
	copy(h[16:], "RGB ")
	copy(h[20:], "XYZ ")
	copy(h[36:], "acsp")
	copy(h[68:], s15(wp[0]))
	copy(h[72:], s15(wp[1]))
	copy(h[76:], s15(wp[2]))
	return append(append(h, table...), data...)
}

// pngWithICC inserts an iCCP chunk with a color space's profile into a
// PNG, after IHDR.
func pngWithICC(png []byte, cs *colorSpace) []byte {
	if len(png) < 33 {
		return png
	}
	var z bytes.Buffer
	zw := zlib.NewWriter(&z)
	_, _ = zw.Write(iccProfile(cs))
	_ = zw.Close()
	body := append([]byte("iCCP"), cs.name...)
	body = append(body, 0, 0)
	body = append(body, z.Bytes()...)
	chunk := binary.BigEndian.AppendUint32(nil, uint32(len(body)-4))
	chunk = append(chunk, body...)
	chunk = binary.BigEndian.AppendUint32(chunk, crc32.ChecksumIEEE(body))
	end := 8 + 12 + int(binary.BigEndian.Uint32(png[8:]))
	out := append([]byte{}, png[:end]...)
	out = append(out, chunk...)
	return append(out, png[end:]...)
}

// jpegWithICC inserts an APP2 segment with a color space's profile into a
// JPEG, after SOI.
func jpegWithICC(jpg []byte, cs *colorSpace) []byte {
	prof := iccProfile(cs)
	if len(jpg) < 2 || len(prof) > 65519 {
		return jpg
	}
	seg := []byte{0xff, 0xe2}
	seg = binary.BigEndian.AppendUint16(seg, uint16(2+14+len(prof)))
	seg = append(seg, "ICC_PROFILE\x00\x01\x01"...)
	seg = append(seg, prof...)
	out := append([]byte{}, jpg[:2]...)
	out = append(out, seg...)
	return append(out, jpg[2:]...)
}

// ---------------------------------------------------------------------------
// ImageData

// readPixels writes the unpremultiplied pixels of rect (in surface
// coordinates; outside the surface, transparent black) to out, in color
// space cs: as bytes, or as little-endian half floats.
func (s *cvSurface) readPixels(out []byte, rect image.Rectangle, cs *colorSpace, float bool) {
	w := rect.Dx()
	r := rect.Intersect(s.bounds())
	x0, y0 := rect.Min.X, rect.Min.Y
	if !float && !s.float && sameSpace(s.cs, cs) {
		for y := r.Min.Y; y < r.Max.Y; y++ {
			row := s.img.Pix[s.img.PixOffset(r.Min.X, y):][:4*r.Dx()]
			dst := out[((y-y0)*w+r.Min.X-x0)*4:][:len(row)]
			for i := 0; i < len(row); i += 4 {
				p, o := row[i:i+4], dst[i:i+4]
				a := p[3]
				switch a {
				case 0:
					continue
				case 255:
					copy(o, p)
					continue
				}
				o[3] = a
				for k := 0; k < 3; k++ {
					o[k] = uint8(min(255, (int(p[k])*255+int(a)/2)/int(a)))
				}
			}
		}
		return
	}
	xf := newColorXform(s.cs, cs)
	p := s.pix()
	memo := map[[4]float32][4]float32{}
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X; x < r.Max.X; x++ {
			c := p.at(x, y)
			a := c[3]
			if a <= 0 {
				continue
			}
			v, ok := memo[c]
			if !ok {
				rgb := xf.apply([3]float64{float64(c[0] / a), float64(c[1] / a), float64(c[2] / a)})
				v = [4]float32{float32(rgb[0]), float32(rgb[1]), float32(rgb[2]), a}
				if len(memo) < 1<<14 {
					memo[c] = v
				}
			}
			i := ((y-y0)*w + x - x0) * 4
			if float {
				for k := 0; k < 4; k++ {
					binary.LittleEndian.PutUint16(out[(i+k)*2:], floatToHalf(v[k]))
				}
				continue
			}
			for k := 0; k < 4; k++ {
				out[i+k] = to8(v[k])
			}
		}
	}
}

// writePixels stores the unpremultiplied pixels of r (in the coordinates
// of data, iw pixels wide) at offset (dx, dy), converting them from color
// space cs; data is bytes, or little-endian half floats.
func (s *cvSurface) writePixels(data []byte, iw int, r image.Rectangle, dx, dy int, cs *colorSpace, float bool) {
	s.changed()
	r = r.Intersect(s.bounds().Sub(image.Pt(dx, dy)))
	if !float && !s.float && sameSpace(s.cs, cs) {
		for y := r.Min.Y; y < r.Max.Y; y++ {
			row := data[(y*iw+r.Min.X)*4:][:4*r.Dx()]
			dst := s.img.Pix[s.img.PixOffset(r.Min.X+dx, y+dy):][:len(row)]
			for i := 0; i < len(row); i += 4 {
				src, d := row[i:i+4], dst[i:i+4]
				a := int(src[3])
				switch {
				case s.opaque || a == 255:
					copy(d, src)
					d[3] = 255
				case a == 0:
					clear(d)
				default:
					d[3] = uint8(a)
					for k := 0; k < 3; k++ {
						d[k] = uint8((int(src[k])*a + 127) / 255)
					}
				}
			}
		}
		return
	}
	xf := newColorXform(cs, s.cs)
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X; x < r.Max.X; x++ {
			tx, ty := x+dx, y+dy
			i := (y*iw + x) * 4
			var c [4]float32
			for k := 0; k < 4; k++ {
				if float {
					c[k] = halfToFloat(binary.LittleEndian.Uint16(data[(i+k)*2:]))
				} else {
					c[k] = float32(data[i+k]) / 255
				}
				if c[k] != c[k] {
					c[k] = 0
				}
			}
			a := max(0, min(1, c[3]))
			if s.opaque {
				a = 1
			}
			rgb := xf.apply([3]float64{float64(c[0]), float64(c[1]), float64(c[2])})
			if s.float {
				d := s.f[(ty*s.w+tx)*4:]
				d[0], d[1], d[2], d[3] = float32(rgb[0])*a, float32(rgb[1])*a, float32(rgb[2])*a, a
				s.stale = true
				continue
			}
			d := s.img.Pix[s.img.PixOffset(tx, ty):]
			a8 := to8(a)
			for k := 0; k < 3; k++ {
				d[k] = min(to8(float32(max(0, min(1, rgb[k])))*a), a8)
			}
			d[3] = a8
		}
	}
}

// ---------------------------------------------------------------------------
// Encoding and decoding

// encodeCanvas encodes pixels as PNG, or as JPEG with quality q > 0, with
// the profile of their color space. Float pixels make 16-bit PNGs; linear
// spaces encode JPEGs with the sRGB curve.
func encodeCanvas(src cvPix, q int) []byte {
	w, h := src.w, src.h
	cs := src.cs.orSRGB()
	var buf bytes.Buffer
	if q > 0 {
		if cs.trc[0].kind == 2 && cs.name != "" {
			nl := spSRGB
			if cs == spP3Linear {
				nl = spP3
			}
			src, cs = src.in(nl, false), nl
		}
		img := src.img
		if src.f != nil {
			img = floatTo8(src.f, w, h)
		}
		out := image.NewRGBA(image.Rect(0, 0, w, h))
		if img != nil {
			copy(out.Pix, img.Pix)
		}
		for i := 3; i < len(out.Pix); i += 4 {
			out.Pix[i] = 255 // premultiplied colors are the image over black
		}
		if jpeg.Encode(&buf, out, &jpeg.Options{Quality: q}) != nil {
			return nil
		}
		if cs != spSRGB {
			return jpegWithICC(buf.Bytes(), cs)
		}
		return buf.Bytes()
	}
	var out image.Image
	if src.f != nil {
		n := image.NewNRGBA64(image.Rect(0, 0, w, h))
		u16 := func(v float32) uint16 { return uint16(math.Round(float64(max(0, min(1, v))) * 65535)) }
		for i := 0; i < w*h; i++ {
			c := src.f[i*4 : i*4+4]
			a := max(0, min(1, c[3]))
			if a <= 0 {
				continue
			}
			o := n.Pix[i*8:]
			for k := 0; k < 3; k++ {
				binary.BigEndian.PutUint16(o[k*2:], u16(c[k]/a))
			}
			binary.BigEndian.PutUint16(o[6:], u16(a))
		}
		out = n
	} else {
		n := image.NewNRGBA(image.Rect(0, 0, w, h))
		if src.img != nil {
			draw.Draw(n, n.Bounds(), src.img, image.Point{}, draw.Src)
		}
		out = n
	}
	enc := png.Encoder{CompressionLevel: png.BestSpeed}
	if enc.Encode(&buf, out) != nil {
		return nil
	}
	if cs != spSRGB {
		return pngWithICC(buf.Bytes(), cs)
	}
	return buf.Bytes()
}

// decodedPix converts a decoded image to premultiplied pixels: 8-bit, or
// float for 16-bit images.
func decodedPix(dec image.Image) cvPix {
	b := dec.Bounds()
	w, h := b.Dx(), b.Dy()
	switch dec.(type) {
	case *image.NRGBA64, *image.RGBA64, *image.Gray16:
		f := make([]float32, w*h*4)
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				r, g, bl, a := dec.At(b.Min.X+x, b.Min.Y+y).RGBA()
				i := (y*w + x) * 4
				f[i], f[i+1], f[i+2], f[i+3] = float32(r)/65535, float32(g)/65535, float32(bl)/65535, float32(a)/65535
			}
		}
		return cvPix{w: w, h: h, f: f}
	}
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(img, img.Bounds(), dec, b.Min, draw.Src)
	return cvPix{w: w, h: h, img: img}
}

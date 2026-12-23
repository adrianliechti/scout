package webgl

import (
	"encoding/binary"
	"math"

	"github.com/adrianliechti/scout/webgl/gl"
	"github.com/adrianliechti/scout/webgl/glsl"
)

// Texels are converted between what pages hand over and read, a format and
// a type of GL, and the drivers' Formats: through floats, or through the
// bits of integers.

// PackFloats packs the formats with several numbers in 32 bits.
func PackFloats(f Format, c [4]float32) uint32 {
	switch f {
	case RGB10A2:
		q := func(v, most float32) uint32 { return uint32(clamp01(v)*most + 0.5) }
		return q(c[0], 1023) | q(c[1], 1023)<<10 | q(c[2], 1023)<<20 | q(c[3], 3)<<30
	case RG11B10F:
		return toSmall(c[0], 6) | toSmall(c[1], 6)<<11 | toSmall(c[2], 5)<<22
	case RGB9E5:
		return packShared(c[0], c[1], c[2])
	}
	return 0
}

// UnpackFloats is PackFloats' other way round.
func UnpackFloats(f Format, v uint32) [4]float32 {
	switch f {
	case RGB10A2:
		return [4]float32{float32(v&1023) / 1023, float32(v>>10&1023) / 1023, float32(v>>20&1023) / 1023, float32(v>>30) / 3}
	case RG11B10F:
		return [4]float32{small(v&0x7ff, 6), small(v>>11&0x7ff, 6), small(v>>22, 5), 1}
	case RGB9E5:
		s := float32(math.Exp2(float64(int(v>>27) - 24)))
		return [4]float32{float32(v&511) * s, float32(v>>9&511) * s, float32(v>>18&511) * s, 1}
	}
	return [4]float32{}
}

// small reads an unsigned float of 5 exponent bits and m of mantissa.
func small(v uint32, m uint) float32 { return glsl.FloatFromHalf(uint16(v << (10 - m))) }

func toSmall(f float32, m uint) uint32 {
	if !(f > 0) {
		if f != f {
			return 31<<m | 1
		}
		return 0
	}
	h := uint32(glsl.HalfFromFloat(f))
	if h == 0x7c00 && !math.IsInf(float64(f), 0) {
		h = 0x7bff
	}
	return h >> (10 - m)
}

// packShared makes a number of three mantissas with one exponent.
func packShared(r, g, b float32) uint32 {
	const most = 65408
	lim := func(v float32) float32 {
		if !(v > 0) {
			return 0
		}
		return min(v, most)
	}
	r, g, b = lim(r), lim(g), lim(b)
	m := max(r, g, b)
	if m == 0 {
		return 0
	}
	e := max(-16, int(math.Floor(math.Log2(float64(m))))) + 16
	s := math.Exp2(float64(e - 24))
	if int(math.Floor(float64(m)/s+0.5)) == 512 {
		s *= 2
		e++
	}
	q := func(v float32) uint32 { return uint32(math.Floor(float64(v)/s + 0.5)) }
	return q(r) | q(g)<<9 | q(b)<<18 | uint32(e)<<27
}

func snorm(v, most float32) float32 { return max(v/most, -1) }

func roundEven(v float32) int32 { return int32(math.RoundToEven(float64(v))) }

// get reads a texel of a format that isn't of integers; the components it
// lacks are 0, and alpha 1.
func (f Format) get(b []byte) (c [4]float32) {
	le := binary.LittleEndian
	c[3] = 1
	n := f.Info().Comps
	switch f {
	case R8, RG8, RGBA8, SRGB8A8:
		for i := range n {
			c[i] = float32(b[i]) / 255
		}
	case R8Snorm, RG8Snorm, RGBA8Snorm:
		for i := range n {
			c[i] = snorm(float32(int8(b[i])), 127)
		}
	case R16F, RG16F, RGBA16F:
		for i := range n {
			c[i] = glsl.FloatFromHalf(le.Uint16(b[2*i:]))
		}
	case R32F, RG32F, RGBA32F:
		for i := range n {
			c[i] = math.Float32frombits(le.Uint32(b[4*i:]))
		}
	case RGB10A2, RG11B10F, RGB9E5:
		return UnpackFloats(f, le.Uint32(b))
	case Depth16:
		c[0] = float32(le.Uint16(b)) / 65535
	case Depth24:
		c[0] = float32(float64(le.Uint32(b)&0xffffff) / 0xffffff)
	case Depth24Stencil8:
		c[0] = float32(float64(le.Uint32(b)>>8) / 0xffffff)
	case Depth32F, Depth32FStencil8:
		c[0] = math.Float32frombits(le.Uint32(b))
	}
	return c
}

func (f Format) put(b []byte, c [4]float32) {
	le := binary.LittleEndian
	n := f.Info().Comps
	switch f {
	case R8, RG8, RGBA8, SRGB8A8:
		for i := range n {
			b[i] = uint8(clamp01(c[i])*255 + 0.5)
		}
	case R8Snorm, RG8Snorm, RGBA8Snorm:
		for i := range n {
			b[i] = uint8(roundEven(max(-1, min(finite(c[i]), 1)) * 127))
		}
	case R16F, RG16F, RGBA16F:
		for i := range n {
			le.PutUint16(b[2*i:], glsl.HalfFromFloat(c[i]))
		}
	case R32F, RG32F, RGBA32F:
		for i := range n {
			le.PutUint32(b[4*i:], math.Float32bits(c[i]))
		}
	case RGB10A2, RG11B10F, RGB9E5:
		le.PutUint32(b, PackFloats(f, c))
	case Depth16:
		le.PutUint16(b, uint16(clamp01(c[0])*65535+0.5))
	case Depth24:
		le.PutUint32(b, uint32(float64(clamp01(c[0]))*0xffffff+0.5))
	case Depth32F, Depth32FStencil8:
		le.PutUint32(b, math.Float32bits(c[0]))
	case Depth24Stencil8:
		le.PutUint32(b, uint32(float64(clamp01(c[0]))*0xffffff+0.5)<<8)
	}
}

// getInts reads a texel of integers.
func (f Format) getInts(b []byte) (c [4]uint32) {
	le := binary.LittleEndian
	c[3] = 1
	if f == RGB10A2UI {
		v := le.Uint32(b)
		return [4]uint32{v & 1023, v >> 10 & 1023, v >> 20 & 1023, v >> 30}
	}
	n := f.Info()
	for i := range n.Comps {
		switch signed := n.Class == ClassInt; n.Bytes / n.Comps {
		case 1:
			if c[i] = uint32(b[i]); signed {
				c[i] = uint32(int8(b[i]))
			}
		case 2:
			v := le.Uint16(b[2*i:])
			if c[i] = uint32(v); signed {
				c[i] = uint32(int16(v))
			}
		default:
			c[i] = le.Uint32(b[4*i:])
		}
	}
	return c
}

func (f Format) putInts(b []byte, c [4]uint32) {
	le := binary.LittleEndian
	if f == RGB10A2UI {
		le.PutUint32(b, c[0]&1023|c[1]&1023<<10|c[2]&1023<<20|c[3]<<30)
		return
	}
	n := f.Info()
	for i := range n.Comps {
		switch n.Bytes / n.Comps {
		case 1:
			b[i] = byte(c[i])
		case 2:
			le.PutUint16(b[2*i:], uint16(c[i]))
		default:
			le.PutUint32(b[4*i:], c[i])
		}
	}
}

// layout is how a page's pixels lie in memory.
type layout struct {
	format, kind uint32
	comps        int
	size         int  // of a component, or of a whole packed pixel
	bytes        int  // of a pixel
	packed       bool // in one number
}

func layoutOf(format, kind uint32) (l layout, ok bool) {
	l = layout{format: format, kind: kind}
	switch format {
	case gl.RED, gl.RED_INTEGER, gl.LUMINANCE, gl.ALPHA, gl.DEPTH_COMPONENT:
		l.comps = 1
	case gl.RG, gl.RG_INTEGER, gl.LUMINANCE_ALPHA:
		l.comps = 2
	case gl.RGB, gl.RGB_INTEGER, gl.SRGB_EXT:
		l.comps = 3
	case gl.RGBA, gl.RGBA_INTEGER, gl.SRGB_ALPHA_EXT:
		l.comps = 4
	case gl.DEPTH_STENCIL:
		l.comps = 1
	default:
		return l, false
	}
	switch kind {
	case gl.UNSIGNED_BYTE, gl.BYTE:
		l.size = 1
	case gl.UNSIGNED_SHORT, gl.SHORT, gl.HALF_FLOAT, gl.HALF_FLOAT_OES:
		l.size = 2
	case gl.UNSIGNED_INT, gl.INT, gl.FLOAT:
		l.size = 4
	case gl.UNSIGNED_SHORT_4_4_4_4, gl.UNSIGNED_SHORT_5_5_5_1, gl.UNSIGNED_SHORT_5_6_5:
		l.size, l.packed = 2, true
	case gl.UNSIGNED_INT_2_10_10_10_REV, gl.UNSIGNED_INT_10F_11F_11F_REV, gl.UNSIGNED_INT_5_9_9_9_REV, gl.UNSIGNED_INT_24_8:
		l.size, l.packed = 4, true
	case gl.FLOAT_32_UNSIGNED_INT_24_8_REV:
		l.size, l.bytes, l.packed = 4, 8, true
		return l, true
	default:
		return l, false
	}
	if l.bytes = l.size; !l.packed {
		l.bytes *= l.comps
	}
	return l, true
}

// place puts the components a layout has where they belong.
func (l *layout) place(v [4]float32) [4]float32 {
	switch l.format {
	case gl.LUMINANCE:
		return [4]float32{v[0], v[0], v[0], 1}
	case gl.ALPHA:
		return [4]float32{0, 0, 0, v[0]}
	case gl.LUMINANCE_ALPHA:
		return [4]float32{v[0], v[0], v[0], v[1]}
	}
	if !l.packed {
		for i := l.comps; i < 3; i++ {
			v[i] = 0
		}
		if l.comps < 4 {
			v[3] = 1
		}
	}
	return v
}

// get reads a pixel that isn't of integers.
func (l *layout) get(b []byte) (v [4]float32) {
	le := binary.LittleEndian
	switch l.kind {
	case gl.UNSIGNED_SHORT_4_4_4_4:
		x := le.Uint16(b)
		return [4]float32{float32(x>>12) / 15, float32(x>>8&15) / 15, float32(x>>4&15) / 15, float32(x&15) / 15}
	case gl.UNSIGNED_SHORT_5_5_5_1:
		x := le.Uint16(b)
		return [4]float32{float32(x>>11) / 31, float32(x>>6&31) / 31, float32(x>>1&31) / 31, float32(x & 1)}
	case gl.UNSIGNED_SHORT_5_6_5:
		x := le.Uint16(b)
		return [4]float32{float32(x>>11) / 31, float32(x>>5&63) / 63, float32(x&31) / 31, 1}
	case gl.UNSIGNED_INT_2_10_10_10_REV:
		return UnpackFloats(RGB10A2, le.Uint32(b))
	case gl.UNSIGNED_INT_10F_11F_11F_REV:
		return UnpackFloats(RG11B10F, le.Uint32(b))
	case gl.UNSIGNED_INT_5_9_9_9_REV:
		return UnpackFloats(RGB9E5, le.Uint32(b))
	}
	for i := range l.comps {
		switch p := b[i*l.size:]; l.kind {
		case gl.UNSIGNED_BYTE:
			v[i] = float32(p[0]) / 255
		case gl.BYTE:
			v[i] = snorm(float32(int8(p[0])), 127)
		case gl.UNSIGNED_SHORT:
			v[i] = float32(le.Uint16(p)) / 65535
		case gl.SHORT:
			v[i] = snorm(float32(int16(le.Uint16(p))), 32767)
		case gl.UNSIGNED_INT:
			v[i] = float32(float64(le.Uint32(p)) / math.MaxUint32)
		case gl.FLOAT:
			v[i] = math.Float32frombits(le.Uint32(p))
		case gl.HALF_FLOAT, gl.HALF_FLOAT_OES:
			v[i] = glsl.FloatFromHalf(le.Uint16(p))
		}
	}
	return l.place(v)
}

func (l *layout) put(b []byte, v [4]float32) {
	le := binary.LittleEndian
	q := func(v float32, most float32) uint16 { return uint16(clamp01(v)*most + 0.5) }
	switch l.kind {
	case gl.UNSIGNED_SHORT_4_4_4_4:
		le.PutUint16(b, q(v[0], 15)<<12|q(v[1], 15)<<8|q(v[2], 15)<<4|q(v[3], 15))
		return
	case gl.UNSIGNED_SHORT_5_5_5_1:
		le.PutUint16(b, q(v[0], 31)<<11|q(v[1], 31)<<6|q(v[2], 31)<<1|q(v[3], 1))
		return
	case gl.UNSIGNED_SHORT_5_6_5:
		le.PutUint16(b, q(v[0], 31)<<11|q(v[1], 63)<<5|q(v[2], 31))
		return
	case gl.UNSIGNED_INT_2_10_10_10_REV:
		le.PutUint32(b, PackFloats(RGB10A2, v))
		return
	case gl.UNSIGNED_INT_10F_11F_11F_REV:
		le.PutUint32(b, PackFloats(RG11B10F, v))
		return
	case gl.UNSIGNED_INT_5_9_9_9_REV:
		le.PutUint32(b, PackFloats(RGB9E5, v))
		return
	}
	switch l.format {
	case gl.ALPHA:
		v[0] = v[3]
	case gl.LUMINANCE_ALPHA:
		v[1] = v[3]
	}
	for i := range l.comps {
		switch p := b[i*l.size:]; l.kind {
		case gl.UNSIGNED_BYTE:
			p[0] = uint8(clamp01(v[i])*255 + 0.5)
		case gl.BYTE:
			p[0] = uint8(roundEven(max(-1, min(finite(v[i]), 1)) * 127))
		case gl.UNSIGNED_SHORT:
			le.PutUint16(p, q(v[i], 65535))
		case gl.FLOAT:
			le.PutUint32(p, math.Float32bits(v[i]))
		case gl.HALF_FLOAT, gl.HALF_FLOAT_OES:
			le.PutUint16(p, glsl.HalfFromFloat(v[i]))
		}
	}
}

// getInts reads a pixel of integers.
func (l *layout) getInts(b []byte) (v [4]uint32) {
	le := binary.LittleEndian
	v[3] = 1
	if l.kind == gl.UNSIGNED_INT_2_10_10_10_REV {
		return RGB10A2UI.getInts(b)
	}
	for i := range l.comps {
		switch p := b[i*l.size:]; l.kind {
		case gl.UNSIGNED_BYTE:
			v[i] = uint32(p[0])
		case gl.BYTE:
			v[i] = uint32(int8(p[0]))
		case gl.UNSIGNED_SHORT:
			v[i] = uint32(le.Uint16(p))
		case gl.SHORT:
			v[i] = uint32(int16(le.Uint16(p)))
		default:
			v[i] = le.Uint32(p)
		}
	}
	return v
}

func (l *layout) putInts(b []byte, v [4]uint32) {
	le := binary.LittleEndian
	if l.kind == gl.UNSIGNED_INT_2_10_10_10_REV {
		RGB10A2UI.putInts(b, v)
		return
	}
	for i := range l.comps {
		switch p := b[i*l.size:]; l.size {
		case 1:
			p[0] = byte(v[i])
		case 2:
			le.PutUint16(p, uint16(v[i]))
		default:
			le.PutUint32(p, v[i])
		}
	}
}

// texFormat is an internal format: what a driver keeps for it and what
// can be done with it.
type texFormat struct {
	name    uint32
	drv     Format
	base    uint32 // RGBA, RGB, RED, ...: the components it has
	swizzle [4]uint8
	opaque  bool // the driver's format has an alpha that has to stay 1
	filter  bool // it can be filtered linearly
	color   bool // it can be drawn to
	unsized bool
	bits    [6]uint8 // red, green, blue, alpha, depth, stencil
	pairs   [][2]uint32
}

var (
	rgb1 = [4]uint8{0, 1, 2, SwizzleOne}
	r001 = [4]uint8{0, SwizzleZero, SwizzleZero, SwizzleOne}
	rg01 = [4]uint8{0, 1, SwizzleZero, SwizzleOne}
	lum1 = [4]uint8{0, 0, 0, SwizzleOne}
	lumA = [4]uint8{0, 0, 0, 1}
	onlA = [4]uint8{SwizzleZero, SwizzleZero, SwizzleZero, 0}
)

const (
	tUB   = gl.UNSIGNED_BYTE
	tB    = gl.BYTE
	tUS   = gl.UNSIGNED_SHORT
	tS    = gl.SHORT
	tUI   = gl.UNSIGNED_INT
	tI    = gl.INT
	tF    = gl.FLOAT
	tH    = gl.HALF_FLOAT
	tHO   = gl.HALF_FLOAT_OES
	t4444 = gl.UNSIGNED_SHORT_4_4_4_4
	t5551 = gl.UNSIGNED_SHORT_5_5_5_1
	t565  = gl.UNSIGNED_SHORT_5_6_5
	t1010 = gl.UNSIGNED_INT_2_10_10_10_REV
)

// sized are WebGL 2's formats with a size, and those extensions add.
var sized = func() map[uint32]*texFormat {
	m := map[uint32]*texFormat{}
	add := func(name uint32, drv Format, base uint32, filter, color bool, bits [6]uint8, format uint32, kinds ...uint32) {
		f := &texFormat{name: name, drv: drv, base: base, swizzle: NoSwizzle, filter: filter, color: color, bits: bits}
		switch base {
		case gl.RED:
			f.swizzle = r001
		case gl.RG:
			f.swizzle = rg01
		case gl.RGB:
			f.swizzle, f.opaque = rgb1, drv.Info().Comps == 4
		case gl.DEPTH_COMPONENT, gl.DEPTH_STENCIL:
			f.swizzle = r001
		}
		for _, k := range kinds {
			f.pairs = append(f.pairs, [2]uint32{format, k})
		}
		m[name] = f
	}
	n := func(b ...uint8) (r [6]uint8) { copy(r[:], b); return r }
	add(gl.R8, R8, gl.RED, true, true, n(8), gl.RED, tUB)
	add(gl.R8_SNORM, R8Snorm, gl.RED, true, false, n(8), gl.RED, tB)
	add(gl.R16F, R16F, gl.RED, true, false, n(16), gl.RED, tH, tF)
	add(gl.R32F, R32F, gl.RED, false, false, n(32), gl.RED, tF)
	add(gl.R8UI, R8UI, gl.RED, false, true, n(8), gl.RED_INTEGER, tUB)
	add(gl.R8I, R8I, gl.RED, false, true, n(8), gl.RED_INTEGER, tB)
	add(gl.R16UI, R16UI, gl.RED, false, true, n(16), gl.RED_INTEGER, tUS)
	add(gl.R16I, R16I, gl.RED, false, true, n(16), gl.RED_INTEGER, tS)
	add(gl.R32UI, R32UI, gl.RED, false, true, n(32), gl.RED_INTEGER, tUI)
	add(gl.R32I, R32I, gl.RED, false, true, n(32), gl.RED_INTEGER, tI)
	add(gl.RG8, RG8, gl.RG, true, true, n(8, 8), gl.RG, tUB)
	add(gl.RG8_SNORM, RG8Snorm, gl.RG, true, false, n(8, 8), gl.RG, tB)
	add(gl.RG16F, RG16F, gl.RG, true, false, n(16, 16), gl.RG, tH, tF)
	add(gl.RG32F, RG32F, gl.RG, false, false, n(32, 32), gl.RG, tF)
	add(gl.RG8UI, RG8UI, gl.RG, false, true, n(8, 8), gl.RG_INTEGER, tUB)
	add(gl.RG8I, RG8I, gl.RG, false, true, n(8, 8), gl.RG_INTEGER, tB)
	add(gl.RG16UI, RG16UI, gl.RG, false, true, n(16, 16), gl.RG_INTEGER, tUS)
	add(gl.RG16I, RG16I, gl.RG, false, true, n(16, 16), gl.RG_INTEGER, tS)
	add(gl.RG32UI, RG32UI, gl.RG, false, true, n(32, 32), gl.RG_INTEGER, tUI)
	add(gl.RG32I, RG32I, gl.RG, false, true, n(32, 32), gl.RG_INTEGER, tI)
	add(gl.RGB8, RGBA8, gl.RGB, true, true, n(8, 8, 8), gl.RGB, tUB)
	add(gl.SRGB8, SRGB8A8, gl.RGB, true, false, n(8, 8, 8), gl.RGB, tUB)
	add(gl.RGB565, RGBA8, gl.RGB, true, true, n(5, 6, 5), gl.RGB, tUB, t565)
	add(gl.RGB8_SNORM, RGBA8Snorm, gl.RGB, true, false, n(8, 8, 8), gl.RGB, tB)
	add(gl.R11F_G11F_B10F, RG11B10F, gl.RGB, true, false, n(11, 11, 10), gl.RGB, gl.UNSIGNED_INT_10F_11F_11F_REV, tH, tF)
	add(gl.RGB9_E5, RGB9E5, gl.RGB, true, false, n(9, 9, 9), gl.RGB, gl.UNSIGNED_INT_5_9_9_9_REV, tH, tF)
	add(gl.RGB16F, RGBA16F, gl.RGB, true, false, n(16, 16, 16), gl.RGB, tH, tF)
	add(gl.RGB32F, RGBA32F, gl.RGB, false, false, n(32, 32, 32), gl.RGB, tF)
	add(gl.RGB8UI, RGBA8UI, gl.RGB, false, false, n(8, 8, 8), gl.RGB_INTEGER, tUB)
	add(gl.RGB8I, RGBA8I, gl.RGB, false, false, n(8, 8, 8), gl.RGB_INTEGER, tB)
	add(gl.RGB16UI, RGBA16UI, gl.RGB, false, false, n(16, 16, 16), gl.RGB_INTEGER, tUS)
	add(gl.RGB16I, RGBA16I, gl.RGB, false, false, n(16, 16, 16), gl.RGB_INTEGER, tS)
	add(gl.RGB32UI, RGBA32UI, gl.RGB, false, false, n(32, 32, 32), gl.RGB_INTEGER, tUI)
	add(gl.RGB32I, RGBA32I, gl.RGB, false, false, n(32, 32, 32), gl.RGB_INTEGER, tI)
	add(gl.RGBA8, RGBA8, gl.RGBA, true, true, n(8, 8, 8, 8), gl.RGBA, tUB)
	add(gl.SRGB8_ALPHA8, SRGB8A8, gl.RGBA, true, true, n(8, 8, 8, 8), gl.RGBA, tUB)
	add(gl.RGBA8_SNORM, RGBA8Snorm, gl.RGBA, true, false, n(8, 8, 8, 8), gl.RGBA, tB)
	add(gl.RGB5_A1, RGBA8, gl.RGBA, true, true, n(5, 5, 5, 1), gl.RGBA, tUB, t5551, t1010)
	add(gl.RGBA4, RGBA8, gl.RGBA, true, true, n(4, 4, 4, 4), gl.RGBA, tUB, t4444)
	add(gl.RGB10_A2, RGB10A2, gl.RGBA, true, true, n(10, 10, 10, 2), gl.RGBA, t1010)
	add(gl.RGBA16F, RGBA16F, gl.RGBA, true, false, n(16, 16, 16, 16), gl.RGBA, tH, tF)
	add(gl.RGBA32F, RGBA32F, gl.RGBA, false, false, n(32, 32, 32, 32), gl.RGBA, tF)
	add(gl.RGBA8UI, RGBA8UI, gl.RGBA, false, true, n(8, 8, 8, 8), gl.RGBA_INTEGER, tUB)
	add(gl.RGBA8I, RGBA8I, gl.RGBA, false, true, n(8, 8, 8, 8), gl.RGBA_INTEGER, tB)
	add(gl.RGB10_A2UI, RGB10A2UI, gl.RGBA, false, true, n(10, 10, 10, 2), gl.RGBA_INTEGER, t1010)
	add(gl.RGBA16UI, RGBA16UI, gl.RGBA, false, true, n(16, 16, 16, 16), gl.RGBA_INTEGER, tUS)
	add(gl.RGBA16I, RGBA16I, gl.RGBA, false, true, n(16, 16, 16, 16), gl.RGBA_INTEGER, tS)
	add(gl.RGBA32UI, RGBA32UI, gl.RGBA, false, true, n(32, 32, 32, 32), gl.RGBA_INTEGER, tUI)
	add(gl.RGBA32I, RGBA32I, gl.RGBA, false, true, n(32, 32, 32, 32), gl.RGBA_INTEGER, tI)
	add(gl.DEPTH_COMPONENT16, Depth16, gl.DEPTH_COMPONENT, false, true, n(0, 0, 0, 0, 16), gl.DEPTH_COMPONENT, tUS, tUI)
	add(gl.DEPTH_COMPONENT24, Depth24, gl.DEPTH_COMPONENT, false, true, n(0, 0, 0, 0, 24), gl.DEPTH_COMPONENT, tUI)
	add(gl.DEPTH_COMPONENT32F, Depth32F, gl.DEPTH_COMPONENT, false, true, n(0, 0, 0, 0, 32), gl.DEPTH_COMPONENT, tF)
	add(gl.DEPTH24_STENCIL8, Depth24Stencil8, gl.DEPTH_STENCIL, false, true, n(0, 0, 0, 0, 24, 8), gl.DEPTH_STENCIL, gl.UNSIGNED_INT_24_8)
	add(gl.DEPTH32F_STENCIL8, Depth32FStencil8, gl.DEPTH_STENCIL, false, true, n(0, 0, 0, 0, 32, 8), gl.DEPTH_STENCIL, gl.FLOAT_32_UNSIGNED_INT_24_8_REV)
	// for renderbuffers only
	add(gl.STENCIL_INDEX8, Stencil8, gl.STENCIL_INDEX8, false, true, n(0, 0, 0, 0, 0, 8), 0)
	return m
}()

// unsized are the formats whose name is their pixels' format, by the type.
var unsized = func() map[[2]uint32]*texFormat {
	m := map[[2]uint32]*texFormat{}
	from := func(name, format, kind, as uint32) {
		f := *sized[as]
		f.name, f.unsized, f.pairs = name, true, [][2]uint32{{format, kind}}
		m[[2]uint32{name, kind}] = &f
	}
	for _, k := range []uint32{tUB, t4444, t5551} {
		from(gl.RGBA, gl.RGBA, k, map[uint32]uint32{tUB: gl.RGBA8, t4444: gl.RGBA4, t5551: gl.RGB5_A1}[k])
	}
	from(gl.RGB, gl.RGB, tUB, gl.RGB8)
	from(gl.RGB, gl.RGB, t565, gl.RGB565)
	from(gl.RGBA, gl.RGBA, tF, gl.RGBA32F)
	from(gl.RGB, gl.RGB, tF, gl.RGB32F)
	from(gl.RGBA, gl.RGBA, tHO, gl.RGBA16F)
	from(gl.RGB, gl.RGB, tHO, gl.RGB16F)
	from(gl.SRGB_EXT, gl.SRGB_EXT, tUB, gl.SRGB8)
	from(gl.SRGB_ALPHA_EXT, gl.SRGB_ALPHA_EXT, tUB, gl.SRGB8_ALPHA8)
	from(gl.DEPTH_COMPONENT, gl.DEPTH_COMPONENT, tUS, gl.DEPTH_COMPONENT16)
	from(gl.DEPTH_COMPONENT, gl.DEPTH_COMPONENT, tUI, gl.DEPTH_COMPONENT24)
	from(gl.DEPTH_STENCIL, gl.DEPTH_STENCIL, gl.UNSIGNED_INT_24_8, gl.DEPTH24_STENCIL8)
	for _, k := range []struct {
		kind    uint32
		one     Format
		two     Format
		bits    uint8
		filters bool
	}{{tUB, R8, RG8, 8, true}, {tF, R32F, RG32F, 32, false}, {tHO, R16F, RG16F, 16, true}} {
		m[[2]uint32{gl.LUMINANCE, k.kind}] = &texFormat{name: gl.LUMINANCE, drv: k.one, base: gl.LUMINANCE, swizzle: lum1, filter: k.filters, unsized: true, pairs: [][2]uint32{{gl.LUMINANCE, k.kind}}}
		m[[2]uint32{gl.ALPHA, k.kind}] = &texFormat{name: gl.ALPHA, drv: k.one, base: gl.ALPHA, swizzle: onlA, filter: k.filters, unsized: true, bits: [6]uint8{0, 0, 0, k.bits}, pairs: [][2]uint32{{gl.ALPHA, k.kind}}}
		m[[2]uint32{gl.LUMINANCE_ALPHA, k.kind}] = &texFormat{name: gl.LUMINANCE_ALPHA, drv: k.two, base: gl.LUMINANCE_ALPHA, swizzle: lumA, filter: k.filters, unsized: true, bits: [6]uint8{0, 0, 0, k.bits}, pairs: [][2]uint32{{gl.LUMINANCE_ALPHA, k.kind}}}
	}
	for _, k := range []uint32{gl.DEPTH_COMPONENT, gl.DEPTH_STENCIL} {
		for _, t := range []uint32{tUS, tUI, gl.UNSIGNED_INT_24_8} {
			if f := m[[2]uint32{k, t}]; f != nil {
				f.swizzle = lum1 // WEBGL_depth_texture's
			}
		}
	}
	return m
}()

// store takes a color to the components the driver's format has.
func (f *texFormat) store(c [4]float32) [4]float32 {
	switch f.base {
	case gl.ALPHA:
		return [4]float32{c[3]}
	case gl.LUMINANCE_ALPHA:
		return [4]float32{c[0], c[3]}
	case gl.RGB:
		c[3] = 1
	}
	return c
}

func (f *texFormat) ints() bool { return f.drv.Info().Class != ClassFloat && !f.drv.Info().Stencil }

func (f *texFormat) isDepth() bool { return f.base == gl.DEPTH_COMPONENT || f.base == gl.DEPTH_STENCIL }

// converter returns what turns a row of n pixels into the format's.
func (f *texFormat) converter(l layout, premultiply bool) func(dst, src []byte, n int) {
	size := f.drv.Info().Bytes
	alpha := l.format == gl.RGBA || l.format == gl.LUMINANCE_ALPHA || l.format == gl.SRGB_ALPHA_EXT
	premultiply = premultiply && alpha
	same := func(dst, src []byte, n int) { copy(dst[:n*size], src) }
	if !premultiply && l.bytes == size {
		switch {
		case l.kind == tUB && f.drv <= SRGB8A8, l.kind == tB && f.drv >= R8Snorm && f.drv <= RGBA8Snorm,
			l.kind == tF && f.drv >= R32F && f.drv <= RGBA32F, l.kind == tF && f.drv == Depth32F,
			(l.kind == tH || l.kind == tHO) && f.drv >= R16F && f.drv <= RGBA16F, f.ints(),
			l.kind == t1010 && f.drv == RGB10A2, l.kind == gl.UNSIGNED_INT_10F_11F_11F_REV && f.drv == RG11B10F,
			l.kind == gl.UNSIGNED_INT_5_9_9_9_REV && f.drv == RGB9E5, l.kind == tUS && f.drv == Depth16,
			l.format == gl.DEPTH_STENCIL:
			return same
		}
	}
	le := binary.LittleEndian
	switch {
	case l.kind == tUB && l.comps == 3 && f.drv.Info().Bytes == 4 && (f.drv == RGBA8 || f.drv == SRGB8A8):
		return func(dst, src []byte, n int) {
			for i := range n {
				d, s := dst[4*i:4*i+4], src[3*i:3*i+3]
				d[0], d[1], d[2], d[3] = s[0], s[1], s[2], 255
			}
		}
	case l.kind == tUB && l.format == gl.RGBA && f.drv == RGBA8 && premultiply:
		return func(dst, src []byte, n int) {
			for i := range n {
				d, s := dst[4*i:4*i+4], src[4*i:4*i+4]
				a := uint32(s[3])
				d[0], d[1], d[2], d[3] = mul255(s[0], a), mul255(s[1], a), mul255(s[2], a), s[3]
			}
		}
	case l.format == gl.DEPTH_COMPONENT && l.kind == tUI && f.drv == Depth24:
		return func(dst, src []byte, n int) {
			for i := range n {
				le.PutUint32(dst[4*i:], le.Uint32(src[4*i:])>>8)
			}
		}
	case l.format == gl.DEPTH_COMPONENT && l.kind == tUI && f.drv == Depth16:
		return func(dst, src []byte, n int) {
			for i := range n {
				le.PutUint16(dst[2*i:], uint16(le.Uint32(src[4*i:])>>16))
			}
		}
	case f.ints():
		return func(dst, src []byte, n int) {
			for i := range n {
				f.drv.putInts(dst[i*size:], l.getInts(src[i*l.bytes:]))
			}
		}
	}
	return func(dst, src []byte, n int) {
		for i := range n {
			c := l.get(src[i*l.bytes:])
			if premultiply {
				c[0], c[1], c[2] = c[0]*c[3], c[1]*c[3], c[2]*c[3]
			}
			f.drv.put(dst[i*size:], f.store(c))
		}
	}
}

func mul255(v uint8, a uint32) uint8 {
	x := uint32(v)*a + 128
	return uint8((x + x>>8) >> 8)
}

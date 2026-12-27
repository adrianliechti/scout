package gpu

import (
	"encoding/binary"
	"math"

	"github.com/adrianliechti/scout/gpu/shader"
)

func clamp01(v float32) float32 {
	if !(v > 0) {
		return 0
	}
	return min(v, 1)
}

func finite(v float32) float32 {
	if v != v {
		return 0
	}
	return v
}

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
func small(v uint32, m uint) float32 { return shader.FloatFromHalf(uint16(v << (10 - m))) }

func toSmall(f float32, m uint) uint32 {
	if !(f > 0) {
		if f != f {
			return 31<<m | 1
		}
		return 0
	}
	h := uint32(shader.HalfFromFloat(f))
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

// Decode reads a texel of a format that isn't of integers; the components it
// lacks are 0, and alpha 1.
func (f Format) Decode(b []byte) (c [4]float32) {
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
			c[i] = shader.FloatFromHalf(le.Uint16(b[2*i:]))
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

// Encode writes a texel in the texture's format.
func (f Format) Encode(b []byte, c [4]float32) {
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
			le.PutUint16(b[2*i:], shader.HalfFromFloat(c[i]))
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

// DecodeInts reads a texel of integers.
func (f Format) DecodeInts(b []byte) (c [4]uint32) {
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

// EncodeInts writes an integer texel.
func (f Format) EncodeInts(b []byte, c [4]uint32) {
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

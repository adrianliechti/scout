package soft

import (
	"encoding/binary"
	"math"

	"github.com/adrianliechti/scout/gpu"
	"github.com/adrianliechti/scout/gpu/shader"
)

// store is how texels are kept: 8-bit numbers as they are, all other
// formats as wider ones, so that drawing knows few kinds.
type store uint8

const (
	store8     store = iota // bytes, 1, 2 or 4 to a texel
	storeFloat              // float32s, 1, 2 or 4
	storeInt                // 32-bit integers, 1, 2 or 4
	storeDepth              // a float32 and a byte for the stencil
)

type texture struct {
	drv    *Driver
	desc   gpu.TextureDesc
	store  store
	comps  int
	srgb   bool
	levels []image
	plain  bool // no swizzle
	busy   bool // draws that wait read it
}

// image is a level of a texture: d slices, faces or layers of w by h.
type image struct {
	w, h, d int
	u8      []uint8
	f       []float32 // or the depth, for each sample
	i       []uint32
	stencil []uint8
	// With samples, u8 (or f, i) holds the first of each pixel and more
	// the others, which count only where mixed is set.
	more  *image
	mixed []uint8
}

func newTexture(d gpu.TextureDesc) *texture {
	t := &texture{desc: d, plain: d.Swizzle == gpu.NoSwizzle}
	info := d.Format.Info()
	t.comps = info.Comps
	if t.comps == 3 {
		t.comps = 4
	}
	switch {
	case info.Depth || info.Stencil:
		t.store = storeDepth
	case info.Class != gpu.ClassFloat:
		t.store = storeInt
	case d.Format <= gpu.SRGB8A8:
		t.store = store8
		t.srgb = d.Format == gpu.SRGB8A8
	default:
		t.store = storeFloat
	}
	d.Samples = max(d.Samples, 1)
	t.desc.Samples = d.Samples
	w, h, z := d.W, d.H, max(d.D, 1)
	if d.Kind == gpu.TextureCube {
		z = 6
	}
	for range max(d.Levels, 1) {
		m := image{w: w, h: h, d: z}
		n := w * h * z
		switch t.store {
		case store8:
			m.u8 = make([]uint8, n*t.comps)
		case storeFloat:
			m.f = make([]float32, n*t.comps)
		case storeInt:
			m.i = make([]uint32, n*t.comps)
		case storeDepth:
			if info.Depth {
				m.f = make([]float32, n*d.Samples)
			}
			if info.Stencil {
				m.stencil = make([]uint8, n*d.Samples)
			}
		}
		if d.Samples > 1 && t.store != storeDepth {
			m.mixed = make([]uint8, n)
			k := n * t.comps * (d.Samples - 1)
			m.more = &image{w: w * (d.Samples - 1), h: h, d: z}
			switch t.store {
			case store8:
				m.more.u8 = make([]uint8, k)
			case storeFloat:
				m.more.f = make([]float32, k)
			case storeInt:
				m.more.i = make([]uint32, k)
			}
		}
		if t.comps == 4 && info.Comps == 3 {
			for i := 3; i < len(m.f); i += 4 {
				m.f[i] = 1
			}
		}
		t.levels = append(t.levels, m)
		w, h = max(w/2, 1), max(h/2, 1)
		if d.Kind == gpu.Texture3D {
			z = max(z/2, 1)
		}
	}
	return t
}

func (t *texture) Free() {
	if t.busy {
		t.drv.Flush()
	}
	t.levels = nil
}

func (t *texture) WriteStencil(level int, b gpu.Box, data []byte) {
	if t.busy || t.drv.drawsTo(t) {
		t.drv.Flush()
	}
	v := *t
	v.desc.Format = gpu.Stencil8
	v.Write(level, b, data)
}

func (t *texture) Write(level int, b gpu.Box, data []byte) {
	if t.busy || t.drv.drawsTo(t) {
		t.drv.Flush()
	}
	if level >= len(t.levels) {
		return
	}
	m := &t.levels[level]
	size := t.desc.Format.Info().Bytes
	for z := range b.D {
		for y := range b.H {
			row := data[(z*b.H+y)*b.W*size:]
			t.decode(m, ((b.Z+z)*m.h+b.Y+y)*m.w+b.X, row, b.W)
		}
	}
}

func snorm(v int, most float32) float32 { return max(float32(v)/most, -1) }

// decode reads n texels in the format's layout to where at is.
func (t *texture) decode(m *image, at int, src []byte, n int) {
	le := binary.LittleEndian
	f := t.desc.Format
	switch t.store {
	case store8:
		copy(m.u8[at*t.comps:(at+n)*t.comps], src)
		return
	case storeInt:
		dst := m.i[at*t.comps : (at+n)*t.comps]
		size := f.Info().Bytes / f.Info().Comps
		signed := f.Info().Class == gpu.ClassInt
		if f == gpu.RGB10A2UI {
			for i := range n {
				v := le.Uint32(src[4*i:])
				dst[4*i], dst[4*i+1], dst[4*i+2], dst[4*i+3] = v&1023, v>>10&1023, v>>20&1023, v>>30
			}
			return
		}
		for i := range dst {
			switch {
			case size == 1 && signed:
				dst[i] = uint32(int8(src[i]))
			case size == 1:
				dst[i] = uint32(src[i])
			case size == 2 && signed:
				dst[i] = uint32(int16(le.Uint16(src[2*i:])))
			case size == 2:
				dst[i] = uint32(le.Uint16(src[2*i:]))
			default:
				dst[i] = le.Uint32(src[4*i:])
			}
		}
		return
	case storeDepth:
		for i := range n {
			switch f {
			case gpu.Depth16:
				m.f[at+i] = float32(le.Uint16(src[2*i:])) / 65535
			case gpu.Depth24:
				m.f[at+i] = float32(float64(le.Uint32(src[4*i:])&0xffffff) / 0xffffff)
			case gpu.Depth32F:
				m.f[at+i] = min(max(funbits(le.Uint32(src[4*i:])), 0), 1)
			case gpu.Depth24Stencil8:
				v := le.Uint32(src[4*i:])
				m.f[at+i], m.stencil[at+i] = float32(float64(v>>8)/0xffffff), uint8(v)
			case gpu.Depth32FStencil8:
				m.f[at+i], m.stencil[at+i] = min(max(funbits(le.Uint32(src[8*i:])), 0), 1), src[8*i+4]
			case gpu.Stencil8:
				m.stencil[at+i] = src[i]
			}
		}
		return
	}
	dst := m.f[at*t.comps : (at+n)*t.comps]
	switch f {
	case gpu.R8Snorm, gpu.RG8Snorm, gpu.RGBA8Snorm:
		for i := range dst {
			dst[i] = snorm(int(int8(src[i])), 127)
		}
	case gpu.R16F, gpu.RG16F, gpu.RGBA16F:
		for i := range dst {
			dst[i] = shader.FloatFromHalf(le.Uint16(src[2*i:]))
		}
	case gpu.R32F, gpu.RG32F, gpu.RGBA32F:
		for i := range dst {
			dst[i] = funbits(le.Uint32(src[4*i:]))
		}
	default:
		for i := range n {
			c := gpu.UnpackFloats(f, le.Uint32(src[4*i:]))
			copy(dst[4*i:], c[:])
		}
	}
}

// PackRGB9E5 makes a number of three mantissas with one exponent.
func PackRGB9E5(r, g, b float32) uint32 {
	return gpu.PackFloats(gpu.RGB9E5, [4]float32{r, g, b, 1})
}

// encode is decode's other way round.
func (t *texture) encode(m *image, at int, dst []byte, n int) {
	le := binary.LittleEndian
	f := t.desc.Format
	switch t.store {
	case store8:
		copy(dst, m.u8[at*t.comps:(at+n)*t.comps])
		return
	case storeInt:
		src := m.i[at*t.comps : (at+n)*t.comps]
		size := f.Info().Bytes / f.Info().Comps
		if f == gpu.RGB10A2UI {
			for i := range n {
				le.PutUint32(dst[4*i:], src[4*i]&1023|src[4*i+1]&1023<<10|src[4*i+2]&1023<<20|src[4*i+3]<<30)
			}
			return
		}
		for i, v := range src {
			switch size {
			case 1:
				dst[i] = byte(v)
			case 2:
				le.PutUint16(dst[2*i:], uint16(v))
			default:
				le.PutUint32(dst[4*i:], v)
			}
		}
		return
	case storeDepth:
		s := max(t.desc.Samples, 1)
		for i := range n {
			k := (at + i) * s
			switch f {
			case gpu.Depth16:
				le.PutUint16(dst[2*i:], uint16(clampLane(m.f[k], 0, 1)*65535+0.5))
			case gpu.Depth24:
				le.PutUint32(dst[4*i:], uint32(float64(clampLane(m.f[k], 0, 1))*0xffffff+0.5))
			case gpu.Depth32F:
				le.PutUint32(dst[4*i:], fbits(m.f[k]))
			case gpu.Depth24Stencil8:
				le.PutUint32(dst[4*i:], uint32(float64(clampLane(m.f[k], 0, 1))*0xffffff+0.5)<<8|uint32(m.stencil[k]))
			case gpu.Depth32FStencil8:
				le.PutUint32(dst[8*i:], fbits(m.f[k]))
				le.PutUint32(dst[8*i+4:], uint32(m.stencil[k]))
			case gpu.Stencil8:
				dst[i] = m.stencil[k]
			}
		}
		return
	}
	src := m.f[at*t.comps : (at+n)*t.comps]
	switch f {
	case gpu.R8Snorm, gpu.RG8Snorm, gpu.RGBA8Snorm:
		for i, v := range src {
			dst[i] = byte(int8(math.RoundToEven(float64(clampLane(v, -1, 1) * 127))))
		}
	case gpu.R16F, gpu.RG16F, gpu.RGBA16F:
		for i, v := range src {
			le.PutUint16(dst[2*i:], shader.HalfFromFloat(v))
		}
	case gpu.R32F, gpu.RG32F, gpu.RGBA32F:
		for i, v := range src {
			le.PutUint32(dst[4*i:], fbits(v))
		}
	default:
		for i := range n {
			le.PutUint32(dst[4*i:], gpu.PackFloats(f, [4]float32(src[4*i:4*i+4])))
		}
	}
}

// linear are the values of sRGB's bytes.
var linear = func() (t [256]float32) {
	for i := range t {
		v := float64(i) / 255
		if v <= 0.04045 {
			v /= 12.92
		} else {
			v = math.Pow((v+0.055)/1.055, 2.4)
		}
		t[i] = float32(v)
	}
	return t
}()

func toSRGB(v float32) float32 {
	switch {
	case !(v > 0):
		return 0
	case v >= 1:
		return 1
	case v < 0.0031308:
		return v * 12.92
	}
	return 1.055*exp2(log2(v)*(1/2.4)) - 0.055
}

func toByte(v float32) uint8 {
	if !(v > 0) {
		return 0
	}
	if v >= 1 {
		return 255
	}
	return uint8(v*255 + 0.5)
}

// texel reads a texel's components, as numbers.
func (t *texture) texel(m *image, at int) (c [4]float32) {
	c[3] = 1
	switch t.store {
	case store8:
		s := m.u8[at*t.comps:]
		if t.srgb {
			return [4]float32{linear[s[0]], linear[s[1]], linear[s[2]], float32(s[3]) * (1.0 / 255)}
		}
		for i := range t.comps {
			c[i] = float32(s[i]) * (1.0 / 255)
		}
	case storeFloat:
		copy(c[:], m.f[at*t.comps:(at+1)*t.comps])
	case storeDepth:
		if m.f != nil {
			c[0] = m.f[at]
		} else {
			c[0] = funbits(uint32(m.stencil[at]))
		}
	}
	return c
}

func roundHalf(p []float32) {
	for i, v := range p {
		p[i] = shader.FloatFromHalf(shader.HalfFromFloat(v))
	}
}

func (t *texture) setTexel(m *image, at int, c [4]float32) {
	switch t.store {
	case store8:
		s := m.u8[at*t.comps : (at+1)*t.comps]
		for i := range s {
			v := c[i]
			if t.srgb && i < 3 {
				v = toSRGB(v)
			}
			s[i] = toByte(v)
		}
	case storeFloat:
		// A later shader may read the stored value without a round trip
		// through encode. Apply format precision and implicit alpha now.
		switch f := t.desc.Format; f {
		case gpu.R8Snorm, gpu.RG8Snorm, gpu.RGBA8Snorm:
			for i := range t.comps {
				c[i] = float32(math.RoundToEven(float64(clampLane(c[i], -1, 1)*127))) / 127
			}
		case gpu.R16F, gpu.RG16F, gpu.RGBA16F:
			roundHalf(c[:t.comps])
		case gpu.RGB10A2, gpu.RG11B10F, gpu.RGB9E5:
			c = gpu.UnpackFloats(f, gpu.PackFloats(f, c))
		}
		copy(m.f[at*t.comps:(at+1)*t.comps], c[:])
	case storeDepth:
		m.f[at] = c[0]
	}
}

// mipmaps computes levels from the ones before, by averaging boxes.
func (t *texture) mipmaps(base, last int) {
	for l := base + 1; l <= last && l < len(t.levels); l++ {
		s, d := &t.levels[l-1], &t.levels[l]
		depth := d.d
		for z := range depth {
			z0, z1 := z, z
			if t.desc.Kind == gpu.Texture3D && s.d > 1 {
				z0, z1 = 2*z, min(2*z+1, s.d-1)
			}
			fast := t.store == store8 && !t.srgb && t.comps == 4 && z0 == z1 && s.w == 2*d.w && s.h == 2*d.h
			for y := range d.h {
				y0 := min(y*s.h/d.h, s.h-1)
				y1 := min(max((y+1)*s.h/d.h-1, y0), s.h-1)
				at := (z*d.h + y) * d.w
				if fast {
					a, b := s.u8[(z0*s.h+y0)*s.w*4:], s.u8[(z0*s.h+y1)*s.w*4:]
					o := d.u8[at*4 : (at+d.w)*4]
					for x := 0; x+4 <= len(o); x += 4 {
						p, q := a[2*x:2*x+8], b[2*x:2*x+8]
						o[x] = uint8((uint32(p[0]) + uint32(p[4]) + uint32(q[0]) + uint32(q[4]) + 2) >> 2)
						o[x+1] = uint8((uint32(p[1]) + uint32(p[5]) + uint32(q[1]) + uint32(q[5]) + 2) >> 2)
						o[x+2] = uint8((uint32(p[2]) + uint32(p[6]) + uint32(q[2]) + uint32(q[6]) + 2) >> 2)
						o[x+3] = uint8((uint32(p[3]) + uint32(p[7]) + uint32(q[3]) + uint32(q[7]) + 2) >> 2)
					}
					continue
				}
				for x := range d.w {
					x0 := min(x*s.w/d.w, s.w-1)
					x1 := min(max((x+1)*s.w/d.w-1, x0), s.w-1)
					var sum [4]float32
					n := 0
					for _, zz := range [2]int{z0, z1} {
						for _, p := range [4]int{(zz*s.h+y0)*s.w + x0, (zz*s.h+y0)*s.w + x1, (zz*s.h+y1)*s.w + x0, (zz*s.h+y1)*s.w + x1} {
							c := t.texel(s, p)
							for i := range sum {
								sum[i] += c[i]
							}
							n++
						}
					}
					for i := range sum {
						sum[i] /= float32(n)
					}
					t.setTexel(d, at+x, sum)
				}
			}
		}
	}
}

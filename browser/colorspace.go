package browser

// Color spaces for the 2D canvas: the predefined RGB spaces of canvases and
// ImageData (srgb, srgb-linear, display-p3, display-p3-linear), the CSS
// color() spaces and Lab/OKLab forms colors can be written in, and the
// ICC profiles embedded in images (matrix/TRC profiles). Conversions go
// through linear light and CIE XYZ relative to D65, as in CSS Color 4.

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"io"
	"math"
	"strings"
	"sync"
)

type mat3 [9]float64

func (m mat3) mul(n mat3) mat3 {
	var r mat3
	for i := 0; i < 3; i++ {
		for j := 0; j < 3; j++ {
			r[i*3+j] = m[i*3]*n[j] + m[i*3+1]*n[3+j] + m[i*3+2]*n[6+j]
		}
	}
	return r
}

func (m mat3) apply(v [3]float64) [3]float64 {
	return [3]float64{
		m[0]*v[0] + m[1]*v[1] + m[2]*v[2],
		m[3]*v[0] + m[4]*v[1] + m[5]*v[2],
		m[6]*v[0] + m[7]*v[1] + m[8]*v[2],
	}
}

func (m mat3) inv() mat3 {
	a, b, c, d, e, f, g, h, i := m[0], m[1], m[2], m[3], m[4], m[5], m[6], m[7], m[8]
	A, B, C := e*i-f*h, -(d*i - f*g), d*h-e*g
	det := a*A + b*B + c*C
	if det == 0 {
		return mat3{1, 0, 0, 0, 1, 0, 0, 0, 1}
	}
	k := 1 / det
	return mat3{
		A * k, -(b*i - c*h) * k, (b*f - c*e) * k,
		B * k, (a*i - c*g) * k, -(a*f - c*d) * k,
		C * k, -(a*h - b*g) * k, (a*e - b*d) * k,
	}
}

// xyWhite returns the XYZ (Y = 1) of a chromaticity.
func xyWhite(x, y float64) [3]float64 { return [3]float64{x / y, 1, (1 - x - y) / y} }

var (
	whiteD65 = xyWhite(0.3127, 0.3290)
	whiteD50 = xyWhite(0.3457, 0.3585)
)

// rgbToXYZ is the matrix from linear RGB with the given primaries and white
// point to XYZ.
func rgbToXYZ(rx, ry, gx, gy, bx, by float64, white [3]float64) mat3 {
	p := mat3{
		rx / ry, gx / gy, bx / by,
		1, 1, 1,
		(1 - rx - ry) / ry, (1 - gx - gy) / gy, (1 - bx - by) / by,
	}
	s := p.inv().apply(white)
	return mat3{
		p[0] * s[0], p[1] * s[1], p[2] * s[2],
		p[3] * s[0], p[4] * s[1], p[5] * s[2],
		p[6] * s[0], p[7] * s[1], p[8] * s[2],
	}
}

// bradford is the chromatic adaptation from one white point to another.
func bradford(from, to [3]float64) mat3 {
	m := mat3{0.8951, 0.2664, -0.1614, -0.7502, 1.7135, 0.0367, 0.0389, -0.0685, 1.0296}
	a, b := m.apply(from), m.apply(to)
	return m.inv().mul(mat3{b[0] / a[0], 0, 0, 0, b[1] / a[1], 0, 0, 0, b[2] / a[2]}).mul(m)
}

var (
	d50ToD65 = bradford(whiteD50, whiteD65)
	d65ToD50 = bradford(whiteD65, whiteD50)
)

// trc is a transfer function from encoded values to linear light: the
// parametric form of ICC curves, y = (a·x + b)^g + e for x ≥ d and
// y = c·x + f below, or a sampled table. Negative values mirror.
type trc struct {
	g, a, b, c, d, e, f float64
	table               []float64
	kind                int // 0 parametric, 1 table, 2 identity
}

var (
	trcSRGB   = trc{g: 2.4, a: 1 / 1.055, b: 0.055 / 1.055, c: 1 / 12.92, d: 0.04045}
	trcLinear = trc{kind: 2}
)

func (t *trc) decode(x float64) float64 {
	if x < 0 {
		return -t.decode(-x)
	}
	switch t.kind {
	case 2:
		return x
	case 1:
		n := len(t.table)
		if x >= 1 {
			return t.table[n-1]
		}
		p := x * float64(n-1)
		i := int(p)
		return t.table[i] + (t.table[i+1]-t.table[i])*(p-float64(i))
	}
	if x < t.d {
		return t.c*x + t.f
	}
	base := t.a*x + t.b
	if base <= 0 {
		return t.e
	}
	return math.Pow(base, t.g) + t.e
}

// encode inverts decode (for the curves of predefined spaces).
func (t *trc) encode(y float64) float64 {
	if y < 0 {
		return -t.encode(-y)
	}
	switch t.kind {
	case 2:
		return y
	case 1:
		// Search the monotonic table.
		n := len(t.table)
		lo, hi := 0, n-1
		if y <= t.table[0] {
			return 0
		}
		if y >= t.table[n-1] {
			return 1
		}
		for hi-lo > 1 {
			m := (lo + hi) / 2
			if t.table[m] <= y {
				lo = m
			} else {
				hi = m
			}
		}
		f := 0.0
		if t.table[hi] != t.table[lo] {
			f = (y - t.table[lo]) / (t.table[hi] - t.table[lo])
		}
		return (float64(lo) + f) / float64(n-1)
	}
	if t.c != 0 && y < t.c*t.d+t.f {
		return (y - t.f) / t.c
	}
	v := y - t.e
	if v <= 0 {
		return t.d
	}
	return (math.Pow(v, 1/t.g) - t.b) / t.a
}

// colorSpace is an RGB color space: its transfer curves and the matrix from
// its linear values to XYZ (D65).
type colorSpace struct {
	name    string // a PredefinedColorSpace, or "" for an image profile
	trc     [3]trc
	toXYZ   mat3
	fromXYZ mat3
}

func newColorSpace(name string, t trc, toXYZ mat3) *colorSpace {
	return &colorSpace{name: name, trc: [3]trc{t, t, t}, toXYZ: toXYZ, fromXYZ: toXYZ.inv()}
}

var (
	srgbToXYZ = rgbToXYZ(0.64, 0.33, 0.30, 0.60, 0.15, 0.06, whiteD65)
	p3ToXYZ   = rgbToXYZ(0.680, 0.320, 0.265, 0.690, 0.150, 0.060, whiteD65)

	spSRGB       = newColorSpace("srgb", trcSRGB, srgbToXYZ)
	spSRGBLinear = newColorSpace("srgb-linear", trcLinear, srgbToXYZ)
	spP3         = newColorSpace("display-p3", trcSRGB, p3ToXYZ)
	spP3Linear   = newColorSpace("display-p3-linear", trcLinear, p3ToXYZ)

	// Further spaces CSS colors can be written in.
	spA98     = newColorSpace("a98-rgb", trc{g: 563.0 / 256, a: 1}, rgbToXYZ(0.64, 0.33, 0.21, 0.71, 0.15, 0.06, whiteD65))
	spRec2020 = newColorSpace("rec2020", trc{g: 1 / 0.45, a: 1 / 1.09929682680944, b: 0.09929682680944 / 1.09929682680944,
		c: 1 / 4.5, d: 0.018053968510807 * 4.5}, rgbToXYZ(0.708, 0.292, 0.170, 0.797, 0.131, 0.046, whiteD65))
	spProPhoto = newColorSpace("prophoto-rgb", trc{g: 1.8, a: 1, c: 1.0 / 16, d: 16.0 / 512},
		d50ToD65.mul(rgbToXYZ(0.734699, 0.265301, 0.159597, 0.840403, 0.036598, 0.000105, whiteD50)))
	spXYZD65 = newColorSpace("xyz-d65", trcLinear, mat3{1, 0, 0, 0, 1, 0, 0, 0, 1})
	spXYZD50 = newColorSpace("xyz-d50", trcLinear, d50ToD65)
)

// predefinedColorSpace returns a canvas or ImageData color space by name.
func predefinedColorSpace(name string) *colorSpace {
	switch name {
	case "srgb-linear":
		return spSRGBLinear
	case "display-p3":
		return spP3
	case "display-p3-linear":
		return spP3Linear
	}
	return spSRGB
}

func cssColorSpaceNamed(name string) *colorSpace {
	switch name {
	case "srgb":
		return spSRGB
	case "srgb-linear":
		return spSRGBLinear
	case "display-p3":
		return spP3
	case "display-p3-linear":
		return spP3Linear
	case "a98-rgb":
		return spA98
	case "rec2020":
		return spRec2020
	case "prophoto-rgb":
		return spProPhoto
	case "xyz", "xyz-d65":
		return spXYZD65
	case "xyz-d50":
		return spXYZD50
	}
	return nil
}

func (cs *colorSpace) orSRGB() *colorSpace {
	if cs == nil {
		return spSRGB
	}
	return cs
}

// colorXform converts unpremultiplied RGB values between two spaces.
type colorXform struct {
	src, dst *colorSpace
	m        mat3
	same     bool
}

func newColorXform(src, dst *colorSpace) *colorXform {
	src, dst = src.orSRGB(), dst.orSRGB()
	return &colorXform{src: src, dst: dst, m: dst.fromXYZ.mul(src.toXYZ), same: src == dst}
}

func (x *colorXform) linear(v [3]float64) [3]float64 {
	if x.same {
		return v
	}
	for k := 0; k < 3; k++ {
		v[k] = x.src.trc[k].decode(v[k])
	}
	return x.m.apply(v)
}

func (x *colorXform) apply(v [3]float64) [3]float64 {
	if x.same {
		return v
	}
	v = x.linear(v)
	for k := 0; k < 3; k++ {
		v[k] = x.dst.trc[k].encode(v[k])
	}
	return v
}

// ---------------------------------------------------------------------------
// CSS colors in any space

// cssColorIn parses a CSS color into unpremultiplied components in cs
// (unclamped, so out of its gamut they fall outside 0-1) and alpha. ok is
// false for colors that aren't valid or can't be converted (system color
// keywords resolve as sRGB; currentcolor is black).
func cssColorIn(s string, cs *colorSpace) ([4]float64, bool) {
	vals := cssTrimWS(cssParseComponents(s))
	if len(vals) != 1 {
		return [4]float64{}, false
	}
	src, rgb, a, ok := cssColorComponents(&vals[0])
	if !ok {
		return [4]float64{}, false
	}
	var out [3]float64
	if src == nil { // XYZ D65
		out = cs.orSRGB().fromXYZ.apply(rgb)
		for k := range out {
			out[k] = cs.orSRGB().trc[k].encode(out[k])
		}
	} else {
		out = newColorXform(src, cs).apply(rgb)
	}
	return [4]float64{out[0], out[1], out[2], a}, true
}

// cssColorComponents returns a color's components in its own space (nil
// for colors given as XYZ D65, from Lab and OKLab forms).
func cssColorComponents(v *cssValue) (cs *colorSpace, c [3]float64, a float64, ok bool) {
	if v.fn {
		name := strings.ToLower(v.tok.value)
		switch name {
		case "color":
			return cssParseColorFn(v.children)
		case "lab", "lch", "oklab", "oklch":
			xyz, a, ok := cssParseLabFn(name, v.children)
			return nil, xyz, a, ok
		}
	}
	rgba, kw, ok := cssParseColor(v)
	if !ok || kw == "opaque" {
		return nil, c, 0, false
	}
	return spSRGB, [3]float64{rgba.r / 255, rgba.g / 255, rgba.b / 255}, rgba.a, true
}

func cssParseColorFn(children []cssValue) (*colorSpace, [3]float64, float64, bool) {
	var c [3]float64
	vals := cssTrimWS(children)
	if len(vals) == 0 || !vals[0].isToken(tkIdent) {
		return nil, c, 0, false
	}
	cs := cssColorSpaceNamed(strings.ToLower(vals[0].tok.value))
	if cs == nil {
		return nil, c, 0, false
	}
	var args []cssValue
	var alpha *cssValue
	rest := vals[1:]
	for i := 0; i < len(rest); i++ {
		r := rest[i]
		if r.isWS() {
			continue
		}
		if r.isDelim("/") {
			tail := cssTrimWS(rest[i+1:])
			if len(tail) != 1 {
				return nil, c, 0, false
			}
			alpha = &tail[0]
			break
		}
		args = append(args, r)
	}
	if len(args) != 3 {
		return nil, c, 0, false
	}
	for i := range args {
		n, u, ok := cssColorNumber(&args[i])
		switch {
		case !ok:
			return nil, c, 0, false
		case u == "%":
			n /= 100
		case u != "" && u != "none":
			return nil, c, 0, false
		}
		c[i] = n
	}
	a, ok := cssAlphaValue(alpha)
	return cs, c, a, ok
}

// cssParseLabFn parses lab(), lch(), oklab() and oklch() to XYZ (D65).
func cssParseLabFn(name string, children []cssValue) ([3]float64, float64, bool) {
	var xyz [3]float64
	args, alpha, legacy, ok := cssColorArgs(children)
	if !ok || legacy {
		return xyz, 0, false
	}
	ok1 := name == "oklab" || name == "oklch"
	polar := name == "lch" || name == "oklch"
	var v [3]float64
	for i := range args {
		if polar && i == 2 {
			h, ok := cssHue(args[i])
			if !ok {
				return xyz, 0, false
			}
			v[2] = h
			continue
		}
		n, u, ok := cssColorNumber(args[i])
		if !ok || (u != "" && u != "%" && u != "none") {
			return xyz, 0, false
		}
		if u == "%" {
			switch {
			case i == 0 && ok1:
				n /= 100
			case i == 0:
				// 100% is L = 100.
			case ok1:
				n *= 0.4 / 100
			case polar:
				n *= 1.5
			default:
				n *= 1.25
			}
		}
		v[i] = n
	}
	a, ok := cssAlphaValue(alpha)
	if !ok {
		return xyz, 0, false
	}
	if ok1 {
		v[0] = math.Max(0, math.Min(1, v[0]))
	} else {
		v[0] = math.Max(0, math.Min(100, v[0]))
	}
	if polar {
		ch := math.Max(0, v[1])
		h := v[2] * math.Pi / 180
		v[1], v[2] = ch*math.Cos(h), ch*math.Sin(h)
	}
	if ok1 {
		return oklabToXYZ(v), a, true
	}
	return d50ToD65.apply(labToXYZD50(v)), a, true
}

func labToXYZD50(lab [3]float64) [3]float64 {
	const kappa, eps = 24389.0 / 27, 216.0 / 24389
	fy := (lab[0] + 16) / 116
	fx := lab[1]/500 + fy
	fz := fy - lab[2]/200
	f := func(t float64) float64 {
		if t*t*t > eps {
			return t * t * t
		}
		return (116*t - 16) / kappa
	}
	y := lab[0] / kappa
	if lab[0] > kappa*eps {
		y = fy * fy * fy
	}
	return [3]float64{f(fx) * whiteD50[0], y, f(fz) * whiteD50[2]}
}

var (
	xyzToLMS   = mat3{0.8190224379967030, 0.3619062600528904, -0.1288737815209879, 0.0329836539323885, 0.9292868615863434, 0.0361446663506424, 0.0481771893596242, 0.2642395317527308, 0.6335478284694309}
	lmsToOKLab = mat3{0.2104542683093140, 0.7936177747023054, -0.0040720430116193, 1.9779985324311684, -2.4285922420485799, 0.4505937096174110, 0.0259040424655478, 0.7827717124575296, -0.8086757549230774}
	lmsToXYZ   = xyzToLMS.inv()
	okLabToLMS = lmsToOKLab.inv()
)

func oklabToXYZ(lab [3]float64) [3]float64 {
	lms := okLabToLMS.apply(lab)
	for k := range lms {
		lms[k] = lms[k] * lms[k] * lms[k]
	}
	return lmsToXYZ.apply(lms)
}

// ---------------------------------------------------------------------------
// ICC profiles

// parseICC reads an RGB matrix/TRC profile; nil for other profiles, and
// spSRGB for profiles that are sRGB in all but name.
func parseICC(p []byte) *colorSpace {
	if len(p) < 132 || string(p[16:20]) != "RGB " || string(p[20:24]) != "XYZ " {
		return nil
	}
	n := int(binary.BigEndian.Uint32(p[128:]))
	tags := map[string][]byte{}
	for i := 0; i < n && 132+i*12+12 <= len(p); i++ {
		e := p[132+i*12:]
		off, size := int(binary.BigEndian.Uint32(e[4:])), int(binary.BigEndian.Uint32(e[8:]))
		if off < 0 || size < 0 || off+size > len(p) || off+size < off {
			continue
		}
		tags[string(e[:4])] = p[off : off+size]
	}
	s15 := func(b []byte) float64 { return float64(int32(binary.BigEndian.Uint32(b))) / 65536 }
	xyz := func(tag string) ([3]float64, bool) {
		b := tags[tag]
		if len(b) < 20 || string(b[:4]) != "XYZ " {
			return [3]float64{}, false
		}
		return [3]float64{s15(b[8:]), s15(b[12:]), s15(b[16:])}, true
	}
	curve := func(tag string) (trc, bool) {
		b := tags[tag]
		if len(b) < 12 {
			return trc{}, false
		}
		switch string(b[:4]) {
		case "curv":
			cnt := int(binary.BigEndian.Uint32(b[8:]))
			switch {
			case cnt == 0:
				return trcLinear, true
			case cnt == 1 && len(b) >= 14:
				return trc{g: float64(binary.BigEndian.Uint16(b[12:])) / 256, a: 1}, true
			case len(b) >= 12+cnt*2:
				t := make([]float64, cnt)
				for i := range t {
					t[i] = float64(binary.BigEndian.Uint16(b[12+i*2:])) / 65535
				}
				return trc{kind: 1, table: t}, true
			}
		case "para":
			typ := int(binary.BigEndian.Uint16(b[8:]))
			np := [...]int{1, 3, 4, 5, 7}
			if typ > 4 || len(b) < 12+np[typ]*4 {
				return trc{}, false
			}
			var v [7]float64
			for i := 0; i < np[typ]; i++ {
				v[i] = s15(b[12+i*4:])
			}
			t := trc{g: v[0], a: 1}
			switch typ {
			case 1, 2:
				t.a, t.b = v[1], v[2]
				if t.a != 0 {
					t.d = -t.b / t.a
				}
				if typ == 2 {
					t.e, t.f = v[3], v[3]
				}
			case 3:
				t.a, t.b, t.c, t.d = v[1], v[2], v[3], v[4]
			case 4:
				t.a, t.b, t.c, t.d, t.e, t.f = v[1], v[2], v[3], v[4], v[5], v[6]
			}
			return t, true
		}
		return trc{}, false
	}
	r, ok1 := xyz("rXYZ")
	g, ok2 := xyz("gXYZ")
	b, ok3 := xyz("bXYZ")
	tr, ok4 := curve("rTRC")
	tg, ok5 := curve("gTRC")
	tb, ok6 := curve("bTRC")
	if !(ok1 && ok2 && ok3 && ok4 && ok5 && ok6) {
		return nil
	}
	m := d50ToD65.mul(mat3{r[0], g[0], b[0], r[1], g[1], b[1], r[2], g[2], b[2]})
	cs := &colorSpace{trc: [3]trc{tr, tg, tb}, toXYZ: m, fromXYZ: m.inv()}
	if cs.near(spSRGB) {
		return spSRGB
	}
	return cs
}

// near reports whether two spaces convert colors alike.
func (cs *colorSpace) near(o *colorSpace) bool {
	for i := range cs.toXYZ {
		if math.Abs(cs.toXYZ[i]-o.toXYZ[i]) > 0.003 {
			return false
		}
	}
	for k := 0; k < 3; k++ {
		for x := 0.0; x <= 1; x += 1.0 / 16 {
			if math.Abs(cs.trc[k].decode(x)-o.trc[k].decode(x)) > 0.002 {
				return false
			}
		}
	}
	return true
}

// imageColorSpace returns the color space an encoded image declares in an
// embedded ICC profile (PNG iCCP, JPEG APP2); nil means sRGB.
func imageColorSpace(b []byte) *colorSpace {
	if len(b) > 64<<20 {
		return nil
	}
	var prof []byte
	switch {
	case bytes.HasPrefix(b, []byte("\x89PNG\r\n\x1a\n")):
		prof = pngICC(b)
	case bytes.HasPrefix(b, []byte{0xff, 0xd8}):
		prof = jpegICC(b)
	}
	if prof == nil {
		return nil
	}
	iccCache.Lock()
	defer iccCache.Unlock()
	if iccCache.m == nil {
		iccCache.m = map[string]*colorSpace{}
	}
	key := string(prof)
	if cs, ok := iccCache.m[key]; ok {
		return cs
	}
	cs := parseICC(prof)
	if cs == spSRGB {
		cs = nil
	}
	if len(iccCache.m) < 64 {
		iccCache.m[key] = cs
	}
	return cs
}

var iccCache struct {
	sync.Mutex
	m map[string]*colorSpace
}

func pngICC(b []byte) []byte {
	for i := 8; i+12 <= len(b); {
		n := int(binary.BigEndian.Uint32(b[i:]))
		typ := string(b[i+4 : i+8])
		if n < 0 || i+12+n > len(b) {
			return nil
		}
		data := b[i+8 : i+8+n]
		switch typ {
		case "iCCP":
			z := bytes.IndexByte(data, 0)
			if z < 0 || z+2 > len(data) || data[z+1] != 0 {
				return nil
			}
			r, err := zlib.NewReader(bytes.NewReader(data[z+2:]))
			if err != nil {
				return nil
			}
			out, err := io.ReadAll(io.LimitReader(r, 4<<20))
			if err != nil {
				return nil
			}
			return out
		case "sRGB", "IDAT", "IEND":
			return nil
		}
		i += 12 + n
	}
	return nil
}

func jpegICC(b []byte) []byte {
	var parts [][]byte
	for i := 2; i+4 <= len(b); {
		if b[i] != 0xff {
			return nil
		}
		m := b[i+1]
		if m == 0xd8 || m == 0x01 || (m >= 0xd0 && m <= 0xd7) {
			i += 2
			continue
		}
		if m == 0xda || m == 0xd9 {
			break
		}
		n := int(binary.BigEndian.Uint16(b[i+2:]))
		if n < 2 || i+2+n > len(b) {
			break
		}
		seg := b[i+4 : i+2+n]
		if m == 0xe2 && len(seg) > 14 && string(seg[:12]) == "ICC_PROFILE\x00" {
			seq := int(seg[12])
			for len(parts) < seq {
				parts = append(parts, nil)
			}
			if seq >= 1 {
				parts[seq-1] = seg[14:]
			}
		}
		i += 2 + n
	}
	if len(parts) == 0 {
		return nil
	}
	return bytes.Join(parts, nil)
}

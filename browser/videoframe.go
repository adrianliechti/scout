package browser

// VideoFrame pixels (media.js keeps the VideoFrame objects): a frame is a
// vfFrame handle, its planes in its pixel format at its coded size, each
// tightly packed. Frames are drawn (canvas drawImage, createImageBitmap,
// patterns) as an RGBA image of their visible rectangle at their display
// size, converted once.

import (
	"encoding/binary"
	"image"
	"math"

	"github.com/adrianliechti/scout/js"
)

// vfFormat is a VideoPixelFormat.
type vfFormat struct {
	name   string
	planes []vfPlane
	bytes  int    // bytes in a sample: 1, or 2 for 10 and 12 bits
	depth  int    // bits in a sample
	rgb    bool   // RGBA, RGBX, BGRA, BGRX: one plane of 4-byte pixels
	bgr    bool   // BGRA, BGRX
	alpha  bool   // an alpha plane or channel that counts
	opaque string // the format without alpha: I420A -> I420, RGBA -> RGBX
}

// vfPlane is a plane's subsampling and the samples in an element (NV12's
// UV: 2, RGBA: 4).
type vfPlane struct{ sx, sy, n int }

var vfFormats = func() map[string]*vfFormat {
	m := map[string]*vfFormat{}
	yuv := func(name string, sx, sy, depth int, alpha bool) {
		f := &vfFormat{name: name, depth: depth, bytes: 1, alpha: alpha, opaque: name}
		if depth > 8 {
			f.bytes = 2
		}
		f.planes = []vfPlane{{1, 1, 1}, {sx, sy, 1}, {sx, sy, 1}}
		if alpha {
			f.planes = append(f.planes, vfPlane{1, 1, 1})
		}
		m[name] = f
	}
	for _, s := range []struct {
		name   string
		sx, sy int
	}{{"I420", 2, 2}, {"I422", 2, 1}, {"I444", 1, 1}} {
		for _, d := range []int{8, 10, 12} {
			suffix := ""
			if d > 8 {
				suffix = "P" + string(rune('0'+d/10)) + string(rune('0'+d%10))
			}
			yuv(s.name+suffix, s.sx, s.sy, d, false)
			yuv(s.name+"A"+suffix, s.sx, s.sy, d, true)
			m[s.name+"A"+suffix].opaque = s.name + suffix
		}
	}
	m["NV12"] = &vfFormat{name: "NV12", planes: []vfPlane{{1, 1, 1}, {2, 2, 2}}, bytes: 1, depth: 8, opaque: "NV12"}
	for _, n := range []string{"RGBA", "RGBX", "BGRA", "BGRX"} {
		m[n] = &vfFormat{name: n, planes: []vfPlane{{1, 1, 4}}, bytes: 1, depth: 8, rgb: true,
			bgr: n[0] == 'B', alpha: n[3] == 'A', opaque: n[:3] + "X"}
	}
	return m
}()

// rows and rowBytes are a plane's size at a coded size.
func (p vfPlane) rows(h int) int            { return (h + p.sy - 1) / p.sy }
func (p vfPlane) rowBytes(w, bytes int) int { return (w + p.sx - 1) / p.sx * p.n * bytes }
func (f *vfFormat) planeSize(i, w, h int) int {
	return f.planes[i].rows(h) * f.planes[i].rowBytes(w, f.bytes)
}
func (f *vfFormat) sampleBytes(i int) int { return f.planes[i].n * f.bytes }
func (f *vfFormat) stride(i, w int) int   { return f.planes[i].rowBytes(w, f.bytes) }

// vfColor is how a frame's YUV samples map to RGB.
type vfColor struct {
	matrix string // bt709, bt470bg, smpte170m, bt2020-ncl, rgb
	full   bool
}

// vfFrame is a frame's pixels: a VideoFrame's resource, shared by its
// clones.
type vfFrame struct {
	f      *vfFormat
	w, h   int // coded size
	planes [][]byte
	color  vfColor

	img    *cvImage // the last image drawn
	imgKey vfView
}

// vfView is how a frame is drawn: its visible rectangle, display size,
// rotation and flip.
type vfView struct {
	x, y, w, h int
	dw, dh     int
	rotation   int
	flip       bool
	opaque     bool
}

// newVfFrame makes a frame of a format at a coded size from planes laid
// out at offsets and strides in data; nil when data is too small.
func newVfFrame(f *vfFormat, w, h int, data []byte, offsets, strides []int) *vfFrame {
	if w <= 0 || h <= 0 || w > cvMaxPixels/h || len(offsets) != len(f.planes) || len(strides) != len(f.planes) {
		return nil
	}
	fr := &vfFrame{f: f, w: w, h: h, planes: make([][]byte, len(f.planes))}
	for i := range f.planes {
		rb, rows := f.stride(i, w), f.planes[i].rows(h)
		off, stride := offsets[i], strides[i]
		if off < 0 || stride < rb || off+stride*(rows-1)+rb > len(data) {
			return nil
		}
		p := make([]byte, rb*rows)
		for y := 0; y < rows; y++ {
			copy(p[y*rb:(y+1)*rb], data[off+y*stride:])
		}
		fr.planes[i] = p
	}
	return fr
}

// vfFromRGBA makes a BGRA (or BGRX) frame of unpremultiplied RGBA pixels.
func vfFromRGBA(pix []byte, w, h int, opaque bool) *vfFrame {
	name := "BGRA"
	if opaque {
		name = "BGRX"
	}
	p := make([]byte, len(pix))
	for i := 0; i+3 < len(pix); i += 4 {
		p[i], p[i+1], p[i+2], p[i+3] = pix[i+2], pix[i+1], pix[i], pix[i+3]
		if opaque {
			p[i+3] = 255
		}
	}
	return &vfFrame{f: vfFormats[name], w: w, h: h, planes: [][]byte{p}, color: vfColor{matrix: "rgb", full: true}}
}

// sample reads plane i's sample k of element (x, y) (in the plane's
// subsampled coordinates).
func (fr *vfFrame) sample(i, x, y, k int) int {
	f := fr.f
	p := fr.planes[i]
	off := y*f.stride(i, fr.w) + (x*f.planes[i].n+k)*f.bytes
	if f.bytes == 2 {
		return int(binary.LittleEndian.Uint16(p[off:]))
	}
	return int(p[off])
}

// yuvCoeffs are fixed-point (16 bits) factors from YUV samples to RGB.
type yuvCoeffs struct {
	yOff, cOff                 int
	yMul, rv, gu, gv, bu, maxv int
}

func (fr *vfFrame) coeffs() yuvCoeffs {
	kr, kb := 0.2126, 0.0722 // bt709
	switch fr.color.matrix {
	case "bt470bg", "smpte170m":
		kr, kb = 0.299, 0.114
	case "bt2020-ncl":
		kr, kb = 0.2627, 0.0593
	}
	kg := 1 - kr - kb
	d := fr.f.depth
	scale := float64(int(1) << (d - 8))
	yRange, cRange := 255.0, 255.0
	yOff, cOff := 0, 128<<(d-8)
	if !fr.color.full {
		yRange, cRange = 219, 224
		yOff = 16 << (d - 8)
	}
	ys := 255 / yRange
	cs := 255 / cRange
	fix := func(v float64) int { return int(math.Round(v * 65536 / scale)) }
	return yuvCoeffs{
		yOff: yOff, cOff: cOff,
		yMul: fix(ys),
		rv:   fix(2 * (1 - kr) * cs),
		gu:   fix(2 * kb * (1 - kb) / kg * cs),
		gv:   fix(2 * kr * (1 - kr) / kg * cs),
		bu:   fix(2 * (1 - kb) * cs),
		maxv: (1 << d) - 1,
	}
}

func clamp8(v int) byte {
	v = (v + 32768) >> 16
	if v < 0 {
		return 0
	}
	if v > 255 {
		return 255
	}
	return byte(v)
}

// rgba converts a rectangle of the frame to unpremultiplied RGBA, written
// at stride in out.
func (fr *vfFrame) rgba(r image.Rectangle, out []byte, stride int, keepAlpha bool) {
	f := fr.f
	if f.rgb {
		for y := r.Min.Y; y < r.Max.Y; y++ {
			src := fr.planes[0][y*f.stride(0, fr.w)+r.Min.X*4:]
			dst := out[(y-r.Min.Y)*stride:]
			for x := 0; x < r.Dx(); x++ {
				s, d := src[x*4:x*4+4], dst[x*4:x*4+4]
				if f.bgr {
					d[0], d[1], d[2] = s[2], s[1], s[0]
				} else {
					d[0], d[1], d[2] = s[0], s[1], s[2]
				}
				d[3] = 255
				if f.alpha && keepAlpha {
					d[3] = s[3]
				}
			}
		}
		return
	}
	k := fr.coeffs()
	if f.bytes == 1 && !(f.alpha && keepAlpha) {
		inRows(r.Min.Y, r.Max.Y, r.Dx(), func(y0, y1 int) {
			for y := y0; y < y1; y++ {
				fr.rgbaRow(y, r.Min.X, r.Max.X, out[(y-r.Min.Y)*stride:], &k)
			}
		})
		return
	}
	nv12 := f.name == "NV12"
	ps := f.planes[1]
	for y := r.Min.Y; y < r.Max.Y; y++ {
		dst := out[(y-r.Min.Y)*stride:]
		for x := r.Min.X; x < r.Max.X; x++ {
			yv := fr.sample(0, x, y, 0) - k.yOff
			var u, v int
			if nv12 {
				u, v = fr.sample(1, x/2, y/2, 0), fr.sample(1, x/2, y/2, 1)
			} else {
				u, v = fr.sample(1, x/ps.sx, y/ps.sy, 0), fr.sample(2, x/ps.sx, y/ps.sy, 0)
			}
			u -= k.cOff
			v -= k.cOff
			yy := yv * k.yMul
			d := dst[(x-r.Min.X)*4:]
			d[0] = clamp8(yy + k.rv*v)
			d[1] = clamp8(yy - k.gu*u - k.gv*v)
			d[2] = clamp8(yy + k.bu*u)
			d[3] = 255
			if f.alpha && keepAlpha {
				d[3] = byte(fr.sample(3, x, y, 0) * 255 / k.maxv)
			}
		}
	}
}

// rgbaRow converts row y of an 8-bit frame, from x0 to x1, to opaque RGBA.
func (fr *vfFrame) rgbaRow(y, x0, x1 int, out []byte, k *yuvCoeffs) {
	f := fr.f
	ps := f.planes[1]
	ys := fr.planes[0][y*fr.w:][x0:x1]
	cs := f.stride(1, fr.w)
	us := fr.planes[1][y/ps.sy*cs:][:cs]
	vs := us[1:] // NV12's samples come in pairs
	if ps.n == 1 {
		vs = fr.planes[2][y/ps.sy*cs:][:cs]
	}
	out = out[:len(ys)*4]
	yOff, cOff, yMul := int32(k.yOff), int32(k.cOff), int32(k.yMul)
	rv, gu, gv, bu := int32(k.rv), int32(k.gu), int32(k.gv), int32(k.bu)
	// The pixels of one sample of chroma at a time.
	for c := x0 / ps.sx; len(ys) > 0; c++ {
		n := min((c+1)*ps.sx-x0, len(ys))
		x0 += n
		u, v := int32(us[c*ps.n])-cOff, int32(vs[c*ps.n])-cOff
		cr, cg, cb := rv*v+1<<15, 1<<15-gu*u-gv*v, bu*u+1<<15
		for i, l := range ys[:n] {
			yy := (int32(l) - yOff) * yMul
			r, g, b := yy+cr, yy+cg, yy+cb
			if uint32(r|g|b) >= 1<<24 {
				r, g, b = clampFix(r), clampFix(g), clampFix(b)
			}
			binary.LittleEndian.PutUint32(out[i*4:], uint32(r)>>16|uint32(g)>>16<<8|uint32(b)>>16<<16|255<<24)
		}
		ys, out = ys[n:], out[n*4:]
	}
}

// clampFix limits a value of 16 fraction bits to those of a byte.
func clampFix(v int32) int32 { return max(0, min(v, 1<<24-1)) }

// image returns the frame drawn as v describes, premultiplied RGBA.
func (fr *vfFrame) image(v vfView) *cvImage {
	if fr.img != nil && fr.imgKey == v {
		return fr.img
	}
	r := image.Rect(v.x, v.y, v.x+v.w, v.y+v.h).Intersect(image.Rect(0, 0, fr.w, fr.h))
	if r.Empty() {
		return nil
	}
	src := image.NewRGBA(image.Rect(0, 0, r.Dx(), r.Dy()))
	fr.rgba(r, src.Pix, src.Stride, !v.opaque)
	if fr.f.alpha && !v.opaque {
		premultiply(src.Pix)
	}
	// The display size is after the rotation: scale before it.
	sw, sh := v.dw, v.dh
	if v.rotation%180 != 0 {
		sw, sh = sh, sw
	}
	if sw > 0 && sh > 0 && (sw != r.Dx() || sh != r.Dy()) && sw <= cvMaxPixels/sh {
		s := &cvSurface{w: sw, h: sh}
		s.alloc()
		st := cvState{m: identity6, alpha: 1, smoothing: true}
		s.drawImage(cvPix{w: r.Dx(), h: r.Dy(), img: src}, 0, 0, float64(r.Dx()), float64(r.Dy()), 0, 0, float64(sw), float64(sh), &st)
		src = s.img
	}
	if v.flip {
		flipColumns(src)
	}
	if v.rotation != 0 {
		src = rotateRGBA(src, v.rotation)
	}
	b := src.Bounds()
	fr.img, fr.imgKey = newCvImage(cvPix{w: b.Dx(), h: b.Dy(), img: src}), v
	return fr.img
}

func premultiply(p []byte) {
	for i := 0; i+3 < len(p); i += 4 {
		a := int(p[i+3])
		if a == 255 {
			continue
		}
		for k := 0; k < 3; k++ {
			p[i+k] = byte((int(p[i+k])*a + 127) / 255)
		}
	}
}

func flipColumns(m *image.RGBA) {
	w, h := m.Rect.Dx(), m.Rect.Dy()
	for y := 0; y < h; y++ {
		row := m.Pix[y*m.Stride:]
		for x := 0; x < w/2; x++ {
			a, b := row[x*4:x*4+4], row[(w-1-x)*4:(w-x)*4]
			for k := 0; k < 4; k++ {
				a[k], b[k] = b[k], a[k]
			}
		}
	}
}

// rotateRGBA rotates an image clockwise by 90, 180 or 270 degrees.
func rotateRGBA(m *image.RGBA, deg int) *image.RGBA {
	w, h := m.Rect.Dx(), m.Rect.Dy()
	ow, oh := w, h
	if deg%180 != 0 {
		ow, oh = h, w
	}
	out := image.NewRGBA(image.Rect(0, 0, ow, oh))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			var nx, ny int
			switch deg {
			case 90:
				nx, ny = h-1-y, x
			case 180:
				nx, ny = w-1-x, h-1-y
			default: // 270
				nx, ny = y, w-1-x
			}
			copy(out.Pix[ny*out.Stride+nx*4:ny*out.Stride+nx*4+4], m.Pix[y*m.Stride+x*4:])
		}
	}
	return out
}

// pixels returns the planes laid end to end (to move a frame between
// realms).
func (fr *vfFrame) pixels() []byte {
	var out []byte
	for _, p := range fr.planes {
		out = append(out, p...)
	}
	return out
}

func vfHost(v js.Value) *vfFrame {
	fr, _ := cvHost(v).(*vfFrame)
	return fr
}

// ints reads an array of integers.
func ints(v js.Value) []int {
	o, ok := asObj(v)
	if !ok {
		return nil
	}
	n := int(toInt(jsGet(o, "length")))
	out := make([]int, n)
	for i := range out {
		out[i] = int(toInt(jsGet(o, itoa(i))))
	}
	return out
}

func (c *Context) installVideoFrame(n *js.Object) {
	vm := c.realm()
	def := func(name string, f func(call *js.Call) js.Value) {
		_ = n.Set(name, newFn(vm, name, func(call *js.Call) (js.Value, error) { return f(call), nil }))
	}
	// vfFormat(name): its planes' [sampleWidth, sampleHeight, sampleBytes],
	// and whether it has alpha and its opaque format; null for an unknown
	// format.
	def("vfFormat", func(call *js.Call) js.Value {
		f := vfFormats[call.String(0)]
		if f == nil {
			return js.Null
		}
		var planes []js.Value
		for i, p := range f.planes {
			planes = append(planes, c.array([]js.Value{js.Int(int64(p.sx)), js.Int(int64(p.sy)), js.Int(int64(f.sampleBytes(i)))}).Value())
		}
		return c.array([]js.Value{c.array(planes).Value(), js.Bool(f.alpha), js.Str(f.opaque)}).Value()
	})
	// vfFromBuffer(data, format, codedWidth, codedHeight, offsets, strides,
	// matrix, fullRange): a frame of the planes in data; null when data
	// is too small.
	def("vfFromBuffer", func(call *js.Call) js.Value {
		f := vfFormats[call.String(1)]
		if f == nil {
			return js.Null
		}
		fr := newVfFrame(f, int(toInt(call.Arg(2))), int(toInt(call.Arg(3))), bytesOf(call.Arg(0)), ints(call.Arg(4)), ints(call.Arg(5)))
		if fr == nil {
			return js.Null
		}
		fr.color = vfColor{matrix: call.String(6), full: call.Bool(7)}
		return c.cvHandle(fr)
	})
	// vfFromImage(source, discardAlpha): [frame, format, width, height] of
	// an image source's pixels, or null when it can't be read.
	def("vfFromImage", func(call *js.Call) js.Value {
		v := call.Arg(0)
		src, _, ok := c.cvSource(v)
		if !ok || src.w <= 0 || src.h <= 0 || src.w > cvMaxPixels/src.h {
			return js.Null
		}
		out := make([]byte, src.w*src.h*4) // a canvas not drawn on: transparent black
		if !src.empty() {
			s := &cvSurface{w: src.w, h: src.h, cs: src.cs, float: src.f != nil, img: src.img, f: src.f}
			s.readPixels(out, image.Rect(0, 0, src.w, src.h), nil, false)
		}
		opaque := call.Bool(1)
		if !opaque {
			if sf, ok := cvHost(v).(*cvSurface); ok {
				opaque = sf.opaque
			} else if n := c.nodeArg(v); n != nil && isHTMLTag(n, "canvas") {
				owner := c.nodeHome(n)
				if owner == nil {
					owner = c
				}
				if sf := owner.lyState().cvSurfaces.get(n); sf != nil {
					opaque = sf.opaque
				}
			} else {
				opaque = true
				for i := 3; i < len(out); i += 4 {
					if out[i] != 255 {
						opaque = false
						break
					}
				}
			}
		}
		fr := vfFromRGBA(out, src.w, src.h, opaque)
		return c.array([]js.Value{c.cvHandle(fr), js.Str(fr.f.name), js.Int(int64(src.w)), js.Int(int64(src.h))}).Value()
	})
	// vfCopy(frame, destination, x, y, width, height, offsets, strides,
	// format): copies the rectangle's planes to destination at the
	// offsets and strides, converted to format (one of the RGB formats)
	// when it isn't the frame's. The layout was checked.
	def("vfCopy", func(call *js.Call) js.Value {
		fr := vfHost(call.Arg(0))
		dst := bytesOf(call.Arg(1))
		if fr == nil {
			return js.False
		}
		x, y, w, h := int(toInt(call.Arg(2))), int(toInt(call.Arg(3))), int(toInt(call.Arg(4))), int(toInt(call.Arg(5)))
		offsets, strides := ints(call.Arg(6)), ints(call.Arg(7))
		to := vfFormats[call.String(8)]
		if to == nil || x < 0 || y < 0 || w <= 0 || h <= 0 || x+w > fr.w || y+h > fr.h {
			return js.False
		}
		if to != fr.f && (to.rgb || to.name != fr.f.opaque) {
			if !to.rgb || len(offsets) != 1 || offsets[0]+strides[0]*(h-1)+w*4 > len(dst) {
				return js.False
			}
			fr.rgba(image.Rect(x, y, x+w, y+h), dst[offsets[0]:], strides[0], to.alpha)
			if to.bgr {
				for row := 0; row < h; row++ {
					p := dst[offsets[0]+row*strides[0]:]
					for i := 0; i < w; i++ {
						p[i*4], p[i*4+2] = p[i*4+2], p[i*4]
					}
				}
			}
			return js.True
		}
		f := fr.f
		if len(offsets) != len(to.planes) || len(strides) != len(to.planes) {
			return js.False
		}
		for i, p := range to.planes {
			top, rows := y/p.sy, (h+p.sy-1)/p.sy
			left := x / p.sx * f.sampleBytes(i)
			width := (w + p.sx - 1) / p.sx * f.sampleBytes(i)
			stride := f.stride(i, fr.w)
			rows = min(rows, p.rows(fr.h)-top)
			width = min(width, stride-left)
			if offsets[i]+strides[i]*(rows-1)+width > len(dst) {
				return js.False
			}
			for r := 0; r < rows; r++ {
				copy(dst[offsets[i]+r*strides[i]:offsets[i]+r*strides[i]+width], fr.planes[i][(top+r)*stride+left:])
			}
		}
		return js.True
	})
	// vfImage(frame, x, y, width, height, displayWidth, displayHeight,
	// rotation, flip, opaque): the image a frame draws (its alpha ignored
	// when opaque), null when there is none.
	def("vfImage", func(call *js.Call) js.Value {
		fr := vfHost(call.Arg(0))
		if fr == nil {
			return js.Null
		}
		v := vfView{int(toInt(call.Arg(1))), int(toInt(call.Arg(2))), int(toInt(call.Arg(3))), int(toInt(call.Arg(4))),
			int(toInt(call.Arg(5))), int(toInt(call.Arg(6))), int(toInt(call.Arg(7))), call.Bool(8), call.Bool(9)}
		im := fr.image(v)
		if im == nil {
			return js.Null
		}
		return c.cvHandle(im)
	})
	// vfExport(frame) and vfImport(pixels, format, width, height, matrix,
	// fullRange) move a frame's planes between realms.
	def("vfExport", func(call *js.Call) js.Value {
		fr := vfHost(call.Arg(0))
		if fr == nil {
			return js.Null
		}
		return c.array([]js.Value{vm.NewArrayBuffer(fr.pixels()).Value(), js.Str(fr.f.name), js.Int(int64(fr.w)), js.Int(int64(fr.h)),
			js.Str(fr.color.matrix), js.Bool(fr.color.full)}).Value()
	})
	def("vfImport", func(call *js.Call) js.Value {
		f := vfFormats[call.String(1)]
		if f == nil {
			return js.Null
		}
		w, h := int(toInt(call.Arg(2))), int(toInt(call.Arg(3)))
		offsets, strides := make([]int, len(f.planes)), make([]int, len(f.planes))
		off := 0
		for i := range f.planes {
			offsets[i], strides[i] = off, f.stride(i, w)
			off += f.planeSize(i, w, h)
		}
		fr := newVfFrame(f, w, h, bytesOf(call.Arg(0)), offsets, strides)
		if fr == nil {
			return js.Null
		}
		fr.color = vfColor{matrix: call.String(4), full: call.Bool(5)}
		return c.cvHandle(fr)
	})
}

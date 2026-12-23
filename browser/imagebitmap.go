package browser

// ImageBitmap pixels (canvas.js keeps the ImageBitmap objects): a bitmap is
// a cvImage handle, premultiplied RGBA like the canvas surfaces it is drawn
// into, in the color space and at the precision of its source.

import (
	"encoding/binary"
	"image"
	"math"

	"github.com/adrianliechti/scout/js"
)

func (c *Context) installImageBitmap(n *js.Object) {
	vm := c.realm()
	def := func(name string, f func(call *js.Call) js.Value) {
		_ = n.Set(name, newFn(vm, name, func(call *js.Call) (js.Value, error) { return f(call), nil }))
	}
	// cvBitmap(source, sx, sy, sw, sh, outW, outH, flipY, smooth,
	// unmultiplied): the source rectangle (normalized, non-empty) scaled to outW×outH, with
	// what lies outside the source transparent black; null when the source
	// can't be read or the bitmap would be too large.
	def("cvBitmap", func(call *js.Call) js.Value {
		src, im, ok := c.cvSource(call.Arg(0))
		if !ok {
			return js.Null
		}
		sx, sy, sw, sh := call.Float(1), call.Float(2), call.Float(3), call.Float(4)
		ow, oh := call.Float(5), call.Float(6)
		if !(ow >= 1 && oh >= 1 && ow*oh <= cvMaxPixels && sw > 0 && sh > 0) || math.IsInf(sx, 0) || math.IsInf(sy, 0) {
			return js.Null
		}
		// The bitmap keeps the source's color space and precision.
		s := &cvSurface{w: int(ow), h: int(oh), cs: src.cs, float: src.f != nil}
		s.alloc()
		if !src.empty() && src.w > 0 && src.h > 0 {
			st := cvState{m: identity6, alpha: 1, smoothing: call.Bool(8), cs: s.cs, float: s.float}
			s.drawImage(srcIn(src, im, s.cs, s.float), sx, sy, sw, sh, 0, 0, ow, oh, &st)
		}
		out := s.pix()
		if call.Bool(7) {
			out.flipRows()
		}
		out.tainted = src.tainted
		bm := newCvImage(out)
		if bm.unmultiplied = call.Bool(9); bm.unmultiplied && im != nil && sx == 0 && sy == 0 && sw == ow && sh == oh && ow == float64(src.w) && oh == float64(src.h) {
			if pix := im.straight(src.cs); pix != nil {
				p := cvPix{w: src.w, h: src.h, img: &image.RGBA{Pix: append([]byte(nil), pix...), Stride: 4 * src.w, Rect: image.Rect(0, 0, src.w, src.h)}}
				if call.Bool(7) {
					p.flipRows()
				}
				bm.plain = p.img.Pix
			}
		}
		return c.cvHandle(bm)
	})
	// cvShow(surface, bitmap) makes a surface show a bitmap (an
	// ImageBitmapRenderingContext's canvas): it takes the bitmap's size
	// and pixels.
	def("cvShow", func(call *js.Call) js.Value {
		s := c.cvSurfaceArg(call.Arg(0))
		src, im, ok := c.cvSource(call.Arg(1))
		if s == nil || !ok || src.w <= 0 || src.h <= 0 {
			return js.False
		}
		s.resize(src.w, src.h)
		s.tainted = src.tainted
		s.alloc()
		w, h := float64(src.w), float64(src.h)
		st := cvState{m: identity6, alpha: 1, cs: s.cs, float: s.float}
		s.drawImage(srcIn(src, im, s.cs, s.float), 0, 0, w, h, 0, 0, w, h, &st)
		return js.True
	})
	// cvImageFromData(data, w, h, colorSpace, float16): a bitmap of
	// unpremultiplied RGBA (an ImageData's: bytes or half floats).
	def("cvImageFromData", func(call *js.Call) js.Value {
		data := bytesOf(call.Arg(0))
		w, h := int(toInt(call.Arg(1))), int(toInt(call.Arg(2)))
		cs, float := predefinedColorSpace(call.String(3)), call.Bool(4)
		size := 4
		if float {
			size = 8
		}
		if w <= 0 || h <= 0 || w > cvMaxPixels/h || len(data) < w*h*size {
			return js.Null
		}
		s := &cvSurface{w: w, h: h, cs: cs, float: float}
		s.alloc()
		s.writePixels(data, w, image.Rect(0, 0, w, h), 0, 0, cs, float)
		return c.cvHandle(newCvImage(s.pix()))
	})
	// cvDecode(bytes, type): a bitmap of an encoded image, or null.
	def("cvDecode", func(call *js.Call) js.Value {
		im := decodeCvImage(bytesOf(call.Arg(0)), toStr(call.Arg(1)), "")
		if im == nil {
			return js.Null
		}
		return c.cvHandle(im)
	})
	// cvImagePixels(bitmap) and cvImageFromPixels(pixels, w, h) move a
	// bitmap's premultiplied pixels between realms: pixels is [bytes,
	// float, colorSpace], float pixels as float32.
	def("cvImagePixels", func(call *js.Call) js.Value {
		im, _ := cvHost(call.Arg(0)).(*cvImage)
		if im == nil || im.empty() {
			return js.Null
		}
		p := im.cvPix
		if p.cs != nil && p.cs.name == "" { // an image profile
			p = p.in(spSRGB, true)
		}
		var buf []byte
		if p.f != nil {
			buf = make([]byte, len(p.f)*4)
			for i, v := range p.f {
				binary.LittleEndian.PutUint32(buf[i*4:], math.Float32bits(v))
			}
		} else {
			buf = append([]byte(nil), p.img.Pix...)
		}
		return c.array([]js.Value{vm.NewArrayBuffer(buf).Value(), js.Bool(p.f != nil), js.Str(p.cs.orSRGB().name)}).Value()
	})
	def("cvImageFromPixels", func(call *js.Call) js.Value {
		arr, ok := asObj(call.Arg(0))
		if !ok {
			return js.Null
		}
		data := bytesOf(jsGet(arr, "0"))
		float := jsGet(arr, "1").Truthy()
		cs := predefinedColorSpace(toStr(jsGet(arr, "2")))
		w, h := int(toInt(call.Arg(1))), int(toInt(call.Arg(2)))
		size := 4
		if float {
			size = 16
		}
		if w <= 0 || h <= 0 || w > cvMaxPixels/h || len(data) < w*h*size {
			return js.Null
		}
		p := cvPix{w: w, h: h, cs: cs}
		if float {
			p.f = make([]float32, w*h*4)
			for i := range p.f {
				p.f[i] = math.Float32frombits(binary.LittleEndian.Uint32(data[i*4:]))
			}
		} else {
			p.img = image.NewRGBA(image.Rect(0, 0, w, h))
			copy(p.img.Pix, data)
		}
		return c.cvHandle(newCvImage(p))
	})
}

// flipRows turns the pixels upside down.
func (p *cvPix) flipRows() {
	if p.f != nil {
		row := p.w * 4
		for y := 0; y < p.h/2; y++ {
			a, b := p.f[y*row:(y+1)*row], p.f[(p.h-1-y)*row:(p.h-y)*row]
			for i := range a {
				a[i], b[i] = b[i], a[i]
			}
		}
		return
	}
	if p.img != nil {
		flipRows(p.img)
	}
}

func flipRows(img *image.RGBA) {
	h := img.Bounds().Dy()
	for y := 0; y < h/2; y++ {
		a := img.Pix[y*img.Stride : y*img.Stride+img.Stride]
		b := img.Pix[(h-1-y)*img.Stride : (h-1-y)*img.Stride+img.Stride]
		for i := range a {
			a[i], b[i] = b[i], a[i]
		}
	}
}

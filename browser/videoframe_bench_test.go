package browser

import (
	"image"
	"testing"
)

// BenchmarkNV12 measures conversion for the desktop H.264 encoder.
func BenchmarkNV12(b *testing.B) {
	const w, h = 1920, 1080
	for _, name := range []string{"NV12", "I420", "RGBA", "I420P10"} {
		b.Run(name, func(b *testing.B) {
			f := vfFormats[name]
			p := DecodedPicture{Format: name, Width: w, Height: h}
			for i := range f.planes {
				p.Planes = append(p.Planes, make([]byte, f.planeSize(i, w, h)))
				p.Strides = append(p.Strides, f.stride(i, w))
			}
			b.Run("new", func(b *testing.B) {
				b.ReportAllocs()
				for b.Loop() {
					p.NV12(w, h)
				}
			})
			b.Run("reuse", func(b *testing.B) {
				dst := p.NV12(w, h)
				b.ReportAllocs()
				for b.Loop() {
					dst = p.AppendNV12(dst[:0], w, h)
				}
			})
		})
	}
}

// BenchmarkVideoFrame is what a picture of a remote screen costs: an NV12
// frame of 1080p converted, and drawn on a canvas of its size.
func BenchmarkVideoFrame(b *testing.B) {
	const w, h = 1920, 1080
	y, uv := make([]byte, w*h), make([]byte, w*h/2)
	for i := range y {
		y[i] = byte(i * 7)
	}
	for i := range uv {
		uv[i] = byte(i * 3)
	}
	p := DecodedPicture{Format: "NV12", Width: w, Height: h, Planes: [][]byte{y, uv}, Strides: []int{w, w}, Matrix: "bt709"}
	b.Run("convert", func(b *testing.B) {
		out := make([]byte, w*h*4)
		fr := pictureFrame(p)
		for b.Loop() {
			fr.rgba(image.Rect(0, 0, w, h), out, w*4, false)
		}
	})
	b.Run("draw", func(b *testing.B) {
		s := &cvSurface{w: w, h: h}
		s.alloc()
		for b.Loop() {
			img := pictureFrame(p).image(vfView{w: w, h: h, dw: w, dh: h, opaque: true})
			st := cvState{m: identity6, alpha: 1, smoothing: true}
			s.drawImage(img.cvPix, 0, 0, w, h, 0, 0, w, h, &st)
		}
	})
}

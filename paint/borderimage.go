package paint

import (
	"image"
	"image/color"
	"math"

	"golang.org/x/image/draw"

	"github.com/adrianliechti/scout/layout"
)

// borderImage paints a box's border-image in the place of its border, as
// Blink's NinePieceImageGrid lays it out; false if the image can't be
// painted (then the border is).
func (p *painter) borderImage(dst *image.RGBA, b *layout.Box, o frect, bw [4]float64) bool {
	bi := b.Style.BorderImage
	out := bi.Outsets([4]float64{bw[0] / p.s, bw[1] / p.s, bw[2] / p.s, bw[3] / p.s})
	area := frect{o.x0 - out[layout.Left]*p.s, o.y0 - out[layout.Top]*p.s, o.x1 + out[layout.Right]*p.s, o.y1 + out[layout.Bottom]*p.s}.snap()
	if area.Empty() {
		return true
	}
	aw, ah := float64(area.Dx()), float64(area.Dy())
	// the image: its size, and how many of its pixels a CSS px is
	var img image.Image
	iw, ih, px := aw, ah, p.s
	if g := bi.Image.Gradient; g == nil {
		if p.opt.URLImage == nil {
			return false
		}
		img = p.opt.URLImage(bi.Image.URL)
		if img == nil || img.Bounds().Empty() {
			return false
		}
		iw, ih, px = float64(img.Bounds().Dx()), float64(img.Bounds().Dy()), 1
		if bi.Image.Density > 0 {
			px = bi.Image.Density
		}
		if svg, ok := img.(*SVG); ok {
			// drawn as large as it shows
			iw, ih, px = math.Round(iw*p.s), math.Round(ih*p.s), px*p.s
			img = p.svgImage(svg, int(iw), int(ih), true)
		}
	} else if area.Dx()*area.Dy() > 4096*4096 {
		return true
	} else {
		img = p.cache(true).get(gradientKey(g, area.Dx(), area.Dy(), p.s), nil, func() *image.RGBA {
			return gradientImage(g, area.Dx(), area.Dy(), p.s, image.Rect(0, 0, area.Dx(), area.Dy()))
		})
	}
	// the widths of the edges in the image and in the box
	var cut, wide [4]float64
	for i := range 4 {
		size, extent := ih, ah
		if i == layout.Left || i == layout.Right {
			size, extent = iw, aw
		}
		cut[i] = math.Min(size, res(bi.Slice[i], size/px)*px)
		switch {
		case bw[i] == 0 && b.Border[i] > 0:
			// (the edge of an inline box that goes on in the next line)
		case bi.WidthTimes[i] >= 0:
			wide[i] = math.Round(bi.WidthTimes[i] * bw[i])
		case bi.Width[i].IsAuto():
			wide[i] = cut[i] / px * p.s
		default:
			wide[i] = math.Floor(res(bi.Width[i], extent/p.s) * p.s)
		}
	}
	f := math.Min(aw/math.Max(1, wide[layout.Left]+wide[layout.Right]), ah/math.Max(1, wide[layout.Top]+wide[layout.Bottom]))
	if f < 1 {
		for i := range wide {
			wide[i] *= f
		}
	}
	at := img.Bounds().Min
	sx := [4]float64{0, cut[layout.Left], iw - cut[layout.Right], iw}
	sy := [4]float64{0, cut[layout.Top], ih - cut[layout.Bottom], ih}
	x0, y0 := float64(area.Min.X), float64(area.Min.Y)
	dx := [4]float64{x0, x0 + wide[layout.Left], x0 + aw - wide[layout.Right], x0 + aw}
	dy := [4]float64{y0, y0 + wide[layout.Top], y0 + ah - wide[layout.Bottom], y0 + ah}
	scale := func(sides ...int) float64 {
		for _, i := range sides {
			if cut[i] > 0 && wide[i] > 0 {
				return wide[i] / cut[i]
			}
		}
		return p.s / px
	}
	for row := range 3 {
		for col := range 3 {
			if row == 1 && col == 1 && !bi.Fill {
				continue
			}
			src := frect{sx[col] + float64(at.X), sy[row] + float64(at.Y), sx[col+1] + float64(at.X), sy[row+1] + float64(at.Y)}
			to := frect{dx[col], dy[row], dx[col+1], dy[row+1]}
			if src.empty() || to.empty() {
				continue
			}
			tx, ty := imageTiles{size: to.w(), n: 1}, imageTiles{size: to.h(), n: 1}
			if col == 1 {
				s := scale(layout.Top, layout.Bottom)
				if row == 2 {
					s = scale(layout.Bottom)
				}
				tx = tilesOf(bi.RepeatX, to.w(), src.w()*s)
			}
			if row == 1 {
				s := scale(layout.Left, layout.Right)
				if col == 2 {
					s = scale(layout.Right)
				}
				ty = tilesOf(bi.RepeatY, to.h(), src.h()*s)
			}
			p.imageTiles(dst, img, src, to, tx, ty)
		}
	}
	return true
}

// imageTiles are the tiles of an image along one axis: n of them, the
// first at from (relative to what they fill), step apart.
type imageTiles struct {
	from, size, step float64
	n                int
}

// tilesOf returns how tiles of the given size fill an extent.
func tilesOf(r layout.BorderImageRepeat, extent, size float64) imageTiles {
	if r == layout.BorderImageStretch || size <= 0 {
		return imageTiles{size: extent, n: 1}
	}
	if size < 1.0/16 {
		return imageTiles{size: extent, n: 1}
	}
	switch r {
	case layout.BorderImageRound:
		n := math.Max(1, math.Round(extent/size))
		return imageTiles{size: extent / n, step: extent / n, n: int(n)}
	case layout.BorderImageSpace:
		n := math.Floor(extent / size)
		if n == 0 {
			return imageTiles{}
		}
		gap := (extent - n*size) / (n + 1)
		return imageTiles{from: gap, size: size, step: size + gap, n: int(n)}
	}
	// tiles from one in the middle on
	from := (extent - size) / 2
	from -= math.Ceil(from/size) * size
	return imageTiles{from: from, size: size, step: size, n: int(math.Ceil((extent - from) / size))}
}

// imageTiles paints the part src of an image in tiles over to.
func (p *painter) imageTiles(dst *image.RGBA, img image.Image, src, to frect, tx, ty imageTiles) {
	clip := to.snap().Intersect(dst.Bounds())
	if clip.Empty() || tx.n == 0 || ty.n == 0 {
		return
	}
	layer := image.NewRGBA(clip)
	paintTiles(layer, img, src, to, tx, ty)
	if p.alpha < 1 {
		draw.DrawMask(dst, clip, layer, clip.Min, image.NewUniform(color.Alpha{A: uint8(math.Round(p.alpha * 255))}), image.Point{}, draw.Over)
		return
	}
	draw.Draw(dst, clip, layer, clip.Min, draw.Over)
}

// paintTiles fills layer: each pixel's center is looked up in the tile
// it is in, averaged over what a pixel covers of the image where that is
// scaled down.
func paintTiles(layer *image.RGBA, img image.Image, src, to frect, tx, ty imageTiles) {
	in, ok := img.(*image.RGBA)
	if !ok {
		b := img.Bounds()
		r := image.Rect(int(math.Floor(src.x0)), int(math.Floor(src.y0)), int(math.Ceil(src.x1)), int(math.Ceil(src.y1))).Intersect(b)
		in = image.NewRGBA(r)
		draw.Draw(in, r, img, r.Min, draw.Src)
	}
	b := in.Bounds()
	type sample struct {
		a, b   int
		wa, wb int32 // of 256
		n      int   // > 1: the average of n pixels from a on
	}
	axis := func(n int, lo int, start float64, t imageTiles, s0, s1 float64, bmin, bmax int) []sample {
		out := make([]sample, n)
		// the first and last pixel of the part
		first, last := max(bmin, int(math.Floor(s0+1e-6))), min(bmax-1, int(math.Ceil(s1-1e-6))-1)
		last = max(first, last)
		f := (s1 - s0) / t.size
		for i := range out {
			at := float64(lo+i) + 0.5 - start - t.from
			if t.n > 1 || t.step > 0 {
				k := math.Floor(at / t.step)
				if at -= k * t.step; k < 0 || int(k) >= t.n {
					at = -1
				}
			}
			if at < 0 || at > t.size {
				out[i].a = -1
				continue
			}
			u := s0 + at*f
			if f > 1.5 {
				a := max(first, int(math.Round(u-f/2)))
				e := min(last+1, int(math.Round(u+f/2)))
				out[i] = sample{a: min(a, last), n: max(1, e-a)}
				continue
			}
			u -= 0.5
			fl := math.Floor(u)
			w := int32(math.Round((u - fl) * 256))
			out[i] = sample{a: max(first, min(last, int(fl))), b: max(first, min(last, int(fl)+1)), wa: 256 - w, wb: w, n: 1}
		}
		return out
	}
	r := layer.Bounds()
	xs := axis(r.Dx(), r.Min.X, to.x0, tx, src.x0, src.x1, b.Min.X, b.Max.X)
	ys := axis(r.Dy(), r.Min.Y, to.y0, ty, src.y0, src.y1, b.Min.Y, b.Max.Y)
	across := func(y int, s sample) (c [4]int64) { // (of 256)
		row := in.Pix[in.PixOffset(b.Min.X, y):]
		if s.n > 1 {
			for x := s.a; x < s.a+s.n; x++ {
				q := row[(x-b.Min.X)*4:][:4]
				for k := range c {
					c[k] += int64(q[k])
				}
			}
			for k := range c {
				c[k] = c[k] * 256 / int64(s.n)
			}
			return c
		}
		if s.wa == 0 && s.wb == 0 {
			s.wa, s.b = 256, s.a
		}
		q, w := row[(s.a-b.Min.X)*4:][:4], row[(s.b-b.Min.X)*4:][:4]
		for k := range c {
			c[k] = int64(q[k])*int64(s.wa) + int64(w[k])*int64(s.wb)
		}
		return c
	}
	for j, sy := range ys {
		if sy.a < 0 {
			continue
		}
		line := layer.Pix[j*layer.Stride:]
		for i, sx := range xs {
			if sx.a < 0 {
				continue
			}
			var c [4]int64
			if sy.n > 1 {
				for y := sy.a; y < sy.a+sy.n; y++ {
					for k, v := range across(y, sx) {
						c[k] += v
					}
				}
				for k := range c {
					c[k] = c[k] * 256 / int64(sy.n)
				}
			} else if sy.wa == 0 && sy.wb == 0 {
				c = across(sy.a, sx)
				for k := range c {
					c[k] *= 256
				}
			} else {
				u, v := across(sy.a, sx), across(sy.b, sx)
				for k := range c {
					c[k] = u[k]*int64(sy.wa) + v[k]*int64(sy.wb)
				}
			}
			q := line[i*4:][:4]
			for k := range c {
				q[k] = uint8((c[k] + 1<<15) >> 16)
			}
		}
	}
}

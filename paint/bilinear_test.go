package paint

import (
	"bytes"
	"image"
	"image/color"
	"math"
	"math/rand/v2"
	"testing"

	"golang.org/x/image/draw"
	"golang.org/x/image/math/f64"
)

func randomImage(rnd *rand.Rand, r image.Rectangle, opaque bool) *image.RGBA {
	img := image.NewRGBA(r)
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X; x < r.Max.X; x++ {
			c := color.NRGBA{uint8(rnd.Uint32()), uint8(rnd.Uint32()), uint8(rnd.Uint32()), 255}
			if !opaque {
				c.A = [...]uint8{0, 255, uint8(rnd.Uint32())}[rnd.IntN(3)]
			}
			img.Set(x, y, c)
		}
	}
	return img
}

func TestDrawFrameOver(t *testing.T) {
	rnd := rand.New(rand.NewPCG(9, 2))
	for i := range 400 {
		sb := image.Rect(-3, 4, 1+rnd.IntN(55), 5+rnd.IntN(40))
		src := randomImage(rnd, sb.Inset(-2), i%3 == 0).SubImage(sb).(*image.RGBA)
		if i%3 == 1 {
			clear(src.Pix)
		}
		dr := sb.Add(image.Pt(rnd.IntN(30)-15, rnd.IntN(30)-15))
		want := randomImage(rnd, image.Rect(-5, -3, 50, 40), i%2 == 0)
		got := image.NewRGBA(want.Rect)
		copy(got.Pix, want.Pix)
		draw.Draw(want, dr, src, sb.Min, draw.Over)
		drawFrameOver(got, dr, src)
		if !bytes.Equal(got.Pix, want.Pix) {
			t.Fatalf("%d: different pixels drawing %v into %v", i, sb, dr)
		}
	}
}

func TestDrawGlyphMask(t *testing.T) {
	rnd := rand.New(rand.NewPCG(123, 456))
	for i := range 400 {
		r := image.Rect(-5, -6, 1+rnd.IntN(44), 2+rnd.IntN(40))
		m := image.NewAlpha(r.Inset(-2)).SubImage(r).(*image.Alpha)
		for j := range m.Pix {
			m.Pix[j] = []uint8{0, 255, uint8(rnd.Uint32())}[rnd.IntN(3)]
		}
		pt := image.Pt(-20+rnd.IntN(50), -20+rnd.IntN(50))
		c := color.NRGBA{uint8(rnd.Uint32()), uint8(rnd.Uint32()), uint8(rnd.Uint32()), 255}
		if i%2 == 0 {
			c.A = uint8(rnd.Uint32())
		}
		want := randomImage(rnd, image.Rect(-6, -6, 40, 50), i%3 == 0)
		got := image.NewRGBA(want.Rect)
		copy(got.Pix, want.Pix)
		draw.DrawMask(want, r.Sub(r.Min).Add(pt), image.NewUniform(c), image.Point{}, m, m.Rect.Min, draw.Over)
		drawGlyphMask(got, pt, m, c)
		if !bytes.Equal(got.Pix, want.Pix) {
			t.Fatalf("%d: mask %v at %v, color %v differs from draw.DrawMask", i, r, pt, c)
		}
	}
}

func TestTransformLayer(t *testing.T) {
	rnd := rand.New(rand.NewPCG(5, 8))
	for i := range 400 {
		r := image.Rect(0, 0, 1+rnd.IntN(49), 1+rnd.IntN(53))
		src := randomImage(rnd, r, i%3 == 0)
		want := randomImage(rnd, image.Rect(-11, -13, 40, 39), i%2 == 0)
		got := image.NewRGBA(want.Rect)
		copy(got.Pix, want.Pix)
		sin, cos := math.Sincos(2 * math.Pi * rnd.Float64())
		sx, sy := 1.0, 1.0
		if i%2 == 0 {
			sx, sy = 0.25+2*rnd.Float64(), 0.25+2*rnd.Float64()
		}
		m := f64.Aff3{sx * cos, -sy * sin, 20 * rnd.Float64(), sx * sin, sy * cos, 20 * rnd.Float64()}
		draw.BiLinear.Transform(want, m, src, r, draw.Over, nil)
		transformLayer(got, m, src)
		// The direct filter truncates instead of rounding a 16-bit channel.
		for k := range want.Pix {
			if d := int(got.Pix[k]) - int(want.Pix[k]); d < -1 || d > 1 {
				t.Fatalf("%d: %v, %v: byte %d is %d, want %d", i, r, m, k, got.Pix[k], want.Pix[k])
			}
		}
	}
}

// TestScaleBilinear compares with package draw, and a whole image with one
// painted in parts.
func TestScaleBilinear(t *testing.T) {
	rnd := rand.New(rand.NewPCG(1, 2))
	for i := range 400 {
		at := image.Pt(rnd.IntN(5)-2, rnd.IntN(5)-2)
		sb := image.Rect(0, 0, 1+rnd.IntN(20), 1+rnd.IntN(20)).Add(at)
		img := randomImage(rnd, sb, i%4 == 0)
		var from image.Image = img
		switch i % 5 {
		case 1: // (a part of a larger one)
			from = randomImage(rnd, sb.Inset(-3), false).SubImage(sb)
		case 2:
			n := image.NewNRGBA(sb)
			draw.Draw(n, sb, img, sb.Min, draw.Src)
			from = n
		case 3:
			n := image.NewGray(sb)
			draw.Draw(n, sb, img, sb.Min, draw.Src)
			from = n
		}
		r := image.Rect(0, 0, (sb.Dx()+1)/2+rnd.IntN(60), (sb.Dy()+1)/2+rnd.IntN(60)).Add(image.Pt(rnd.IntN(30)-15, rnd.IntN(30)-15))
		alpha, src := uint32(255), i%7 == 0
		if i%3 == 0 && !src {
			alpha = uint32(rnd.IntN(256))
		}
		under := randomImage(rnd, image.Rect(0, 0, 50, 40), i%2 == 0)
		clone := func() *image.RGBA {
			c := image.NewRGBA(under.Rect)
			copy(c.Pix, under.Pix)
			return c
		}
		want, got, parts := clone(), clone(), clone()
		op, opts := draw.Over, &draw.Options{DstMask: image.NewUniform(color.Alpha{A: uint8(alpha)})}
		if src {
			op = draw.Src
		}
		draw.ApproxBiLinear.Scale(want, r, from, sb, op, opts)
		scaleBilinear(got, got.Rect, r, from, alpha, src)
		for y := 0; y < 40; y += 7 {
			for x := 0; x < 50; x += 11 {
				scaleBilinear(parts, image.Rect(x, y, x+11, y+7), r, from, alpha, src)
			}
		}
		for k := range want.Pix {
			if d := int(want.Pix[k]) - int(got.Pix[k]); d < -2 || d > 2 {
				t.Fatalf("%d: %v to %v, alpha %d, src %v: byte %d is %d, want %d", i, sb, r, alpha, src, k, got.Pix[k], want.Pix[k])
			}
			if got.Pix[k] != parts.Pix[k] {
				t.Fatalf("%d: byte %d is %d painted in parts, %d whole", i, k, parts.Pix[k], got.Pix[k])
			}
		}
	}
}

// At twice the source size, the direct filter and the general row filter
// must give identical pixels. Tiles can start or end halfway through any
// pair, including at a clamped image edge.
func TestScaleBilinearDouble(t *testing.T) {
	type indirect struct{ *image.RGBA } // force the general filter
	rnd := rand.New(rand.NewPCG(724, 912))
	for i := range 500 {
		sb := image.Rect(-8, 3, rnd.IntN(35)-7, rnd.IntN(32)+4)
		img := randomImage(rnd, sb.Inset(-5), i%3 == 0).SubImage(sb).(*image.RGBA)
		switch i % 7 {
		case 0:
			clear(img.Pix)
		case 1:
			draw.Draw(img, sb, image.NewUniform(color.RGBA{11, 93, 53, 255}), image.Point{}, draw.Src)
		}
		r := image.Rectangle{Max: sb.Size().Mul(2)}.Add(image.Pt(rnd.IntN(21)-15, rnd.IntN(23)-13))
		bounds := image.Rect(-11, -7, 62, 53)
		want := randomImage(rnd, bounds, i%2 == 0)
		got := image.NewRGBA(bounds)
		copy(got.Pix, want.Pix)
		scaleBilinear(want, bounds, r, indirect{img}, 255, false)
		w, h := 1+rnd.IntN(20), 1+rnd.IntN(20)
		for y := bounds.Min.Y; y < bounds.Max.Y; y += h {
			for x := bounds.Min.X; x < bounds.Max.X; x += w {
				tile := image.Rect(x, y, x+w, y+h)
				scaleBilinear(got, tile, r, img, 255, false)
			}
		}
		if !bytes.Equal(got.Pix, want.Pix) {
			t.Fatalf("%d: doubled %v to %v in %d×%d tiles, pixels differ from general filter", i, sb, r, w, h)
		}
	}
}

func BenchmarkScaleBilinear(b *testing.B) {
	rnd := rand.New(rand.NewPCG(1, 2))
	img := randomImage(rnd, image.Rect(0, 0, 1024, 1024), true)
	ycc := image.NewYCbCr(img.Rect, image.YCbCrSubsampleRatio420)
	dst := image.NewRGBA(image.Rect(0, 0, 512, 512))
	r := image.Rect(-900, -700, 2124, 1020)
	run := func(name string, f func()) {
		b.Run(name, func(b *testing.B) {
			for b.Loop() {
				f()
			}
			b.ReportMetric(float64(b.Elapsed().Nanoseconds())/float64(b.N)/(512*512), "ns/px")
		})
	}
	clear := randomImage(rnd, img.Rect, false)
	run("opaque", func() { scaleBilinear(dst, dst.Rect, r, img, 255, false) })
	run("transparent", func() { scaleBilinear(dst, dst.Rect, r, clear, 255, false) })
	doubled := image.Rect(0, 0, 2048, 2048)
	run("2x-mixed", func() { scaleBilinear(dst, dst.Rect, doubled, clear, 255, false) })
	sparse := image.NewRGBA(img.Rect)
	draw.Draw(sparse, image.Rect(32, 8, 120, 56), img, image.Point{}, draw.Src)
	run("2x-sparse", func() { scaleBilinear(dst, dst.Rect, doubled, sparse, 255, false) })
	run("YCbCr", func() { scaleBilinear(dst, dst.Rect, r, ycc, 255, false) })
	run("draw", func() { draw.ApproxBiLinear.Scale(dst, r, img, img.Rect, draw.Over, nil) })
	run("draw-YCbCr", func() { draw.ApproxBiLinear.Scale(dst, r, ycc, img.Rect, draw.Over, nil) })
}

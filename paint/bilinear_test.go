package paint

import (
	"image"
	"image/color"
	"math/rand/v2"
	"testing"

	"golang.org/x/image/draw"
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
	run("YCbCr", func() { scaleBilinear(dst, dst.Rect, r, ycc, 255, false) })
	run("draw", func() { draw.ApproxBiLinear.Scale(dst, r, img, img.Rect, draw.Over, nil) })
	run("draw-YCbCr", func() { draw.ApproxBiLinear.Scale(dst, r, ycc, img.Rect, draw.Over, nil) })
}

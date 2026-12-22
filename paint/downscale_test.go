package paint

import (
	"image"
	"image/color"
	"math"
	"testing"

	"golang.org/x/image/draw"
)

// testImage is a smooth image, with an alpha channel if alpha.
func testImage(w, h int, alpha bool) *image.NRGBA {
	im := image.NewNRGBA(image.Rect(3, 5, 3+w, 5+h))
	for y := range h {
		for x := range w {
			fx, fy := float64(x)/float64(w), float64(y)/float64(h)
			c := color.NRGBA{uint8(255 * fx), uint8(255 * fy), uint8(127 + 127*math.Sin(6*fx+4*fy)), 255}
			if alpha {
				c.A = uint8(255 * (1 - fx*fy))
			}
			im.SetNRGBA(3+x, 5+y, c)
		}
	}
	return im
}

func TestDownscale(t *testing.T) {
	nrgba := testImage(301, 207, true)
	opaque := testImage(301, 207, false)
	rgba := image.NewRGBA(nrgba.Rect)
	draw.Draw(rgba, rgba.Rect, nrgba, nrgba.Rect.Min, draw.Src)
	images := map[string]image.Image{"NRGBA": nrgba, "RGBA": rgba, "opaque": opaque, "sub": nrgba.SubImage(image.Rect(20, 30, 240, 190)),
		"other": struct{ image.Image }{nrgba}}
	for name, ratio := range map[string]image.YCbCrSubsampleRatio{"444": image.YCbCrSubsampleRatio444, "422": image.YCbCrSubsampleRatio422, "420": image.YCbCrSubsampleRatio420} {
		im := image.NewYCbCr(opaque.Rect, ratio)
		b := opaque.Rect
		for y := b.Min.Y; y < b.Max.Y; y++ {
			for x := b.Min.X; x < b.Max.X; x++ {
				c := opaque.NRGBAAt(x, y)
				yy, cb, cr := color.RGBToYCbCr(c.R, c.G, c.B)
				im.Y[im.YOffset(x, y)] = yy
				im.Cb[im.COffset(x, y)], im.Cr[im.COffset(x, y)] = cb, cr
			}
		}
		images[name] = im
		images[name+" sub"] = im.SubImage(image.Rect(21, 31, 240, 190))
	}
	for name, im := range images {
		for _, size := range []image.Point{{100, 69}, {97, 60}, {40, 100}, {110, 80}, {301, 20}} {
			got := downscale(im, size.X, size.Y)
			want := image.NewRGBA(image.Rectangle{Max: size})
			draw.CatmullRom.Scale(want, want.Rect, im, im.Bounds(), draw.Src, nil)
			if got.Rect != want.Rect {
				t.Fatalf("%s to %v: %v", name, size, got.Rect)
			}
			worst := 0
			for i := range got.Pix {
				worst = max(worst, int(got.Pix[i])-int(want.Pix[i]), int(want.Pix[i])-int(got.Pix[i]))
			}
			if worst > 5 {
				t.Errorf("%s to %v: differs by %d", name, size, worst)
			}
		}
	}
}

// Averages of white and of black stay white and black.
func TestDownscaleExact(t *testing.T) {
	for _, v := range []uint8{0, 255} {
		im := image.NewRGBA(image.Rect(0, 0, 1021, 533))
		for i := range im.Pix {
			im.Pix[i] = v
		}
		for w := 1; w < 500; w += 7 {
			for i, p := range downscale(im, w, 41).Pix {
				if p != v {
					t.Fatalf("%d wide: %d at %d, want %d", w, p, i, v)
				}
			}
		}
	}
}

func BenchmarkDownscale(b *testing.B) {
	im := image.NewYCbCr(image.Rect(0, 0, 1600, 1200), image.YCbCrSubsampleRatio420)
	b.Run("YCbCr", func(b *testing.B) {
		for b.Loop() {
			downscale(im, 600, 450)
		}
	})
	b.Run("NRGBA", func(b *testing.B) {
		im := testImage(1600, 1200, true)
		for b.Loop() {
			downscale(im, 600, 450)
		}
	})
	b.Run("CatmullRom", func(b *testing.B) {
		dst := image.NewRGBA(image.Rect(0, 0, 600, 450))
		for b.Loop() {
			draw.CatmullRom.Scale(dst, dst.Rect, im, im.Rect, draw.Src, nil)
		}
	})
}

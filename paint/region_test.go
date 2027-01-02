package paint

import (
	"image"
	"image/color"
	"testing"

	"github.com/adrianliechti/scout/layout"
	"github.com/adrianliechti/scout/layout/layouttest"
)

// diffPixels counts the pixels of a and b that differ by more than tol in
// a channel, and returns the largest difference.
func diffPixels(a, b *image.RGBA, tol int) (n, worst int) {
	if a.Bounds() != b.Bounds() {
		return a.Bounds().Dx() * a.Bounds().Dy(), 255
	}
	for i := range a.Pix {
		d := int(a.Pix[i]) - int(b.Pix[i])
		if d < 0 {
			d = -d
		}
		worst = max(worst, d)
		if d > tol {
			n++
		}
	}
	return n, worst
}

func TestPaintIntoMatchesPaint(t *testing.T) {
	root, s := layouttest.Parse(smokePage)
	tree := layout.Layout(root, s, layout.Options{ViewportWidth: 600, ViewportHeight: 400})
	for _, scale := range []float64{1, 2} {
		opt := Options{Scale: scale}
		want := Paint(tree, opt)

		// in parallel bands
		par := opt
		par.Parallel = 4
		got := Paint(tree, par)
		if n, worst := diffPixels(want, got, 2); n > 0 {
			t.Errorf("scale %v parallel: %d pixels differ (worst %d)", scale, n, worst)
		}

		// in pieces, over an image holding something else
		img := image.NewRGBA(want.Bounds())
		for i := range img.Pix {
			img.Pix[i] = 0x80
		}
		b := img.Bounds()
		for _, r := range []image.Rectangle{
			image.Rect(0, 0, b.Dx(), b.Dy()/3),
			image.Rect(0, b.Dy()/3, b.Dx()/2, b.Dy()),
			image.Rect(b.Dx()/2, b.Dy()/3, b.Dx(), b.Dy()*2/3+7),
			image.Rect(b.Dx()/2, b.Dy()*2/3+7, b.Dx(), b.Dy()),
		} {
			PaintInto(img, r, tree, opt)
		}
		if n, worst := diffPixels(want, img, 2); n > 0 {
			t.Errorf("scale %v in pieces: %d pixels differ (worst %d)", scale, n, worst)
		}
	}
}

// At 2× this body's background is 2880×8640 pixels. A small paint region
// can show the end of one repetition and the start of the next.
func TestLargeCanvasBackground(t *testing.T) {
	root, s := layouttest.Parse(`<!doctype html><body id="bg" style="margin:0;height:10000px">`)
	tree := layout.Layout(root, s, layout.Options{ViewportWidth: 1440, ViewportHeight: 900})
	body := tree.Box(layouttest.Find(root, "bg"))
	top, bottom := color.RGBA{R: 255, A: 255}, color.RGBA{B: 255, A: 255}
	white := color.RGBA{255, 255, 255, 255}
	middle := color.RGBA{127, 255, 127, 255} // half-opaque green over white
	img := image.NewRGBA(image.Rect(0, 0, 1, 3))
	img.SetRGBA(0, 0, top)
	img.SetRGBA(0, 1, color.RGBA{G: 128, A: 128})
	img.SetRGBA(0, 2, bottom)
	for _, c := range []struct {
		repeat        layout.Repeat
		y             float64
		before, after color.RGBA
	}{
		{layout.RepeatTile, 350, bottom, top},
		{layout.RepeatTile, 350 + 2160, middle, middle},
		{layout.RepeatTile, 350 + 4320, bottom, top},
		{layout.RepeatNone, 350, white, top},
		{layout.RepeatNone, 350 + 4320, bottom, white},
		{layout.RepeatSpace, 4320, bottom, white},
		{layout.RepeatSpace, 10000 - 4320, white, top},
		{layout.RepeatRound, 350 + 5000, bottom, top},
	} {
		body.Style.BgLayers = []layout.BackgroundLayer{{
			URL: "bg.png", SizeKind: layout.SizeExplicit, W: layout.Pct(100), H: layout.Auto,
			Y: layout.Px(350), RepeatX: c.repeat, RepeatY: c.repeat,
		}}
		got := Paint(tree, Options{
			Scale: 2, Clip: layout.Rect{X: 100, Y: c.y - 1, W: 2, H: 2},
			URLImage: func(string) image.Image { return img },
		})
		if a, b := got.RGBAAt(1, 1), got.RGBAAt(1, 2); a != c.before || b != c.after {
			t.Errorf("repeat %d at y=%v: got %v and %v, want %v and %v", c.repeat, c.y, a, b, c.before, c.after)
		}
	}
}

func TestPaintIntoLeavesTheRest(t *testing.T) {
	root, s := layouttest.Parse(smokePage)
	tree := layout.Layout(root, s, layout.Options{ViewportWidth: 600, ViewportHeight: 400})
	img := image.NewRGBA(image.Rect(0, 0, 600, 400))
	marker := color.RGBA{1, 2, 3, 4}
	for y := 0; y < 400; y++ {
		for x := 0; x < 600; x++ {
			img.SetRGBA(x, y, marker)
		}
	}
	r := image.Rect(100, 50, 300, 150)
	PaintInto(img, r, tree, Options{Parallel: 3})
	for y := 0; y < 400; y++ {
		for x := 0; x < 600; x++ {
			inside := image.Pt(x, y).In(r)
			if got := img.RGBAAt(x, y); (got == marker) == inside {
				t.Fatalf("pixel %d,%d inside=%v: %v", x, y, inside, got)
			}
		}
	}
}

func TestSize(t *testing.T) {
	root, s := layouttest.Parse(smokePage)
	tree := layout.Layout(root, s, layout.Options{ViewportWidth: 600, ViewportHeight: 400})
	if w, h := Size(tree, Options{Scale: 1.5}); w != 900 || h != 600 {
		t.Errorf("size %dx%d", w, h)
	}
}

func BenchmarkPaintParallel(b *testing.B) {
	root, s := layouttest.Parse(smokePage)
	tree := layout.Layout(root, s, layout.Options{ViewportWidth: 600, ViewportHeight: 400})
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		Paint(tree, Options{Scale: 2, Parallel: 4})
	}
}

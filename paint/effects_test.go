package paint

import (
	"bytes"
	"image"
	"image/color"
	"math/rand/v2"
	"testing"

	"github.com/adrianliechti/scout/layout"
	"github.com/adrianliechti/scout/layout/layouttest"
)

// A layer taken for another tile can have a different origin and stride.
// The whole layer, including pixels that the next group skips, must start
// transparent.
func TestEffectBufferReuse(t *testing.T) {
	var buf effectBuffers
	buf.reset(image.Rect(10, 11, 66, 43))
	base := &buf.layer.Pix[0]
	for i := range buf.layer.Pix {
		buf.layer.Pix[i] = 255
	}
	for _, r := range []image.Rectangle{
		image.Rect(70, 80, 90, 94),
		image.Rect(-14, -29, 14, 35),
		image.Rect(0, 0, 100, 110),
	} {
		buf.reset(r)
		if r.Dx()*r.Dy() <= 56*32 && base != &buf.layer.Pix[0] {
			t.Error("reallocated a large enough buffer")
		}
		want := image.NewRGBA(r)
		if buf.layer.Rect != r || buf.layer.Stride != want.Stride || !bytes.Equal(buf.layer.Pix, want.Pix) {
			t.Errorf("reused layer differs from a new layer for %v", r)
		}
	}
}

func TestCompositeClipShape(t *testing.T) {
	// Every combination of source and mask alpha, with an offset tile
	// inside a larger layer. Masking in-place used to be a separate pass.
	r := image.Rect(-5, 8, 251, 264)
	layer := image.NewRGBA(r.Inset(-3))
	m := image.NewAlpha(layer.Bounds())
	dst, want := image.NewRGBA(r), image.NewRGBA(r)
	for y := range 256 {
		for x := range 256 {
			i, j := r.Min.X+x, r.Min.Y+y
			a := uint8(y)
			layer.SetRGBA(i, j, color.RGBA{a, a / 2, a / 3, a})
			m.SetAlpha(i, j, color.Alpha{uint8(x)})
			dst.SetRGBA(i, j, color.RGBA{43, 32, 100, 177})
		}
	}
	copy(want.Pix, dst.Pix)
	composite(dst, r, layer, 1, m, layout.BlendNormal)
	mulAlpha(layer, m)
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X; x < r.Max.X; x++ {
			s, d := layer.PixOffset(x, y), want.PixOffset(x, y)
			ia := 255 - int(layer.Pix[s+3])
			for c := range 4 {
				want.Pix[d+c] = layer.Pix[s+c] + uint8((int(want.Pix[d+c])*ia+127)/255)
			}
		}
	}
	if !bytes.Equal(dst.Pix, want.Pix) {
		t.Error("combining the mask with source-over changed the pixels")
	}
}

func BenchmarkPaintClippedLayers(b *testing.B) {
	root, s := layouttest.Parse(`<!doctype html><style>
	body{margin:0;background-color:#fefefe}
	div{position:absolute;width:510px;height:502px;left:9px;top:12px;background-color:rgba(87,63,136,.75);clip-path:circle(48%)}
	div>div{left:240px;top:10px;width:220px;height:172px;background-color:#f84;clip-path:polygon(3% 5%,77% 66%,33% 94%)}
	section{position:absolute;top:33px;left:2px;width:207px;height:451px;clip-path:inset(2% 3% 2% 3% round 35px);background-color:#91f}
	</style><body><div><div></div></div><section></section></body>`)
	tree := layout.Layout(root, s, layout.Options{ViewportWidth: 600, ViewportHeight: 540})
	dst := Paint(tree, Options{})
	b.ReportAllocs()
	for b.Loop() {
		PaintInto(dst, dst.Bounds(), tree, Options{})
	}
}

// effectsTestPage has filters, blend modes, backdrop-filters and clip-path
// shapes; TestEffects checks pixels of it against Chromium's (a screenshot
// of the same page, 600x400 at scale 1, Chromium 158).
const effectsTestPage = `<!DOCTYPE html><html><head><style>
body { margin: 0; background-color: #ffffff }
div { position: absolute; width: 80px; height: 80px }
#blur { left: 20px; top: 20px; background-color: #ff0000; filter: blur(5px) }
#gray { left: 140px; top: 20px; background-color: #ff0000; filter: grayscale(1) }
#chain { left: 260px; top: 20px; background-color: #3a7bd5; filter: sepia(40%) hue-rotate(200deg) invert(0.2) }
#shadow { left: 380px; top: 20px; background-color: #ff0000; filter: drop-shadow(10px 10px 0 #0000ff) }
#soft { left: 500px; top: 20px; width: 40px; height: 40px; background-color: #0000ff; filter: drop-shadow(0 0 8px #000000) }
#bg { left: 20px; top: 160px; width: 360px; height: 80px; background-color: #ff0000 }
#mul { left: 40px; top: 180px; width: 40px; height: 40px; background-color: #00ff00; mix-blend-mode: multiply }
#dif { left: 100px; top: 180px; width: 40px; height: 40px; background-color: #2a9d8f; mix-blend-mode: difference }
#lum { left: 160px; top: 180px; width: 40px; height: 40px; background-color: #2a9d8f; mix-blend-mode: luminosity }
#iso { left: 220px; top: 180px; width: 40px; height: 40px; isolation: isolate }
#iso2 { left: 0px; top: 0px; width: 40px; height: 40px; background-color: #00ff00; mix-blend-mode: multiply }
#half { left: 280px; top: 180px; width: 40px; height: 40px; background-color: #0000ff; mix-blend-mode: screen; opacity: 0.5 }
#left { left: 400px; top: 160px; width: 60px; height: 100px; background-color: #ff0000 }
#right { left: 460px; top: 160px; width: 60px; height: 100px; background-color: #0000ff }
#inv { left: 420px; top: 170px; width: 80px; height: 30px; backdrop-filter: invert(1) }
#bblur { left: 420px; top: 220px; width: 80px; height: 30px; backdrop-filter: blur(4px) }
#dot { left: 482px; top: 226px; width: 8px; height: 8px; background-color: #000000 }
#circle { left: 20px; top: 280px; background-color: #ff0000; clip-path: circle(10px) }
#poly { left: 140px; top: 280px; background-color: #ff0000; clip-path: polygon(50% 0, 100% 100%, 0 100%) }
</style></head><body>
<div id=blur></div><div id=gray></div><div id=chain></div><div id=shadow></div><div id=soft></div>
<div id=bg></div><div id=mul></div><div id=dif></div><div id=lum></div><div id=iso><div id=iso2></div></div><div id=half></div>
<div id=left></div><div id=right></div><div id=dot></div><div id=inv></div><div id=bblur></div>
<div id=circle></div><div id=poly></div>
</body></html>`

// effectsTestPixels are Chromium's pixels of effectsTestPage at scale 1
// (at scale 2, the same at twice the coordinates).
var effectsTestPixels = []struct {
	what    string
	x, y    int
	r, g, b uint8
}{
	{"blur: inside", 60, 60, 255, 0, 0},
	{"blur: at the edge", 20, 60, 255, 117, 117},
	{"blur: 5px out", 15, 60, 255, 213, 213},
	{"blur: 10px out", 10, 60, 255, 252, 252},
	{"grayscale", 180, 60, 54, 54, 54},
	{"sepia, hue-rotate, invert", 300, 60, 133, 128, 95},
	{"drop-shadow: the box", 420, 60, 255, 0, 0},
	{"drop-shadow: the shadow", 465, 105, 0, 0, 255},
	{"drop-shadow: outside", 385, 105, 255, 255, 255},
	{"blurred drop-shadow: the box", 520, 40, 0, 0, 255},
	{"blurred drop-shadow: 1px out", 540, 40, 134, 134, 134},
	{"blurred drop-shadow: 6px out", 545, 40, 194, 194, 194},
	{"multiply", 60, 200, 0, 0, 0},
	{"difference", 120, 200, 213, 157, 143},
	{"luminosity", 180, 200, 255, 64, 64},
	{"multiply in an isolated group", 240, 200, 0, 255, 0},
	{"screen at opacity 0.5", 300, 200, 255, 0, 128},
	{"backdrop invert: red", 430, 185, 0, 255, 255},
	{"backdrop invert: blue", 490, 185, 255, 255, 0},
	{"backdrop blur: left", 450, 235, 253, 0, 2},
	{"backdrop blur: middle", 458, 235, 162, 0, 93},
	{"backdrop blur: right", 466, 235, 15, 0, 240},
	{"backdrop blur: at its edge", 421, 235, 255, 0, 0},
	{"clip-path circle: center", 60, 320, 255, 0, 0},
	{"clip-path circle: outside", 45, 320, 255, 255, 255},
	{"clip-path circle: corner", 22, 282, 255, 255, 255},
	{"clip-path polygon: inside", 180, 350, 255, 0, 0},
	{"clip-path polygon: outside", 150, 290, 255, 255, 255},
}

// TestEffects checks filters, blend modes, backdrop-filters and clip-path
// shapes against Chromium's pixels: within 2 levels at scale 1 (blurs are
// the box blurs Skia makes them of), and painted in bands.
func TestEffects(t *testing.T) {
	for _, opt := range []Options{{}, {Parallel: 4}} {
		img, _, _ := render(t, effectsTestPage, opt)
		for _, p := range effectsTestPixels {
			if c := px(img, p.x, p.y); !within(c, p.r, p.g, p.b, 2) {
				t.Errorf("parallel %d: %s (%d, %d): %v, want %v", opt.Parallel, p.what, p.x, p.y, c, [3]uint8{p.r, p.g, p.b})
			}
		}
	}
	// at scale 2 the blurs are of twice the deviation: away from edges,
	// the same colors
	img, _, _ := render(t, effectsTestPage, Options{Scale: 2})
	for _, p := range effectsTestPixels {
		switch p.what {
		case "grayscale", "sepia, hue-rotate, invert", "multiply", "difference", "luminosity", "multiply in an isolated group",
			"screen at opacity 0.5", "backdrop invert: red", "backdrop invert: blue", "blur: inside", "clip-path circle: center":
			if c := px(img, 2*p.x, 2*p.y); !within(c, p.r, p.g, p.b, 2) {
				t.Errorf("scale 2: %s: %v, want %v", p.what, c, [3]uint8{p.r, p.g, p.b})
			}
		}
	}
}

func within(c color.RGBA, r, g, b uint8, tol int) bool {
	d := func(a, b uint8) int { return max(int(a)-int(b), int(b)-int(a)) }
	return d(c.R, r) <= tol && d(c.G, g) <= tol && d(c.B, b) <= tol
}

// TestEffectsInParts paints a page with effects in parts (as a renderer
// repaints damage, and a compositor tiles): the parts join up to what a
// whole paint paints, though blurs and backdrops reach across them.
func TestEffectsInParts(t *testing.T) {
	root, s := layouttest.Parse(effectsTestPage)
	tree := layout.Layout(root, s, layout.Options{ViewportWidth: 600, ViewportHeight: 400})
	want := Paint(tree, Options{})
	got := image.NewRGBA(want.Bounds())
	for y := 0; y < 400; y += 37 {
		for x := 0; x < 600; x += 53 {
			PaintInto(got, image.Rect(x, y, x+53, y+37), tree, Options{})
		}
	}
	n, worst := 0, 0
	for i := range want.Pix {
		d := max(int(want.Pix[i])-int(got.Pix[i]), int(got.Pix[i])-int(want.Pix[i]))
		if d > 1 {
			n++
		}
		worst = max(worst, d)
	}
	if n > 0 {
		t.Errorf("%d channels differ from a whole paint (worst %d)", n, worst)
	}
}

// TestBlurBoxes checks the box blurs of Gaussian blurs against the sizes
// SVG gives (and Skia uses).
func TestBlurBoxes(t *testing.T) {
	for _, tc := range []struct {
		sigma      float64
		n          int
		size, offs [3]int
	}{
		{0.5, 0, [3]int{}, [3]int{}},
		{1, 3, [3]int{2, 2, 3}, [3]int{1, 0, 1}},
		{2, 3, [3]int{4, 4, 5}, [3]int{2, 1, 2}},
		{5, 3, [3]int{9, 9, 9}, [3]int{4, 4, 4}},
		{20, 3, [3]int{38, 38, 39}, [3]int{19, 18, 19}},
	} {
		n, size, off := blurBoxes(tc.sigma)
		if n != tc.n || size != tc.size || off != tc.offs {
			t.Errorf("sigma %v: %d boxes %v at %v, want %d %v at %v", tc.sigma, n, size, off, tc.n, tc.size, tc.offs)
		}
	}
}

// Cutting a repaint short must not change the blur of pixels that
// still have all their neighbours in the cropped image.
func TestBlurCrop(t *testing.T) {
	const n, start, end = 4096, 768, 3072
	for _, ch := range []int{1, 4} {
		rng := rand.New(rand.NewPCG(1, 2))
		src := make([]byte, n*ch)
		for i := range src {
			src[i] = byte(rng.Uint32())
		}
		for _, sigma := range []float64{6, 10, 20, 72} {
			pad := blurReach(sigma)
			for _, vertical := range []bool{false, true} {
				blur := func(line []byte) []byte {
					p := bytes.Clone(line)
					if vertical {
						blurColumns(p, ch, 1, len(p)/ch, ch, sigma, false)
					} else {
						blurRows(p, len(p), len(p)/ch, 1, ch, sigma, false)
					}
					return p[pad*ch : len(p)-pad*ch]
				}
				full := blur(src)
				crop := blur(src[start*ch : end*ch])
				if !bytes.Equal(full[start*ch:start*ch+len(crop)], crop) {
					t.Errorf("crop changed blur: channels %d, sigma %g, vertical %t", ch, sigma, vertical)
				}
			}
		}
	}
}

// Compare the strips and parallel passes with a single line at a time.
// Include an incomplete strip and a blur that reaches beyond both edges
// of the image. Bytes between rows must be untouched.
func TestBlurStrips(t *testing.T) {
	for _, tc := range []struct {
		w, h, ch int
		sigma    float64
	}{
		{1, 1, 4, 8}, {17, 3, 1, 5}, {115, 64, 4, 12},
		{1033, 200, 4, 72},
	} {
		w, h, ch := tc.w, tc.h, tc.ch
		stride := w*ch + 19
		_, size, off := blurBoxes(tc.sigma)
		pad := blurReach(tc.sigma)
		for _, mirror := range []bool{false, true} {
			want := make([]byte, h*stride)
			for i := range want {
				want[i] = byte(i*17 + i/7)
			}
			for i := 1; i < min(h, 12); i++ {
				copy(want[i*stride:], want[:w*ch])
			}
			got := bytes.Clone(want)
			blurPlane(got, stride, w, h, ch, tc.sigma, mirror)
			pass := func(count, n, step, pitch int) {
				line := make([]float32, (n+2*pad)*ch)
				tmp := make([]float32, len(line))
				for i := range count {
					clear(line)
					for j := -pad; j < n+pad; j++ {
						if !mirror && (j < 0 || j >= n) {
							continue
						}
						at := i*pitch + mirrorIndex(j, n)*step
						for k := range ch {
							line[(j+pad)*ch+k] = float32(want[at+k])
						}
					}
					out := boxPasses(line, tmp, ch, size, off)
					for j := range n {
						for k := range ch {
							want[i*pitch+j*step+k] = round8(out[(j+pad)*ch+k])
						}
					}
				}
			}
			pass(h, w, ch, stride)
			pass(w, h, stride, ch)
			if !bytes.Equal(got, want) {
				t.Errorf("different pixels for %+v, mirror %v", tc, mirror)
			}
		}
	}
}

// BenchmarkBlurHeader models a shallow, fixed backdrop at scale 2.
func BenchmarkBlurHeader(b *testing.B) {
	img := image.NewRGBA(image.Rect(0, 0, 2568, 112))
	for i := range img.Pix {
		img.Pix[i] = byte(i*17 + i/7)
	}
	for b.Loop() {
		blurRGBA(img, 96, true)
	}
}

// BenchmarkBlurViewport blurs a viewport at scale 2 (1440×900 CSS px),
// as a full-page backdrop-filter: blur(40px) does.
func BenchmarkBlurViewport(b *testing.B) {
	img := image.NewRGBA(image.Rect(0, 0, 2880, 1800))
	for i := range img.Pix {
		img.Pix[i] = uint8(i * 7)
	}
	b.ResetTimer()
	for range b.N {
		blurRGBA(img, 80, true)
	}
}

// BenchmarkBlurCard blurs a card's layer (180×120 CSS px, blur(6px), scale 2).
func BenchmarkBlurCard(b *testing.B) {
	img := image.NewRGBA(image.Rect(0, 0, 460, 340))
	for range b.N {
		blurRGBA(img, 12, false)
	}
}

// BenchmarkEffects paints a page of drop-shadowed and blurred cards under
// a backdrop-blurred header and a full-viewport backdrop-filter, at scale
// 2.
func BenchmarkEffects(b *testing.B) {
	src := `<html><head><style>body{margin:0;background-color:#f06} .c{display:inline-block;width:180px;height:120px;margin:10px;background-color:#fff;border-radius:12px;filter:drop-shadow(0 8px 16px rgba(0,0,0,.4))}
.b{filter:blur(6px)} .h{position:fixed;top:0;left:0;width:1440px;height:80px;backdrop-filter:saturate(1.8) blur(20px);background-color:rgba(255,255,255,.4);z-index:2}
.full{position:fixed;left:0;top:0;width:1440px;height:900px;backdrop-filter:blur(40px);z-index:1}</style></head><body><div class=h></div><div class=full></div>`
	for i := 0; i < 60; i++ {
		if i%3 == 0 {
			src += `<div class="c b"></div>`
		} else {
			src += `<div class=c></div>`
		}
	}
	root, s := layouttest.Parse(src + `</body></html>`)
	tree := layout.Layout(root, s, layout.Options{ViewportWidth: 1440, ViewportHeight: 900})
	b.ResetTimer()
	for range b.N {
		Paint(tree, Options{Scale: 2})
	}
}

// TestEvenOddMask checks the even-odd rasterizer against coverage
// sampled 32×32 times per pixel: a triangle crossing both sides of the
// mask, and a square with a square hole drawn in the same direction (a
// hole only by the even-odd rule).
func TestEvenOddMask(t *testing.T) {
	for _, polys := range [][][][2]float64{
		{{{-30, 5}, {70, 40}, {-10, 60}}},
		{{{2, 2}, {40, 2}, {40, 40}, {2, 40}}, {{10.5, 10.25}, {30.5, 10.25}, {30.5, 30.75}, {10.5, 30.75}}},
	} {
		var pa path
		for _, poly := range polys {
			pa.moveTo(poly[0][0], poly[0][1])
			for _, pt := range poly[1:] {
				pa.lineTo(pt[0], pt[1])
			}
			pa.close()
		}
		b := image.Rect(10, 0, 50, 64)
		m := evenOddMask(b, &pa)
		// the number of polygon edges a ray to the right crosses
		inside := func(x, y float64) bool {
			in := false
			for _, poly := range polys {
				for i := range poly {
					a, c := poly[i], poly[(i+1)%len(poly)]
					if (a[1] > y) != (c[1] > y) && x < a[0]+(y-a[1])*(c[0]-a[0])/(c[1]-a[1]) {
						in = !in
					}
				}
			}
			return in
		}
		worst := 0
		for y := b.Min.Y; y < b.Max.Y; y++ {
			for x := b.Min.X; x < b.Max.X; x++ {
				n := 0
				for sy := range 32 {
					for sx := range 32 {
						if inside(float64(x)+(float64(sx)+0.5)/32, float64(y)+(float64(sy)+0.5)/32) {
							n++
						}
					}
				}
				worst = max(worst, max(int(m.AlphaAt(x, y).A)-n*255/1024, n*255/1024-int(m.AlphaAt(x, y).A)))
			}
		}
		if worst > 2 {
			t.Errorf("%v: coverage off by %d", polys, worst)
		}
	}
}

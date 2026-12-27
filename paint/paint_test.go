package paint

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"os"
	"sync"
	"testing"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/layout"
	"github.com/adrianliechti/scout/layout/layouttest"
)

const smokePage = `<!DOCTYPE html><html><head><style>
body { font-family: Arial; margin: 10px; background-color: #f4f4f4 }
.card { background-color: #ffffff; border: 2px solid #3366cc; border-radius: 8px; padding: 12px; width: 300px }
h1 { color: #222222; font-size: 24px }
.red { background-color: #ff0000; width: 50px; height: 50px; display: inline-block }
.half { opacity: 0.5 }
.hidden { visibility: hidden }
.clip { overflow: hidden; width: 40px; height: 20px; background-color: #00ff00 }
.wide { width: 200px; height: 40px; background-color: #0000ff }
.abs { position: absolute; left: 400px; top: 10px; width: 30px; height: 30px; background-color: #00ff00; z-index: 2 }
.under { position: absolute; left: 400px; top: 10px; width: 30px; height: 30px; background-color: #ff0000; z-index: 1 }
</style></head><body>
<div class=card id=card><h1 id=h>Hello, World!</h1><p id=p>Some <b>bold</b> and <i>italic</i> text, <u>underlined</u>.</p>
<ul><li>One</li><li>Two</li></ul>
<input id=in value="typed"> <input type=checkbox checked> <button>Go</button></div>
<div class="red" id=red></div><div class="red half" id=half></div><div class="red hidden" id=hid></div>
<div class=clip id=clip><div class=wide id=wide></div></div>
<div class=under id=under></div><div class=abs id=abs></div>
</body></html>`

func render(t testing.TB, src string, opt Options) (*image.RGBA, *layout.Tree, *html.Node) {
	root, s := layouttest.Parse(src)
	tree := layout.Layout(root, s, layout.Options{ViewportWidth: 600, ViewportHeight: 400})
	return Paint(tree, opt), tree, root
}

func px(img *image.RGBA, x, y int) color.RGBA {
	return img.RGBAAt(x, y)
}

func near(c color.RGBA, r, g, b uint8) bool {
	d := func(a, b uint8) int {
		if a > b {
			return int(a - b)
		}
		return int(b - a)
	}
	return d(c.R, r) <= 8 && d(c.G, g) <= 8 && d(c.B, b) <= 8
}

func center(tree *layout.Tree, root *html.Node, id string) (int, int) {
	r := tree.BoundingRect(layouttest.Find(root, id))
	return int(r.X + r.W/2), int(r.Y + r.H/2)
}

func TestPaintSmoke(t *testing.T) {
	img, tree, root := render(t, smokePage, Options{})
	if img.Bounds().Dx() != 600 || img.Bounds().Dy() != 400 {
		t.Fatalf("size %v", img.Bounds())
	}
	if c := px(img, 2, 2); !near(c, 0xf4, 0xf4, 0xf4) {
		t.Errorf("canvas %v", c)
	}
	x, y := center(tree, root, "red")
	if c := px(img, x, y); !near(c, 255, 0, 0) {
		t.Errorf("red %v", c)
	}
	x, y = center(tree, root, "half")
	if c := px(img, x, y); !near(c, 255, 0x7a, 0x7a) {
		t.Errorf("half %v", c)
	}
	x, y = center(tree, root, "hid")
	if c := px(img, x, y); !near(c, 0xf4, 0xf4, 0xf4) {
		t.Errorf("hidden %v", c)
	}
	// overflow clip: the blue child is cut at 40px
	r := tree.BoundingRect(layouttest.Find(root, "clip"))
	if c := px(img, int(r.X)+30, int(r.Y)+10); !near(c, 0, 0, 255) {
		t.Errorf("inside clip %v", c)
	}
	if c := px(img, int(r.X)+60, int(r.Y)+10); !near(c, 0xf4, 0xf4, 0xf4) {
		t.Errorf("outside clip %v", c)
	}
	// z-index
	if c := px(img, 415, 25); !near(c, 0, 255, 0) {
		t.Errorf("z-index %v", c)
	}
	// text is drawn: dark pixels in the heading
	hr := tree.BoundingRect(layouttest.Find(root, "h"))
	dark := 0
	for y := int(hr.Y); y < int(hr.Y+hr.H); y++ {
		for x := int(hr.X); x < int(hr.X+hr.W); x++ {
			if c := px(img, x, y); c.R < 100 {
				dark++
			}
		}
	}
	if dark < 100 {
		t.Errorf("heading: %d dark pixels", dark)
	}
	// the card border
	cr := tree.BoundingRect(layouttest.Find(root, "card"))
	if c := px(img, int(cr.X+cr.W/2), int(cr.Y)); !near(c, 0x33, 0x66, 0xcc) {
		t.Errorf("border %v", c)
	}
	// rounded corner: the very corner pixel shows the canvas
	if c := px(img, int(cr.X), int(cr.Y)); !near(c, 0xf4, 0xf4, 0xf4) {
		t.Errorf("corner %v", c)
	}
	if os.Getenv("PAINT_OUT") != "" {
		var buf bytes.Buffer
		png.Encode(&buf, img)
		os.WriteFile(os.Getenv("PAINT_OUT"), buf.Bytes(), 0o644)
	}
}

func TestInlineSVGLayer(t *testing.T) {
	for _, shape := range []string{`<rect width="60" height="40"/>`, `<circle cx="20" cy="22" r="12"/>`, ""} {
		s := ParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" width="60" height="40">` + shape + `</svg>`))
		s.Props = func(n *html.Node, set func(string, string)) { set("fill", "red") }
		for _, opacity := range []float64{1, 0.4} {
			paint := func(still bool) []byte {
				p := painter{alpha: opacity, s: 1, sh: &shared{}}
				dst := image.NewRGBA(image.Rect(3, 2, 95, 60))
				fillRect(dst, dst.Rect, color.NRGBA{R: 42, G: 57, A: 192})
				p.drawImage(dst, s, frect{-2, 4, 100, 67}, still)
				return dst.Pix
			}
			if !bytes.Equal(paint(false), paint(true)) {
				t.Fatalf("inline SVG differs from cached image: %q at opacity %g", shape, opacity)
			}
		}
	}
}

// Only the overflow reaches this tile. Its negative raster origin must
// neither move the SVG nor change the scale of the viewBox.
func TestInlineSVGLayerOverflow(t *testing.T) {
	s := ParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 20 10">
		<rect x="-12" y="-4" width="10" height="12"/>
	</svg>`))
	s.W, s.H = 40, 20
	s.Props = func(n *html.Node, set func(string, string)) { set("fill", "red") }
	s.ShowOverflow(true, false)
	for _, still := range []bool{false, true} {
		p := painter{alpha: 1, s: 2, sh: &shared{}}
		dst := image.NewRGBA(image.Rect(0, 0, 64, 64))
		p.drawImage(dst, s, frect{80, 8, 160, 48}, still)
		for y := range 64 {
			for x := range 64 {
				var want color.RGBA
				if x >= 32 && y >= 8 && y < 40 {
					want = color.RGBA{R: 255, A: 255}
				}
				if got := dst.RGBAAt(x, y); got != want {
					t.Fatalf("still=%t at %d,%d: got %v, want %v", still, x, y, got, want)
				}
			}
		}
	}
}

func TestInlineSVGMeasuredScene(t *testing.T) {
	s := ParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" width="24" height="8">
		<defs><linearGradient id="g"><stop stop-color="red"/><stop offset="1" stop-color="blue"/></linearGradient></defs>
		<path d="M0 0h8v8H0Z" transform="translate(-8)" fill="url(#g)"/>
		<path d="M0 0h8v8H0Z" transform="translate(8)" fill="red"/>
		<path d="M0 0h8v8H0Z" transform="translate(16)" fill="blue"/>
	</svg>`))
	roots := 0
	s.Props = func(n *html.Node, set func(string, string)) {
		if n == s.Root {
			roots++
		}
		for _, a := range n.Attr {
			if svgPresentation[a.Key] {
				set(a.Key, a.Val)
			}
		}
	}
	s.ShowOverflow(true, true)
	want := s.Render(24, 8)
	if want.RGBAAt(-7, 3).R == 0 || want.RGBAAt(10, 3).R != 255 || want.RGBAAt(18, 3).B != 255 {
		t.Fatal("repeated path lost its own transform or fill")
	}
	var mu sync.Mutex
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			got := s.Locked(&mu).Render(24, 8)
			if got.Rect != want.Rect || !bytes.Equal(got.Pix, want.Pix) {
				t.Error("a tile painter changed the measured scene")
			}
		})
	}
	wg.Wait()
	if roots != 1 {
		t.Fatalf("looked up the same root's properties %d times", roots)
	}
	s.Locked(&mu).RenderAt(24, 8, 48, 16)
	if roots != 2 {
		t.Fatal("reused the measured scene at another CSS viewport size")
	}
}

// An animated gradient makes an image in each frame. Those must not fill a
// cache, nor drop what every frame uses.
func TestCacheOfAnimation(t *testing.T) {
	const limit = 64 * 4 * 100 * 100 // 64 images
	c := NewCache(limit)
	made := map[int]int{}
	get := func(key int) {
		c.get(cacheKey{sig: uint64(key), w: 100, h: 100}, nil, func() *image.RGBA {
			made[key]++
			return image.NewRGBA(image.Rect(0, 0, 100, 100))
		})
	}
	for frame := range 200 {
		c.NextFrame()
		for still := range 10 {
			get(still)
		}
		get(1000 + frame) // in two tiles
		get(1000 + frame)
	}
	for key, n := range made {
		if n != 1 {
			t.Errorf("image %d made %d times", key, n)
		}
	}
	if c.Len() > 10+64/4+1 {
		t.Errorf("%d entries", c.Len())
	}
	// what comes back in a later frame is known, but not what is new
	k := cacheKey{sig: 5000, w: 1, h: 1}
	if c.known(k) || c.known(k) {
		t.Error("known in its first frame")
	}
	if c.NextFrame(); !c.known(k) {
		t.Error("not known in the next frame")
	}
	for i := range 2000 {
		c.NextFrame()
		c.known(cacheKey{sig: uint64(10000 + i), w: 1, h: 1})
	}
	if len(c.asked) > 256 {
		t.Errorf("%d keys asked for are kept", len(c.asked))
	}
	// one frame may need more than that share
	c.Clear()
	clear(made)
	c.NextFrame()
	for range 2 {
		for key := range 40 {
			get(key)
		}
	}
	for key, n := range made {
		if n != 1 {
			t.Errorf("image %d made %d times in a frame", key, n)
		}
	}
	for key := range 100 {
		get(key)
	}
	if c.size > limit || c.Len() > 64 {
		t.Errorf("%d entries of %d bytes", c.Len(), c.size)
	}
}

// Painting a scrolling strip on several tiles should share its gradient
// and the scaled still image. Mutable images must still be read afresh.
func TestRepaintCache(t *testing.T) {
	g := &layout.Gradient{Angle: 180, Stops: []layout.GradientStop{
		{Pos: 1, Px: -16, IsPx: true, Color: color.NRGBA{A: 255}},
		{Pos: 1},
	}}
	src := image.NewNRGBA(image.Rect(0, 0, 120, 90))
	for y := range 90 {
		for x := range 120 {
			src.SetNRGBA(x, y, color.NRGBA{uint8(2 * x), 0, uint8(y), uint8(min(255, 4*x+y))})
		}
	}
	r := image.Rect(0, 0, 96, 64)
	paint := func(dst *image.RGBA, cache *Cache, scale float64, still bool) {
		p := painter{opt: Options{Cache: cache}, s: scale, alpha: 1, sh: &shared{}}
		b := &layout.Box{Style: layout.NewStyle()}
		o := frect{0, 0, 96, 64}
		fillRect(dst, dst.Bounds(), color.NRGBA{17, 119, 165, 222})
		p.alpha = 1 / scale
		p.drawImage(dst, src, o, still)
		p.alpha = 1
		p.imageLayers(dst, b, []layout.BackgroundLayer{{Gradient: g}}, p.bgArea(b, o, radii{}, [4]float64{}, -1), nil)
	}
	cache := NewCache(0)
	for _, scale := range []float64{1, 2} {
		want, got := image.NewRGBA(r), image.NewRGBA(r)
		paint(want, nil, scale, true)
		for x := 0; x < 96; x += 32 {
			paint(got.SubImage(image.Rect(x, 0, x+32, 64)).(*image.RGBA), cache, scale, true)
		}
		if !bytes.Equal(got.Pix, want.Pix) {
			t.Errorf("cached tiles differ at scale %g", scale)
		}
	}
	if n := cache.Len(); n != 3 {
		t.Errorf("cache has %d entries, want one image and two gradient scales", n)
	}
	clear(src.Pix)
	want, got := image.NewRGBA(r), image.NewRGBA(r)
	paint(want, nil, 1, false)
	paint(got, cache, 1, false)
	if !bytes.Equal(got.Pix, want.Pix) {
		t.Error("reused pixels of a mutable image")
	}
}

// The single-column mask must exactly match painting the whole layer,
// including clipped tiles and areas just outside the box.
func TestVerticalMask(t *testing.T) {
	_, tree, root := render(t, smokePage, Options{})
	b := tree.Box(layouttest.Find(root, "red"))
	g := &layout.Gradient{Stops: []layout.GradientStop{
		{Pos: 1, Px: -20, IsPx: true, Color: color.NRGBA{A: 255}},
		{Pos: -1, Color: color.NRGBA{A: 64}},
		{Pos: 1},
	}}
	b.Style.MaskLayers = []layout.BackgroundLayer{{Gradient: g}}
	it := &layout.DisplayItem{Box: b, Xform: layout.Identity}
	for _, scale := range []float64{1, 1.5, 2} {
		p := painter{s: scale, ox: 3.4, oy: 9.1, alpha: 1, sh: &shared{}}
		bb := p.boxRect(b, b.BorderBox())
		for _, angle := range []float64{0, 180} {
			g.Angle = angle
			for _, r := range []image.Rectangle{bb.Inset(-1), bb.Inset(9), bb.Add(image.Pt(17, 27))} {
				got := p.verticalMask(it, r)
				if got == nil {
					t.Fatal("didn't use vertical mask")
				}
				want := p.maskOf(r, b.Style.MaskLayers, func(dst *image.RGBA, layers []layout.BackgroundLayer) {
					p.maskImages(dst, b, layers, b.BorderBox(), -1)
				})
				for y := r.Min.Y; y < r.Max.Y; y++ {
					for x := r.Min.X; x < r.Max.X; x++ {
						if got.AlphaAt(x, y) != want.AlphaAt(x, y) {
							t.Fatalf("mask at (%d,%d) differs at %gx, %gdeg", x, y, scale, angle)
						}
					}
				}
			}
		}
	}
}

func TestPaintScaleAndClip(t *testing.T) {
	img, tree, root := render(t, smokePage, Options{Scale: 2})
	if img.Bounds().Dx() != 1200 || img.Bounds().Dy() != 800 {
		t.Fatalf("size %v", img.Bounds())
	}
	x, y := center(tree, root, "red")
	if c := px(img, 2*x, 2*y); !near(c, 255, 0, 0) {
		t.Errorf("red at 2x %v", c)
	}
	r := tree.BoundingRect(layouttest.Find(root, "red"))
	img, _, _ = render(t, smokePage, Options{Clip: r})
	if img.Bounds().Dx() != 50 || img.Bounds().Dy() != 50 {
		t.Fatalf("clip size %v", img.Bounds())
	}
	if c := px(img, 25, 25); !near(c, 255, 0, 0) {
		t.Errorf("clipped red %v", c)
	}
	full, tree, _ := render(t, `<div style="height:1500px;background-color:#00f"></div>`, Options{FullPage: true})
	if full.Bounds().Dy() != int(tree.Height) || tree.Height < 1500 {
		t.Errorf("full page %v (doc %v)", full.Bounds(), tree.Height)
	}
}

func TestEncode(t *testing.T) {
	img, _, _ := render(t, smokePage, Options{})
	for _, f := range []string{"png", "jpeg"} {
		b, err := EncodeBytes(img, f, 80)
		if err != nil || len(b) < 100 {
			t.Fatalf("%s: %v %d", f, err, len(b))
		}
		dec, err := Decode(b)
		if err != nil || dec.Bounds() != img.Bounds() {
			t.Fatalf("%s: decode %v %v", f, err, dec.Bounds())
		}
	}
}

func BenchmarkPaint(b *testing.B) {
	root, s := layouttest.Parse(smokePage)
	tree := layout.Layout(root, s, layout.Options{ViewportWidth: 600, ViewportHeight: 400})
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		Paint(tree, Options{})
	}
}

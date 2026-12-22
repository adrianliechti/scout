package paint

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"os"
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

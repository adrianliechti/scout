package browser

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math/rand"
	"slices"
	"testing"
	"time"
)

// rendererPage has what the renderer must repaint right when the viewport
// scrolls: a fixed header with a shadow, sticky headings, a fixed button
// at the bottom, shadows, radii, gradients, transforms, opacity, images,
// an inline SVG and text.
func rendererPage() string {
	img := image.NewRGBA(image.Rect(0, 0, 40, 30))
	for y := 0; y < 30; y++ {
		for x := 0; x < 40; x++ {
			img.Set(x, y, color.RGBA{uint8(x * 6), uint8(y * 8), 200, 255})
		}
	}
	var buf bytes.Buffer
	png.Encode(&buf, img)
	src := "data:image/png;base64," + base64.StdEncoding.EncodeToString(buf.Bytes())
	var b bytes.Buffer
	b.WriteString(`<!DOCTYPE html><html><head><style>
body { margin: 0; font: 15px/1.4 sans-serif; background: #f6f6f6 }
header { position: fixed; top: 0; left: 0; right: 0; height: 48px; background: #234; color: white; box-shadow: 0 2px 8px rgba(0,0,0,.4); z-index: 5 }
.fab { position: fixed; right: 20px; bottom: 20px; width: 56px; height: 56px; border-radius: 50%; background: #e33; box-shadow: 0 4px 12px rgba(0,0,0,.5) }
main { padding: 60px 20px }
h2 { position: sticky; top: 48px; background: #ddeeff; margin: 0; padding: 6px }
.card { background: white; border-radius: 10px; box-shadow: 0 1px 6px rgba(0,0,0,.25); margin: 14px 0; padding: 12px }
.grad { height: 40px; background: linear-gradient(90deg, #f80, #08f) }
.rot { width: 80px; height: 30px; background: #6a6; transform: rotate(12deg); margin: 20px }
.half { opacity: .5 }
img { width: 120px; height: 90px; border-radius: 6px }
</style></head><body><header>Header</header><div class=fab></div><main>`)
	for i := 0; i < 12; i++ {
		fmt.Fprintf(&b, `<section><h2>Section %d</h2>`, i)
		for j := 0; j < 3; j++ {
			fmt.Fprintf(&b, `<div class="card%s"><b>Card %d.%d</b> Lorem ipsum dolor sit amet, consectetur adipiscing elit, sed do eiusmod tempor incididunt ut labore.
<div class=grad></div><div class=rot></div><img src="%s"> <svg width=40 height=40><circle cx=20 cy=20 r=16 fill=teal /></svg>
<ul><li>one</li><li>two</li></ul></div>`, map[bool]string{true: " half"}[j == 2], i, j, src)
		}
		b.WriteString(`</section>`)
	}
	b.WriteString(`</main></body></html>`)
	return b.String()
}

func diffRGBA(a, b *image.RGBA, tol int) (n, worst int) {
	if a.Bounds() != b.Bounds() {
		return -1, 255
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

// TestRendererScroll scrolls a page and checks that every frame the
// renderer paints from the one before is the frame a full paint gives, and
// that scrolling moves the pixels rather than painting them all.
func TestRendererScroll(t *testing.T) {
	_, p := newTestPage(t)
	p.SetViewport(500, 400)
	loadHTML(t, p, rendererPage())
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	for _, scale := range []float64{1, 2} {
		eval(t, p, `scrollTo(0, 0)`)
		// the images, loaded as screenshots load them
		if _, err := p.ScreenshotImage(ctx, ScreenshotOptions{Scale: scale}); err != nil {
			t.Fatal(err)
		}
		r := p.NewRenderer(nil)
		f, err := r.Render(RenderOptions{Scale: scale})
		if err != nil {
			t.Fatal(err)
		}
		w, h := f.Image.Bounds().Dx(), f.Image.Bounds().Dy()
		if len(f.Damage) != 1 || f.Damage[0] != f.Image.Bounds() {
			t.Fatalf("scale %v: first frame damage %v", scale, f.Damage)
		}
		if f, _ = r.Render(RenderOptions{Scale: scale}); f.Changed() {
			t.Errorf("scale %v: unchanged page painted %v %v", scale, f.Shift, f.Damage)
		}
		rng := rand.New(rand.NewSource(1))
		y := 0.0
		for step := 0; step < 12; step++ {
			dy := float64(rng.Intn(300) - 100)
			if step%4 == 3 {
				dy = 37.5 // half a pixel at 1x: painted in full
			}
			y = max(0, y+dy)
			eval(t, p, fmt.Sprintf(`scrollTo(0, %v)`, y))
			f, err := r.Render(RenderOptions{Scale: scale})
			if err != nil {
				t.Fatal(err)
			}
			var sy float64
			p.Do(func(c *Context) { _, sy = c.windowScroll() })
			want, err := p.ScreenshotImage(ctx, ScreenshotOptions{Scale: scale})
			if err != nil {
				t.Fatal(err)
			}
			if n, worst := diffRGBA(want, f.Image, 3); n > 0 {
				t.Errorf("scale %v, step %d (y %v): %d channels differ from a full paint (worst %d), shift %v damage %v",
					scale, step, sy, n, worst, f.Shift, f.Damage)
			}
			painted := 0
			for _, d := range f.Damage {
				painted += d.Dx() * d.Dy()
			}
			if f.Shift != (image.Point{}) && painted > w*h*3/4 {
				t.Errorf("scale %v, step %d: a scroll by %v painted %d of %d pixels", scale, step, f.Shift, painted, w*h)
			}
		}
	}
}

// TestRendererChanges checks that frames repaint what the layout shows
// changed: styles of the element under the mouse, the DOM, the viewport
// size, and nothing when the mouse moves over elements no :hover rule
// matches.
func TestRendererChanges(t *testing.T) {
	_, p := newTestPage(t)
	p.SetViewport(400, 300)
	loadHTML(t, p, `<!DOCTYPE html><style>body{margin:0} div{height:50px} #h:hover{background:red}</style>
<div id=plain>plain</div><div id=h>hover</div><div id=x></div>`)
	r := p.NewRenderer(nil)
	render := func() RenderFrame {
		t.Helper()
		f, err := r.Render(RenderOptions{Scale: 1})
		if err != nil {
			t.Fatal(err)
		}
		return f
	}
	move := func(x, y float64) {
		p.Do(func(c *Context) { c.MouseEvent("mouseMoved", MouseInit{X: x, Y: y}) })
	}
	render()
	render() // (the first layout after loading is computed again)
	move(10, 20)
	if f := render(); f.Changed() {
		t.Errorf("hover without :hover rules repainted %v", f.Damage)
	}
	move(10, 70)
	f := render()
	if !f.Changed() {
		t.Fatal("hover over #h: no repaint")
	}
	for _, d := range f.Damage {
		if d.Max.Y > 140 { // #x starts at 150 (damage is in 32px cells)
			t.Errorf("hover over #h repainted %v, beyond it", f.Damage)
		}
	}
	if c := f.Image.RGBAAt(200, 75); c != (color.RGBA{255, 0, 0, 255}) {
		t.Errorf("hovered #h: %v", c)
	}
	eval(t, p, `document.getElementById('x').style.background = 'blue'`)
	if f = render(); f.Image.RGBAAt(200, 125) != (color.RGBA{0, 0, 255, 255}) {
		t.Errorf("after a DOM change: %v", f.Image.RGBAAt(200, 125))
	}
	p.SetViewport(300, 200)
	if f = render(); f.Image.Bounds() != image.Rect(0, 0, 300, 200) {
		t.Errorf("after a resize: %v", f.Image.Bounds())
	}
	if f = render(); f.Changed() {
		t.Errorf("unchanged page repainted %v", f.Damage)
	}
	if f = renderFull(t, r); len(f.Damage) != 1 {
		t.Errorf("full frame damage %v", f.Damage)
	}
}

func renderFull(t *testing.T, r *Renderer) RenderFrame {
	t.Helper()
	f, err := r.Render(RenderOptions{Scale: 1, Full: true})
	if err != nil {
		t.Fatal(err)
	}
	return f
}

// TestRendererImages checks that frames do not wait for images, and that
// the renderer reports when loaded images change the frame.
func TestRendererImages(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 10, 10))
	for i := range img.Pix {
		img.Pix[i] = 0xff
		if i%4 == 1 || i%4 == 2 {
			img.Pix[i] = 0
		}
	}
	var buf bytes.Buffer
	png.Encode(&buf, img)
	_, p := newTestPage(t)
	p.SetViewport(200, 100)
	loadHTML(t, p, `<!DOCTYPE html><body style="margin:0"><div style="width:100px;height:50px;background:url(data:image/png;base64,`+
		base64.StdEncoding.EncodeToString(buf.Bytes())+`)"></div>`)
	changed := make(chan struct{}, 1)
	r := p.NewRenderer(func() {
		select {
		case changed <- struct{}{}:
		default:
		}
	})
	if _, err := r.Render(RenderOptions{Scale: 1}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-changed:
	case <-time.After(10 * time.Second):
		t.Fatal("no change reported for the loaded image")
	}
	f, err := r.Render(RenderOptions{Scale: 1})
	if err != nil {
		t.Fatal(err)
	}
	if c := f.Image.RGBAAt(50, 25); c != (color.RGBA{255, 0, 0, 255}) {
		t.Errorf("background image: %v", c)
	}
}

func TestShiftImage(t *testing.T) {
	mk := func() *image.RGBA {
		img := image.NewRGBA(image.Rect(0, 0, 7, 5))
		for y := 0; y < 5; y++ {
			for x := 0; x < 7; x++ {
				img.SetRGBA(x, y, color.RGBA{uint8(x), uint8(y), 0, 255})
			}
		}
		return img
	}
	for _, d := range []image.Point{{0, -2}, {0, 3}, {2, 0}, {-3, 0}, {2, -1}, {-1, 2}} {
		img := mk()
		shiftImage(img, d.X, d.Y)
		for y := 0; y < 5; y++ {
			for x := 0; x < 7; x++ {
				sx, sy := x-d.X, y-d.Y
				if sx < 0 || sx >= 7 || sy < 0 || sy >= 5 {
					continue
				}
				if got := img.RGBAAt(x, y); got.R != uint8(sx) || got.G != uint8(sy) {
					t.Fatalf("shift %v: pixel %d,%d is %d,%d", d, x, y, got.R, got.G)
				}
			}
		}
	}
}

func TestCoalesce(t *testing.T) {
	b := image.Rect(0, 0, 640, 480)
	in := []image.Rectangle{
		image.Rect(0, 0, 640, 48), image.Rect(10, 10, 100, 40), image.Rect(600, 400, 650, 500),
		image.Rect(0, 30, 640, 60), image.Rect(300, 200, 301, 201),
	}
	out := coalesce(in, b)
	for _, r := range in {
		r = r.Intersect(b)
		covered := 0
		for _, o := range out {
			covered += r.Intersect(o).Dx() * r.Intersect(o).Dy()
		}
		if covered < r.Dx()*r.Dy() {
			t.Errorf("%v not covered by %v", r, out)
		}
	}
	for i, a := range out {
		if !a.In(b) {
			t.Errorf("%v outside %v", a, b)
		}
		for _, o := range out[i+1:] {
			if a.Overlaps(o) {
				t.Errorf("%v overlaps %v", a, o)
			}
		}
	}
	if len(out) > 4 {
		t.Errorf("%d rectangles: %v", len(out), out)
	}
}

// TestRendererLive checks that live frames show what scripts draw on a
// canvas, and report damage only when its pixels changed.
func TestRendererLive(t *testing.T) {
	_, p := newTestPage(t)
	p.SetViewport(300, 200)
	loadHTML(t, p, `<!DOCTYPE html><body style="margin:0"><canvas id=c width=100 height=50></canvas>`)
	r := p.NewRenderer(nil)
	live := func() RenderFrame {
		t.Helper()
		f, err := r.Render(RenderOptions{Scale: 1, Live: true})
		if err != nil {
			t.Fatal(err)
		}
		return f
	}
	live()
	live()
	if f := live(); f.Changed() {
		t.Errorf("an unchanged canvas repainted %v", f.Damage)
	}
	eval(t, p, `document.getElementById('c').getContext('2d').fillStyle = 'lime'; document.getElementById('c').getContext('2d').fillRect(0, 0, 100, 50)`)
	f := live()
	if !f.Changed() {
		t.Fatal("drawing on the canvas: no damage")
	}
	if c := f.Image.RGBAAt(50, 25); c != (color.RGBA{0, 255, 0, 255}) {
		t.Errorf("canvas pixel %v", c)
	}
	if f := live(); f.Changed() {
		t.Errorf("an unchanged canvas repainted %v", f.Damage)
	}
}

// The same signature can occur several times on each side of a change.
// Match in paint order, accounting for the shift only on removed items.
func TestDiffItemsDuplicates(t *testing.T) {
	items := func(ids string) []itemSig {
		var out []itemSig
		for _, id := range ids {
			x := int(id)
			out = append(out, itemSig{sig: uint64(id), area: image.Rect(x, 0, x+1, 1)})
		}
		return out
	}
	old, cur := items("xaabay"), items("zabaac")
	cur[2].drawn++ // the retained b changed its bitmap
	shift := image.Pt(0, -5)
	got := diffItems(old, cur, shift)
	want := []image.Rectangle{old[0].area.Add(shift), cur[0].area, old[2].area.Add(shift), cur[2].area, old[5].area.Add(shift), cur[4].area, cur[5].area}
	if !slices.Equal(got, want) {
		t.Errorf("damage %v, want %v", got, want)
	}
}

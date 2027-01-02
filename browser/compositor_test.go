package browser

import (
	"context"
	"fmt"
	"image"
	"image/png"
	"math"
	"math/rand"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/image/draw"

	"github.com/adrianliechti/scout/layout"
	"github.com/adrianliechti/scout/paint"
)

// testWindow is a window that composites a Compositor's frames: it keeps
// the tiles and contents of the layers, as a window's GPU does, and draws
// them at a scroll position.
type testWindow struct {
	t        *testing.T
	f        CompositorFrame // the last frame's metadata
	layers   []CompositorLayer
	tiles    map[TileRef]*image.RGBA
	contents map[int]LayerContent
}

func newTestWindow(t *testing.T) *testWindow {
	return &testWindow{t: t, tiles: map[TileRef]*image.RGBA{}, contents: map[int]LayerContent{}}
}

// apply applies a frame, and returns the tiles it painted that the window
// had before and the tiles it painted anew.
func (w *testWindow) apply(f CompositorFrame) (repainted, added int) {
	w.t.Helper()
	if f.Reset {
		w.layers = nil
		clear(w.tiles)
		clear(w.contents)
	}
	if f.LayersChanged {
		w.layers = f.Layers
		ids := map[int]bool{}
		for _, l := range f.Layers {
			ids[l.ID] = true
		}
		for k := range w.tiles {
			if !ids[k.Layer] {
				delete(w.tiles, k)
			}
		}
		for k := range w.contents {
			if !ids[k] {
				delete(w.contents, k)
			}
		}
	}
	for _, d := range f.Drops {
		if w.tiles[d] == nil {
			w.t.Errorf("dropped tile %v the window doesn't have", d)
		}
		delete(w.tiles, d)
	}
	for _, u := range f.Tiles {
		tile := w.tiles[u.TileRef]
		if tile == nil || tile.Bounds().Size() != u.Size {
			if u.Image.Bounds() != (image.Rectangle{Max: u.Size}) {
				w.t.Errorf("tile %v: part %v of a tile the window doesn't have", u.TileRef, u.Image.Bounds())
			}
			tile = image.NewRGBA(image.Rectangle{Max: u.Size})
			w.tiles[u.TileRef] = tile
			added++
		} else {
			repainted++
		}
		draw.Draw(tile, u.Image.Bounds(), u.Image, u.Image.Bounds().Min, draw.Src)
	}
	for _, c := range f.Contents {
		if c.Damage != nil {
			retained := w.contents[c.Layer]
			if retained.Image == nil || retained.Image.Rect.Size() != c.ContentSize() {
				w.t.Fatalf("patch for missing or resized layer %d", c.Layer)
			}
			if patch := c.Patch(); patch != nil {
				draw.Draw(retained.Image, patch.Rect, patch, patch.Rect.Min, draw.Src)
			}
			if c.Size != (image.Point{}) {
				if !c.Damage.In(c.Image.Rect) || !c.Image.Rect.In(retained.Image.Rect) {
					w.t.Fatalf("patch %v outside of the part %v of layer %d", c.Damage, c.Image.Rect, c.Layer)
				}
			} else if !slices.Equal(retained.Image.Pix, c.Image.Pix) {
				w.t.Fatalf("patch %v left stale pixels on layer %d", c.Damage, c.Layer)
			}
			c.Image = retained.Image
		} else if c.Image != nil {
			c.Image = &image.RGBA{Pix: slices.Clone(c.Image.Pix), Stride: c.Image.Stride, Rect: c.Image.Rect}
		}
		w.contents[c.Layer] = c
	}
	w.f = f
	return repainted, added
}

// compose draws what the window shows at a scroll position.
func (w *testWindow) compose(sx, sy float64) *image.RGBA {
	f := w.f
	s := f.Scale
	vw, vh := int(math.Ceil(f.ViewportWidth*s-0.001)), int(math.Ceil(f.ViewportHeight*s-0.001))
	img := image.NewRGBA(image.Rect(0, 0, vw, vh))
	draw.Draw(img, img.Bounds(), image.NewUniform(f.Background), image.Point{}, draw.Src)
	o := image.Pt(int(math.Round(sx*s)), int(math.Round(sy*s)))
	for _, l := range w.layers {
		switch l.Kind {
		case DocumentLayer:
			for k, tile := range w.tiles {
				if k.Layer == l.ID {
					at := image.Pt(k.X, k.Y).Mul(f.TileSize).Add(image.Pt(0, l.TileY)).Sub(o)
					draw.Draw(img, tile.Bounds().Add(at), tile, image.Point{}, draw.Over)
				}
			}
		case CanvasLayer:
			c := w.contents[l.ID]
			if c.Image == nil {
				continue
			}
			x, y := c.X, c.Y
			if !l.Fixed {
				x, y = x-sx, y-sy
			}
			r := image.Rect(int(math.Round(x*s)), int(math.Round(y*s)), int(math.Round((x+c.W)*s)), int(math.Round((y+c.H)*s)))
			draw.ApproxBiLinear.Scale(img, r, c.Image, c.Image.Rect, draw.Over, nil)
		case FixedLayer, StickyLayer:
			c, ok := w.contents[l.ID]
			if !ok || c.Image == nil {
				continue
			}
			x, y := c.X, c.Y
			if l.Kind == StickyLayer {
				dx, dy := l.Sticky.Offset(sx, sy)
				x, y = x+dx-sx, y+dy-sy
			}
			at := image.Pt(paint.SnapPixel(x*s), paint.SnapPixel(y*s))
			draw.Draw(img, c.Image.Bounds().Add(at), c.Image, image.Point{}, draw.Over)
		}
	}
	return img
}

// check compares what the window shows with a screenshot of the viewport.
func (w *testWindow) check(p *Page, what string) {
	w.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	want, err := p.ScreenshotImage(ctx, ScreenshotOptions{Scale: w.f.Scale})
	if err != nil {
		w.t.Fatal(err)
	}
	got := w.compose(w.f.ScrollX, w.f.ScrollY)
	// tiles painted apart differ in the antialiasing along their edges,
	// and a sticky box that is not stuck is drawn at whole device pixels
	if n, worst := diffRGBA(want, got, 8); n > len(got.Pix)/400 {
		w.t.Errorf("%s: %d channels differ from a screenshot (worst %d)", what, n, worst)
		if dir := os.Getenv("SCOUT_COMPOSITOR_DEBUG"); dir != "" {
			name := strings.NewReplacer(" ", "_", ",", "", ":", "", "(", "", ")", "").Replace(what)
			for k, im := range map[string]*image.RGBA{"want": want, "got": got} {
				fh, _ := os.Create(filepath.Join(dir, name+"-"+k+".png"))
				png.Encode(fh, im)
				fh.Close()
			}
		}
	}
}

// An inline SVG can paint in a different tile than the one containing
// its viewport. Changes to its ink and to its clip must invalidate both.
func TestCompositorInlineSVGOverflow(t *testing.T) {
	_, p := newTestPage(t)
	p.SetViewport(512, 200)
	loadHTML(t, p, `<!doctype html><body style="margin:0">
		<svg id="drawing" style="position:absolute;left:300px;top:60px;overflow:visible"
			width="60" height="60" viewBox="0 0 30 30">
			<rect id="shape" x="-60" width="80" height="30" fill="red"/>
		</svg>`)
	cp := p.NewCompositor(nil)
	w := newTestWindow(t)
	for _, src := range []string{
		"",
		"shape.setAttribute('fill','green')",
		"drawing.style.overflow = 'hidden'",
		"drawing.style.overflow = 'visible'",
		"drawing.style.transform = 'scale(1.25)'",
		"shape.setAttribute('x','-80')",
	} {
		eval(t, p, src+"; 0")
		f, err := cp.Frame(CompositeOptions{Scale: 1, TileSize: 256, Live: true})
		if err != nil {
			t.Fatal(err)
		}
		w.apply(f)
		w.check(p, "inline SVG: "+src)
	}
}

// The canvas fills the tiles: they repaint when its color or background
// changes, though no box does.
func TestCompositorPageBackground(t *testing.T) {
	_, p := newTestPage(t)
	loadHTML(t, p, `<!doctype html><body><p style="color:blue">text`)
	cp := p.NewCompositor(nil)
	w := newTestWindow(t)
	for _, src := range []string{
		``,
		`document.documentElement.style.colorScheme = 'dark'`,
		`document.documentElement.style.colorScheme = ''`,
		`document.body.style.background = 'gold'`,
		`document.documentElement.style.background = 'teal'`,
		`document.documentElement.style.background = ''`,
		`document.body.style.background = 'linear-gradient(red, blue)'`,
		`document.body.style.height = '90px'`,
		`document.body.style.cssText = ''`,
	} {
		eval(t, p, src+"; 0")
		f, err := cp.Frame(CompositeOptions{Live: true})
		if err != nil {
			t.Fatal(err)
		}
		w.apply(f)
		w.check(p, "canvas: "+src)
	}
	// what changes in a box repaints only that
	eval(t, p, `document.querySelector('p').style.color = 'red'; 0`)
	f, err := cp.Frame(CompositeOptions{Live: true})
	if err != nil {
		t.Fatal(err)
	}
	if n, _ := w.apply(f); n == 0 || n > 4 {
		t.Errorf("%d tiles repainted for a paragraph", n)
	}
}

// Growing a document below the viewport doesn't change its solid canvas.
// The body's background can move between the canvas and a layer above a
// fixed box without a change in the body's style.
func TestCompositorGrowingDocument(t *testing.T) {
	_, p := newTestPage(t)
	p.SetViewport(320, 240)
	loadHTML(t, p, `<!doctype html>
		<style>
			body { background: gold; height: 4000px; margin: 20px; outline: 2px solid transparent }
			div { position: fixed; inset: 0; background: teal; z-index: -1 }
		</style><div></div><p>top`)
	cp := p.NewCompositor(nil)
	w := newTestWindow(t)
	frame := func(src string) int {
		t.Helper()
		eval(t, p, src+"; 0")
		f, err := cp.Frame(CompositeOptions{Live: true, TileSize: 128, Budget: time.Second})
		if err != nil {
			t.Fatal(err)
		}
		w.apply(f)
		w.check(p, src)
		return len(f.Tiles)
	}
	frame("")
	if n := frame("document.body.style.height = '4098px'"); n != 0 {
		t.Errorf("painted %d tiles for a change below the viewport", n)
	}
	frame("document.documentElement.style.background = 'gold'")
	frame("document.documentElement.style.background = ''")
	frame("document.body.style.border = '8px solid red'")
	frame("document.body.style.borderColor = 'blue'")
	frame("document.body.style.outline = '4px solid green'")
	frame("document.body.style.background = 'linear-gradient(red, blue)'")
	frame("document.body.style.height = '500px'")
}

func TestCompositorHiddenFixedItems(t *testing.T) {
	_, p := newTestPage(t)
	p.SetViewport(400, 360)
	loadHTML(t, p, `<!doctype html><style>
		body { height: 1500px; background: linear-gradient(white, black) }
		div { position: fixed; inset: 0; background: blue }
		#head { height: 25px; background: red }
		#drawer { visibility: hidden; backdrop-filter: invert(1) }
		#drawer b { display: block; height: 15px; width: 40px; background: green; visibility: visible }
		#fade { opacity: 0; backdrop-filter: blur(3px) }
		#bar { top: auto; height: 0 }
		#off { top: 400px; height: 25px }
	</style>
	<div id=head></div><div id=drawer><b></b></div><div id=fade></div><div id=bar></div><div id=off></div>`)
	cp, w := p.NewCompositor(nil), newTestWindow(t)
	frame := func(label string, small bool) CompositorFrame {
		t.Helper()
		f, err := cp.Frame(CompositeOptions{Budget: time.Second})
		if err != nil {
			t.Fatal(err)
		}
		w.apply(f)
		w.check(p, label)
		height := 0
		for _, layer := range w.layers {
			if layer.Kind == FixedLayer {
				if im := w.contents[layer.ID].Image; im != nil {
					height = max(height, im.Bounds().Dy())
				}
			}
		}
		if height == 0 || (height < 40) != small {
			t.Errorf("%s: got fixed image height %d", label, height)
		}
		return f
	}
	frame("hidden", true)
	scrollPage(t, p, 0, 80)
	if f := frame("scrolled", true); len(f.Contents) != 0 {
		t.Error("hidden filters made the fixed layer repaint on scroll")
	}
	eval(t, p, "drawer.style.visibility='visible'")
	frame("drawer", false)
	eval(t, p, "drawer.style.visibility=''; bar.style.height='6px'")
	frame("bar", false)
	eval(t, p, "bar.style.height=''; fade.style.opacity='0.5'")
	frame("translucent", false)
	eval(t, p, "fade.style.opacity=''")
	frame("hidden again", true)
}

// Only the bottom of this header sees the page. Over a uniform
// background even that strip can stay on the window's surface.
func TestCompositorBackdropDamage(t *testing.T) {
	_, p := newTestPage(t)
	p.SetViewport(360, 240)
	loadHTML(t, p, `<!doctype html><style>
		body { margin: 0; height: 2000px; background: white }
		main { position: absolute; top: 300px; width: 100%; height: 300px; background: blue }
		header { position: fixed; top: 0; width: 100%; height: 80px; opacity: .95 }
		nav { height: 56px; background: teal }
		aside { height: 24px; backdrop-filter: blur(2px) }
	</style><main></main><header id=bar><nav></nav><aside></aside></header>`)
	cp, w := p.NewCompositor(nil), newTestWindow(t)
	frame := func(y float64, want string) {
		t.Helper()
		scrollPage(t, p, 0, y)
		f, err := cp.Frame(CompositeOptions{Budget: time.Second})
		if err != nil {
			t.Fatal(err)
		}
		defer cp.ReleaseFrame(f)
		got := "none"
		for _, c := range f.Contents {
			got = "full"
			if c.Damage != nil && c.Damage.Empty() {
				got = "move"
			} else if c.Damage != nil {
				got = "strip"
				if c.Damage.Min.Y < 48 || c.Damage.Dy() > 32 {
					t.Errorf("unchanged upper header repainted at %g: %v", y, c.Damage)
				}
			}
		}
		if len(f.Contents) > 1 || got != want {
			t.Errorf("at %g got %d updates (%s), want %s", y, len(f.Contents), got, want)
		}
		w.apply(f)
		w.check(p, fmt.Sprintf("header at %g", y))
	}
	frame(0, "full")
	frame(100, "none")
	frame(230, "strip")
	frame(260, "strip")
	frame(300, "none")
	eval(t, p, "bar.style.top = '10px'")
	frame(300, "full") // no longer clipped at the top
	eval(t, p, "bar.style.top = '20px'")
	frame(300, "move")
	frame(0, "strip")
}

// A dialog can lock scrolling with a fixed box around the whole page. An
// animation in there, or behind the blur of the dialog, repaints the area
// it affects, not the window. Each step must match a frame painted whole.
func TestCompositorFixedDamage(t *testing.T) {
	const page = `<!doctype html><style>
		html, body { margin: 0; height: 100%%; background: white }
		#page { position: fixed; inset: 0; overflow: hidden; background: linear-gradient(gold, teal) }
		#spin { position: absolute; left: 40px; top: 300px; width: 40px; height: 20px; background: red }
		#move { position: absolute; left: 300px; top: 60px; width: 30px; height: 30px; background: blue }
		#text { position: absolute; left: 200px; top: 420px; font: 16px sans-serif }
		canvas { position: absolute; left: 340px; top: 320px }
		#veil { position: fixed; inset: 0; background: #0002; backdrop-filter: blur(4px) }
		#glass { position: fixed; left: 20px; top: 280px; width: 90px; height: 60px; backdrop-filter: invert(1) }
	</style><div id=page><div id=spin></div><div id=move></div><p id=text>Text</p><canvas id=c width=40 height=30></canvas></div>%s
	<script>const g = c.getContext('2d')</script>`
	for _, tc := range []struct{ name, over string }{
		{"plain", ""},
		{"blurred", `<div id=veil></div>`},
		{"glass", `<div id=glass></div>`},
		{"stacked", `<div id=glass></div><div style="position:absolute;top:0;height:10px;width:10px;background:lime"></div><div id=veil></div>`},
	} {
		for _, scale := range []float64{1, 1.5, 2} {
			t.Run(fmt.Sprintf("%s at %g", tc.name, scale), func(t *testing.T) {
				_, p := newTestPage(t)
				p.SetViewport(480, 520)
				loadHTML(t, p, fmt.Sprintf(page, tc.over))
				cp, w := p.NewCompositor(nil), newTestWindow(t)
				window := int(480 * scale * 520 * scale)
				frame := func(label string) (painted int) {
					t.Helper()
					o := CompositeOptions{Scale: scale, Budget: time.Second, Live: true}
					f, err := cp.Frame(o)
					if err != nil {
						t.Fatal(err)
					}
					defer cp.ReleaseFrame(f)
					for _, c := range f.Contents {
						painted += c.Image.Rect.Dx() * c.Image.Rect.Dy()
					}
					w.apply(f)
					w.check(p, label)
					// a screenshot's tolerance is larger than these changes
					whole, err := p.NewCompositor(nil).Frame(o)
					if err != nil {
						t.Fatal(err)
					}
					fresh := newTestWindow(t)
					fresh.apply(whole)
					if n, worst := diffRGBA(fresh.compose(0, 0), w.compose(0, 0), 3); n > 0 {
						t.Errorf("%s: %d channels differ from a whole frame (worst %d)", label, n, worst)
					}
					return painted
				}
				if n := frame("first"); n < window {
					t.Fatalf("first frame painted %d pixels of %d", n, window)
				}
				if n := frame("unchanged"); n != 0 {
					t.Errorf("unchanged page painted %d pixels", n)
				}
				for i, change := range []string{
					"spin.style.background = 'lime'",
					"spin.style.transform = 'rotate(30deg)'",
					"move.style.left = '310px'",
					"move.style.top = '90px'; spin.style.opacity = '.5'",
					"text.textContent = 'Changed'",
					"g.fillStyle = 'red'; g.fillRect(5, 5, 20, 10)",
					"g.fillStyle = 'blue'; g.fillRect(15, 10, 20, 10)",
					"move.style.display = 'none'",
					"move.style.display = 'block'; move.style.filter = 'blur(2px)'",
				} {
					eval(t, p, change)
					// (a filter paints more around each change, one above it again)
					if n := frame(change); n == 0 || n > window/2 {
						t.Errorf("step %d (%s) painted %d pixels of %d", i, change, n, window)
					}
				}
				eval(t, p, "document.getElementById('page').style.background = 'silver'")
				if n := frame("background"); n < window {
					t.Errorf("a new background painted %d pixels of %d", n, window)
				}
				eval(t, p, "document.getElementById('page').style.top = '30px'")
				frame("moved")
				eval(t, p, "spin.style.background = 'black'")
				frame("changed after it moved")
			})
		}
	}
}

// A blurred box next to an animation is painted again with it, from the
// filtered pixels of the frames before. What clips or masks the box must
// not change those.
func TestCompositorRepeatedFilters(t *testing.T) {
	for _, look := range []string{
		"", "opacity: .6", "clip-path: circle(40%)", "mask-image: linear-gradient(black, transparent)",
		"mix-blend-mode: multiply", "border-radius: 20px; overflow: hidden", "filter: drop-shadow(4px 6px 5px blue) blur(2px)",
	} {
		_, p := newTestPage(t)
		p.SetViewport(320, 240)
		loadHTML(t, p, `<!doctype html><style>
			body { margin: 0; background: linear-gradient(white, gold) }
			#glow { position: absolute; left: 60px; top: 60px; width: 120px; height: 80px; background: linear-gradient(red, lime); filter: blur(6px) }
			#spin { position: absolute; left: 100px; top: 90px; width: 40px; height: 40px; background: blue }
		</style><div id=glow style="`+look+`"></div><div id=spin></div>`)
		cp, w := p.NewCompositor(nil), newTestWindow(t)
		o := CompositeOptions{Scale: 2, Budget: time.Second}
		for i, change := range []string{
			"", "spin.style.background = 'red'", "spin.style.background = 'lime'", "spin.style.background = 'teal'", "spin.style.background = 'navy'",
			"glow.style.background = 'black'", "spin.style.background = 'red'", "spin.style.background = 'lime'", "spin.style.background = 'teal'",
			"glow.style.left = '64px'", "spin.style.background = 'navy'", "spin.style.background = 'gold'",
		} {
			if change != "" {
				eval(t, p, change)
			}
			f, err := cp.Frame(o)
			if err != nil {
				t.Fatal(err)
			}
			if len(f.Tiles) == 0 {
				t.Errorf("%q step %d: nothing painted", look, i)
			}
			w.apply(f)
			cp.ReleaseFrame(f)
			whole, err := p.NewCompositor(nil).Frame(o)
			if err != nil {
				t.Fatal(err)
			}
			fresh := newTestWindow(t)
			fresh.apply(whole)
			if n, worst := diffRGBA(fresh.compose(0, 0), w.compose(0, 0), 3); n > 0 {
				t.Errorf("%q step %d: %d channels differ from a whole frame (worst %d)", look, i, n, worst)
			}
		}
	}
}

// Before a sticky box sticks, its backdrop moves with it. Once it
// sticks, the content behind the filter changes on every scroll.
func TestCompositorStickyBackdrop(t *testing.T) {
	_, p := newTestPage(t)
	p.SetViewport(360, 240)
	loadHTML(t, p, `<!doctype html><style>
		body { margin: 0; height: 2000px; background: linear-gradient(red, blue) }
		header { position: sticky; top: 0; height: 60px; backdrop-filter: invert(1) }
	</style><div style="height:300px"></div><header>Glass</header>`)
	cp, w := p.NewCompositor(nil), newTestWindow(t)
	for _, step := range []struct {
		y     float64
		paint bool
	}{{0, true}, {20, false}, {180, false}, {300, false}, {320, true}, {440, true}, {100, true}, {120, false}} {
		scrollPage(t, p, 0, step.y)
		f, err := cp.Frame(CompositeOptions{Budget: time.Second})
		if err != nil {
			t.Fatal(err)
		}
		if (len(f.Contents) != 0) != step.paint {
			t.Errorf("at y=%g: painted %d layers, want repaint=%t", step.y, len(f.Contents), step.paint)
		}
		w.apply(f)
		w.check(p, fmt.Sprintf("sticky backdrop at %g", step.y))
	}
}

// A menu slides under the top row of a header. The page itself fades
// between themes behind an opaque wrapper. Only what shows should repaint.
func TestCompositorCoveredItems(t *testing.T) {
	_, p := newTestPage(t)
	p.SetViewport(360, 240)
	loadHTML(t, p, `<!doctype html><style>
		html { background: navy }
		body { margin: 0; background: blue }
		main { height: 1200px; background: white }
		header { position: sticky; top: 0; height: 80px }
		#menu { position: absolute; top: 10px; width: 100%; height: 40px; background: gold }
		#bar { position: relative; height: 80px; background: teal }
	</style><main><header><div id=menu></div><div id=bar></div></header></main>`)
	cp, w := p.NewCompositor(nil), newTestWindow(t)
	scale := 2.0
	frame := func(label string) CompositorFrame {
		t.Helper()
		f, err := cp.Frame(CompositeOptions{Scale: scale, Budget: time.Second})
		if err != nil {
			t.Fatal(err)
		}
		w.apply(f)
		w.check(p, label)
		return f
	}
	scrollPage(t, p, 0, 120)
	frame("initial")
	eval(t, p, "menu.style.top = '20px'; document.body.style.background = 'lime'; document.documentElement.style.background = 'red'")
	if f := frame("covered"); len(f.Tiles)+len(f.Contents) != 0 {
		t.Errorf("painted %d tiles and %d layers behind opaque boxes", len(f.Tiles), len(f.Contents))
	}
	eval(t, p, "menu.style.top = '60px'; document.querySelector('main').style.background = 'transparent'")
	frame("uncovered")
	eval(t, p, "menu.style.top = '0'")
	for _, style := range []string{"opacity:.8", "background:#0888", "border-radius:24px", "clip-path:inset(0 10px)", "transform:translateX(10px)"} {
		eval(t, p, "bar.style.cssText = '"+style+"'; menu.style.background = 'red'")
		frame(style)
		eval(t, p, "menu.style.background = 'green'")
		frame("behind " + style)
	}
	// The top edge of the bar rounds down in the document but up
	// within the fixed layer, exposing the first row of pixels.
	scale = 0.85
	eval(t, p, `document.querySelector('header').style.cssText = 'position:fixed; top:.3125px; width:100%'
		bar.style.cssText = 'top:.375px'`)
	scrollPage(t, p, 0, 190)
	frame("fractional edge")
	eval(t, p, "menu.style.background = 'red'")
	if f := frame("exposed edge"); len(f.Contents) == 0 {
		t.Error("did not repaint the exposed edge of the menu")
	}
}

// A narrow update invalidates just the strips it touches. Restoring
// their old pixels has to reach the window, even if their hashes match
// the last full repaint.
func TestCompositorTileDamage(t *testing.T) {
	cp := &Compositor{tiles: new(tileBuffers)}
	l := &compLayer{tiles: map[image.Point]*compTile{}}
	all := image.Rect(0, 0, 32, 27)
	update := func(r image.Rectangle, value byte, want image.Rectangle) {
		t.Helper()
		im := cp.tiles.take(r)
		for i := range im.Pix {
			im.Pix[i] = value
		}
		var f CompositorFrame
		cp.commit(&compJob{l: l, t: l.tiles[image.Point{}], rect: r, img: im}, &f)
		defer cp.ReleaseFrame(f)
		if want.Empty() && len(f.Tiles) == 0 {
			return
		}
		if len(f.Tiles) != 1 || f.Tiles[0].Image.Rect != want || f.Tiles[0].Size != all.Size() {
			t.Fatalf("painted %v, want patch %v, got %v", r, want, f.Tiles)
		}
		for _, b := range f.Tiles[0].Image.Pix {
			if b != value {
				t.Fatal("wrong pixels in tile patch")
			}
		}
	}
	update(all, 0, all)
	update(all, 1, all)
	update(all, 1, image.Rectangle{})
	for _, r := range []image.Rectangle{image.Rect(3, 9, 5, 10), image.Rect(0, 9, 32, 12)} {
		update(r, 2, r)
		update(all, 1, image.Rect(0, 8, 32, 16))
		update(all, 1, image.Rectangle{})
	}
	last := image.Rect(0, 24, 32, 27)
	update(last, 2, last)
	update(last, 2, image.Rectangle{})
}

func TestCompositorReleaseFrame(t *testing.T) {
	_, p := newTestPage(t)
	p.SetViewport(1024, 512)
	loadHTML(t, p, `<!doctype html><style>
		html { background: red }
		body { margin: 0 }
		div { position: fixed; z-index: -1; inset: 0; background: gold }
		p { margin: 0; width: 10px; height: 10px; background: blue }
	</style><div></div><p></p>`)
	cp := p.NewCompositor(nil)
	w := newTestWindow(t)
	frame := func() CompositorFrame {
		t.Helper()
		f, err := cp.Frame(CompositeOptions{Full: true, Budget: time.Second})
		if err != nil {
			t.Fatal(err)
		}
		w.apply(f)
		w.check(p, "whole tiles, including a transparent layer")
		return f
	}
	retained := frame()
	first := frame()
	given := map[*image.RGBA]bool{}
	for _, u := range first.Tiles {
		given[u.Image] = true
	}
	cp.ReleaseFrame(first)
	eval(t, p, "document.documentElement.style.background = 'green'")
	second := frame()
	if len(second.Tiles) < 3 {
		t.Fatalf("want two opaque tiles and a transparent one, got %d", len(second.Tiles))
	}
	for _, u := range second.Tiles {
		if !given[u.Image] {
			t.Error("didn't reuse a released tile")
		}
		delete(given, u.Image)
	}
	w.apply(retained)
	eval(t, p, "document.documentElement.style.background = 'red'")
	w.check(p, "unreleased tiles")
}

func TestCompositorReusePixels(t *testing.T) {
	cp := &Compositor{tiles: new(tileBuffers)}
	part := image.NewRGBA(image.Rect(25, 50, 225, 150))
	fixed := image.NewRGBA(image.Rect(0, 0, 1200, 300))
	canvas := image.NewRGBA(fixed.Rect)
	cp.ReleaseFrame(CompositorFrame{
		Tiles:    []TileUpdate{{Image: part}},
		Contents: []LayerContent{{Image: fixed}, {Image: canvas, W: 600, H: 150}},
	})
	// A partial repaint can use the same bytes at another origin,
	// with a different number of pixels per row.
	r := image.Rect(4, 80, 104, 280)
	if got := cp.tiles.take(r); got != part || got.Bounds() != r || got.Stride != 400 || got.PixOffset(4, 80) != 0 {
		t.Error("bad partial update")
	}
	if got := cp.tiles.take(fixed.Rect); got != fixed {
		t.Error("did not reuse a released layer")
	}
	if got := cp.tiles.take(canvas.Rect); got == canvas || got == fixed {
		t.Error("reused a canvas surface or a layer still being painted")
	}
	for i := range part.Pix {
		part.Pix[i] = 255
	}
	cp.ReleaseFrame(CompositorFrame{Tiles: []TileUpdate{{Image: part}}})
	smaller := cp.tiles.take(image.Rect(0, 0, 100, 100))
	if smaller != part || len(smaller.Pix) != 40000 {
		t.Fatal("did not use a larger buffer for the smaller update")
	}
	for _, b := range smaller.Pix[len(smaller.Pix):cap(smaller.Pix)] {
		if b != 0 {
			t.Fatal("pixels of the prior frame past the end of the image")
		}
	}
	cp.ReleaseFrame(CompositorFrame{Tiles: []TileUpdate{{Image: smaller}}})
	if cp.tiles.take(r) != part {
		t.Error("lost the capacity of the buffer after a smaller update")
	}
}

func TestTileBufferLimit(t *testing.T) {
	b := new(tileBuffers)
	for range maxTileBuffers + 1 {
		b.put(image.NewRGBA(image.Rect(0, 0, 8, 8)))
	}
	if len(b.free) > maxTileBuffers {
		t.Fatal("too many small buffers")
	}
	for range 7 {
		b.put(image.NewRGBA(image.Rect(0, 0, 1024, 1024)))
	}
	size := 0
	for _, im := range b.free {
		size += len(im.Pix)
	}
	if size != b.bytes || size > tileBufferLimit {
		t.Fatalf("kept %d bytes, accounted for %d", size, b.bytes)
	}
}

func scrollPage(t *testing.T, p *Page, x, y float64) {
	t.Helper()
	if err := p.Do(func(c *Context) { c.ScrollViewportTo(x, y) }); err != nil {
		t.Fatal(err)
	}
}

// A scroll-driven edge mask has to update in the window's tiles, and
// wheel events and clicks still reach the rows painted through it.
func TestCompositorScrollMask(t *testing.T) {
	_, p := newTestPage(t)
	p.SetViewport(300, 180)
	p.SetDeviceScaleFactor(2)
	loadHTML(t, p, `<!doctype html><style>
@property --edge { syntax: "<length>"; inherits: false; initial-value: 0px }
@keyframes fade { from { --edge: 16px } to { --edge: 0 } }
body { margin: 0; background: white }
nav { height: 96px; width: 140px; overflow: auto; animation: fade linear both;
      animation-timeline: scroll(self y); animation-range: calc(100% - 16px) 100%;
      mask-image: linear-gradient(black calc(100% - var(--edge)), transparent) }
a { display: block; height: 32px; background: black }
</style><nav><a></a><a></a><a></a><a></a><a id=last href="#last"></a></nav>
<script>last.onclick = e => { e.preventDefault(); window.picked = e.currentTarget.id }</script>`)
	cp, w := p.NewCompositor(nil), newTestWindow(t)
	frame := func(top float64, fade bool) {
		t.Helper()
		f, err := cp.Frame(CompositeOptions{Scale: 2, TileSize: 128, Live: true})
		if err != nil {
			t.Fatal(err)
		}
		w.apply(f)
		if !f.ScrollersChanged || len(f.Scrollers) != 1 || f.Scrollers[0].ScrollY != top || f.Scrollers[0].MaxY != 64 || f.ScrollY != 0 {
			t.Errorf("scroll at %g: viewport %g, scrollers %+v", top, f.ScrollY, f.Scrollers)
		}
		img := w.compose(0, 0)
		if mid, edge := img.RGBAAt(150, 120).R, img.RGBAAt(150, 184).R; mid != 0 || fade && edge < 160 || !fade && edge != 0 {
			t.Errorf("scroll at %g: center %d, edge %d, want fade %v", top, mid, edge, fade)
		}
	}
	wheel := func(dy float64) {
		p.Do(func(c *Context) {
			c.MouseEvent("mouseWheel", MouseInit{X: 75, Y: 80, DeltaY: dy})
		})
	}
	frame(0, true)
	wheel(100)
	frame(64, false)
	p.Do(func(c *Context) {
		m := MouseInit{X: 75, Y: 80, Buttons: 1, ClickCount: 1}
		c.MouseEvent("mousePressed", m)
		m.Buttons = 0
		c.MouseEvent("mouseReleased", m)
	})
	if got := eval(t, p, "window.picked"); got != "last" {
		t.Errorf("click on scrolled row picked %q", got)
	}
	wheel(-64)
	frame(0, true)
}

// TestCompositorScroll scrolls a page with fixed and sticky boxes: every
// frame composites to what a screenshot shows, and scrolling paints only
// tiles the window doesn't have.
func TestCompositorScroll(t *testing.T) {
	_, p := newTestPage(t)
	p.SetViewport(500, 400)
	loadHTML(t, p, rendererPage())
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	if _, err := p.ScreenshotImage(ctx, ScreenshotOptions{}); err != nil { // (loads the images)
		t.Fatal(err)
	}
	for _, scale := range []float64{1, 2} {
		scrollPage(t, p, 0, 0)
		cp := p.NewCompositor(nil)
		w := newTestWindow(t)
		o := CompositeOptions{Scale: scale, TileSize: 128}
		f, err := cp.Frame(o)
		if err != nil {
			t.Fatal(err)
		}
		if !f.Reset || !f.LayersChanged {
			t.Fatalf("scale %v: first frame: reset %v, layers %v", scale, f.Reset, f.LayersChanged)
		}
		kinds := map[LayerKind]int{}
		for _, l := range f.Layers {
			kinds[l.Kind]++
		}
		// the canvas and content, the h2s, the header and the button
		if kinds[DocumentLayer] < 1 || kinds[StickyLayer] != 12 || kinds[FixedLayer] < 1 {
			t.Errorf("scale %v: layers %v", scale, kinds)
		}
		w.apply(f)
		w.check(p, fmt.Sprintf("scale %v: first frame", scale))
		for f.More {
			if f, err = cp.Frame(o); err != nil {
				t.Fatal(err)
			}
			w.apply(f)
		}
		if f, _ = cp.Frame(o); f.Changed() {
			t.Errorf("scale %v: unchanged page painted: %d tiles, %d contents", scale, len(f.Tiles), len(f.Contents))
		}

		rng := rand.New(rand.NewSource(1))
		y := 0.0
		for step := 0; step < 16; step++ {
			y = max(0, y+float64(rng.Intn(500)-150))
			scrollPage(t, p, 0, y)
			f, err := cp.Frame(o)
			if err != nil {
				t.Fatal(err)
			}
			repainted, _ := w.apply(f)
			if repainted > 0 || len(f.Contents) > 0 || f.LayersChanged {
				t.Errorf("scale %v, step %d: scrolling repainted %d tiles, %d contents, layers changed %v",
					scale, step, repainted, len(f.Contents), f.LayersChanged)
			}
			w.check(p, fmt.Sprintf("scale %v, step %d (y %v)", scale, step, f.ScrollY))
			// the window composites the sticky headings where they move to
			// before the page has caught up (once it has the tiles near the
			// viewport: the out of view ones a frame paints depend on how
			// fast it paints, as Budget allows)
			if step%4 == 1 {
				for g := f; g.More; {
					if g, err = cp.Frame(o); err != nil {
						t.Fatal(err)
					}
					w.apply(g)
				}
				ahead := min(f.ScrollY+90, f.Height-f.ViewportHeight)
				pre := w.compose(f.ScrollX, ahead)
				scrollPage(t, p, 0, ahead)
				f, _ := cp.Frame(o)
				w.apply(f)
				got := w.compose(f.ScrollX, f.ScrollY)
				if n, worst := diffRGBA(pre, got, 8); n > len(got.Pix)/200 {
					t.Errorf("scale %v, step %d: composited ahead of the page: %d channels differ (worst %d)", scale, step, n, worst)
				}
				y = ahead
			}
		}
	}
}

// TestCompositorFixedInSticky checks that a fixed box inside a sticky one
// stays where it is in the viewport, and that scrolling repaints neither,
// as on pages whose menu is fixed inside a sticky header, while the page
// changes elsewhere.
func TestCompositorFixedInSticky(t *testing.T) {
	_, p := newTestPage(t)
	p.SetViewport(400, 300)
	var b strings.Builder
	b.WriteString(`<!doctype html><html><head><style>
body { margin: 0; font: 14px sans-serif }
.bar { position: sticky; top: 0; height: 40px; background: #234; color: white; z-index: 2 }
.arrow { position: absolute; right: 10px; top: 8px; width: 20px; height: 20px; background: gold;
  transform: rotate(30deg); border-radius: 5px; overflow: hidden }
.arrow b { display: block; width: 8px; height: 20px; background: red }
.menu { position: fixed; left: 20px; top: 120px; width: 120px; height: 80px; background: #e33; box-shadow: 0 2px 6px rgba(0,0,0,.5) }
p { margin: 0; padding: 8px; height: 40px; border-bottom: 1px solid #ccc }
</style></head><body><div style="height:60px;background:#ffd">intro</div><div class=bar>Bar<div class=arrow><b></b></div><div class=menu>Menu</div></div>`)
	for i := range 60 {
		fmt.Fprintf(&b, "<p>Paragraph %d</p>", i)
	}
	b.WriteString(`</body></html>`)
	loadHTML(t, p, b.String())
	cp := p.NewCompositor(nil)
	w := newTestWindow(t)
	o := CompositeOptions{Scale: 2, TileSize: 128}
	frame := func() CompositorFrame {
		t.Helper()
		f, err := cp.Frame(o)
		if err != nil {
			t.Fatal(err)
		}
		w.apply(f)
		return f
	}
	for f := frame(); f.More; f = frame() {
	}
	w.check(p, "first frame")
	for i, y := range []float64{30, 200, 650, 1200, 900} {
		scrollPage(t, p, 0, y)
		// (a change elsewhere: the frame lays the layers out again)
		eval(t, p, fmt.Sprintf(`document.querySelectorAll('p')[59].textContent = 'Paragraph %d'`, 100+i))
		f, err := cp.Frame(o)
		if err != nil {
			t.Fatal(err)
		}
		if w.apply(f); len(f.Contents) > 0 || f.LayersChanged {
			t.Errorf("step %d (y %v): %d contents, layers changed %v", i, y, len(f.Contents), f.LayersChanged)
		}
		w.check(p, fmt.Sprintf("step %d (y %v)", i, y))
	}
	eval(t, p, `document.querySelector('.arrow').style.transform = 'rotate(-90deg)'`)
	if f := frame(); len(f.Contents) != 1 {
		t.Errorf("rotating the arrow repainted %d layers, want the sticky bar", len(f.Contents))
	}
	w.check(p, "rotated arrow")
}

// TestCompositorDocumentBackdrop checks that what filters or blends with
// what is below it, in the document above fixed and sticky boxes and other
// layers of the document, follows those as they change and as it scrolls.
func TestCompositorDocumentBackdrop(t *testing.T) {
	for _, look := range []string{"backdrop-filter: invert(1)", "backdrop-filter: blur(6px)", "mix-blend-mode: difference; background: #fc8"} {
		_, p := newTestPage(t)
		p.SetViewport(300, 200)
		loadHTML(t, p, `<!doctype html><style>
body { margin: 0; height: 1500px; background: linear-gradient(#fff, #abc) }
#back { position: fixed; left: 40px; top: 60px; width: 150px; height: 70px; background: repeating-linear-gradient(90deg, #06c 0 10px, #fff 10px 20px) }
#bar { position: sticky; top: 10px; width: 90px; height: 30px; background: #c33 }
#low { position: absolute; left: 200px; top: 90px; width: 60px; height: 60px; background: #393 }
.glass { position: relative; z-index: 1; margin: 30px 20px; height: 90px; border: 2px solid #000; `+look+` }
.glass i { position: absolute; left: 100px; top: 80px; width: 30px; height: 40px; background: #840 }
#top { position: fixed; z-index: 2; left: 100px; top: 100px; width: 40px; height: 60px; `+look+` }
</style><div id=low></div><div id=bar></div><div id=back></div><div class=glass><i></i></div><div class=glass><i></i></div><div class=glass></div><div id=top></div>`)
		cp := p.NewCompositor(nil)
		w := newTestWindow(t)
		check := func(what string) {
			t.Helper()
			for more := true; more; {
				f, err := cp.Frame(CompositeOptions{Scale: 1, TileSize: 128, MoveTiles: true})
				if err != nil {
					t.Fatal(err)
				}
				w.apply(f)
				more = f.More
			}
			w.check(p, look+": "+what)
		}
		check("first frame")
		scroll := func(ys ...float64) {
			t.Helper()
			for _, y := range ys {
				scrollPage(t, p, 0, y)
				check(fmt.Sprintf("scrolled to %v", y))
			}
		}
		scroll(7, 30, 61, 100, 40, 0)
		scroll(160) // past the absolutely positioned #low, so a glass box anchors
		eval(t, p, `bar.style.height = '50px'`)
		check("resize above a backdrop on a patterned canvas")
		if w.f.ScrollShift != 20 || w.layers[0].TileY != 0 {
			t.Errorf("patterned canvas: shift %g, grid %d", w.f.ScrollShift, w.layers[0].TileY)
		}
		eval(t, p, `document.body.style.background = '#eee'; bar.style.height = '30px'`)
		check("resize above a backdrop on a solid canvas")
		if w.layers[0].TileY != -20 {
			t.Errorf("grid moved to %d, want -20", w.layers[0].TileY)
		}
		scroll(0)
		for _, change := range []string{`low.style.background = "#fd0"`, `back.style.left = "60px"`, `bar.style.background = "#0dd"`, `bar.style.top = "50px"`,
			`back.remove()`, `document.querySelector(".glass").before(back)`, `back.style.zIndex = -1`} {
			eval(t, p, change)
			check(change)
			scroll(20, 0)
		}
	}
}

// TestCompositorFarChanges changes a long document at random places, most of
// them far from the viewport, where items are not signed, and scrolls: what
// comes into view is up to date, also where there were tiles before.
func TestCompositorFarChanges(t *testing.T) {
	const viewW, viewH = 200, 150
	defer func(v float64) { nearViews = v }(nearViews)
	nearViews = 0.5
	for seed := range int64(12) {
		_, p := newTestPage(t)
		p.SetViewport(viewW, viewH)
		var b strings.Builder
		b.WriteString(`<!doctype html><style>
body { margin: 0; font: 12px sans-serif }
section { width: 140px; height: 70px; border-bottom: 1px solid #888; overflow: hidden; background: linear-gradient(#fff, #dde) }
.bar { position: sticky; bottom: 0; height: 20px; background: #234 }
.glass { position: absolute; left: 60px; width: 100px; height: 90px; backdrop-filter: blur(6px) }
main { background: rgba(0, 60, 200, .25); margin-top: 20px }
section:nth-child(3n) { border: 0; background: #ffc; margin-left: 5px }
.mark { position: absolute; left: 150px; width: 20px; height: 90px; background: rgba(200, 0, 0, .8) }
.faded { opacity: .5 }
</style><main>`)
		for i := range 90 {
			fmt.Fprintf(&b, "<section>Section %d</section>", i)
		}
		b.WriteString(`<div class=glass style="top: 900px"></div><div class=glass style="top: 4000px"></div><div class=glass style="top: 2400px; height: 700px; backdrop-filter: invert(1); z-index: 1"></div><div class=mark style="top: 200px"></div><div class=mark style="top: 1500px"></div><div class=mark style="top: 3500px"></div><div class=bar></div></main>
<script>
let k = 0
const at = (i) => document.querySelectorAll('section')[i % document.querySelectorAll('section').length]
const change = (op, i, j) => {
  const e = at(i)
  switch (op) {
  case 0: e.textContent = 'Changed ' + k++; break
  case 1: e.style.background = ['#fc8', '#8cf', '#8f8', ''][j % 4]; break
  case 2: e.style.height = 40.25 + j % 90 * 1.1 + 'px'; break
  case 3: e.remove(); break
  case 4: e.before(Object.assign(document.createElement('section'), { textContent: 'New ' + k++ })); break
  case 5: at(j).before(e); break
  case 6: e.classList.toggle('faded'); break
  case 7: document.querySelector('.bar').textContent = 'Bar ' + k++; break
  case 8: document.querySelectorAll('.mark')[i % 3].style.top = j * 40 + 'px'; break
  case 10: document.querySelector('main').style.width = 190 - j % 3 * 20.6 + 'px'; break
  case 11: document.querySelector('main').style.overflow = ['', 'clip', 'hidden'][j % 3]; break
  case 12: e.style.width = 90 + j + 'px'; break
  case 9: getSelection().setBaseAndExtent(at(i), 0, at(j), 0); break
  }
}
</script>`)
		loadHTML(t, p, b.String())
		cp := p.NewCompositor(nil)
		w := newTestWindow(t)
		o := CompositeOptions{Scale: 1, TileSize: 64, Live: true}
		frames := func() {
			for more := true; more; {
				f, err := cp.Frame(o)
				if err != nil {
					t.Fatal(err)
				}
				w.apply(f)
				more = f.More
			}
		}
		frames()
		rnd := rand.New(rand.NewSource(seed))
		y, far := 0, 0
		for step := range 60 {
			if rnd.Intn(4) > 0 {
				near := (y / 70) + rnd.Intn(12) - 4
				eval(t, p, fmt.Sprintf(`change(%d, %d, %d)`, rnd.Intn(13), max(0, []int{near, rnd.Intn(90)}[rnd.Intn(2)]), rnd.Intn(90)))
				if rnd.Intn(3) > 0 {
					frames()
				}
			}
			switch rnd.Intn(4) {
			case 0:
				y = rnd.Intn(6000)
			default:
				y = max(0, y+rnd.Intn(4*viewH)-2*viewH)
			}
			// (not to the end, which can be a fraction of a pixel)
			if end, err := strconv.Atoi(eval(t, p, `document.documentElement.scrollHeight - innerHeight - 1`)); err == nil {
				y = min(y, end)
			}
			scrollPage(t, p, 0, float64(y))
			frames()
			for _, l := range cp.layers {
				for _, sg := range l.sigs {
					if sg.far {
						far++
					}
				}
			}
			// (less exactly than check: blurs differ a little by tile)
			want, err := p.ScreenshotImage(context.Background(), ScreenshotOptions{Scale: 1})
			if err != nil {
				t.Fatal(err)
			}
			if n, worst := diffRGBA(want, w.compose(w.f.ScrollX, w.f.ScrollY), 40); n > 50 {
				t.Fatalf("seed %d, step %d (y %d): %d channels differ from a screenshot (worst %d)", seed, step, y, n, worst)
			}
		}
		if far == 0 {
			t.Error("no item was far")
		}
	}
}

// TestCompositorChanges changes the document: a frame repaints the parts
// of the tiles that changed, and composites to what a screenshot shows.
func TestCompositorChanges(t *testing.T) {
	_, p := newTestPage(t)
	p.SetViewport(500, 400)
	loadHTML(t, p, rendererPage())
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	if _, err := p.ScreenshotImage(ctx, ScreenshotOptions{}); err != nil {
		t.Fatal(err)
	}
	cp := p.NewCompositor(nil)
	w := newTestWindow(t)
	o := CompositeOptions{Scale: 2, TileSize: 256}
	frame := func() CompositorFrame {
		t.Helper()
		f, err := cp.Frame(o)
		if err != nil {
			t.Fatal(err)
		}
		w.apply(f)
		return f
	}
	// settle paints what frames leave to the next (More): a frame paints
	// the tiles out of view as its budget allows, and those left would
	// count as what a change repaints
	settle := func(f CompositorFrame) {
		t.Helper()
		for f.More {
			f = frame()
		}
	}
	settle(frame())
	scrollPage(t, p, 0, 300)
	settle(frame())

	// a word of the same width: a part of a tile or two
	eval(t, p, `document.querySelectorAll('.card b')[2].textContent = 'Card 9.9'`)
	f := frame()
	area := 0
	for _, u := range f.Tiles {
		area += u.Image.Bounds().Dx() * u.Image.Bounds().Dy()
	}
	if len(f.Tiles) == 0 || area > 256*256 {
		t.Errorf("a word changed: %d tiles, %d pixels painted", len(f.Tiles), area)
	}
	w.check(p, "word changed")
	settle(f)

	// the fixed header's text: its layer only
	eval(t, p, `document.querySelector('header').textContent = 'Another header'`)
	f = frame()
	if len(f.Tiles) > 0 || len(f.Contents) != 1 {
		t.Errorf("header changed: %d tiles, %d contents", len(f.Tiles), len(f.Contents))
	}
	w.check(p, "header changed")

	// a style
	eval(t, p, `document.querySelectorAll('.card')[3].style.background = '#fe8'`)
	frame()
	w.check(p, "style changed")

	// an element removed: what follows moves up
	eval(t, p, `document.querySelectorAll('.card')[1].remove()`)
	frame()
	w.check(p, "element removed")

	// a fixed element below the content: new layers
	eval(t, p, `document.body.insertAdjacentHTML('beforeend', '<div style="position:fixed;z-index:-1;left:10px;top:100px;width:80px;height:60px;background:rgba(0,128,0,.6)"></div>')`)
	if f = frame(); !f.LayersChanged {
		t.Error("fixed element added: layers unchanged")
	}
	w.check(p, "fixed element added")

	// a smaller viewport: the document grows longer
	p.SetViewport(320, 400)
	frame()
	w.check(p, "resized")

	// another document
	loadHTML(t, p, `<body style="background:#123;color:#fff"><p>Another page</p>`)
	if f = frame(); !f.Reset {
		t.Error("another document: no reset")
	}
	w.check(p, "another document")
}

// TestCompositorCanvas checks that live frames repaint a canvas when the
// page draws on it, and only then: not in every frame, nor when the layout
// changes elsewhere; and that a canvas drawn on out of view shows what was
// drawn when the window scrolls back to it.
func TestCompositorCanvas(t *testing.T) {
	_, p := newTestPage(t)
	p.SetViewport(300, 200)
	loadHTML(t, p, `<!DOCTYPE html><body style="margin:0"><canvas id=c width=100 height=50></canvas>`+
		`<p id=t style="margin:0;position:absolute;top:150px">text</p><div style="height:2000px"></div>`)
	cp := p.NewCompositor(nil)
	w := newTestWindow(t)
	o := CompositeOptions{Scale: 1, TileSize: 64, Live: true}
	frame := func() CompositorFrame {
		t.Helper()
		f, err := cp.Frame(o)
		if err != nil {
			t.Fatal(err)
		}
		w.apply(f)
		return f
	}
	settle := func() {
		t.Helper()
		for f := frame(); f.More; {
			f = frame()
		}
	}
	unchanged := func(what string) {
		t.Helper()
		if f := frame(); f.Changed() {
			t.Errorf("%s: %d tiles, %d contents painted", what, len(f.Tiles), len(f.Contents))
		}
	}
	draw := func(color string) {
		t.Helper()
		eval(t, p, `{ const g = document.getElementById('c').getContext('2d'); g.fillStyle = '`+color+`'; g.fillRect(0, 0, 100, 50) }`)
	}
	settle()
	unchanged("an empty canvas")

	draw("lime")
	f := frame()
	if len(f.Tiles) == 0 {
		t.Fatal("drawing on the canvas: no tiles painted")
	}
	for _, u := range f.Tiles {
		if u.Y > 0 {
			t.Errorf("drawing on the canvas painted tile %v", u.TileRef)
		}
	}
	w.check(p, "canvas drawn")
	unchanged("a canvas drawn on before")

	eval(t, p, `document.getElementById('t').textContent = 'other text'`)
	for _, u := range frame().Tiles {
		if u.Y == 0 {
			t.Errorf("a change below the canvas painted its tile %v", u.TileRef)
		}
	}
	w.check(p, "text changed")
	unchanged("a canvas after the layout changed")

	// (the window keeps the canvas's tiles out of view)
	scrollPage(t, p, 0, 120)
	settle()
	draw("blue")
	settle()
	scrollPage(t, p, 0, 0)
	settle()
	w.check(p, "canvas drawn on out of view")
}

// TestCompositorImagesLoad checks that images loading repaint their
// items.
func TestCompositorImagesLoad(t *testing.T) {
	_, p := newTestPage(t)
	p.SetViewport(500, 400)
	loadHTML(t, p, rendererPage())
	changed := make(chan struct{}, 8)
	cp := p.NewCompositor(func() { changed <- struct{}{} })
	w := newTestWindow(t)
	o := CompositeOptions{Scale: 1}
	f, err := cp.Frame(o)
	if err != nil {
		t.Fatal(err)
	}
	w.apply(f)
	select {
	case <-changed:
	case <-time.After(20 * time.Second):
		t.Fatal("images not loaded")
	}
	if f, err = cp.Frame(o); err != nil {
		t.Fatal(err)
	}
	if len(f.Tiles) == 0 {
		t.Fatal("images loaded: nothing painted")
	}
	w.apply(f)
	w.check(p, "images loaded")
}

// TestStickyConstraint checks that the offsets a compositor computes from
// a sticky box's constraint are the layout's.
func TestStickyConstraint(t *testing.T) {
	_, p := newTestPage(t)
	p.SetViewport(500, 400)
	loadHTML(t, p, rendererPage())
	var cons []layout.StickyConstraint
	var boxes []func(c *Context) layout.Rect
	p.Do(func(c *Context) {
		c.layoutTree().Root.Walk(func(b *layout.Box) bool {
			if sc, ok := b.Sticky(); ok && sc.Viewport {
				cons = append(cons, sc)
				n := b.Node
				boxes = append(boxes, func(c *Context) layout.Rect { return c.layoutTree().Box(n).BorderBox() })
			}
			return true
		})
	})
	if len(cons) != 12 {
		t.Fatalf("%d sticky boxes", len(cons))
	}
	for _, y := range []float64{0, 100, 431, 900, 1777, 3000} {
		scrollPage(t, p, 0, y)
		p.Do(func(c *Context) {
			_, sy := c.windowScroll()
			for i, sc := range cons {
				r := boxes[i](c)
				_, dy := sc.Offset(0, sy)
				if math.Abs(sc.Rect.Y+dy-r.Y) > 1e-6 {
					t.Errorf("scroll %v: sticky box %d at %v, constraint says %v", sy, i, r.Y, sc.Rect.Y+dy)
				}
			}
		})
	}
}

// BenchmarkCompositorScroll measures frames that scroll a page.
func BenchmarkCompositorScroll(b *testing.B) {
	br := New(Options{})
	defer br.Close()
	p := br.NewPage()
	p.SetViewport(1200, 800)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := p.SetContent(ctx, rendererPage()); err != nil {
		b.Fatal(err)
	}
	cp := p.NewCompositor(nil)
	o := CompositeOptions{Scale: 2}
	if _, err := cp.Frame(o); err != nil {
		b.Fatal(err)
	}
	y := 0.0
	b.ResetTimer()
	for b.Loop() {
		y += 40
		if y > 3000 {
			y = 0
		}
		p.Do(func(c *Context) { c.ScrollViewportTo(0, y) })
		if _, err := cp.Frame(o); err != nil {
			b.Fatal(err)
		}
	}
}

// A frame's document that changes, or scrolls, is painted again: the
// frame element's content follows its document.
func TestCompositorFrameChanges(t *testing.T) {
	_, p := newTestPage(t)
	loadHTML(t, p, `<body style="margin:0"><iframe id=f style="display:block;border:0;width:300px;height:150px" srcdoc="<body style='margin:0;height:400px'><div id=d style='width:50px;height:50px;background:blue'></div>"></iframe></body>`)
	comp := p.NewCompositor(nil)
	for range 2 {
		if _, err := comp.Frame(CompositeOptions{Scale: 1, Live: true}); err != nil {
			t.Fatal(err)
		}
	}
	for _, change := range []string{
		`f.contentDocument.getElementById('d').style.background = 'red'`,
		`f.contentWindow.scrollTo(0, 20)`,
		`var cv = f.contentDocument.body.appendChild(f.contentDocument.createElement('canvas')), c2 = cv.getContext('2d'); c2.fillRect(0, 0, 9, 9)`,
		`c2.fillStyle = 'red'; c2.fillRect(0, 0, 9, 9)`,
	} {
		eval(t, p, change+`; 0`)
		g, err := comp.Frame(CompositeOptions{Scale: 1, Live: true})
		if err != nil {
			t.Fatal(err)
		}
		if len(g.Tiles) == 0 {
			t.Errorf("%s: no tile painted again", change)
		}
	}
	// the Renderer too
	r := p.NewRenderer(nil)
	for range 2 {
		if _, err := r.Render(RenderOptions{Scale: 1}); err != nil {
			t.Fatal(err)
		}
	}
	eval(t, p, `f.contentDocument.getElementById('d').style.background = 'green'; 0`)
	if rf, err := r.Render(RenderOptions{Scale: 1}); err != nil || len(rf.Damage) == 0 {
		t.Errorf("Renderer: no damage after the frame changed (%v)", err)
	}
}

// An embedded document may cross several tiles. Reusing its bitmap must
// leave holes transparent and keep sibling frames independent.
func TestCompositorFrameBuffers(t *testing.T) {
	_, p := newTestPage(t)
	p.SetViewport(480, 240)
	loadHTML(t, p, `<!doctype html><style>body{margin:0;background:#345}iframe{border:0;width:210px;height:180px}</style>
		<iframe id=a srcdoc="<body style='margin:0'><canvas width=210 height=180></canvas>"></iframe><iframe id=b srcdoc="<body style='margin:0'><canvas width=210 height=180></canvas>"></iframe>`)
	cp, w := p.NewCompositor(nil), newTestWindow(t)
	for _, script := range []string{
		`var ca=a.contentDocument.querySelector('canvas').getContext('2d'),cb=b.contentDocument.querySelector('canvas').getContext('2d');
		ca.fillStyle='red'; ca.fillRect(0,0,210,180);cb.fillStyle='green'; cb.fillRect(0,0,210,180)`,
		`ca.clearRect(0,0,210,180); cb.clearRect(37,18,120,105)`,
		`a.style.width='145px'; ca.fillRect(5,63,130,57); cb.clearRect(0,0,210,180)`,
	} {
		if out := eval(t, p, script+"; 1"); out != "1" {
			t.Fatal(out)
		}
		f, err := cp.Frame(CompositeOptions{Scale: 1, Live: true, TileSize: 96})
		if err != nil {
			t.Fatal(err)
		}
		w.apply(f)
		cp.ReleaseFrame(f)
		w.check(p, script)
	}
}

// The pixels of an embedded canvas are scaled into its document before
// that document is drawn into window tiles. Redrawing a sparse frame must
// replace both the interior of the old sector and its antialiased edge.
func TestCompositorScaledFrameCanvas(t *testing.T) {
	_, p := newTestPage(t)
	p.SetViewport(320, 200)
	p.SetDeviceScaleFactor(2)
	loadHTML(t, p, `<!doctype html><body style="margin:0;background:#345">
		<iframe id=f style="width:240px;height:160px;border:0" srcdoc="<body style='margin:0'><canvas width=240 height=160></canvas>"></iframe>`)
	cp, w := p.NewCompositor(nil), newTestWindow(t)
	for i, script := range []string{
		`var g=f.contentDocument.querySelector("canvas").getContext("2d");
		g.beginPath(); g.lineTo(100,70); g.arc(100,70,54,0,Math.PI/2); g.lineTo(100,70);
		g.fillStyle="#e01040"; g.fill()`,
		`g.clearRect(0,0,240,160); g.beginPath(); g.arc(100,70,54,0,Math.PI);
		g.lineWidth=8; g.strokeStyle="#10c030"; g.stroke()`,
	} {
		if got := eval(t, p, script+"; 1"); got != "1" {
			t.Fatal(got)
		}
		f, err := cp.Frame(CompositeOptions{Scale: 2, Live: true, Canvases: true, TileSize: 97})
		if err != nil {
			t.Fatal(err)
		}
		w.apply(f)
		cp.ReleaseFrame(f)
		w.check(p, script)
		img := w.compose(0, 0)
		want := [][3]byte{{224, 16, 64}, {51, 68, 85}}[i]
		if c := img.RGBAAt(242, 184); [3]byte{c.R, c.G, c.B} != want || c.A != 255 {
			t.Fatalf("frame %d: sector interior is %v, want %v", i, c, want)
		}
		if c := img.RGBAAt(200, 248); i == 1 && (c.R != 16 || c.G != 192 || c.B != 48 || c.A != 255) {
			t.Fatalf("stroke is %v", c)
		}
	}
}

// TestCompositorPrefetchWhileScrolling checks that a frame paints tiles
// further ahead the faster the viewport scrolls, as far as it scrolls in
// skewTime, and only the usual Prefetch when it scrolls slowly.
func TestCompositorPrefetchWhileScrolling(t *testing.T) {
	_, p := newTestPage(t)
	p.SetViewport(500, 400)
	loadHTML(t, p, `<!DOCTYPE html><html><body style="margin:0">`+strings.Repeat(`<p style="height:100px;margin:0;background:#cde">text</p>`, 100)+`</body></html>`)
	const ts = 128
	for _, tc := range []struct {
		name    string
		elapsed time.Duration // since the frame before
		ahead   float64       // how far below the viewport tiles are wanted
	}{
		{"slow", 10 * time.Second, 400},                                               // Prefetch: one viewport
		{"fast", 100 * time.Millisecond, min(4000*skewTime.Seconds(), skewLimit*400)}, // 4000 px/s
	} {
		scrollPage(t, p, 0, 0)
		cp := p.NewCompositor(nil)
		w := newTestWindow(t)
		o := CompositeOptions{Scale: 1, TileSize: ts, Budget: time.Minute}
		f, err := cp.Frame(o)
		if err != nil {
			t.Fatal(err)
		}
		w.apply(f)
		cp.at = cp.at.Add(-tc.elapsed)
		scrollPage(t, p, 0, 400)
		if f, err = cp.Frame(o); err != nil {
			t.Fatal(err)
		}
		w.apply(f)
		bottom := 0
		for k := range w.tiles {
			bottom = max(bottom, (k.Y+1)*ts)
		}
		want := 400 + 400 + int(tc.ahead) // the viewport's bottom, and ahead
		if bottom < want || bottom >= want+ts {
			t.Errorf("%s: tiles painted down to %d px, want %d (rounded up to a tile)", tc.name, bottom, want)
		}
	}
}

// A window that scrolls independently gets the whole viewport at once,
// followed by the rest of its prefetch in bounded frames.
func TestCompositorPrefetchUploads(t *testing.T) {
	_, p := newTestPage(t)
	p.SetViewport(1024, 768)
	loadHTML(t, p, `<!doctype html><body style="margin:0;height:6000px"><div style="height:768px;background:gold"></div>`)
	cp, w := p.NewCompositor(nil), newTestWindow(t)
	o := CompositeOptions{Scale: 2, Live: true, TileSize: 512, Prefetch: 2, Window: func() (float64, float64, bool) { return 0, 0, false }}
	for i := 0; ; i++ {
		f, err := cp.Frame(o)
		if err != nil {
			t.Fatal(err)
		}
		w.apply(f)
		bytes := 0
		for _, u := range f.Tiles {
			bytes += len(u.Image.Pix)
		}
		cp.ReleaseFrame(f)
		if bytes > tileBufferLimit {
			t.Fatalf("frame %d: uploaded %d bytes", i, bytes)
		}
		if i == 0 {
			w.check(p, "before prefetch finishes")
		}
		if !f.More {
			break
		}
		if i > 36 {
			t.Fatal("prefetch did not finish")
		}
	}
	// Three screens of 4 by 3 tiles.
	if len(w.tiles) != 36 {
		t.Errorf("got %d tiles, want 36", len(w.tiles))
	}
}

func TestScrollSpeedBetweenPaints(t *testing.T) {
	start := time.Now()
	cp := Compositor{at: start}
	cp.track(30, start.Add(30*time.Millisecond))
	cp.track(30, start.Add(59*time.Millisecond)) // an image arrived
	cp.track(60, start.Add(60*time.Millisecond))
	if cp.vel != 1000 {
		t.Fatalf("scroll speed = %v px/s, want 1000", cp.vel)
	}
	cp.track(60, start.Add(time.Second))
	if cp.vel != 0 {
		t.Fatal("viewport did not come to rest")
	}
}

func TestScrollSpeedUnevenSamples(t *testing.T) {
	// Two 32 px wheel steps every 32 ms. Every other sample arrives
	// just in time for the next one, e.g. after a busy layout.
	start := time.Now()
	cp := Compositor{at: start}
	for i := range 6 {
		at := start.Add(time.Duration(i+1) * 32 * time.Millisecond)
		cp.track(float64(i*64+32), at.Add(-time.Millisecond))
		cp.track(float64(i*64+64), at)
		if cp.vel < 1500 || cp.vel > 3000 {
			t.Errorf("pair %d: speed = %g px/s, want about 2000", i, cp.vel)
		}
	}
	cp.track(352, cp.at.Add(time.Millisecond))
	if cp.dir != -1 || cp.vel >= 0 || cp.vel < -3000 {
		t.Errorf("on reversal: direction %g, speed %g", cp.dir, cp.vel)
	}
}

// When a fullscreen gallery returns to the flow, anchoring to the text
// below it would scroll the picture out of view. An independent scroller
// still follows its content as a spacer above it grows.
func TestGalleryScrollAnchoring(t *testing.T) {
	_, p := newTestPage(t)
	p.SetViewport(320, 240)
	loadHTML(t, p, `<!doctype html><body style="margin:0">
		<div style="height:600px"></div>
		<div id=gallery style="position:fixed;top:0;width:100%;height:200px"></div>
		<div id=story style="overflow:auto;height:120px">
			<div id=spacer style="height:100px"></div>
			<p style="margin:0;height:40px">Article</p>
			<div style="height:400px"></div>
		</div>
		<div style="height:1000px"></div>`)
	scrollPage(t, p, 0, 600)
	if got := eval(t, p, `story.scrollTop = 100;
		gallery.style.position = 'relative';
		spacer.style.height = '140px';
		[gallery.getBoundingClientRect().top, scrollY, story.scrollTop].join()`); got != "0,600,140" {
		t.Fatalf("gallery top and scroll positions after closing: %s", got)
	}
}

// A sticky header shrinks while scrolling down and grows while scrolling
// up. The viewport moves with the articles, so neither change should turn
// the compositor around and have it paint ahead in the opposite direction.
func TestCompositorScrollAnchoring(t *testing.T) {
	_, p := newTestPage(t)
	p.SetViewport(320, 240)
	loadHTML(t, p, `<!doctype html><body style="margin:0">
		<header id="bar" style="position:sticky;top:0;height:80px"></header>`+
		strings.Repeat(`<p style="margin:0;height:40px">Article</p>`, 100))
	cp := p.NewCompositor(nil)
	frame := func() CompositorFrame {
		t.Helper()
		f, err := cp.Frame(CompositeOptions{})
		if err != nil {
			t.Fatal(err)
		}
		return f
	}
	frame()
	for _, step := range []struct{ y, height, shift, dir float64 }{
		{500, 32, -48, 1},
		{400, 80, 0, -1},
	} {
		scrollPage(t, p, 0, step.y)
		before := frame()
		at := cp.at
		eval(t, p, fmt.Sprintf(`bar.style.height = '%gpx'`, step.height))
		f := frame()
		if f.ScrollShift != step.shift || f.ScrollY != step.y+step.shift-before.ScrollShift {
			t.Fatalf("scroll = %g, shift = %g after resizing the header", f.ScrollY, f.ScrollShift)
		}
		if cp.at != at || cp.dir != step.dir {
			t.Errorf("height %g: anchoring counted as scrolling, direction = %g", step.height, cp.dir)
		}
	}
}

// When a sticky header resizes, the articles move with the viewport
// anchor. Reuse their pixels, including across a reversal of direction,
// but still paint real changes and the rows exposed at either end.
func TestCompositorMoveTiles(t *testing.T) {
	_, p := newTestPage(t)
	p.SetViewport(320, 240)
	loadHTML(t, p, `<!doctype html><style>
		body { margin: 0 }
		header { position: sticky; top: 0; height: 80px; background: navy }
		p { margin: 0; height: 40px; background: #eee }
		p:nth-child(odd) { background: #fce }
	</style><header id=bar>News</header>`+strings.Repeat("<p>Article</p>", 100))
	cp, w := p.NewCompositor(nil), newTestWindow(t)
	o := CompositeOptions{MoveTiles: true, Scale: 2, TileSize: 128, Budget: time.Second}
	frame := func(label string) CompositorFrame {
		t.Helper()
		f, err := cp.Frame(o)
		if err != nil {
			t.Fatal(err)
		}
		w.apply(f)
		w.check(p, label)
		return f
	}
	frame("initial")
	for _, height := range []int{100, 40, 80} {
		scrollPage(t, p, 0, 500)
		frame("scroll")
		eval(t, p, fmt.Sprintf(`bar.style.height = '%dpx'`, height))
		f := frame("resize")
		if want := (height - 80) * 2; !f.LayersChanged || w.layers[0].TileY != want {
			t.Fatalf("height %d: grid moved to %d, want %d", height, w.layers[0].TileY, want)
		}
		view := image.Rect(0, int(f.ScrollY*2), 640, int(f.ScrollY*2)+480)
		for _, u := range f.Tiles {
			at := image.Pt(u.X*128, u.Y*128+w.layers[0].TileY)
			if u.Image.Bounds().Add(at).Overlaps(view) {
				t.Fatalf("repainted the visible articles at height %d", height)
			}
		}
		eval(t, p, fmt.Sprintf(`document.querySelectorAll('p')[14].style.background = 'rgb(%d,100,100)'`, height))
		if len(frame("article color").Tiles) == 0 {
			t.Fatal("did not repaint a changed article")
		}
		scrollPage(t, p, 0, 0)
		frame("top")
		scrollPage(t, p, 0, 5000)
		frame("bottom")
	}
	// Some headers only expand after reaching the top. The grid should
	// follow the articles back without moving the viewport or drifting.
	for range 2 {
		scrollPage(t, p, 0, 500)
		frame("down")
		eval(t, p, `bar.style.height = '40px'`)
		collapsed := frame("shrink")
		scrollPage(t, p, 0, 0)
		frame("return to top")
		eval(t, p, `bar.style.height = '80px'`)
		f := frame("expand at top")
		if f.ScrollY != 0 || f.ScrollShift != collapsed.ScrollShift || w.layers[0].TileY != 0 {
			t.Fatalf("expanded header at top: scroll %g, shift %g, grid %d", f.ScrollY, f.ScrollShift, w.layers[0].TileY)
		}
		for _, u := range f.Tiles {
			if u.Y > 0 {
				t.Errorf("repainted article below the header at row %d", u.Y)
			}
		}
	}
	scrollPage(t, p, 0, 500)
	frame("back")
	eval(t, p, `bar.style.height = '260px'`)
	frame("more than one tile")
	if w.layers[0].TileY != 0 {
		t.Error("did not reset the grid after a large shift")
	}
}

// At fractional scale, the same half-pixel edge or baseline can be on
// opposite sides of the origin in two grids. It must snap the same way.
func TestCompositorFractionalTiles(t *testing.T) {
	for _, scale := range []float64{1.25, 1.5} {
		_, p := newTestPage(t)
		p.SetViewport(200, 150)
		loadHTML(t, p, `<!doctype html><style>
			body { margin: 0; font: 12px sans-serif }
			section { height: 70px; border-bottom: 1px solid #888 }
			footer { position: sticky; bottom: 0; height: 20px; background: navy; color: white }
		</style><header id=bar style="height:20px"></header>`+
			strings.Repeat("<section>Article</section>", 90)+`<footer>Footer</footer>`)
		cp, w := p.NewCompositor(nil), newTestWindow(t)
		render := func(full bool) {
			t.Helper()
			f, err := cp.Frame(CompositeOptions{Scale: scale, TileSize: 256, MoveTiles: true, Full: full, Budget: time.Second})
			if err != nil {
				t.Fatal(err)
			}
			w.apply(f)
			cp.ReleaseFrame(f)
		}
		render(false)
		scrollPage(t, p, 0, 5147)
		render(false)
		eval(t, p, `bar.style.height = "92px"`)
		render(false)
		if w.layers[0].TileY != int(72*scale) {
			t.Fatalf("scale %g: did not shift the tiles", scale)
		}
		got := w.compose(w.f.ScrollX, w.f.ScrollY)
		render(true)
		if n, worst := diffRGBA(w.compose(w.f.ScrollX, w.f.ScrollY), got, 0); n != 0 {
			t.Errorf("scale %g: %d channels differ on a fresh grid (worst %d)", scale, n, worst)
		}
	}
}

// TestCompositorVisual checks that a window magnifying part of the
// viewport (CompositeOptions.Visual) has the tiles of that part painted
// first, at the scale it magnifies them to, and not the rest of the
// viewport's: a frame without time for tiles out of view paints just them.
func TestCompositorVisual(t *testing.T) {
	_, p := newTestPage(t)
	p.SetViewport(500, 400)
	loadHTML(t, p, `<!DOCTYPE html><html><body style="margin:0">`+strings.Repeat(`<p style="height:100px;margin:0;background:#cde">text</p>`, 100)+`</body></html>`)
	scrollPage(t, p, 0, 1000)
	const ts, scale = 128, 4
	visual := layout.Rect{X: 200, Y: 100, W: 125, H: 100} // magnified 4 times
	cp := p.NewCompositor(nil)
	f, err := cp.Frame(CompositeOptions{Scale: scale, TileSize: ts, Budget: time.Nanosecond, Visual: visual})
	if err != nil {
		t.Fatal(err)
	}
	view := image.Rect(int(visual.X*scale), int((1000+visual.Y)*scale), int((visual.X+visual.W)*scale), int((1000+visual.Y+visual.H)*scale))
	want := map[image.Point]bool{}
	for y := view.Min.Y / ts; y*ts < view.Max.Y; y++ {
		for x := view.Min.X / ts; x*ts < view.Max.X; x++ {
			want[image.Pt(x, y)] = true
		}
	}
	got := map[image.Point]bool{}
	for _, tile := range f.Tiles {
		got[image.Pt(tile.X, tile.Y)] = true
	}
	if len(got) != len(want) {
		t.Errorf("painted %d tiles, want the %d of the visual viewport", len(got), len(want))
	}
	for pt := range want {
		if !got[pt] {
			t.Errorf("tile %v of the visual viewport not painted", pt)
		}
	}
	if !f.More {
		t.Error("tiles near the visual viewport are not left for the next frames")
	}
}

// TestCompositorBefore checks that CompositeOptions.Before runs in the
// frame's task, before it renders: a frame paints where Before scrolled.
func TestCompositorBefore(t *testing.T) {
	_, p := newTestPage(t)
	p.SetViewport(500, 400)
	loadHTML(t, p, `<!DOCTYPE html><html><body style="margin:0">`+strings.Repeat(`<p style="height:100px;margin:0">text</p>`, 100)+`</body></html>`)
	cp := p.NewCompositor(nil)
	o := CompositeOptions{Scale: 1, TileSize: 128}
	if _, err := cp.Frame(o); err != nil {
		t.Fatal(err)
	}
	o.Before = func(c *Context) { c.ScrollViewportTo(0, 3000) }
	f, err := cp.Frame(o)
	if err != nil {
		t.Fatal(err)
	}
	if f.ScrollY != 3000 {
		t.Errorf("frame at y %v, want 3000", f.ScrollY)
	}
	for _, u := range f.Tiles {
		if y := u.Y * 128; y+128 <= 3000 || y >= 3400 {
			continue
		}
		return // a tile in view
	}
	t.Errorf("no tile painted in view at y 3000: %d tiles", len(f.Tiles))
}

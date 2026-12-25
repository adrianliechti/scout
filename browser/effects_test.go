package browser

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"
)

// effectsPage has filters, backdrop-filters, blend modes and clip-path
// shapes, in the document and in fixed and sticky boxes.
func effectsPage() string {
	var b strings.Builder
	b.WriteString(`<!doctype html><html><head><style>
body { margin: 0; font: 14px sans-serif }
header { position: fixed; top: 0; left: 0; right: 0; height: 50px; z-index: 5;
  backdrop-filter: blur(8px) saturate(1.5); background: rgba(255,255,255,.3) }
.logo { position: fixed; top: 60px; right: 20px; width: 80px; height: 40px; background: #0c8; mix-blend-mode: difference; z-index: 6 }
.bar { position: sticky; top: 50px; height: 24px; backdrop-filter: invert(1); z-index: 3 }
.card { margin: 16px; height: 90px; background: linear-gradient(90deg, #e33, #33e); filter: drop-shadow(4px 6px 6px rgba(0,0,0,.5)) }
.blur { filter: blur(3px) grayscale(.5) }
.clip { clip-path: circle(40%); background: #fa0 }
p { margin: 0; padding: 8px; height: 40px; border-bottom: 1px solid #ccc }
p:nth-child(3n) { background: #cde }
p:nth-child(5n) { background: #333; color: white }
.glass { position: absolute; top: 200px; left: 50px; width: 200px; height: 100px; backdrop-filter: blur(10px); z-index: 2 }
#dot { position: absolute; top: 240px; left: 140px; width: 20px; height: 20px; background: #00f; z-index: 1 }
</style></head><body><header>Header</header><div class=logo></div><div id=dot></div><div class=glass></div>`)
	for i := range 30 {
		fmt.Fprintf(&b, "<p>Paragraph %d</p>", i)
		switch i % 10 {
		case 2:
			b.WriteString(`<div class=card></div>`)
		case 5:
			b.WriteString(`<div class="card blur"></div>`)
		case 7:
			b.WriteString(`<div class="card clip"></div><div class=bar>Bar</div>`)
		}
	}
	b.WriteString(`</body></html>`)
	return b.String()
}

// TestRendererEffects scrolls a page with effects: every frame, painted
// in parts where it changed, shows what a screenshot shows.
func TestRendererEffects(t *testing.T) {
	_, p := newTestPage(t)
	p.SetViewport(400, 300)
	loadHTML(t, p, effectsPage())
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	r := p.NewRenderer(nil)
	if _, err := r.Render(RenderOptions{Scale: 1}); err != nil {
		t.Fatal(err)
	}
	for step, y := range []float64{40, 130, 130, 135, 400, 380, 900, 600} {
		eval(t, p, fmt.Sprintf(`scrollTo(0, %v)`, y))
		switch step {
		case 2:
			// a change below a backdrop-filter, in part of it
			eval(t, p, `document.getElementById('dot').style.background = '#f00'`)
		case 5:
			// a change below the fixed header
			eval(t, p, `document.querySelectorAll('p')[9].style.background = '#f0f'`)
		}
		f, err := r.Render(RenderOptions{Scale: 1})
		if err != nil {
			t.Fatal(err)
		}
		want, err := p.ScreenshotImage(ctx, ScreenshotOptions{Scale: 1})
		if err != nil {
			t.Fatal(err)
		}
		if n, worst := diffRGBA(want, f.Image, 3); n > 0 {
			t.Errorf("step %d (y %v): %d channels differ from a full paint (worst %d), shift %v damage %v",
				step, y, n, worst, f.Shift, f.Damage)
		}
	}
}

// TestCompositorEffects composites a page whose fixed and sticky layers
// filter and blend with what is below them: they are painted with it
// again as the viewport scrolls.
func TestCompositorEffects(t *testing.T) {
	_, p := newTestPage(t)
	p.SetViewport(400, 300)
	loadHTML(t, p, effectsPage())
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
	for i, y := range []float64{40, 300, 310, 700, 120} {
		scrollPage(t, p, 0, y)
		if i == 3 {
			eval(t, p, `document.querySelectorAll('p')[20].style.background = '#f0f'`)
		}
		for f := frame(); f.More; f = frame() {
		}
		w.check(p, fmt.Sprintf("step %d (y %v)", i, y))
	}
}

// TestEffectValues checks the specified and computed values of filter,
// backdrop-filter, clip-path and background-blend-mode against
// Chromium's.
func TestEffectValues(t *testing.T) {
	_, p := newTestPage(t)
	loadHTML(t, p, `<!DOCTYPE html><div id=d></div>`)
	for _, tc := range []struct{ prop, value, specified, computed string }{
		{"filter", "blur(1em)", "blur(1em)", "blur(16px)"},
		{"filter", "blur()", "blur()", "blur(0px)"},
		{"filter", "grayscale(50%)", "grayscale(50%)", "grayscale(0.5)"},
		{"filter", "grayscale()", "grayscale()", "grayscale(1)"},
		{"filter", "grayscale(2)", "grayscale(1)", "grayscale(1)"},
		{"filter", "brightness(150%) contrast(2)", "brightness(150%) contrast(2)", "brightness(1.5) contrast(2)"},
		{"filter", "hue-rotate(1turn)", "hue-rotate(1turn)", "hue-rotate(360deg)"},
		{"filter", "hue-rotate(0)", "hue-rotate(0deg)", "hue-rotate(0deg)"},
		{"filter", "drop-shadow(2px 3px 4px red)", "drop-shadow(red 2px 3px 4px)", "drop-shadow(rgb(255, 0, 0) 2px 3px 4px)"},
		{"filter", "drop-shadow(2px 3px)", "drop-shadow(2px 3px)", "drop-shadow(rgb(0, 0, 0) 2px 3px 0px)"},
		{"filter", "drop-shadow(1em 0 0 rgb(0 0 0 / 50%))", "drop-shadow(rgba(0, 0, 0, 0.5) 1em 0px 0px)", "drop-shadow(rgba(0, 0, 0, 0.5) 16px 0px 0px)"},
		{"filter", "invert(.5) sepia(1) saturate(200%) opacity(0.3)", "invert(0.5) sepia(1) saturate(200%) opacity(0.3)", "invert(0.5) sepia(1) saturate(2) opacity(0.3)"},
		{"filter", "url(#f) blur(2px)", `url("#f") blur(2px)`, `url("#f") blur(2px)`},
		{"filter", "BLUR(2PX)", "blur(2px)", "blur(2px)"},
		{"filter", "blur(calc(2px + 1em))", "blur(calc(1em + 2px))", "blur(18px)"},
		{"filter", "blur(-1px)", "", "none"},
		{"backdrop-filter", "saturate(180%) blur(20px)", "saturate(180%) blur(20px)", "saturate(1.8) blur(20px)"},
		{"clip-path", "circle(closest-side at left top)", "circle(at left top)", "circle(at 0% 0%)"},
		{"clip-path", "circle(at center)", "circle(at center center)", "circle(at 50% 50%)"},
		{"clip-path", "inset(0 round 10px 10px 10px 10px)", "inset(0px round 10px)", "inset(0px round 10px)"},
		{"clip-path", "polygon(50% 0, 100% 100%, 0 100%)", "polygon(50% 0px, 100% 100%, 0px 100%)", "polygon(50% 0px, 100% 100%, 0px 100%)"},
		{"clip-path", `path(evenodd, "M0 0L1 1")`, `path(evenodd, "M 0 0 L 1 1")`, `path(evenodd, "M 0 0 L 1 1")`},
		{"clip-path", "padding-box circle(5px)", "circle(5px) padding-box", "circle(5px) padding-box"},
		{"clip-path", "url(#c)", `url("#c")`, `url("#c")`},
		{"clip-path", "xywh(10px 20px 50% 40px round 5px)", "xywh(10px 20px 50% 40px round 5px)", "inset(20px calc(50% - 10px) calc(100% - 60px) 10px round 5px)"},
		{"clip-path", "rect(10px 80px 60px 20px)", "rect(10px 80px 60px 20px)", "inset(10px calc(100% - 80px) calc(100% - 60px) 20px)"},
		{"clip-path", "circle(calc(10px + 5%))", "circle(calc(5% + 10px))", "circle(calc(5% + 10px))"},
		{"background-blend-mode", "multiply, screen", "multiply, screen", "multiply"},
	} {
		src := fmt.Sprintf(`d.style.cssText = ''; d.style.setProperty(%q, %q); d.style.getPropertyValue(%[1]q) + '|' + getComputedStyle(d).getPropertyValue(%[1]q)`, tc.prop, tc.value)
		if got, want := eval(t, p, src), tc.specified+"|"+tc.computed; got != want {
			t.Errorf("%s: %s: %q, want %q", tc.prop, tc.value, got, want)
		}
	}
}

// TestBackgroundBlendMode checks background layers that blend with those
// and the color below them, and not with what is behind the element,
// against Chromium's pixels (within 2 levels).
func TestBackgroundBlendMode(t *testing.T) {
	_, p := newTestPage(t)
	p.SetViewport(720, 300)
	loadHTML(t, p, `<!doctype html><style>body{margin:0;background:#fff} div{position:absolute;width:150px;height:100px;top:20px}</style>
<div style="left:20px;background:linear-gradient(90deg,#f00,#00f),#0f0;background-blend-mode:multiply"></div>
<div style="left:190px;background:linear-gradient(#ff0,#0ff),linear-gradient(90deg,#f00,#00f);background-blend-mode:screen,normal"></div>
<div style="left:360px;background:linear-gradient(90deg,#f80,#08f) #888;background-blend-mode:luminosity;border-radius:20px"></div>
<div style="left:530px;background:linear-gradient(90deg,rgba(255,0,0,.5),rgba(0,0,255,.5)) #ffeb3b;background-blend-mode:difference;opacity:.7"></div>
<div style="left:20px;top:160px;background:radial-gradient(circle,#fff,#000) #e91e63;background-blend-mode:overlay"></div>
<div style="left:360px;top:160px;background:linear-gradient(#000,#fff) #4caf50;background-blend-mode:color-dodge"></div>
<div style="left:530px;top:160px;background:linear-gradient(90deg,#f00,#0f0) #00f;background-blend-mode:hue"></div>`)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	img, err := p.ScreenshotImage(ctx, ScreenshotOptions{Scale: 1})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		x, y    int
		r, g, b int
	}{
		{95, 70, 0, 0, 0},        // multiply: red to blue over green
		{265, 40, 229, 255, 155}, // screen over the layer below
		{435, 70, 133, 133, 133}, // luminosity over gray
		{605, 70, 210, 240, 121}, // difference, at opacity 0.7 over white
		{95, 210, 255, 60, 197},  // overlay
		{435, 180, 96, 220, 101}, // color-dodge
		{605, 210, 31, 32, 0},    // hue
	} {
		c := img.RGBAAt(tc.x, tc.y)
		d := max(abs(int(c.R)-tc.r), abs(int(c.G)-tc.g), abs(int(c.B)-tc.b))
		if d > 2 {
			t.Errorf("(%d, %d): %v, want %v", tc.x, tc.y, c, [3]int{tc.r, tc.g, tc.b})
		}
	}
}

// TestRootFixedContainingBlock checks which properties of the root element
// make it the containing block of its fixed positioned descendants, which
// then scroll with the page: its transform, perspective and containment
// do, its filters and container-type don't (Chromium's geometry).
func TestRootFixedContainingBlock(t *testing.T) {
	_, p := newTestPage(t)
	for _, tc := range []struct {
		decl string
		top  string // the fixed box's top after scrolling 500px
	}{
		{"transform:translateX(0)", "-490"},
		{"perspective:100px", "-490"},
		{"transform-style:preserve-3d", "-490"},
		{"contain:paint", "-490"},
		{"will-change:transform", "-490"},
		{"will-change:contain", "-490"},
		{"filter:blur(0px)", "10"},
		{"backdrop-filter:blur(1px)", "10"},
		{"will-change:filter", "10"},
		{"container-type:inline-size", "10"},
	} {
		loadHTML(t, p, `<!doctype html><style>html{`+tc.decl+`}body{margin:0;height:3000px}
#f{position:fixed;top:10px;left:0;width:50px;height:50px}</style><div style="height:100px"></div><div id=f></div>`)
		if got := eval(t, p, `scrollTo(0, 500); String(Math.round(document.getElementById('f').getBoundingClientRect().top))`); got != tc.top {
			t.Errorf("html{%s}: fixed box at %s, want %s", tc.decl, got, tc.top)
		}
	}
}

// TestCompositorBackdropChanges changes what fixed, sticky and other boxes
// filter or blend with: the window shows what it would of a compositor
// that starts there.
func TestCompositorBackdropChanges(t *testing.T) {
	_, p := newTestPage(t)
	p.SetViewport(400, 300)
	loadHTML(t, p, effectsPage())
	scrollPage(t, p, 0, 130)
	eval(t, p, `window.at = (y) => [...document.querySelectorAll('p, .card')].find(e => { const r = e.getBoundingClientRect(); return r.top <= y && r.bottom > y - 20 })`)
	o := CompositeOptions{Scale: 1, TileSize: 128}
	settle := func(cp *Compositor, w *testWindow) {
		for {
			f, err := cp.Frame(o)
			if err != nil {
				t.Fatal(err)
			}
			w.apply(f)
			if !f.More {
				return
			}
		}
	}
	cp, w := p.NewCompositor(nil), newTestWindow(t)
	settle(cp, w)
	y := 130.0
	for step, js := range []string{
		`dot.style.background = '#f00'`, // below the glass
		`dot.style.left = '30px'`,       // partly out of it
		`document.querySelector('.glass').style.top = '180px'`,
		`document.querySelectorAll('p')[2].textContent = 'Another'`, // below the header
		`document.querySelectorAll('p')[3].style.background = '#0f0'`,
		`dot.style.cssText = 'left: 330px; top: 215px'`, // below the logo that blends
		`scrollTo(0, 800)`,
		`at(60).style.background = '#0f0'`, // below the stuck bar
		`at(20).style.background = '#00f'`,
		`document.querySelectorAll('.bar').forEach(e => e.style.top = '30px')`, // partly below the header
		`document.querySelectorAll('.bar').forEach(e => e.style.background = '#fc0')`,
		`document.querySelector('.logo').style.top = '20px'`, // over the header, which changes next
		`document.querySelector('header').style.background = 'rgba(255, 0, 0, .3)'`,
		`at(200).style.background = '#0f0'`,
	} {
		eval(t, p, js)
		before := w.compose(0, y)
		settle(cp, w)
		y = w.f.ScrollY
		fresh := newTestWindow(t)
		settle(p.NewCompositor(nil), fresh)
		got, want := w.compose(0, y), fresh.compose(0, y)
		if n, worst := diffRGBA(want, got, 2); n > 0 {
			t.Errorf("step %d (%s): %d channels differ from a new window's (worst %d)", step, js, n, worst)
		}
		if n, _ := diffRGBA(before, got, 2); n == 0 {
			t.Errorf("step %d (%s) changes nothing in view", step, js)
		}
	}
}

// TestCompositorReferences changes the SVG masks, clip paths and filters
// that boxes reference, and what they apply to: the window shows what it
// would of a compositor that starts there.
func TestCompositorReferences(t *testing.T) {
	_, p := newTestPage(t)
	p.SetViewport(400, 300)
	loadHTML(t, p, `<!DOCTYPE html><style>body{margin:0;height:2000px}.g{position:absolute;width:80px;height:60px;background:#39f;top:20px}.g b{display:block;margin:10px;height:20px;background:#c00}</style>
<svg width=0 height=0 style="position:absolute"><mask id=m maskContentUnits=objectBoundingBox><rect id=r width=.5 height=1 fill=white /></mask>
<clipPath id=c><circle id=o cx=40 cy=30 r=25 /></clipPath><filter id=f><feOffset id=off dx=5 dy=5 /><feColorMatrix id=hue type=hueRotate values=90 /></filter></svg>
<div class=g style="left:10px;mask:url(#m)"><b></b></div>
<div class=g style="left:110px;clip-path:url(#c)"><b></b></div>
<div class=g style="left:210px;filter:url(#f)"><b></b></div>
<div class=g id=img style="left:310px;mask:linear-gradient(90deg,#000,transparent)"><b></b></div>
<div class=g style="left:10px;top:120px;position:fixed;backdrop-filter:url(#f);background:none"></div><div class=g style="left:10px;top:120px;z-index:-1"><b></b></div>`)
	compositorSteps(t, p, []string{
		`r.setAttribute('width', '.8')`,
		`r.style.fill = '#888'`,
		`o.setAttribute('r', '15')`,
		`o.parentNode.setAttribute('clipPathUnits', 'objectBoundingBox'); o.setAttribute('cx', '.5'); o.setAttribute('cy', '.5'); o.setAttribute('r', '.3')`,
		`hue.setAttribute('values', '200')`,
		`off.setAttribute('dx', '-8')`,
		`document.querySelectorAll('.g b')[0].style.background = '#0c0'`,
		`document.querySelectorAll('.g b')[3].style.background = '#0c0'`,
		`img.style.maskImage = 'linear-gradient(#000, transparent)'`,
		`document.getElementById('m').remove()`,
		`document.getElementById('c').id = 'other'`,
		`document.getElementById('f').remove()`,
	})
}

// compositorSteps runs scripts that each change what a page shows, and
// checks that a window it is open in shows what a new one would.
func compositorSteps(t *testing.T, p *Page, steps []string) {
	t.Helper()
	o := CompositeOptions{Scale: 1, TileSize: 128}
	settle := func(cp *Compositor, w *testWindow) {
		for {
			f, err := cp.Frame(o)
			if err != nil {
				t.Fatal(err)
			}
			w.apply(f)
			if !f.More {
				return
			}
		}
	}
	cp, w := p.NewCompositor(nil), newTestWindow(t)
	settle(cp, w)
	w.check(p, "first frame")
	for step, js := range steps {
		before := w.compose(0, 0)
		eval(t, p, js)
		settle(cp, w)
		fresh := newTestWindow(t)
		settle(p.NewCompositor(nil), fresh)
		got, want := w.compose(0, 0), fresh.compose(0, 0)
		if n, worst := diffRGBA(want, got, 2); n > 0 {
			t.Errorf("step %d (%s): %d channels differ from a new window's (worst %d)", step, js, n, worst)
		}
		if n, _ := diffRGBA(before, got, 2); n == 0 {
			t.Errorf("step %d (%s) changes nothing in view", step, js)
		}
	}
}

// TestCompositorClips: what is under several clips, some of them round,
// turned or outside of a filter.
func TestCompositorClips(t *testing.T) {
	_, p := newTestPage(t)
	p.SetViewport(500, 300)
	loadHTML(t, p, `<!DOCTYPE html><style>body{margin:0;height:2000px}.g{position:absolute;width:80px;height:60px;background:#9cf;top:20px;overflow:hidden}
.g b{display:block;height:100%;background:linear-gradient(90deg,#c00,#0c0)}</style>
<div class=g style="left:10px;border-radius:20px" id=a><b style="transform:scale(1.2)"></b></div>
<div class=g style="left:110px;transform:rotate(10deg)" id=b><b style="width:150%;margin:-10px"></b></div>
<div class=g style="left:210px" id=c><b style="position:absolute;width:80px;left:-90px;filter:drop-shadow(60px 0 #00c)"></b></div>
<div class=g style="left:310px;border-radius:10px" id=d><b style="transform:scale(1.3);filter:blur(8px)"></b></div>
<div class=g style="left:410px" id=e><b style="mix-blend-mode:multiply;height:30px"><i style="position:absolute;top:100px;width:50px;height:50px;background:#c0c"></i></b></div>
<div class=g style="left:10px;top:150px;border-radius:30px;transform:translateX(5px)" id=f><b style="will-change:transform;transform:translateX(9px)"></b></div>`)
	compositorSteps(t, p, []string{
		`a.style.borderRadius = '5px'`,
		`a.firstChild.style.transform = 'scale(1.2) rotate(30deg)'`,
		`a.firstChild.style.background = '#00f'`,
		`b.style.transform = 'rotate(-20deg)'`,
		`b.firstChild.style.background = '#00f'`,
		`c.firstChild.style.clipPath = 'inset(0 -60px 30px 0)'`,
		`c.firstChild.style.width = '40px'`,
		`c.firstChild.style.left = '-50px'`,
		`d.firstChild.style.transform = 'scale(1.1)'`,
		`d.firstChild.style.background = 'linear-gradient(90deg, #00f 10%, #fff)'`,
		`d.style.width = '70px'`,
		`e.style.position = 'static'`,
		`e.firstChild.firstChild.style.background = '#cc0'`,
		`f.firstChild.style.transform = 'translateX(-20px)'`,
		`f.style.borderRadius = '0'`,
	})
}

func TestShapeCommandClips(t *testing.T) {
	_, p := newTestPage(t)
	p.SetViewport(200, 70)
	loadHTML(t, p, `<!doctype html><style>body{margin:0;background:white}#box{position:absolute;left:8px;top:10px;background:black;height:40px}</style><div id=box></div>`)
	const half = "shape(from 0 0, hline to 50%, vline by 100%, hline to left, close)"
	for _, tc := range []struct {
		width       int
		shape, path string
	}{
		{100, half, "M0 0h50v40H0Z"},
		{100, "polygon(round 8px, 0 0, 50% 0, 50% 100%, 0 100%)", "M0 8A8 8 0 0 1 8 0H42A8 8 0 0 1 50 8V32A8 8 0 0 1 42 40H8A8 8 0 0 1 0 32Z"},
		{160, half, "M0 0h80v40H0Z"},
		{160, "shape(from 0 0, curve by 30px 0 with 10px 20px, smooth by 30px 0, curve to 90px 20px with 10px 0 from start / -5px 0 from end, smooth to 130px 10px with 120px 0, line to 130px 40px, hline to 0, close)",
			"M0 0Q10 20 30 0T60 0C70 0 85 20 90 20S120 0 130 10L130 40H0Z"},
		{100, "shape(from 0 0, arc to 50% 50% of 25% 50% cw, line to 50% 100%, hline to left, close)", "M0 0A25 20 0 0 1 50 20L50 40H0Z"},
	} {
		eval(t, p, fmt.Sprintf(`box.style.width="%dpx";box.style.clipPath=%q`, tc.width, tc.shape))
		got, err := p.ScreenshotImage(t.Context(), ScreenshotOptions{Scale: 1})
		if err != nil {
			t.Fatal(err)
		}
		eval(t, p, fmt.Sprintf(`box.style.clipPath="path('%s')"`, tc.path))
		want, err := p.ScreenshotImage(t.Context(), ScreenshotOptions{Scale: 1})
		if err != nil {
			t.Fatal(err)
		}
		if want.RGBAAt(12, 46).R != 0 || want.RGBAAt(8+tc.width-3, 46).R != 255 {
			t.Errorf("expected a partially clipped box with %s", tc.path)
		}
		if n, worst := diffRGBA(want, got, 0); n != 0 {
			t.Errorf("width %d, %s differs from %s in %d channels, worst %d", tc.width, tc.shape, tc.path, n, worst)
		}
	}
}

func TestPolygonClipHitTesting(t *testing.T) {
	_, p := newTestPage(t)
	p.SetViewport(160, 140)
	loadHTML(t, p, `<html><style>body{margin:0}#box{width:100px;height:80px;background:black}</style><div id=box></div>`)
	eval(t, p, `const hits = (...points) => points.map(([x,y])=>+(document.elementFromPoint(x,y)===box)).join("")`)
	for _, shape := range []string{
		"polygon(round 100px,0 0,100% 0,100% 100%,0 100%)",
		"polygon(evenodd round 100px,0 0,0 100%,100% 100%,100% 0)",
	} {
		expect(t, p, fmt.Sprintf(`box.style.clipPath=%q;hits([1,1],[15,15],[98,79],[50,2],[50,40])`, shape), "01011")
	}
	expect(t, p, `box.style.clipPath="polygon(round 12px,0 0,100% 0,100% 50%,50% 50%,50% 100%,0 100%)";hits([51,41],[63,52],[45,50],[0,0])`, "1010")
	expect(t, p, `box.style.clipPath="polygon(0 0,0 0,100% 0,100% 100%,0 100%)";hits([1,1],[50,40])`, "11")
	expect(t, p, `box.style.border="solid";box.style.borderWidth="10px 20px 6px 8px";box.style.clipPath="inset(0) half-border-box";hits([3,10],[5,6],[12,4],[117,80],[119,80],[90,94])`, "010100")
}

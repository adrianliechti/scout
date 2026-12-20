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

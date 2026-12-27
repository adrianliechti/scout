package browser

import (
	"fmt"
	"image/color"
	"testing"
)

// A group clips the HTML of a foreignObject and the SVG shapes painted
// over it alike. Google Search draws its icon this way, with the gradient
// extending past the clip so that the blur reaches the edge.
func TestSVGForeignObjectGroupClip(t *testing.T) {
	_, p := newTestPage(t)
	p.SetViewport(96, 96)
	loadHTML(t, p, `<!doctype html><style>body{margin:0;background:white}</style>
		<svg width="96" height="96" viewBox="0 0 48 48">
			<clipPath id="ring"><path clip-rule="evenodd" d="M20 0L40 20 20 40 0 20Z M20 10L30 20 20 30 10 20Z"/></clipPath>
			<filter id="blur"><feGaussianBlur stdDeviation="1"/></filter>
			<g transform="translate(4 4)" style="clip-path:url(#ring)">
				<foreignObject width="48" height="48" transform="translate(-4 -4)" style="filter:url(#blur)">
					<div style="width:100%;height:100%;background:conic-gradient(red,red,lime,red,red)"></div>
				</foreignObject>
				<rect x="20" y="16" width="24" height="8" fill="blue"/>
			</g>
		</svg>`)
	if got := eval(t, p, `[[16,16],[48,48],[48,14],[80,48]].map(([x,y])=>document.elementFromPoint(x,y).localName).join()`); got != "svg,svg,div,rect" {
		t.Errorf("hits in clipped group: %s", got)
	}
	white := color.RGBA{255, 255, 255, 255}
	red := color.RGBA{R: 255, A: 255}
	blue := color.RGBA{B: 255, A: 255}
	for _, scale := range []int{1, 2} {
		img, err := p.ScreenshotImage(t.Context(), ScreenshotOptions{Scale: float64(scale)})
		if err != nil {
			t.Fatal(err)
		}
		for _, pt := range []struct {
			x, y int
			want color.RGBA
		}{
			{16, 16, white}, // in the bounding box, outside the path
			{48, 48, white}, // hole
			{48, 14, red},   // gradient, in the group's coordinates
			{48, 24, red},
			{80, 48, blue}, // the shape over the gradient
		} {
			if got := img.RGBAAt(pt.x*scale, pt.y*scale); got != pt.want {
				t.Errorf("scale %d at %d,%d: got %v, want %v", scale, pt.x, pt.y, got, pt.want)
			}
		}
	}
}

// The referenced path can change independently of the drawing's layout.
func TestSVGForeignObjectClipChange(t *testing.T) {
	_, p := newTestPage(t)
	p.SetViewport(160, 80)
	loadHTML(t, p, `<!doctype html><style>body{margin:0;background:white}</style>
		<svg width="0" height="0" style="position:absolute">
			<clipPath id="cut"><circle id="disc" cx="20" cy="40" r="16"/></clipPath>
		</svg>
		<svg width="160" height="80">
			<clipPath id="half" clipPathUnits="objectBoundingBox"><rect width=".5" height="1"/></clipPath>
			<g clip-path="url(#cut)">
				<g clip-path="url(#half)">
					<foreignObject width="160" height="80"><div style="height:100%;background:red"></div></foreignObject>
				</g>
			</g>
		</svg>`)
	cp, w := p.NewCompositor(nil), newTestWindow(t)
	check := func(left, right bool) {
		t.Helper()
		f, err := cp.Frame(CompositeOptions{Scale: 1, Live: true})
		if err != nil {
			t.Fatal(err)
		}
		w.apply(f)
		img := w.compose(0, 0)
		for x, red := range map[int]bool{20: left, 72: right, 84: false} {
			want := color.RGBA{255, 255, 255, 255}
			if red {
				want = color.RGBA{R: 255, A: 255}
			}
			if c := img.RGBAAt(x, 40); c != want {
				t.Errorf("at x=%d: got %v, want %v", x, c, want)
			}
		}
	}
	check(true, false)
	eval(t, p, `disc.setAttribute("cx", "72")`)
	check(false, true)
	eval(t, p, `disc.remove()`)
	check(false, false)
}

// An effect can reference an SVG element that has no box, in a document
// with a drawing that shows HTML.
func TestEffectReferencesWithoutBox(t *testing.T) {
	for name, def := range map[string][2]string{
		"mask":     {`<mask id="r"><rect width="50" height="50" fill="#fff"/></mask>`, "mask:url(#r)"},
		"clipPath": {`<clipPath id="r"><rect width="50" height="50"/></clipPath>`, "clip-path:url(#r)"},
		"filter":   {`<filter id="r"><feGaussianBlur stdDeviation="2"/></filter>`, "filter:url(#r)"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, p := newTestPage(t)
			p.SetViewport(300, 300)
			loadHTML(t, p, fmt.Sprintf(`<!DOCTYPE html>
				<svg width="100" height="100"><foreignObject width="100" height="100"><p>text</p></foreignObject></svg>
				<svg width="0" height="0"><defs>%s</defs></svg>
				<div style="width:100px;height:100px;background:red;%s">a</div>`, def[0], def[1]))
			cp, w := p.NewCompositor(nil), newTestWindow(t)
			for {
				f, err := cp.Frame(CompositeOptions{Scale: 1})
				if err != nil {
					t.Fatal(err)
				}
				w.apply(f)
				if len(f.Tiles)+len(f.Contents) == 0 {
					break
				}
			}
			w.check(p, name)
			if p.Crashed() {
				t.Error("page crashed")
			}
		})
	}
}

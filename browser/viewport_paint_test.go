package browser

import (
	"fmt"
	"image"
	"image/color"
	"testing"
)

// Compare incremental scrolling, compositor tiles and a full repaint at
// both device scales. Also check colors independently of the paint path.
func checkViewportScroll(t *testing.T, p *Page, scrolls []image.Point, check func(*image.RGBA, int, image.Point)) {
	t.Helper()
	for _, scale := range []int{1, 2} {
		cp, w, r := p.NewCompositor(nil), newTestWindow(t), p.NewRenderer(nil)
		for _, at := range scrolls {
			scrollPage(t, p, float64(at.X), float64(at.Y))
			f, err := cp.Frame(CompositeOptions{Scale: float64(scale), TileSize: 128})
			if err != nil {
				t.Fatal(err)
			}
			w.apply(f)
			label := fmt.Sprintf("scale %d at %v", scale, at)
			w.check(p, label)
			rf, err := r.Render(RenderOptions{Scale: float64(scale)})
			if err != nil {
				t.Fatal(err)
			}
			want := w.compose(f.ScrollX, f.ScrollY)
			if n, worst := diffRGBA(want, rf.Image, 2); n != 0 {
				t.Errorf("%s: renderer and compositor differ in %d channels (worst %d)", label, n, worst)
			}
			check(rf.Image, scale, at)
		}
	}
}

func TestFixedBackgroundScroll(t *testing.T) {
	_, p := newTestPage(t)
	p.SetViewport(320, 200)
	loadHTML(t, p, `<!doctype html><style>
        html, section { background: linear-gradient(red 100px, blue 100px) fixed; }
        body { margin: 0; height: 1100px; }
        section { position: absolute; top: 40px; width: 80px; height: 960px; }
        .fixed { left: 80px; }
        .scroll { left: 160px; background-attachment: scroll; }
        .transform { transform: translateX(240px); }
    </style><section class=fixed></section><section class=scroll></section>
    <div class=transform><section></section></div>`)
	checkViewportScroll(t, p, []image.Point{{}, {Y: 60}, {Y: 160}, {Y: 652}, {Y: 12}}, func(im *image.RGBA, s int, at image.Point) {
		red, blue := color.RGBA{255, 0, 0, 255}, color.RGBA{0, 0, 255, 255}
		for _, x := range []int{20, 100, 180, 260} {
			for _, y := range []int{70, 120, 170} {
				pos := y
				if x >= 160 {
					pos += at.Y - 40
				}
				want := red
				if pos >= 100 {
					want = blue
				}
				if c := im.RGBAAt(x*s, y*s); c != want {
					t.Errorf("scale %d, y offset %d: (%d,%d) = %v, want %v", s, at.Y, x, y, c, want)
				}
			}
		}
	})
}

func TestRootScrollbarGutter(t *testing.T) {
	_, p := newTestPage(t)
	p.SetViewport(320, 200)
	loadHTML(t, p, `<!doctype html><style>
        html {scrollbar-gutter:stable}
        body {margin:0}
        #pinned {position:fixed;inset:0}
        #units {width:100vw}
    </style><div id=pinned></div><div id=units></div>`)
	const sizes = `[innerWidth,document.documentElement.clientWidth,document.body.offsetWidth,pinned.offsetLeft,pinned.offsetWidth,units.offsetWidth].join()`
	expect(t, p, sizes, "320,320,305,0,305,320")
	eval(t, p, `document.documentElement.style.scrollbarGutter="both-edges stable"`)
	expect(t, p, `getComputedStyle(document.documentElement).scrollbarGutter`, "stable both-edges")
	expect(t, p, sizes, "320,320,290,15,290,320")
	eval(t, p, `document.documentElement.style.scrollbarWidth="thin"`)
	expect(t, p, sizes, "320,320,298,11,298,320")
	eval(t, p, `document.documentElement.style.scrollbarWidth="none"`)
	expect(t, p, sizes, "320,320,320,0,320,320")
	expect(t, p, `CSS.supports("scrollbar-gutter", "both-edges")`, "false")
}

func TestRootScrollbarGutterCustom(t *testing.T) {
	_, p := newTestPage(t)
	p.SetViewport(320, 200)
	for _, tc := range []struct{ root, bar, want string }{
		{"", "width:12px", "308,0"},
		{"", "width:1.5em", "302,0"},
		{"", "width:12px;min-width:24px", "296,0"},
		{"", "max-width:5px", "315,0"},
		{"", "display:none", "320,0"},
		{"scrollbar-width:thin", "display:none", "309,0"},
		{"scrollbar-width:none", "width:12px", "320,0"},
		{"writing-mode:vertical-rl", "width:12px;height:8px", "0,192"},
	} {
		t.Run(tc.root+"/"+tc.bar, func(t *testing.T) {
			loadHTML(t, p, `<!doctype html><style>
                html {font-size:12px;scrollbar-gutter:stable;`+tc.root+`}
                html::-webkit-scrollbar {`+tc.bar+`}
                body {margin:0}
            </style><body>`)
			expect(t, p, `[document.body.offsetWidth,document.body.offsetHeight].join()`, tc.want)
		})
	}
}

func TestRootScrollbarGutterScroll(t *testing.T) {
	_, p := newTestPage(t)
	p.SetViewport(320, 200)
	loadHTML(t, p, `<!doctype html><style>
        html {scrollbar-gutter:stable both-edges; background:white}
        body {width:640px; height:900px; margin:0; background:blue}
        #target {position:absolute;left:220px;top:60px;width:20px;height:20px}
    </style><div id=target></div>`)
	eval(t, p, `target.scrollIntoView({inline:"start",block:"start"})`)
	expect(t, p, `[scrollX,scrollY,target.getBoundingClientRect().left].join()`, "220,60,15")
	eval(t, p, "scrollTo(999,999)")
	expect(t, p, `[scrollX,scrollY].join()`, "350,700")
	checkViewportScroll(t, p, []image.Point{{}, {X: 220, Y: 60}, {X: 220, Y: 300}, {X: 350, Y: 700}, {}}, func(im *image.RGBA, s int, at image.Point) {
		for _, x := range []int{0, 14, 15, 304, 305, 319} {
			want := color.RGBA{0, 0, 255, 255}
			if x < 15 || x >= 305 {
				want = color.RGBA{255, 255, 255, 255}
			}
			if got := im.RGBAAt(x*s, 80*s); got != want {
				t.Errorf("scale %d, scroll %v, column %d: %v, want %v", s, at, x, got, want)
			}
		}
	})
}

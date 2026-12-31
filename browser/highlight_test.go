package browser

import (
	"fmt"
	"image/color"
	"slices"
	"strings"
	"testing"
	"time"
)

// highlightPage has text in all kinds of layers and effects.
func highlightPage() string {
	var b strings.Builder
	b.WriteString(`<!DOCTYPE html><html><head><style>
body { margin: 0; font: 14px sans-serif } p { margin: 0; padding: 8px; height: 24px; border-bottom: 1px solid #ccc }
.bar { position: sticky; top: 0; height: 30px; background: #234; color: white; z-index: 2 }
.menu { position: fixed; left: 220px; top: 60px; width: 120px; height: 60px; background: #e33 }
.glass { position: fixed; left: 220px; top: 150px; width: 120px; height: 60px; backdrop-filter: blur(3px) }
#fx { filter: blur(2px) } #op { opacity: .5 } #tr { transform: rotate(4deg); width: 200px }
#sel::selection { background: #fc0; color: #c00 } #no { user-select: none }
</style></head><body><div class=bar>Bar text</div><div class=menu>Menu text</div><div class=glass></div>
<p id=fx>blurred text</p><p id=op>translucent text</p><p id=tr>turned text</p><p id=sel>own colours <b>bold</b></p><p id=no>not selectable</p>
<p id=im>an <img width=20 height=16 src="data:image/svg+xml,<svg xmlns='http://www.w3.org/2000/svg'><rect width='20' height='20' fill='green'/></svg>"> image <input value=field size=5> end</p>
<p id=ce contenteditable>editable</p>`)
	for i := range 40 {
		fmt.Fprintf(&b, "<p id=p%d>Paragraph %d</p>", i, i)
	}
	return b.String()
}

// highlightSteps are selections made one after the other.
var highlightSteps = []string{
	`getSelection().setBaseAndExtent(p0.firstChild, 2, p1.firstChild, 5)`,
	`getSelection().extend(p2.firstChild, 3)`,
	`getSelection().extend(p1.firstChild, 1)`,
	`getSelection().setBaseAndExtent(fx.firstChild, 3, sel.lastChild.firstChild, 2)`,
	`getSelection().extend(im.lastChild, 2)`,
	`getSelection().extend(tr.firstChild, 4)`,
	`getSelection().selectAllChildren(document.querySelector('.menu'))`,
	`getSelection().selectAllChildren(document.querySelector('.bar'))`,
	`getSelection().selectAllChildren(document.body)`,
	`scrollTo(0, 90)`,
	`getSelection().setBaseAndExtent(p1.firstChild, 0, p4.firstChild, 5); scrollTo(0, 133)`,
	`getSelection().removeAllRanges()`,
}

// TestHighlightFrames changes the selection and checks that the frames,
// which repaint only what shows otherwise, are what a screenshot shows.
func TestHighlightFrames(t *testing.T) {
	for _, scale := range []float64{1, 2} {
		t.Run(fmt.Sprint(scale), func(t *testing.T) {
			_, p := newTestPage(t)
			p.SetViewport(400, 300)
			loadHTML(t, p, highlightPage())
			cp, r := p.NewCompositor(nil), p.NewRenderer(nil)
			w := newTestWindow(t)
			frame := func(name string) (tiles int) {
				t.Helper()
				for {
					f, err := cp.Frame(CompositeOptions{Scale: scale, TileSize: 128})
					if err != nil {
						t.Fatal(err)
					}
					n, _ := w.apply(f)
					if tiles += n; !f.More {
						break
					}
				}
				w.check(p, name)
				f, err := r.Render(RenderOptions{Scale: 1})
				if err != nil {
					t.Fatal(err)
				}
				got := *f.Image
				got.Pix = slices.Clone(got.Pix)
				full := renderFull(t, r)
				if n, worst := diffRGBA(&got, full.Image, 2); n > 0 {
					t.Errorf("%s: %d channels of the frame differ from a full one (worst %d)", name, n, worst)
				}
				return tiles
			}
			frame("first")
			for _, s := range highlightSteps {
				eval(t, p, s)
				frame(s)
			}
			// one paragraph: not the whole page
			eval(t, p, `scrollTo(0, 0); getSelection().setBaseAndExtent(p0.firstChild, 0, p0.firstChild, 2)`)
			frame("before")
			eval(t, p, `getSelection().extend(p0.firstChild, 5)`)
			if n := frame("a few characters"); n > 4 {
				t.Errorf("a few characters more selected repainted %d tiles", n)
			}
		})
	}
}

// TestHighlightColors checks what a selection paints.
func TestHighlightColors(t *testing.T) {
	_, p := newTestPage(t)
	p.SetViewport(400, 300)
	loadHTML(t, p, `<!DOCTYPE html><style>body{margin:0;font:20px/40px Arial}p{margin:0}#b::selection{background:rgb(255,204,0)}</style>
<p id=a>first line</p><p id=b>second</p><p id=c>third</p>`)
	at := func(sel string, x, y int) color.RGBA {
		t.Helper()
		eval(t, p, "getSelection()."+sel)
		return renderFull(t, p.NewRenderer(nil)).Image.RGBAAt(x, y)
	}
	white, blue, yellow := color.RGBA{255, 255, 255, 255}, color.RGBA{171, 207, 255, 255}, color.RGBA{255, 204, 0, 255}
	for _, tc := range []struct {
		name string
		x, y int
		want color.RGBA
	}{
		{"above the first line's text", 40, 2, blue}, // (the whole line's height)
		{"the space of a selected line break", 72, 20, blue},
		{"beyond it", 80, 20, white},
		{"::selection", 20, 42, yellow},
		{"not selected", 38, 82, white},
	} {
		if got := at("setBaseAndExtent(a.firstChild, 0, c.firstChild, 2)", tc.x, tc.y); got != tc.want {
			t.Errorf("%s: %v, want %v", tc.name, got, tc.want)
		}
	}
	if got := at("setBaseAndExtent(a.firstChild, 0, a.firstChild, 5)", 2, 2); got != blue {
		t.Errorf("within one text: %v, want %v", got, blue)
	}
	if got := at("removeAllRanges()", 40, 2); got != white {
		t.Errorf("no selection: %v", got)
	}
}

// TestSelectionAutoscroll drags a selection to the edge of its scroller
// and beyond, which scrolls (Chrome's zone is 20px wide).
func TestSelectionAutoscroll(t *testing.T) {
	_, p := newTestPage(t)
	p.SetViewport(600, 400)
	var b strings.Builder
	b.WriteString(`<!DOCTYPE html><style>body{margin:8px;font:16px Arial}p{margin:0;line-height:20px}#box{height:200px;overflow:auto;border:1px solid}</style><div id=box>`)
	for i := range 40 {
		fmt.Fprintf(&b, "<p id=b%d>b line %d</p>", i, i)
	}
	b.WriteString("</div>")
	for i := range 60 {
		fmt.Fprintf(&b, "<p id=a%d>a line %d</p>", i, i)
	}
	loadHTML(t, p, b.String())
	m := &testMouse{t: t, p: p}
	state := func() string {
		s := ""
		_ = p.Do(func(c *Context) {
			s = evalString(t, c, "[scrollY, box.scrollTop, getSelection().focusNode?.parentNode.id].join()")
		})
		return s
	}
	wait := func(want string) {
		t.Helper()
		got := ""
		for range 300 {
			if got = state(); got == want {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Errorf("scrolled to %s, want %s", got, want)
	}
	drag := func(x, y, tx, ty float64) {
		m.event("mousePressed", x, y, MouseInit{Buttons: 1, ClickCount: 1})
		m.event("mouseMoved", tx, ty, MouseInit{Buttons: 1})
	}
	up := func() { m.event("mouseReleased", m.x, m.y, MouseInit{ClickCount: 1}) }
	drag(9, 19, 100, 180) // short of the zone
	time.Sleep(60 * time.Millisecond)
	if got := state(); got != "0,0,b8" {
		t.Errorf("a drag that stays inside scrolled: %s", got)
	}
	m.event("mouseMoved", 100, 205, MouseInit{Buttons: 1})
	wait("0,600,b39") // the box, to its end
	up()
	drag(9, 300, 100, 430)
	wait("1018,600,a59") // the page
	up()
	time.Sleep(60 * time.Millisecond)
	eval(t, p, "scrollTo(0, 500)")
	time.Sleep(60 * time.Millisecond)
	if got := state(); got != "500,600,a59" {
		t.Errorf("after the release: %s", got)
	}
}

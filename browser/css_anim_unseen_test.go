package browser

import (
	"context"
	"fmt"
	"image"
	"math"
	"math/rand/v2"
	"strings"
	"testing"
	"time"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/layout"
	"github.com/adrianliechti/scout/paint"
)

// animSamples runs frames of p for a while and returns how many samples each
// element's animations took, by ID.
func animSamples(t *testing.T, p *Page, ids ...string) map[string]int {
	t.Helper()
	got := map[string]int{}
	last := map[string]uint64{}
	for range 12 {
		_ = p.Do(func(c *Context) {
			c.layoutTree()
			for _, id := range ids {
				if ae := c.css.anim.elems[cssStyleKey{n: findByID(c.doc, id)}]; ae != nil && ae.sig != last[id] {
					last[id] = ae.sig
					got[id]++
				}
			}
		})
		time.Sleep(20 * time.Millisecond)
	}
	return got
}

// Endless animations that nobody sees leave the styles behind, until they
// come into view or something reads them.
func TestAnimationUnseen(t *testing.T) {
	_, p := newTestPage(t)
	p.SetViewport(800, 600)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	if err := p.SetContent(ctx, `<!doctype html><style>
body { margin: 0; height: 9000px; position: relative }
div { width: 50px; height: 50px }
@keyframes fade { from { opacity: 1; content: 'x' } to { opacity: 0; content: 'x' } }
@keyframes fade2 { from { opacity: 1 } to { opacity: 0 } }
@keyframes slide { from { transform: translateX(-3000px) } to { transform: translateX(3000px) } }
@keyframes grow { from { width: 50px } to { width: 100px } }
.f { animation: fade 7s infinite alternate linear } .s { animation: slide 7s infinite linear }
#below { position: absolute; top: 3000px }
#once { position: absolute; top: 3000px; animation: fade2 60s linear }
#grows { position: absolute; top: 3000px; animation: grow 7s infinite linear }
#clear { opacity: 0 } #clip { overflow: hidden; height: 0 } #out { position: absolute; top: 100px; left: 100px }
#strip { position: absolute; top: 2500px; overflow: hidden }
#wide { position: absolute; top: 200px; width: 800px; overflow: hidden }
#far { position: absolute; top: 5000px } #back { position: absolute; top: -4900px }
#hid { visibility: hidden }
</style><div id=seen class=f></div><div id=below class=f></div><div id=once></div><div id=grows></div>
<div id=clear><div id=clear2 class=f></div></div><div id=clip><div id=clip2 class=f></div><div id=clip3 class=f><div id=out></div></div></div>
<div id=strip><div id=strip2 class=s></div></div><div id=wide><div id=wide2 class=s></div></div>
<div id=far class=f><div id=back></div></div><div id=hid class=f></div>`); err != nil {
		t.Fatal(err)
	}
	got := animSamples(t, p, "seen", "below", "once", "grows", "clear2", "clip2", "clip3", "strip2", "wide2", "far", "hid")
	for id, moves := range map[string]bool{"seen": true, "below": false, "once": true, "grows": true, "clear2": false, "clip2": false, "clip3": true,
		"strip2": false, "wide2": true, "far": true, "hid": false} {
		if n := got[id]; moves && n < 5 || !moves && n > 2 {
			t.Errorf("#%s took %d samples", id, n)
		}
	}

	// a script reads the present values
	read := func(js string) string { return eval(t, p, js) }
	if g := read(`(() => { const s = +getComputedStyle(seen).opacity, b = +getComputedStyle(below).opacity, c = +getComputedStyle(clear2).opacity;
return Math.abs(s - b) < .02 && Math.abs(s - c) < .02 ? 'same' : [s, b, c].join() })()`); g != "same" {
		t.Errorf("the opacities read are %s", g)
	}
	if g := read(`(() => { const a = wide2.getBoundingClientRect().left - wide.getBoundingClientRect().left, b = strip2.getBoundingClientRect().left - strip.getBoundingClientRect().left;
return Math.abs(a - b) < 30 ? 'same' : [a, b].join() })()`); g != "same" {
		t.Errorf("the positions read are %s", g)
	}

	// what scrolls into view goes on
	read(`scrollTo(0, 2450)`)
	got = animSamples(t, p, "seen", "below", "strip2")
	if got["seen"] > 2 || got["below"] < 5 || got["strip2"] < 5 {
		t.Errorf("after scrolling: %v samples", got)
	}
	read(`scrollTo(0, 0); clear.style.opacity = 1`)
	time.Sleep(unseenRest)
	if got = animSamples(t, p, "clear2"); got["clear2"] < 5 {
		t.Errorf("shown: %v samples", got)
	}
}

// Animated borders turn the angle of a gradient with a custom property. It
// can rest like the background it paints, but not where it may change the
// layout or another element.
func TestAnimationUnseenVariables(t *testing.T) {
	_, p := newTestPage(t)
	p.SetViewport(800, 600)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	if err := p.SetContent(ctx, `<!doctype html><style>
@property --own { syntax: '<angle>'; inherits: false; initial-value: 0deg }
@property --size { syntax: '<length>'; inherits: false; initial-value: 0px }
@property --shared { syntax: '<angle>'; inherits: true; initial-value: 0deg }
body { margin: 0; height: 9000px }
div { width: 50px; height: 50px }
@keyframes own { to { --own: 360deg } }
@keyframes size { to { --size: 100px } }
@keyframes shared { to { --shared: 360deg } }
.own { animation: own 7s infinite linear } .size { animation: size 7s infinite linear } .shared { animation: shared 7s infinite linear }
.paint { background: conic-gradient(from var(--own), red, blue) }
.far { position: absolute; top: 3000px }
</style><div id=seen class="own paint"></div><div id=below class="own paint far"></div>
<div id=wide class="size far" style="width: calc(50px + var(--size))"></div>
<div id=chain class="own far" style="--other: var(--own); background: conic-gradient(from var(--other), red, blue)"></div>
<div id=all class="shared far"><div style="rotate: var(--shared)"></div></div>
<div id=given class="own paint far"><div style="--own: inherit; rotate: var(--own)"></div></div>`); err != nil {
		t.Fatal(err)
	}
	got := animSamples(t, p, "seen", "below", "wide", "chain", "all", "given")
	for id, moves := range map[string]bool{"seen": true, "below": false, "wide": true, "chain": true, "all": true, "given": true} {
		if n := got[id]; moves && n < 5 || !moves && n > 2 {
			t.Errorf("#%s took %d samples", id, n)
		}
	}
	// a script reads the present values
	if g := eval(t, p, `(() => { const v = e => parseFloat(getComputedStyle(e).getPropertyValue('--own')), a = v(seen), b = v(below);
return a > 0 && Math.abs(a - b) < 5 ? 'same' : [a, b].join() })()`); g != "same" {
		t.Errorf("the angles read are %s", g)
	}
	// they rest between frames that cost much, as other endless ones do
	_ = p.Do(func(c *Context) { c.page.frameCost = 1000 })
	if got = animSamples(t, p, "seen", "wide"); got["seen"] > 6 || got["wide"] < 7 {
		t.Errorf("with expensive frames: %v samples", got)
	}
}

// An animation or transition that only a style attribute in the page's HTML
// declares runs.
func TestAnimationInStyleAttribute(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	if err := p.SetContent(ctx, `<!doctype html><style>@keyframes a { from { opacity: .5 } to { opacity: .2 } }</style>
<div id=x style='animation: a 90s infinite'></div>`); err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond)
	if g := eval(t, p, `getComputedStyle(x).opacity < .51`); g != "true" {
		t.Errorf("the animation doesn't run: opacity %s", eval(t, p, `getComputedStyle(x).opacity`))
	}
	if err := p.SetContent(ctx, `<!doctype html><svg><g id=y style='opacity: 1; transition: opacity 90s'></g></svg>`); err != nil {
		t.Fatal(err)
	}
	if g := eval(t, p, `getComputedStyle(y).opacity; y.style.opacity = 0; getComputedStyle(y).opacity > .9`); g != "true" {
		t.Errorf("the transition doesn't run: opacity %s", eval(t, p, `getComputedStyle(y).opacity`))
	}
}

// A caret that blinks (steps) is restyled when it blinks.
func TestAnimationSteps(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	if err := p.SetContent(ctx, `<!doctype html><style>@keyframes blink { 0%, 49% { opacity: 1 } 50%, to { opacity: 0 } }
#c { width: 2px; height: 20px; background: red; animation: blink 200s infinite steps(1) }</style><div id=c>x</div>`); err != nil {
		t.Fatal(err)
	}
	var es []*cssElemStyle
	for range 5 {
		_ = p.Do(func(c *Context) { es = append(es, c.cssStyleOf(findByID(c.doc, "c"), "")) })
		time.Sleep(20 * time.Millisecond)
	}
	for _, e := range es[1:] {
		if e != es[0] {
			t.Fatal("restyled though its opacity stays")
		}
	}
}

// Whatever cssUnseen says is out of view paints nothing in view.
func TestAnimationUnseenRandom(t *testing.T) {
	_, p := newTestPage(t)
	p.SetViewport(800, 600)
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Second)
	defer cancel()
	seeds := uint64(150)
	if testing.Short() {
		seeds = 40
	}
	left, seen := 0, 0
	for seed := uint64(1); seed <= seeds; seed++ {
		r := rand.New(rand.NewPCG(seed, 5))
		pick := func(vs ...string) string { return vs[r.IntN(len(vs))] }
		num := func() string { return fmt.Sprint(r.IntN(1600) - 500) }
		var sb strings.Builder
		sb.WriteString(`<!doctype html><style>body { margin: 0 } div, span { width: 120px; height: 90px; background: #abc }
@keyframes a { from { opacity: 1 } to { opacity: .2 } } @keyframes b { from { rotate: 0deg } to { rotate: 1deg } } @keyframes c { from { box-shadow: 0 0 9px red } to { box-shadow: 0 0 60px red } }</style>`)
		var tree func(depth int)
		tree = func(depth int) {
			for range 1 + r.IntN(3) {
				tag := pick("div", "div", "div", "span")
				fmt.Fprintf(&sb, "<%s style='", tag)
				if r.IntN(3) == 0 {
					fmt.Fprintf(&sb, "position: %s; left: %spx; top: %spx;", pick("absolute", "fixed", "relative", "sticky"), num(), num())
				}
				if r.IntN(4) == 0 {
					sb.WriteString("overflow: " + pick("hidden", "clip", "auto") + ";")
				}
				if r.IntN(6) == 0 {
					sb.WriteString("transform: " + pick("translateX("+num()+"px)", "scale(.5)", "rotate(30deg)") + ";")
				}
				if r.IntN(8) == 0 {
					sb.WriteString("opacity: " + pick("0", ".5") + ";")
				}
				if r.IntN(8) == 0 {
					sb.WriteString("visibility: " + pick("hidden", "visible") + ";")
				}
				if r.IntN(8) == 0 {
					sb.WriteString("margin-left: " + num() + "px;")
				}
				if r.IntN(3) == 0 {
					sb.WriteString("animation: " + pick("a", "b", "c") + " 9s infinite")
				}
				sb.WriteString("'>")
				if depth < 5 {
					tree(depth + 1)
				}
				if r.IntN(3) == 0 {
					sb.WriteString("text")
				}
				fmt.Fprintf(&sb, "</%s>", tag)
			}
		}
		tree(0)
		if err := p.SetContent(ctx, sb.String()); err != nil {
			t.Fatal(err)
		}
		_ = p.Do(func(c *Context) { c.ScrollViewportTo(0, float64(r.IntN(500))) })
		_ = p.Do(func(c *Context) { c.layoutTree() })
		time.Sleep(20 * time.Millisecond)
		_ = p.Do(func(c *Context) {
			c.cssValidateCache()
			tree := c.layoutTree()
			sx, sy := c.windowScroll()
			list := tree.DisplayList()
			view := image.Rect(0, 0, 800, 600).Add(image.Pt(int(sx), int(sy)))
			within := map[*html.Node]bool{}
			for k, ae := range c.css.anim.elems {
				if ae.behind {
					within[k.n] = true
					left++
				} else {
					seen++
				}
			}
			for _, a := range paint.ItemAreas(tree, paint.Options{ScrollX: sx, ScrollY: sy, Scale: 1, Clip: layout.Rect{W: 1, H: 1}}) {
				// (areas have a pixel around them)
				if a.Alpha == 0 || a.Area.Inset(1).Intersect(view).Empty() {
					continue
				}
				it := &list[a.Index]
				if it.Box == nil || it.Box.Style != nil && it.Box.Style.Visibility != layout.Visible {
					continue
				}
				for b := it.Box; b != nil; b = b.Parent {
					if b.Node != nil && within[b.Node] {
						t.Errorf("seed %d: %s paints in view (%v, scrolled to %v): %s", seed, b.Node.Data, a.Area, math.Round(sy), attr(b.Node, "style"))
						return
					}
				}
			}
		})
		if t.Failed() {
			t.Fatal(sb.String())
		}
	}
	t.Logf("%d elements left behind, %d not", left, seen)
	if left < int(seeds)/2 {
		t.Errorf("only %d elements left behind, %d not", left, seen)
	}
}

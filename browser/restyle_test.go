package browser

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/layout"
)

// Restyling the layout (layout.go lyRestyle): changes of styles that only
// painting reads keep the layout and give a copy of the tree with the new
// styles; the others lay the document out again.

// layoutCounts returns how many layouts were computed and restyled.
func layoutCounts(c *Context) (layouts, restyles int) {
	ly := c.lyState()
	return ly.layouts, ly.restyles
}

// sameAsFresh reports whether the page painted from its current layout
// is the page painted from a layout computed anew.
func sameAsFresh(t *testing.T, c *Context) bool {
	t.Helper()
	a, err := c.screenshot(ScreenshotOptions{Scale: 1}, nil)
	if err != nil {
		t.Fatal(err)
	}
	c.layoutCache = nil
	c.lyState().full = true // the incremental pass could reuse the same boxes
	b, err := c.screenshot(ScreenshotOptions{Scale: 1}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return a.Bounds() == b.Bounds() && bytes.Equal(a.Pix, b.Pix)
}

func TestLayoutRestyledSplitInline(t *testing.T) {
	_, p := newTestPage(t)
	loadHTML(t, p, `<!doctype html><style>
		span::before, span::after { content:"generated"; display:block; border:1px solid }
	</style><p>one <span id=split>two</span> three</p>`)
	if err := p.Do(func(c *Context) {
		n := findByID(c.doc, "split")
		if got := len(c.layoutTree().Boxes(n)); got != 3 {
			t.Errorf("got %d pieces of the inline, want 3", got)
		}
		before, _ := layoutCounts(c)
		if _, err := c.Evaluate(`split.style.color = "green"`); err != nil {
			t.Error(err)
		}
		tree := c.layoutTree()
		for _, name := range []string{"before", "after"} {
			b := tree.PseudoBox(n, name)
			if b == nil || b.Style.Color.G != 128 || len(b.Children) != 1 || b.Children[0].Style.Color.G != 128 {
				t.Errorf("::%s or its generated text did not change color", name)
			}
		}
		if after, _ := layoutCounts(c); after != before {
			t.Error("a color change recomputed the layout")
		}
		if !sameAsFresh(t, c) {
			t.Error("paint differs from a new layout")
		}
	}); err != nil {
		t.Fatal(err)
	}
}

// hoverOver moves the mouse to the middle of the element of id.
func hoverOver(c *Context, id string) {
	x, y, w, h := c.Box(findByID(c.doc, id))
	c.MouseEvent("mouseMoved", MouseInit{X: x + w/2, Y: y + h/2})
}

const restyleHoverPage = `<!DOCTYPE html><style>
body { margin: 0; font: 16px Arial }
a { color: blue }
a:hover { color: red; background: yellow }
.card { padding: 10px; border: 1px solid gray; margin: 4px }
.card:hover .title { text-decoration: underline; color: green }
input:hover + .btn { outline: 2px solid orange }
.s1:hover + .s2 ~ .s3 { color: purple }
.grow { width: 100px; height: 20px; background: #ccc }
.grow:hover { width: 300px }
.nav .menu { display: none }
.nav:hover .menu { display: block }
.tip:hover::after { content: " (tip)" }
.spin { display: inline-block; width: 50px; height: 20px; background: red; transform: rotate(0deg) }
.spin:hover { transform: rotate(30deg) }
</style>
<p><a id=a1 href=#>first link</a> text</p>
<p><a id=a2 href=#>second link</a> text</p>
<div class=card id=card><div class=title id=title>Title</div><div>body</div></div>
<div><input id=in><span class=btn id=btn>button</span></div>
<div><span class=s1 id=s1>one</span> <span class=s2>two</span> <span class=s3 id=s3>three</span></div>
<div class=grow id=grow></div>
<div class=nav id=nav>nav<div class=menu id=menu>menu</div></div>
<div><span class=tip id=tip>tip</span></div>
<div><span class=spin id=spin></span></div>`

// TestLayoutRestyledOnHover checks that :hover styles that change only
// what painting reads keep the layout (no layout.Layout), with the new
// styles painted as a new layout paints them, and that the others lay
// the document out again.
func TestLayoutRestyledOnHover(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := p.SetContent(ctx, restyleHoverPage); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		hover    string
		relayout bool
		check    string // a script true once the styles changed
	}{
		{"a1", false, `getComputedStyle(a1).color == 'rgb(255, 0, 0)'`},
		{"a2", false, `getComputedStyle(a1).color == 'rgb(0, 0, 255)' && getComputedStyle(a2).color == 'rgb(255, 0, 0)'`},
		{"title", false, `getComputedStyle(title).color == 'rgb(0, 128, 0)' && getComputedStyle(a2).color == 'rgb(0, 0, 255)'`},
		{"in", false, `getComputedStyle(btn).outlineStyle == 'solid'`},
		{"s1", false, `getComputedStyle(s3).color == 'rgb(128, 0, 128)' && getComputedStyle(btn).outlineStyle == 'none'`},
		{"spin", false, `getComputedStyle(spin).transform != 'matrix(1, 0, 0, 1, 0, 0)'`},
		{"grow", true, `grow.offsetWidth == 300`},
		{"nav", true, `menu.offsetHeight > 0`},
		{"tip", true, `getComputedStyle(tip, '::after').content == '" (tip)"'`},
		{"a1", true, `menu.offsetHeight == 0 && grow.offsetWidth == 100`}, // (tip::after goes)
	} {
		var rect0 rect
		p.Do(func(c *Context) {
			c.layoutTree()
			if tc.hover == "spin" {
				rect0 = c.box(findByID(c.doc, "spin"))
			}
			old := c.layoutTree()
			snap := snapBoxes(old)
			l0, r0 := layoutCounts(c)
			hoverOver(c, tc.hover)
			tree := c.layoutTree()
			l1, r1 := layoutCounts(c)
			if relaid := l1 > l0; relaid != tc.relayout {
				t.Errorf("hover %s: laid out again = %v (%d layouts, %d restyles), want %v", tc.hover, relaid, l1-l0, r1-r0, tc.relayout)
			}
			if !tc.relayout {
				if tree == old {
					t.Errorf("hover %s: the layout tree is the old one", tc.hover)
				}
				checkRestyledTree(t, tc.hover, snap, tree)
			}
			if tc.hover == "spin" {
				if r := c.box(findByID(c.doc, "spin")); r.w <= rect0.w {
					t.Errorf("hover spin: rotated box %v, not wider than %v", r, rect0)
				}
			}
			if !sameAsFresh(t, c) {
				t.Errorf("hover %s: the restyled layout paints otherwise than a new one", tc.hover)
			}
		})
		if got := eval(t, p, tc.check); got != "true" {
			t.Errorf("hover %s: %s = %s", tc.hover, tc.check, got)
		}
	}
}

// checkRestyledTree checks that a restyled tree has the geometry of the
// old one, and new style pointers only where the styles changed.
// boxSnap is what checkRestyledTree compares of a layout's boxes: a
// layout restyled in place shares its boxes with the one before.
type boxSnap struct {
	node   *html.Node
	style  *layout.Style
	border layout.Rect
}

func snapBoxes(tree *layout.Tree) []boxSnap {
	var out []boxSnap
	tree.Root.Walk(func(x *layout.Box) bool {
		out = append(out, boxSnap{x.Node, x.Style, x.BorderBox()})
		return true
	})
	return out
}

func checkRestyledTree(t *testing.T, name string, a []boxSnap, tree *layout.Tree) {
	t.Helper()
	b := snapBoxes(tree)
	if len(a) != len(b) {
		t.Errorf("%s: %d boxes, were %d", name, len(b), len(a))
		return
	}
	changed := 0
	for i := range a {
		if a[i].border != b[i].border || a[i].node != b[i].node {
			t.Errorf("%s: box %d moved or changed: %v, was %v", name, i, b[i].border, a[i].border)
		}
		if a[i].style != b[i].style {
			changed++
			if a[i].style.Equal(b[i].style) {
				t.Errorf("%s: box %d has a new style pointer for an equal style", name, i)
			}
		}
	}
	if changed == 0 || changed == len(a) {
		t.Errorf("%s: %d of %d boxes have new styles", name, changed, len(a))
	}
}

// TestLayoutRestyledByEffects checks that transitions and animations of
// what painting reads keep the layout as they run, and that those of
// what layout reads lay out again.
func TestLayoutRestyledByEffects(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	src := `<!DOCTYPE html><style>
body { margin: 0 }
.t { color: rgb(255, 0, 0); transition: color 2s linear }
.t.on { color: rgb(0, 0, 255) }
.w { width: 10px; height: 10px; background: blue; transition: width 2s linear }
.w.on { width: 200px }
@keyframes pulse { from { opacity: 1; transform: scale(1) } to { opacity: 0.2; transform: scale(1.5) } }
.dot { width: 10px; height: 10px; background: red; animation: pulse 300ms infinite }
</style>
<div class=t id=t>text</div><div class=w id=w></div><div class=dot id=dot></div>`
	if err := p.SetContent(ctx, src); err != nil {
		t.Fatal(err)
	}
	// frames: the layout at a later frame time
	frames := func(n int) (layouts, restyles int, values []string) {
		var l0, r0 int
		var prev []boxSnap
		p.Do(func(c *Context) { prev = snapBoxes(c.layoutTree()); l0, r0 = layoutCounts(c) })
		for range n {
			time.Sleep(40 * time.Millisecond)
			p.Do(func(c *Context) {
				tree := c.layoutTree() // at this task's frame time
				if l, _ := layoutCounts(c); l == l0 {
					checkRestyledTree(t, "frame", prev, tree)
				}
				prev = snapBoxes(tree)
				v, _ := c.Evaluate(`getComputedStyle(t).color + ' ' + getComputedStyle(dot).opacity`)
				values = append(values, v.String())
			})
		}
		p.Do(func(c *Context) {
			l, r := layoutCounts(c)
			layouts, restyles = l-l0, r-r0
			if !sameAsFresh(t, c) {
				t.Error("the restyled layout paints otherwise than a new one")
			}
		})
		return
	}
	// an infinite animation of opacity and transform
	if l, r, v := frames(4); l != 0 || r < 3 || v[0] == v[len(v)-1] {
		t.Errorf("animation: %d layouts, %d restyles, values %q; want no layout, a restyle a frame", l, r, v)
	}
	// a color transition
	eval(t, p, `t.classList.add('on')`)
	if l, r, v := frames(4); l != 0 || r < 3 || v[0] == v[len(v)-1] {
		t.Errorf("color transition: %d layouts, %d restyles, values %q; want no layout", l, r, v)
	}
	// a width transition lays out at each frame
	eval(t, p, `w.classList.add('on')`)
	if l, _, _ := frames(3); l < 3 {
		t.Errorf("width transition: %d layouts in 3 frames", l)
	}
	if got := eval(t, p, `w.offsetWidth > 10 && w.offsetWidth < 200`); got != "true" {
		t.Errorf("width transition: offsetWidth not between its ends")
	}
}

// TestLayoutRestyledOnStyleMutation checks that changes of class and
// style attributes that change only what painting reads keep the layout,
// and that the others, and other attributes, lay out again.
func TestLayoutRestyledOnStyleMutation(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	src := `<!DOCTYPE html><style>
body { margin: 0 }
.hi { background: yellow; color: red }
#box.wide { width: 300px }
#box { width: 100px; height: 20px; transform: translateX(0) }
</style>
<div id=box>box <span id=sp>span</span></div><div id=other>other</div>`
	if err := p.SetContent(ctx, src); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		js       string
		relayout bool
	}{
		{`box.classList.add('hi')`, false},
		{`sp.style.color = 'green'`, false},
		{`box.style.transform = 'translateX(30px)'`, false},
		{`box.style.opacity = '0.5'; box.style.outline = '3px solid red'`, false},
		{`box.dataset.state = 'x'; box.classList.remove('hi')`, false},
		{`box.classList.add('wide')`, true},
		{`box.style.transform = 'none'`, true}, // (no transform: not a containing block)
		{`sp.style.fontSize = '30px'`, true},
		{`box.style.display = 'none'`, true},
		{`box.style.display = ''`, true},
		{`box.hidden = true`, true},
	} {
		p.Do(func(c *Context) {
			c.layoutTree()
			l0, _ := layoutCounts(c)
			x0, _, _, _ := c.Box(findByID(c.doc, "box"))
			if _, err := c.Evaluate(tc.js); err != nil {
				t.Fatal(err)
			}
			c.layoutTree()
			l1, _ := layoutCounts(c)
			if relaid := l1 > l0; relaid != tc.relayout {
				t.Errorf("%s: laid out again = %v, want %v", tc.js, relaid, tc.relayout)
			}
			if x, _, _, _ := c.Box(findByID(c.doc, "box")); tc.js == `box.style.transform = 'translateX(30px)'` && x != x0+30 {
				t.Errorf("%s: box at x %v, was %v", tc.js, x, x0)
			}
			if !sameAsFresh(t, c) {
				t.Errorf("%s: the restyled layout paints otherwise than a new one", tc.js)
			}
		})
	}
}

// TestCSSStateInvalidation checks that a change of the hovered element
// drops only the styles selectors with :hover may change from the
// elements whose state flips.
func TestCSSStateInvalidation(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := p.SetContent(ctx, restyleHoverPage); err != nil {
		t.Fatal(err)
	}
	dropped := func(c *Context, id string) (int, bool) {
		var n *html.Node
		if id != "" {
			n = findByID(c.doc, id)
		}
		c.layoutTree()
		c.hovered = n
		st := c.cssValidateCache()
		return len(st.dropped), st.droppedAll
	}
	p.Do(func(c *Context) {
		dropped(c, "a1")
		// from one link to the other: the two links
		if n, all := dropped(c, "a2"); all || n == 0 || n > 4 {
			t.Errorf("a1 to a2: %d dropped (all %v), want the links'", n, all)
		}
		// into the card: its title, by .card:hover .title
		if n, all := dropped(c, "title"); all || n == 0 || n > 8 {
			t.Errorf("a2 to the title: %d dropped (all %v)", n, all)
		}
		// out of the document
		if n, all := dropped(c, ""); all || n > 8 {
			t.Errorf("out: %d dropped (all %v)", n, all)
		}
	})
	if got := eval(t, p, `getComputedStyle(title).color`); got != "rgb(0, 0, 0)" {
		t.Errorf("title color without hover = %s", got)
	}
	// through :has(:hover): the paragraphs of the links
	eval(t, p, `document.head.insertAdjacentHTML('beforeend', '<style>p:has(:hover) { color: gray }</style>')`)
	p.Do(func(c *Context) {
		dropped(c, "a1")
		if n, all := dropped(c, "a2"); all || n > 8 {
			t.Errorf("a1 to a2 in :has(:hover): %d dropped (all %v)", n, all)
		}
	})
	if got := eval(t, p, `getComputedStyle(a1.parentNode).color + ' ' + getComputedStyle(a2.parentNode).color`); got != "rgb(0, 0, 0) rgb(128, 128, 128)" {
		t.Errorf("p:has(:hover) colors = %s", got)
	}
}

// TestLayoutKeptAfterLoad checks that a layout right after a page loads
// is the one the next asks give, form state (a script-set value) or not.
func TestLayoutKeptAfterLoad(t *testing.T) {
	for _, src := range []string{
		`<!DOCTYPE html><p>text</p>`,
		`<!DOCTYPE html><style>p { color: red }</style><p>text</p>`, // (its sheet is made by the first layout)
		`<!DOCTYPE html><input id=i><p>text</p><script>i.value = 'typed'</script>`,
		`<!DOCTYPE html><input type=checkbox id=i><p>text</p><script>i.checked = true</script>`,
		`<!DOCTYPE html><style>:checked + p { color: red }</style><input type=checkbox id=i><p>text</p><script>i.checked = true</script>`,
	} {
		_, p := newTestPage(t)
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		if err := p.SetContent(ctx, src); err != nil {
			t.Fatal(err)
		}
		cancel()
		p.Do(func(c *Context) {
			a := c.layoutTree() // (the first since the page loaded)
			l, r := layoutCounts(c)
			if b := c.layoutTree(); b != a {
				l2, r2 := layoutCounts(c)
				t.Errorf("%s: the second layout is a new tree (%d layouts, %d restyles)", src, l2-l, r2-r)
			}
		})
	}
}

// TestLayoutRestyledWhileScrolling scrolls a page under a still mouse.
// The element under the mouse changes at each step, its :hover styles
// start color transitions, and a sticky header follows the viewport.
// None of it lays out again.
func TestLayoutRestyledWhileScrolling(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	src := `<!DOCTYPE html><style>
body { margin: 0; font: 16px Arial }
header { position: sticky; top: 0; height: 30px; background: white }
a { display: block; height: 40px; color: blue; transition: color 150ms linear, background-color 150ms }
a:hover { color: red; background: #eee }
</style><header id=h>header</header>` + strings.Repeat(`<a href=#>link</a>`, 60)
	if err := p.SetContent(ctx, src); err != nil {
		t.Fatal(err)
	}
	var l0, r0 int
	p.Do(func(c *Context) {
		c.MouseEvent("mouseMoved", MouseInit{X: 20, Y: 100})
		c.layoutTree()
		l0, r0 = layoutCounts(c)
	})
	hovered := map[*html.Node]bool{}
	for range 12 {
		p.Do(func(c *Context) {
			c.MouseEvent("mouseWheel", MouseInit{X: 20, Y: 100, DeltaY: 40})
			c.MouseEvent("mouseMoved", MouseInit{X: 20, Y: 100})
			c.layoutTree()
			hovered[c.hovered] = true
		})
		time.Sleep(20 * time.Millisecond)
	}
	p.Do(func(c *Context) {
		l, r := layoutCounts(c)
		if l != l0 || r == r0 {
			t.Errorf("scrolling: %d layouts, %d restyles; want none, some", l-l0, r-r0)
		}
		if _, y := c.windowScroll(); y != 480 || len(hovered) < 10 {
			t.Errorf("scrolled to %v, hovered %d links", y, len(hovered))
		}
		if x, y, _, _ := c.Box(findByID(c.doc, "h")); x != 0 || y != 0 {
			t.Errorf("sticky header at %v,%v", x, y)
		}
		if !sameAsFresh(t, c) {
			t.Error("the restyled layout paints otherwise than a new one")
		}
	})
}

const sheetChangesPage = `<!DOCTYPE html><html><head><style id=first>
@layer base, theme;
@layer base { p { color: red !important; margin: 1px } .a { padding: 2px; --v: base } }
@layer theme { p { color: blue !important; margin: 2px } .a { padding: revert-layer } }
:root { --size: 10px; --v: root }
.b { color: green; font-size: 2em; width: calc(var(--size) * 2) }
.c { background: var(--bg, white) }
.d::before { content: 'x'; color: inherit }
</style><style id=second>.a { border: 1px solid } .b { margin-left: var(--size) } .e > * { letter-spacing: 1px }</style></head>
<body class=c><div class=a><p class=b>one <i>two</i></p><p class=d>three <b class=c>four</b></p></div>
<ul class=e><li class=a>1<li class=b>2<li class="c d">3</ul><div id=host></div><x-y class=a></x-y></body>`

// TestSheetChanges checks that sheets and rules that come, go or change
// give every element the computed values it has when they are computed
// anew, and that the styles of the elements no rule changes for are kept.
func TestSheetChanges(t *testing.T) {
	_, p := newTestPage(t)
	loadHTML(t, p, sheetChangesPage)
	eval(t, p, `host.attachShadow({ mode: 'open' }).innerHTML = '<style>:host { color: teal } p { margin: 3px }</style><p>in <span>shadow</span></p>';
window.add = (css, before) => { const s = document.createElement('style'); s.textContent = css; document.head.insertBefore(s, before || null); return s; };
window.dump = () => {
  const out = [];
  const walk = (root) => {
    for (const e of root.querySelectorAll('*')) {
      for (const pseudo of [null, '::before']) {
        const s = getComputedStyle(e, pseudo);
        out.push(e.tagName + '.' + e.className + (pseudo || '') + ' ' + [...s].map((k) => k + ':' + s.getPropertyValue(k)).join(';') + ';--v:' + s.getPropertyValue('--v') + ';--size:' + s.getPropertyValue('--size'));
      }
      if (e.shadowRoot) walk(e.shadowRoot);
    }
  };
  walk(document);
  return out.join('\n');
}; dump().length`)
	dropped := func(fresh bool) (kept int) {
		_ = p.Do(func(c *Context) {
			if fresh {
				c.cssChanged()
				return
			}
			before := map[*html.Node]*cssElemStyle{}
			c.layoutTree()
			for n := range c.lyState().styles { // (what the layout styled)
				if es := c.cssState().styles[n]; es != nil {
					before[n] = es
				}
			}
			_, _ = c.Evaluate(`add('.nothing, .has > .none { color: red } @media print { p { color: red } }')`)
			c.layoutTree()
			for n, es := range before {
				if c.cssState().styles[n] == es {
					kept++
				}
			}
			kept = 100 * kept / len(before)
		})
		return kept
	}
	for _, change := range []string{
		`add('.b { color: orange }')`,
		`add('.b { color: purple; padding: 3px } i { color: red }', first)`,
		`add('p { color: black }', second)`,
		`add('@layer early { .a { padding: 9px !important; color: olive } }', first)`,
		`add('@layer theme { p { color: gray !important } } .a { --v: later }')`,
		`first.sheet.insertRule('.c { background: pink; margin-top: 5px }', 4)`,
		`first.sheet.insertRule('.a { --size: 14px }', 5)`,
		`first.sheet.deleteRule(4)`,
		`second.sheet.cssRules[1].style.marginLeft = '7px'`,
		`second.sheet.cssRules[1].style.setProperty('--size', '3px')`,
		`second.sheet.cssRules[0].selectorText = '.d'`,
		`second.sheet.disabled = true`,
		`add('@property --size { syntax: "<length>"; inherits: false; initial-value: 21px }')`,
		`second.sheet.disabled = false`,
		`document.head.lastChild.remove()`,
		`CSS.registerProperty({ name: '--v', syntax: '*', inherits: false })`,
		`host.shadowRoot.querySelector('style').after(Object.assign(document.createElement('style'), { textContent: 'p { color: navy } span { color: inherit; margin: inherit }' }))`,
		`second.media = 'print'`,
		`(() => { const s = new CSSStyleSheet(); s.replaceSync('.e { color: brown } p { font-size: 1.5em }'); document.adoptedStyleSheets = [s]; window.s = s; })()`,
		`s.insertRule('.a { font-size: 30px }')`,
		`s.replaceSync('.a > p { font-size: 11px }')`,
		`document.adoptedStyleSheets = []`,
		`first.remove()`,
		// shadow trees: with slots, nested ones and shared sheets
		`(() => { window.t = new CSSStyleSheet(); t.replaceSync('p { color: olive } ::slotted(b) { color: crimson }');
			for (const id of ['h1', 'h2', 'h3']) {
				const h = document.createElement('div'); h.id = id; h.className = 'a'; h.innerHTML = '<b class=c>slotted <i>x</i></b>';
				h.attachShadow({ mode: 'open' }).innerHTML = '<p>top <slot></slot></p><div class=in></div>';
				if (id != 'h3') h.shadowRoot.adoptedStyleSheets = [t];
				const inner = h.shadowRoot.querySelector('.in');
				inner.attachShadow({ mode: 'open' }).innerHTML = '<style>p { margin: 1px }</style><p>inner</p>';
				document.body.append(h);
			}
			window.inner = (h) => h.shadowRoot.querySelector('.in').shadowRoot; })()`,
		`t.insertRule('::slotted(*) { letter-spacing: 2px }')`,
		`t.cssRules[1].selectorText = 'slot'`,
		`h1.shadowRoot.append(Object.assign(document.createElement('style'), { id: 'late', textContent: ':host { font-size: 20px; border: 2px solid } p { color: gold !important }' }))`,
		`inner(h1).querySelector('style').textContent = 'p { margin: 4px; color: cyan }'`,
		`inner(h2).append(Object.assign(document.createElement('style'), { textContent: ':host { color: magenta }' }))`,
		`h1.shadowRoot.getElementById('late').media = 'print'`,
		`h1.shadowRoot.getElementById('late').media = ''`,
		`h1.shadowRoot.adoptedStyleSheets = []`,
		`h2.after(h1)`,
		`(() => { h2.remove(); inner(h2).append(Object.assign(document.createElement('style'), { textContent: 'p { padding: 6px }' })); document.body.prepend(h2); })()`,
		`h3.shadowRoot.adoptedStyleSheets = [t, s]`,
		`t.disabled = true`,
		`h1.shadowRoot.getElementById('late').remove()`,
		`document.body.prepend(Object.assign(document.createElement('div'), { id: 'moved', innerHTML: '<style>@scope { p { color: teal } i { margin: 5px } }</style><p>scoped <i>y</i></p>' }))`,
		`h1.append(moved.firstChild)`,
		`document.head.prepend(Object.assign(document.createElement('base'), { href: 'http://other.test/dir/' }))`,
		`add('.a { background-image: url(x.png) }')`,
		`document.querySelector('base').href = 'http://third.test/'`,
		`document.querySelector('base').remove()`,
	} {
		eval(t, p, change+"; 0")
		got := eval(t, p, "dump()")
		dropped(true)
		if want := eval(t, p, "dump()"); got != want {
			g, w := strings.Split(got, "\n"), strings.Split(want, "\n")
			for i := range w {
				if i < len(g) && g[i] != w[i] {
					gs, ws := strings.Split(g[i], ";"), strings.Split(w[i], ";")
					for j := range ws {
						if j >= len(gs) || gs[j] != ws[j] {
							t.Errorf("after %s\n%.40s: kept %s, computed anew %s", change, w[i], gs[min(j, len(gs)-1)], ws[j])
							break
						}
					}
				}
			}
		}
		if kept := dropped(false); kept != 100 {
			t.Errorf("after %s, a sheet that matches nothing keeps %d%% of the styles", change, kept)
		}
	}
}

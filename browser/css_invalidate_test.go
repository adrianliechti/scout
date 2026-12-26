package browser

import (
	"context"
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"
	"time"
)

// An invalidation test loads src, then runs drops, each a mutation and
// whether the style of the element with the id stays cached (is not
// dropped), and cases, each a script and its result.
type cssDropCase struct {
	id, js string
	kept   bool
}

type cssEvalCase struct{ src, want string }

func testCSSInvalidation(t *testing.T, src string, drops []cssDropCase, cases []cssEvalCase) {
	t.Helper()
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := p.SetContent(ctx, src); err != nil {
		t.Fatal(err)
	}
	for _, tc := range drops {
		var kept, cached bool
		p.Do(func(c *Context) {
			c.Evaluate(`document.body.offsetWidth`)
			n := findByID(c.doc, tc.id)
			c.cssStyleOf(n, "")
			before := c.css.styles[n]
			cached = before != nil
			c.Evaluate(tc.js)
			if c.css.stale || len(c.css.formChanged) > 0 || len(c.css.definedChanged) > 0 {
				c.cssValidateCache() // (sheets and element state drop styles only then)
			}
			kept = before != nil && c.css.styles[n] == before && !c.css.dropAll
		})
		if !cached {
			t.Errorf("%s: style of %s not cached before", tc.js, tc.id)
		} else if kept != tc.kept {
			t.Errorf("%s: style of %s kept = %v, want %v", tc.js, tc.id, kept, tc.kept)
		}
	}
	for _, tc := range cases {
		if got := eval(t, p, tc.src); got != tc.want {
			t.Errorf("%s = %q, want %q", tc.src, got, tc.want)
		}
	}
}

// Attribute changes drop styles only when an attribute selector's result
// changes.
func TestCSSInvalidationAttributes(t *testing.T) {
	testCSSInvalidation(t, `<!DOCTYPE html><style>
.icon[class*="-big"] { width: 50px }
[data-state=open] { width: 60px }
[data-l|=en] { width: 70px }
[title] { width: 80px }
input[type=text] { width: 90px }
[data-s^=a i] { width: 33px }
.h:has(.z) { width: 20px }
.icon, [data-state], [data-l], [data-s], .t, .h { display: block; height: 1px }
</style><body>
<div id=a class=icon></div><div id=b data-state=closed></div><div id=c data-l=de></div>
<div id=d class=t></div><input id=e type=TEXT><div id=f data-s=x></div>
<div id=h class=h><i id=hi></i></div>
</body>`, []cssDropCase{
		{"a", `a.className = 'icon x-small'`, true},
		{"a", `a.className = 'icon x-big'`, false},
		{"a", `a.className = 'icon'`, false},
		{"b", `b.dataset.state = 'half'`, true},
		{"b", `b.dataset.state = 'open'`, false},
		{"c", `c.dataset.l = 'fr'`, true},
		{"c", `c.dataset.l = 'en-GB'`, false},
		{"d", `d.title = 'x'`, false},
		{"d", `d.title = 'y'`, true},
		{"d", `d.removeAttribute('title')`, false},
		{"f", `f.dataset.s = 'y'`, true},
		{"f", `f.dataset.s = 'Ab'`, false},
		// in a :has() argument
		{"h", `hi.className = 'y'`, true},
		{"h", `hi.className = 'z'`, false},
		{"h", `hi.className = ''`, false},
	}, []cssEvalCase{
		{`a.className = 'icon x-big'; a.offsetWidth`, "50"},
		{`a.className = 'icon x-small'; a.offsetWidth`, "1904"},
		{`b.dataset.state = 'open'; b.offsetWidth`, "60"},
		{`b.dataset.state = 'shut'; b.offsetWidth`, "1904"},
		{`c.dataset.l = 'en'; c.offsetWidth`, "70"},
		{`c.dataset.l = 'english'; c.offsetWidth`, "1904"},
		{`d.title = ''; d.offsetWidth`, "80"},
		{`d.removeAttribute('title'); d.offsetWidth`, "1904"},
		{`getComputedStyle(e).width`, "90px"},
		{`e.type = 'Text'; getComputedStyle(e).width`, "90px"},
		{`f.dataset.s = 'AB'; f.offsetWidth`, "33"},
		{`f.dataset.s = 'b'; f.offsetWidth`, "1904"},
		{`hi.className = 'z'; h.offsetWidth`, "20"},
		{`hi.className = 'y'; h.offsetWidth`, "1904"},
	})
}

// Text changes drop the styles :dir() and :empty read, and only those.
func TestCSSInvalidationText(t *testing.T) {
	testCSSInvalidation(t, `<!DOCTYPE html><style>
span:dir(rtl) { color: rgb(255, 0, 0) }
div:empty { color: rgb(0, 0, 255) }
.x:has(:empty) { color: rgb(0, 128, 0) }
.k ~ .k, .h:has(b:dir(rtl)) { color: rgb(1, 2, 3) }
</style><body>
<i id=pre></i><div dir=auto id=da><span id=ds>abc</span></div>
<p class=k id=pt>text</p><p class=k id=pn>next</p>
<div id=em></div>
<div class=x id=hx><i id=hi></i></div>
<bdi id=bd><span id=bs>abc</span></bdi>
<div class=h id=hd><p dir=auto><b id=hb>abc</b></p></div>
</body>`, []cssDropCase{
		{"pn", `pt.firstChild.data = 'other'`, true},
		{"pt", `pt.firstChild.data = 'more'`, true},
		{"ds", `ds.firstChild.data = 'xyz'`, false},
		{"pre", `ds.firstChild.data = 'xyzw'`, true},
	}, []cssEvalCase{
		{`getComputedStyle(ds).color`, "rgb(0, 0, 0)"},
		{`ds.firstChild.data = 'שלום'; getComputedStyle(ds).color`, "rgb(255, 0, 0)"},
		{`ds.firstChild.data = 'abc'; getComputedStyle(ds).color`, "rgb(0, 0, 0)"},
		{`bs.firstChild.data = 'שלום'; getComputedStyle(bs).color`, "rgb(255, 0, 0)"},
		{`hb.firstChild.data = 'שלום'; getComputedStyle(hd).color`, "rgb(1, 2, 3)"},
		{`hb.firstChild.data = 'abc'; getComputedStyle(hd).color`, "rgb(0, 0, 0)"},
		{`getComputedStyle(em).color`, "rgb(0, 0, 255)"},
		{`em.append(''); getComputedStyle(em).color`, "rgb(0, 0, 255)"},
		{`em.firstChild.data = 'x'; getComputedStyle(em).color`, "rgb(0, 0, 0)"},
		{`em.firstChild.data = ''; getComputedStyle(em).color`, "rgb(0, 0, 255)"},
		{`hi.append(''); getComputedStyle(hx).color`, "rgb(0, 128, 0)"},
		{`hi.firstChild.data = 'x'; getComputedStyle(hx).color`, "rgb(0, 0, 0)"},
		{`hi.firstChild.data = ''; getComputedStyle(hx).color`, "rgb(0, 128, 0)"},
	})
}

// Insertions and removals drop the parent's subtree for :empty only when
// its emptiness changes.
func TestCSSInvalidationEmpty(t *testing.T) {
	testCSSInvalidation(t, `<!DOCTYPE html><style>
div:empty { color: rgb(0, 0, 255) }
</style><body>
<div id=ep><b id=eb></b></div><div id=ee></div>
</body>`, []cssDropCase{
		{"eb", `ep.append(document.createElement('i'))`, true},
		{"eb", `ep.lastChild.remove()`, true},
		{"ee", `ee.append(document.createElement('i'))`, false},
	}, []cssEvalCase{
		{`getComputedStyle(ee).color`, "rgb(0, 0, 0)"},
		{`ee.firstChild.remove(); getComputedStyle(ee).color`, "rgb(0, 0, 255)"},
		{`ee.append(''); getComputedStyle(ee).color`, "rgb(0, 0, 255)"},
		{`ee.append('x'); getComputedStyle(ee).color`, "rgb(0, 0, 0)"},
		{`ee.lastChild.remove(); getComputedStyle(ee).color`, "rgb(0, 0, 255)"},
		{`ee.replaceChildren(document.createElement('i')); getComputedStyle(ee).color`, "rgb(0, 0, 0)"},
		{`ee.replaceChildren(); getComputedStyle(ee).color`, "rgb(0, 0, 255)"},
	})
}

// The *-of-type pseudo-classes follow insertions and removals.
func TestCSSInvalidationOfType(t *testing.T) {
	testCSSInvalidation(t, `<!DOCTYPE html><style>
li:last-of-type, li:nth-of-type(2) { color: rgb(255, 0, 0) }
</style><body>
<ul id=ul><li id=o1>1</li><li id=o2>2</li><span id=o3></span></ul>
</body>`, []cssDropCase{
		{"o2", `ul.append(document.createElement('li'))`, false},
	}, []cssEvalCase{
		{`ul.lastElementChild.remove(); getComputedStyle(o2).color`, "rgb(255, 0, 0)"},
		{`ul.append(document.createElement('li')); getComputedStyle(o2).color`, "rgb(255, 0, 0)"},
		{`ul.prepend(document.createElement('li')); getComputedStyle(o2).color + getComputedStyle(o1).color`, "rgb(0, 0, 0)rgb(255, 0, 0)"},
		{`ul.firstElementChild.remove(); getComputedStyle(o2).color`, "rgb(255, 0, 0)"},
	})
}

// An insertion can change the subject's position, but its ancestors'
// classes are stable. Changing an ancestor class still crosses the anchor.
func TestCSSInvalidationHasStaticAncestors(t *testing.T) {
	_, p := newTestPage(t)
	const items = 500
	loadHTML(t, p, `<!doctype html><style>
.box { width: 10px }
.box:has(.action:not(.hidden > section .skip):first-child) { width: 20px }
</style><main id=wrap><section><div id=panel class=box></div></section></main>`+
		strings.Repeat("<div></div>", items))
	p.Do(func(c *Context) {
		n := findByID(c.doc, "panel")
		c.Box(n)
		for _, tc := range []struct {
			change string
			width  float64
			local  bool
		}{
			{`panel.innerHTML = '<i class="action skip"></i>'`, 20, true},
			{`wrap.className = "hidden"`, 10, false},
			{`wrap.className = ""`, 20, false},
			{`panel.prepend(document.createElement("i"))`, 10, true},
			{`panel.firstChild.remove()`, 20, true},
			{`panel.firstChild.remove()`, 10, true},
		} {
			c.css.looked = 0
			if _, err := c.Evaluate(tc.change); err != nil {
				t.Error(err)
			}
			if tc.local && (c.css.looked >= items || c.css.dropAll) {
				t.Errorf("after %s: %d checks, dropAll=%v", tc.change, c.css.looked, c.css.dropAll)
			}
			if _, _, w, _ := c.Box(n); w != tc.width {
				t.Errorf("after %s: width %g, want %g", tc.change, w, tc.width)
			}
		}
	})
}

func TestCSSInvalidationHasOutsideTree(t *testing.T) {
	testCSSInvalidation(t, `<!doctype html><style>
.box { width: 10px; height: 10px }
.box:has(.action:is(.wrap:first-child .action)) { width: 20px }
.box:has(.action:is(.before + .wrap .action)) { height: 30px }
</style><main><section class=wrap id=wrap><div class=box id=panel><i class=action></i></div></section></main>`, nil, []cssEvalCase{
		{`panel.offsetWidth + "," + panel.offsetHeight`, "20,10"},
		{`wrap.insertAdjacentHTML("beforebegin", '<i class=before></i>'); panel.offsetWidth + "," + panel.offsetHeight`, "10,30"},
		{`wrap.previousSibling.remove(); panel.offsetWidth + "," + panel.offsetHeight`, "20,10"},
	})
}

// Sibling :has() anchors are dropped when a change is within the reach of
// their relative selectors.
func TestCSSInvalidationHas(t *testing.T) {
	testCSSInvalidation(t, `<!DOCTYPE html><style>
.r:has(+ .s) { color: rgb(0, 128, 0) }
.ga:has(+ .gx > .gy) { color: rgb(0, 128, 0) }
</style><body>
<section><b class=r id=r1></b><b id=r2></b><b id=r3></b></section>
<section><b class=ga id=ga></b><b class=gx id=gx></b></section>
</body>`, []cssDropCase{
		// :has(+ .s) reaches one sibling
		{"r1", `r3.after(document.createElement('b'))`, true},
		{"r1", `r2.after(document.createElement('b'))`, true},
		{"r1", `r2.className = 's'`, false},
		{"r1", `r3.className = 's'`, true},
		{"r1", `r1.after(document.createElement('b'))`, false},
	}, []cssEvalCase{
		{`getComputedStyle(r1).color`, "rgb(0, 0, 0)"},
		{`(() => { const e = document.createElement('b'); e.className = 's'; r1.after(e); return getComputedStyle(r1).color })()`, "rgb(0, 128, 0)"},
		{`r1.nextElementSibling.className = ''; getComputedStyle(r1).color`, "rgb(0, 0, 0)"},
		{`r1.nextElementSibling.className = 's'; getComputedStyle(r1).color`, "rgb(0, 128, 0)"},
		{`r1.nextElementSibling.remove(); getComputedStyle(r1).color`, "rgb(0, 0, 0)"},
		// an insertion into the anchor's next sibling
		{`getComputedStyle(ga).color`, "rgb(0, 0, 0)"},
		{`(() => { const e = document.createElement('i'); e.className = 'gy'; gx.append(e); return getComputedStyle(ga).color })()`, "rgb(0, 128, 0)"},
		{`gx.firstChild.remove(); getComputedStyle(ga).color`, "rgb(0, 0, 0)"},
	})
}

// Inserting controls with common attributes should not search the whole
// list for a :has() argument whose subject is missing from the insertion.
func TestCSSInvalidationHasSubject(t *testing.T) {
	_, p := newTestPage(t)
	const items = 500
	loadHTML(t, p, `<!doctype html><style>
#marker { width: 20px }
:has(> [role=dialog]:not([aria-hidden=true]) .action, section #active) #marker { width: 40px }
:has([role] span[data-label]) #marker { height: 50px }
</style><div id=marker></div><section id=panel role=dialog></section>`+
		strings.Repeat("<div></div>", items))
	p.Do(func(c *Context) {
		marker := findByID(c.doc, "marker")
		c.Box(marker)
		c.css.looked = 0
		run := func(code string) {
			if _, err := c.Evaluate(code); err != nil {
				t.Error(err)
			}
		}
		run(`panel.innerHTML = '<span role="button">Open</span><div data-other></div>'`)
		if n := c.css.looked; n >= items || c.css.dropAll {
			t.Errorf("unrelated children caused %d checks, dropAll=%v", n, c.css.dropAll)
		}
		run(`panel.lastChild.setAttribute('aria-hidden', 'true')`)
		if n := c.css.looked; n >= items || c.css.dropAll {
			t.Errorf("unrelated attribute caused %d checks, dropAll=%v", n, c.css.dropAll)
		}
		for _, tc := range []struct {
			change        string
			width, height float64
		}{
			{`panel.innerHTML = '<div><b class="action"></b></div>'`, 40, 0},
			{`panel.setAttribute('aria-hidden','true')`, 20, 0},
			{`panel.innerHTML = '<i id="active"></i><span data-label></span>'`, 40, 50},
			{`panel.lastChild.removeAttribute('data-label')`, 40, 0},
			{`panel.replaceChildren()`, 20, 0},
		} {
			run(tc.change)
			if _, _, w, h := c.Box(marker); w != tc.width || h != tc.height {
				t.Errorf("after %s: marker %g×%g, want %g×%g", tc.change, w, h, tc.width, tc.height)
			}
		}
	})
}

// Moving into a nested row changes :hover on its whole ancestor chain.
// Each :has() at the list sees the same final state for every change.
func TestCSSInvalidationHasHover(t *testing.T) {
	_, p := newTestPage(t)
	row := func(id string) string {
		return "<section class=" + id + ">" + strings.Repeat("<div>", 12) +
			"<div id=" + id + ">row</div>" + strings.Repeat("</div>", 12) + "</section>"
	}
	const items = 300
	loadHTML(t, p, `<!doctype html><style>
:is(:where(.list):has(.one:hover) .marker) { width: 50px }
:is(body .list):has(> .two:hover) .marker { width: 80px }
:where(.unrelated):has(:hover) .other { opacity: .5 }
:where(.unrelated):has(:hover) .label { opacity: .5 }
:is(.absent):has(:hover) .title { opacity: .5 }
:has(.missing:hover) .tip { opacity: .5 }
:has(+ .sibling .missing:hover) .link { opacity: .5 }
:where(.unrelated, .other):hover .tip { opacity: .5 }
:is(.absent, body .list):hover .marker { height: 10px }
</style><main class=list>`+row("one")+row("two")+`<div id=marker class=marker></div>`+
		strings.Repeat("<div></div>", items)+"</main>")
	p.Do(func(c *Context) {
		for _, tc := range []struct {
			id    string
			width float64
		}{{"one", 50}, {"two", 80}, {"one", 50}} {
			hoverOver(c, tc.id)
			_, _, w, h := c.Box(findByID(c.doc, "marker"))
			if w != tc.width || h != 10 {
				t.Errorf("hover %s: marker %g×%g, want %g×10", tc.id, w, h, tc.width)
			}
			if n := c.css.looked; n > 4*items {
				t.Errorf("hover %s: %d invalidation checks for %d items", tc.id, n, items)
			}
		}
	})
}

// An ancestor matches :focus-within, but rules like :focus .item must
// not search its entire subtree for every level above a focused link.
func TestCSSInvalidationFocusWithin(t *testing.T) {
	_, p := newTestPage(t)
	const items = 300
	row := func(id string) string {
		return "<section>" + strings.Repeat("<div>", 15) + "<a href=# id=" + id +
			">link</a>" + strings.Repeat("</div>", 15) + "<div class=marker id=m" + id + "></div></section>"
	}
	loadHTML(t, p, `<!doctype html><style>
:focus .item, :focus-visible .item, :target .item { opacity: .5 }
section:focus-within .marker { width: 40px }
section:has(a:focus) .marker { height: 20px }
section:has(div:focus-within) .marker { margin-top: 5px }
section:target-within .marker { padding-left: 3px }
a:focus { color: green }
a:focus-visible { order: 1 }
a:target { z-index: 2 }
.marker { width: 10px; height: 10px }
</style>`+row("one")+row("two")+strings.Repeat("<div class=item></div>", items))
	p.Do(func(c *Context) {
		c.layoutTree()
		for _, id := range []string{"one", "two", "one"} {
			a := findByID(c.doc, id)
			c.focused, c.target = a, a
			c.focus.shown = true
			c.cssValidateCache()
			if n := c.css.looked; n > 2*items {
				t.Errorf("focus %s: %d invalidation checks for %d unrelated items", id, n, items)
			}
			for _, row := range []string{"one", "two"} {
				m := c.cssStyleOf(findByID(c.doc, "m"+row), "")
				got := strings.Join([]string{c.cssGet(m, "width"), c.cssGet(m, "height"),
					c.cssGet(m, "margin-top"), c.cssGet(m, "padding-left")}, " ")
				want := "10px 10px 0px 0px"
				if row == id {
					want = "40px 20px 5px 3px"
				}
				if got != want {
					t.Errorf("focus %s, marker %s: %s, want %s", id, row, got, want)
				}
			}
			if es := c.cssStyleOf(a, ""); c.cssGet(es, "order") != "1" || c.cssGet(es, "z-index") != "2" {
				t.Errorf("missing focus-visible or target on %s", id)
			}
			c.focus.shown = false
			if got := c.cssGet(c.cssStyleOf(a, ""), "order"); got != "0" {
				t.Errorf("focus-visible still matches %s", id)
			}
		}
	})
}

func TestCSSInvalidationFocusHost(t *testing.T) {
	testCSSInvalidation(t, `<!doctype html><style>
	#host:focus { order: 1 }
	main:focus-within { order: 2 }
	main:focus { order: 3 }
	</style><main><div id=host></div></main><button id=outside>outside</button>
	<script>
	const root = host.attachShadow({mode: "open"})
	root.innerHTML = "<style>:host(:focus) { z-index: 4 }</style><button>inside</button>"
	const read = () => [getComputedStyle(host).order, getComputedStyle(host).zIndex,
		getComputedStyle(host.parentElement).order].join(" ")
	</script>`, nil, []cssEvalCase{
		{`read()`, "0 auto 0"},
		{`root.querySelector("button").focus(); read()`, "1 4 2"},
		{`outside.focus(); read()`, "0 auto 0"},
	})
}

// :has() whose anchor has no tag, id or class of its own (*, in :not(),
// :is() or :where(), an attribute) no longer drops every style: only
// mutations touching what its arguments read do, and only where its
// relative selectors reach.
func TestCSSInvalidationHasUnkeyed(t *testing.T) {
	testCSSInvalidation(t, `<!DOCTYPE html><style>
*:has(> .tip) { color: rgb(0, 128, 0) }
.site:not(:has(> a)) { order: 10 }
[data-type=img]:has(.ph) { order: 5 }
.w:where(:has(.tl)) + .w { order: 20 }
.m > *:not(:last-child):not(:has(+ *:empty)) { order: 7 }
*:has(> .q) + .ny { order: 3 }
:where(:has([data-on])) > .dz { order: 4 }
.ae:has(> * > *) { order: 8 }
.tg:has(> div > u) { order: 9 }
.nh:has(> .p:has(> .c)) { order: 11 } /* invalid: :has() does not nest */
</style><body>
<div id=p1><span id=s1></span></div>
<div class=site id=site><span id=s2></span></div>
<div data-type=img id=di><i id=i1></i></div>
<div class=w id=w1></div><div class=w id=w2></div>
<div class=m id=m><b id=m1>x</b><b id=m2>y</b><b id=m3>z</b></div>
<div id=far><p id=fp>far</p></div>
<div id=nx><i id=nq></i></div><div class=ny id=ny></div>
<section id=dw><div id=dd><p class=dz id=dz></p><span id=don></span></div></section>
<div class=ae id=ae><p id=aep></p></div>
<div class=tg id=tg><div id=tgd></div></div>
<div class=nh id=nh><div class=p><i id=nc></i></div></div>
</body>`, []cssDropCase{
		// an element any compound of the argument matches, two levels down
		{"ae", `aep.append(document.createElement('s'))`, false},
		// a tag the argument names
		{"tg", `tgd.append(document.createElement('u'))`, false},
		{"tg", `tgd.append(document.createElement('s'))`, true},

		// :has() followed by +: the anchor's next sibling
		{"ny", `nq.className = 'q'`, false},
		{"ny", `nq.className = ''`, false},
		// an attribute an argument names, one level down
		{"dz", `don.setAttribute('data-on', '')`, false},
		{"dz", `don.removeAttribute('data-on')`, false},
		// two levels down, through an insertion
		{"dd", `dz.append(document.createElement('b'))`, true},
		{"dz", `(() => { const e = document.createElement('div'); e.innerHTML = '<b data-on></b>'; dz.append(e) })()`, false},
		// (the anchor itself matches no other rule)
		{"dd", `dz.lastChild.firstChild.removeAttribute('data-on')`, true},
		{"dd", `dz.lastChild.firstChild.setAttribute('data-on', '')`, true},
		// a class no :has() argument names: nothing else is dropped
		{"fp", `s1.className = 'other'`, true},
		{"p1", `s1.className = 'other2'`, true},
		// > .tip reaches the parent only
		{"p1", `s1.className = 'tip'`, false},
		{"fp", `s1.className = ''`, true},
		// an insertion without .tip, a, .ph or .tl into an unrelated subtree
		{"p1", `fp.append(document.createElement('span'))`, true},
		// an <a> into .site: its :not(:has(> a)) changes
		{"site", `site.append(document.createElement('a'))`, false},
		{"fp", `site.lastChild.remove()`, true},
		// an attribute anchor
		{"di", `i1.className = 'ph'`, false},
		{"fp", `i1.className = ''`, true},
	}, []cssEvalCase{
		{`getComputedStyle(p1).color`, "rgb(0, 0, 0)"},
		{`s1.className = 'tip'; getComputedStyle(p1).color`, "rgb(0, 128, 0)"},
		{`s1.className = ''; getComputedStyle(p1).color`, "rgb(0, 0, 0)"},
		{`getComputedStyle(site).order`, "10"},
		{`site.append(document.createElement('a')); getComputedStyle(site).order`, "0"},
		{`site.lastChild.remove(); getComputedStyle(site).order`, "10"},
		{`getComputedStyle(di).order`, "0"},
		{`i1.className = 'ph'; getComputedStyle(di).order`, "5"},
		{`getComputedStyle(w2).order`, "0"},
		{`w1.innerHTML = '<i class=tl></i>'; getComputedStyle(w2).order`, "20"},
		{`getComputedStyle(ny).order + getComputedStyle(dz).order`, "04"},
		{`nq.className = 'q'; getComputedStyle(ny).order`, "3"},
		{`dz.lastChild.remove(); getComputedStyle(dz).order`, "0"},
		{`don.dataset.on = ''; getComputedStyle(dz).order`, "4"},
		{`nc.className = 'c'; getComputedStyle(ae).order + getComputedStyle(tg).order + getComputedStyle(nh).order`, "890"},
		{`aep.textContent = ''; tgd.textContent = ''; nc.className = ''; getComputedStyle(ae).order + getComputedStyle(tg).order + getComputedStyle(nh).order`, "000"},
		{`getComputedStyle(m1).order`, "7"},
		{`m2.textContent = ''; getComputedStyle(m1).order`, "0"},
		{`m2.textContent = 'y'; getComputedStyle(m1).order`, "7"},
	})
}

// Changes to form controls drop the styles of the select, form and
// fieldset whose validity they may change, and of :has() anchors reading
// form state, not every style.
func TestCSSInvalidationForm(t *testing.T) {
	testCSSInvalidation(t, `<!DOCTYPE html><style>
form:invalid { order: 1 }
select:invalid { order: 2 }
fieldset:invalid { order: 3 }
.hu:has(> textarea:placeholder-shown) { order: 4 }
.c:invalid { color: rgb(255, 0, 0) }
</style><body>
<form id=f1></form><input id=fi form=f1>
<select required id=sl><option id=o1 value="">a<option id=o2 value=v>b</select>
<fieldset id=fs></fieldset>
<div class=hu id=hu><textarea id=ht placeholder=p></textarea></div>
<p id=far>far</p>
</body>`, []cssDropCase{
		// the form owner, by the form attribute
		{"f1", `fi.setAttribute('required', '')`, false},
		{"far", `fi.removeAttribute('required')`, true},
		// the select of an option
		{"sl", `o2.setAttribute('selected', '')`, false},
		{"far", `o2.removeAttribute('selected')`, true},
		// a fieldset a control is inserted into
		{"fs", `fs.insertAdjacentHTML('beforeend', '<div><input required></div>')`, false},
		{"far", `fs.lastChild.remove()`, true},
		// the text of a textarea, one level below the anchor's child
		{"hu", `ht.append('x')`, false},
		{"far", `ht.textContent = ''`, true},
	}, []cssEvalCase{
		{`getComputedStyle(f1).order + getComputedStyle(sl).order + getComputedStyle(fs).order + getComputedStyle(hu).order`, "0204"},
		{`fi.required = true; getComputedStyle(f1).order`, "1"},
		{`o2.setAttribute('selected', ''); getComputedStyle(sl).order`, "0"},
		{`fs.insertAdjacentHTML('beforeend', '<div><input required></div>'); getComputedStyle(fs).order`, "3"},
		{`ht.append('x'); getComputedStyle(hu).order`, "0"},
		{`ht.textContent = ''; getComputedStyle(hu).order`, "4"},
	})
}

func TestCSSInvalidationInputGroup(t *testing.T) {
	testCSSInvalidation(t, `<!doctype html><style>
form:invalid { order: 1 }
input[name=query] { order: 2 }
input:indeterminate { order: 3 }
input:default { order: 4 }
</style>
<p id=far></p>
<form id=group><input id=field required></form>
<input id=other type=radio name=q form=group checked>
<input id=peer type=radio name=q form=group>
<input id=send type=submit form=group>`, []cssDropCase{
		{"far", `field.type = 'search'`, true},
		{"far", `field.name = 'query'`, true},
	}, []cssEvalCase{
		{`getComputedStyle(field).order`, "2"},
		{`getComputedStyle(group).order`, "1"},
		{`field.type = 'hidden'; getComputedStyle(group).order`, "0"},
		{`other.name = 'newGroup'; getComputedStyle(peer).order`, "3"},
		{`other.name = 'q'; getComputedStyle(peer).order`, "0"},
		{`other.type = 'text'; getComputedStyle(peer).order`, "3"},
		{`field.type = 'submit'; getComputedStyle(send).order`, "0"},
		{`field.type = 'text'; getComputedStyle(send).order`, "4"},
	})
}

func TestCSSInvalidationNewSubtree(t *testing.T) {
	testCSSInvalidation(t, `<!doctype html><style>
#list:has(.done) { order: 2 }
</style><p id=far></p><div id=list></div>`, []cssDropCase{
		{"far", `list.innerHTML = '<section>' + '<span>item</span>'.repeat(2000) + '<i class=done></i></section>'`, true},
	}, []cssEvalCase{
		{`getComputedStyle(list).order`, "2"},
		{`list.replaceChildren(); getComputedStyle(list).order`, "0"},
	})
}

// Styles kept up to date across random mutations equal styles computed
// from scratch, for many forms of :has().
func TestCSSInvalidationHasRandom(t *testing.T) {
	rules := []string{
		`*:has(> .x) { --a: 1 }`,
		`.p:not(:has(> .x)) { --b: 1 }`,
		`[data-q]:has(+ .y) { --c: 1 }`,
		`:is(div, li):where(:has(.z .x)) { --d: 1 }`,
		`*:not(:last-child):not(:has(+ *:empty)) { --e: 1 }`,
		`li:has(~ .x) { --f: 1 }`,
		`.p:has(> b:first-child) { --g: 1 }`,
		`section:has(.x) > b { --h: 1 }`,
		`:has(> [data-q=on]) + * { --i: 1 }`,
		`.k .p:has(.y) .x { --j: 1 }`,
		`[data-q]:not(.k):has(> span:empty) { --l: 1 }`,
		`div:has(> .y:nth-child(2)) { --m: 1 }`,
		`:has(> [data-q] .x, .p > span.y) .k { --n: 1 }`,
		`section:has(.x :is(.y, .z)) { --o: 1 }`,
		`div:has(.x:not([data-q] .y)) { --p: 1 }`,
		`li:has(.p:where([data-q], .z)) { --q: 1 }`,
		`*:has(.p:nth-child(2 of [data-q])) { --r: 1 }`,
	}
	tags := []string{"div", "section", "b", "li", "span"}
	classes := []string{"", "x", "y", "z", "k", "p", "x y", "p k"}
	testCSSRandom(t, rules, 40, func(r *rand.Rand, el string) string {
		pick := func(vs []string) string { return vs[r.IntN(len(vs))] }
		switch r.IntN(4) {
		case 0:
			return fmt.Sprintf(`%s.className = %q`, el, pick(classes))
		case 1:
			return fmt.Sprintf(`%s.setAttribute('data-q', %q)`, el, []string{"on", "off"}[r.IntN(2)])
		case 2:
			return fmt.Sprintf(`%s.removeAttribute('data-q')`, el)
		}
		return fmt.Sprintf(`(() => { const e = document.createElement(%q); e.className = %q; %s.append(e) })()`, pick(tags), pick(classes), el)
	}, func(r *rand.Rand) string {
		return fmt.Sprintf(`<%[1]s class="%[2]s"%[3]s>`, tags[r.IntN(len(tags))], classes[r.IntN(len(classes))],
			[]string{"", ` data-q=on`, ` data-q=off`}[r.IntN(3)])
	})
}

// The same for the selectors that read form validity and state: of the
// element, of a form's or fieldset's controls, of a select's options.
func TestCSSInvalidationFormRandom(t *testing.T) {
	rules := []string{
		`.c:invalid { --a: 1 }`,
		`form:invalid .x { --b: 1 }`,
		`fieldset:valid { --c: 1 }`,
		`.c:default { --d: 1 }`,
		`select:invalid { --e: 1 }`,
		`:checked + .x { --f: 1 }`,
		`input:placeholder-shown ~ .x { --g: 1 }`,
		`.c:in-range { --h: 1 }`,
		`.x:has(:invalid) { --i: 1 }`,
		`:not(form):valid { --j: 1 }`,
		`.c:required { --k: 1 }`,
		`fieldset:disabled .c { --l: 1 }`,
	}
	opens := []string{`form class=c`, `fieldset class=c`, `div class=x`, `select class=c required`, `textarea class=c required`,
		`input class=c`, `input class=c type=number min=1 max=5 value=3`, `input class=c type=checkbox required`,
		`input class=c type=email value=a`, `button class=c`, `option value=""`, `option value=v selected`, `span class=x`,
		`input class=c placeholder=p`, `button class=c type=submit`}
	attrs := [][2]string{{"required", ""}, {"value", ""}, {"value", "9"}, {"value", "a@b.c"}, {"min", "4"}, {"max", "2"},
		{"pattern", "[0-9]+"}, {"disabled", ""}, {"checked", ""}, {"selected", ""}, {"placeholder", "q"}, {"class", "x"},
		{"class", "c"}, {"readonly", ""}, {"type", "submit"}, {"type", "reset"}, {"minlength", "3"}}
	testCSSRandom(t, rules, 40, func(r *rand.Rand, el string) string {
		switch r.IntN(4) {
		case 0, 1:
			a := attrs[r.IntN(len(attrs))]
			return fmt.Sprintf(`%s.setAttribute(%q, %q)`, el, a[0], a[1])
		case 2:
			return fmt.Sprintf(`%s.removeAttribute(%q)`, el, attrs[r.IntN(len(attrs))][0])
		}
		return fmt.Sprintf(`%s.insertAdjacentHTML('beforeend', %q)`, el, "<"+opens[r.IntN(len(opens))]+">")
	}, func(r *rand.Rand) string { return "<" + opens[r.IntN(len(opens))] + ">" })
}

// testCSSRandom loads random trees of elements (open returns a start tag)
// with the rules, applies random mutations (mutate is given an expression
// for a random element) and generic ones (removals, text, moves), and
// compares the styles kept up to date with styles computed from scratch:
// the custom properties the rules set.
func testCSSRandom(t *testing.T, rules []string, seeds int, mutate func(r *rand.Rand, el string) string, open func(r *rand.Rand) string) {
	t.Helper()
	_, p := newTestPage(t)
	var props []string
	for _, rule := range rules {
		i := strings.Index(rule, "--")
		props = append(props, rule[i:i+strings.Index(rule[i:], ":")])
	}
	for seed := uint64(1); seed <= uint64(seeds); seed++ {
		r := rand.New(rand.NewPCG(seed, 7))
		var sb strings.Builder
		sb.WriteString(`<!DOCTYPE html><style>` + strings.Join(rules, "\n") + `</style><body>`)
		var tree func(depth int)
		tree = func(depth int) {
			for range 1 + r.IntN(3) {
				tag := open(r)
				sb.WriteString(tag)
				if depth < 5 && r.IntN(3) > 0 {
					tree(depth + 1)
				} else if r.IntN(2) == 0 {
					sb.WriteString("t")
				}
				fmt.Fprintf(&sb, `</%s>`, strings.Fields(strings.Trim(tag, "<>"))[0])
			}
		}
		tree(0)
		sb.WriteString(`</body>`)
		loadHTML(t, p, sb.String())
		dump := `(() => { const ps = ["` + strings.Join(props, `", "`) + `"]; return [...document.body.querySelectorAll('*')].map((e, i) => i + e.tagName + ':' + ps.map(p => getComputedStyle(e).getPropertyValue(p)).join(',')).join('\n') })()`
		var steps []string
		for step := range 60 {
			el := fmt.Sprintf(`(() => { const all = document.body.querySelectorAll('*'); return all[%d %% Math.max(all.length, 1)] || document.body })()`, r.IntN(1000))
			var js string
			switch r.IntN(6) {
			case 0:
				js = fmt.Sprintf(`(() => { const e = %s; if (e !== document.body) e.remove() })()`, el)
			case 1:
				js = fmt.Sprintf(`(() => { const e = %s; e.textContent ? (e.textContent = '') : e.append('t') })()`, el)
			case 2:
				js = fmt.Sprintf(`(() => { const a = %s, b = %s; if (a !== document.body && !a.contains(b)) b.prepend(a) })()`, el, fmt.Sprintf(`document.body.querySelectorAll('*')[%d] || document.body`, r.IntN(30)))
			default:
				js = mutate(r, el)
			}
			steps = append(steps, js)
			var inc, full string
			p.Do(func(c *Context) {
				if _, err := c.Evaluate(js); err != nil {
					t.Fatalf("seed %d step %d: %s: %v", seed, step, js, err)
				}
				v, err := c.Evaluate(dump)
				if err != nil {
					t.Fatal(err)
				}
				inc = v.String()
				c.cssChanged()
				v, _ = c.Evaluate(dump)
				full = v.String()
			})
			if inc != full {
				il, fl := strings.Split(inc, "\n"), strings.Split(full, "\n")
				for i := range min(len(il), len(fl)) {
					if il[i] != fl[i] {
						t.Errorf("seed %d after step %d: element %s, kept up to date %s, from scratch %s (%v)\nsteps:\n%s\npage:\n%s",
							seed, step, il[i][:strings.Index(il[i], ":")], il[i], fl[i], props, strings.Join(steps, "\n"), sb.String())
						break
					}
				}
				break
			}
		}
	}
}

func TestCSSInvalidationDefined(t *testing.T) {
	testCSSInvalidation(t, `<!doctype html><style>
x-card:not(:defined) { display: none }
x-card:defined span { order: 2 }
x-card:defined + p { order: 3 }
main:has(x-card:defined) { order: 4 }
main:has(x-tag:not(:defined)) { order: 5 }
</style><main id=box><x-card id=card><span id=inside>content</span></x-card>
<p id=next></p></main><div id=far></div>`, []cssDropCase{
		{"far", `document.createElement("x-detached")`, true},
		{"far", `customElements.define("x-card", class extends HTMLElement {})`, true},
	}, []cssEvalCase{
		{`getComputedStyle(card).display`, "inline"},
		{`getComputedStyle(inside).order`, "2"},
		{`getComputedStyle(next).order`, "3"},
		{`getComputedStyle(box).order`, "4"},
		{`box.append(document.createElement("x-tag")); getComputedStyle(box).order`, "5"},
		{`customElements.define("x-tag", class extends HTMLElement {}); getComputedStyle(box).order`, "4"},
	})
}

// Adding and deleting custom states restyles (:state()).
func TestCSSInvalidationCustomState(t *testing.T) {
	testCSSInvalidation(t, `<!DOCTYPE html><style>x-s:state(on) { order: 2 } x-s:has(:state(on)) { order: 3 }</style><body>
<x-s id=a></x-s><x-s id=b><x-s id=c></x-s></x-s>
<script>customElements.define('x-s', class extends HTMLElement { constructor() { super(); this.i = this.attachInternals() } })</script>
</body>`, nil, []cssEvalCase{
		{`getComputedStyle(a).order + getComputedStyle(b).order`, "00"},
		{`a.i.states.add('on'); c.i.states.add('on'); getComputedStyle(a).order + getComputedStyle(b).order`, "23"},
		{`a.i.states.add('on'); getComputedStyle(a).order`, "2"},
		{`a.i.states.delete('on'); c.i.states.clear(); getComputedStyle(a).order + getComputedStyle(b).order`, "00"},
	})
}

// A shadow root attached, and the sheets a shadow root adopts, restyle the
// host's subtree only (its tree, the host and the slotted children); the
// document's adopted sheets restyle everything.
func TestCSSInvalidationShadowSheets(t *testing.T) {
	testCSSInvalidation(t, `<!DOCTYPE html><body>
<div id=o>other</div><div id=h><p id=c>light</p></div><div id=h2><p id=c2>light</p></div>
<script>
window.s1 = new CSSStyleSheet(); s1.replaceSync(':host { order: 5 } ::slotted(p) { order: 6 } b { order: 8 }');
window.s2 = new CSSStyleSheet(); s2.replaceSync(':host { order: 7 }');
window.s3 = new CSSStyleSheet(); s3.replaceSync('#o { order: 9 }');
</script></body>`, []cssDropCase{
		{"o", `window.r2 = h2.attachShadow({mode: 'open'})`, true},
		{"c", `window.r = h.attachShadow({mode: 'open'})`, false},
		{"o", `r.adoptedStyleSheets = [s1]`, true},
		{"h", `r.adoptedStyleSheets = [s2]`, false},
		// (changed in place: seen at the next mutation)
		{"o", `r.adoptedStyleSheets.push(s1); document.body.dataset.x = 1`, true},
	}, []cssEvalCase{
		{`r.innerHTML = '<slot></slot><b id=in>x</b>'; [h, c, r.getElementById('in'), o].map(e => getComputedStyle(e).order).join()`, "5,6,8,0"},
		{`c2.getBoundingClientRect().height == 0 && c.getBoundingClientRect().height > 0`, "true"},
		{`r2.adoptedStyleSheets = [s2]; r2.innerHTML = '<slot></slot>'; getComputedStyle(h2).order + ',' + (c2.getBoundingClientRect().height > 0)`, "7,true"},
		{`document.adoptedStyleSheets = [s3]; getComputedStyle(o).order`, "9"},
	})
}

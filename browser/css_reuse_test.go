package browser

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/adrianliechti/scout/html"
)

func TestCSSCandidateReuse(t *testing.T) {
	_, p := newTestPage(t)
	loadHTML(t, p, `<!doctype html><style>`+strings.Repeat(".off *{color:red}", 300)+`
	.row { width:10px; height:10px }
	.row.b { width:11px }
	:is(.row,.b)[data-on=y] { width:12px }
	.on > .row { width:13px }
	.row:nth-child(even) { height:14px }
	#special { width:15px }
	.row::before { content:"x"; width:16px }
	</style><main id=list><div id=a class="row b" data-on=x></div><div id=b class="row b" data-on=y></div></main>
	<section class=on id=dest><div id=d class="row b" data-on=x></div></section>`)
	const sizes = `[a,b,dest.firstElementChild].map(n=>n.offsetWidth+"x"+n.offsetHeight).join()`
	for _, tc := range []struct{ change, want string }{
		{"", "11x10,12x14,13x10"},
		{`dest.append(b)`, "11x10,13x14,13x10"},
		{`list.prepend(b); a.dataset.on="y"`, "12x14,12x10,13x10"},
		{`dest.firstElementChild.id="special"`, "12x14,12x10,15x10"},
		{`document.styleSheets[0].insertRule(".row.b {width:17px}", document.styleSheets[0].cssRules.length)`, "17x14,17x10,15x10"},
		{`document.styleSheets[0].deleteRule(document.styleSheets[0].cssRules.length-1); b.removeAttribute("data-on")`, "12x14,11x10,15x10"},
	} {
		if got := eval(t, p, tc.change+";"+sizes); got != tc.want {
			t.Errorf("after %s: %s, want %s", tc.change, got, tc.want)
		}
	}
	if got := eval(t, p, `getComputedStyle(a,"::before").width`); got != "16px" {
		t.Errorf("pseudo-element width: %s", got)
	}
	p.Do(func(c *Context) {
		if len(c.css.docCandidates) == 0 {
			t.Error("document candidate cache was not exercised")
		}
	})
}

// TestCSSStyleReuse checks that styles dropped by mutations and state
// changes are reused only while their inputs hold: the same matched
// declarations and the same inherited style.
func TestCSSStyleReuse(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	src := `<!DOCTYPE html><style>
.unused .nothing { color: red }
body.on .a { width: 50px }
.a { display: block; width: 20px; height: 10px }
.big { font-size: 20px }
.em { display: block; width: 2em; height: 1px }
.vw { display: block; width: 10vw; height: 1px; margin-left: 1vw }
.p::before { content: attr(data-x) }
.p { display: inline-block }
li::before { content: counter(list-item) ". " }
ul { list-style: none }
li { width: max-content }
</style><body>
<div class=a id=a></div>
<div id=box><span class=em id=em></span></div><div class=big id=big></div>
<span class=vw id=vw></span>
<span class=p id=pp data-x="x"></span>
<details id=det><summary>s</summary><div id=dc>content</div></details>
<ul id=ul><li id=li1>a</li><li id=li2>a</li></ul>
</body>`
	if err := p.SetContent(ctx, src); err != nil {
		t.Fatal(err)
	}
	same := func(js string) bool {
		var ok bool
		p.Do(func(c *Context) {
			n := findByID(c.doc, "a")
			c.Evaluate(`document.body.offsetWidth`) // sheets parsed, styles settled
			before := c.cssStyleOf(n, "")
			c.Evaluate(js)
			ok = c.cssStyleOf(n, "") == before
		})
		return ok
	}
	// a class some selector names drops the subtree: the styles come back
	if !same(`document.body.className = 'unused'; document.body.offsetWidth`) {
		t.Error("style not reused after an unrelated class change")
	}
	// a class that changes the matched rules gives a new style
	if same(`document.body.className = 'on'; document.body.offsetWidth`) {
		t.Error("style reused although its rules changed")
	}
	cases := []struct{ src, want string }{
		{`a.offsetWidth`, "50"},
		{`document.body.className = ''; a.offsetWidth`, "20"},
		{`document.body.className = 'on'; a.offsetWidth`, "50"},
		{`document.body.className = 'unused'; a.offsetWidth`, "20"},
		// the style attribute is a declaration block of its own
		{`a.style.width = '30px'; a.offsetWidth`, "30"},
		{`a.removeAttribute('style'); a.offsetWidth`, "20"},
		// a CSSOM edit changes a block in place: no reuse
		{`document.styleSheets[0].cssRules[2].style.width = '70px'; a.offsetWidth`, "70"},
		{`document.styleSheets[0].cssRules[2].style.width = '20px'; a.offsetWidth`, "20"},
		{`getComputedStyle(a).paddingLeft`, "0px"},
		{`document.styleSheets[0].cssRules[2].style.paddingLeft = '7px'; getComputedStyle(a).paddingLeft`, "7px"},
		// moved under another parent: the inherited font size changes
		{`em.offsetWidth`, "32"},
		{`big.appendChild(em); em.offsetWidth`, "40"},
		{`box.appendChild(em); em.offsetWidth`, "32"},
		// generated content follows attributes and list positions
		{`pp.dataset.x = 'xxxxxxxx'; pp.offsetWidth > 30`, "true"},
		{`pp.dataset.x = ''; pp.offsetWidth`, "0"},
		{`li2.offsetWidth === li1.offsetWidth`, "true"},
		{`const w = li2.offsetWidth; for (let i = 0; i < 9; i++) ul.prepend(document.createElement('li')); li2.offsetWidth > w`, "true"},
		// Closed details keep measurable contents. Only opening the
		// disclosure makes them visible and adds to the details' height.
		{`const closed = det.offsetHeight; !dc.checkVisibility() && dc.offsetHeight > 0`, "true"},
		{`det.open = true; dc.checkVisibility() && det.offsetHeight === closed + dc.offsetHeight`, "true"},
		{`det.open = false; !dc.checkVisibility() && dc.offsetHeight > 0 && det.offsetHeight === closed`, "true"},
	}
	for _, tc := range cases {
		if got := eval(t, p, tc.src); got != tc.want {
			t.Errorf("%s = %q, want %q", tc.src, got, tc.want)
		}
	}
	// another viewport: no reuse of viewport-relative values
	if got := eval(t, p, `vw.offsetWidth === Math.round(innerWidth / 10) && getComputedStyle(vw).marginLeft === innerWidth / 100 + 'px'`); got != "true" {
		t.Errorf("vw: not 10vw wide or a 1vw margin")
	}
	p.SetViewport(800, 600)
	if got := eval(t, p, `document.body.className = 'x'; vw.offsetWidth + ' ' + getComputedStyle(vw).marginLeft`); got != "80 8px" {
		t.Errorf("after resize: vw width and margin = %q, want 80 8px", got)
	}
}

// TestCSSStandIn checks that the children of an element whose new style
// only changes properties they do not read keep their styles, and that
// every other change restyles them.
func TestCSSStandIn(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	src := `<!DOCTYPE html><style>
.bg { background: yellow; border: 2px solid; padding: 3px 4px; width: 300px; outline: 1px solid red }
.red { color: rgb(255, 0, 0) }
.wide { width: 333px }
.flex { display: flex }
.var { --w: 44px }
.pad { padding-left: 5px }
.under { text-decoration: underline }
#c { width: 100px }
#iw { width: inherit; display: block }
#vw { width: var(--w, 10px); display: block }
#ip { padding-left: inherit }
#ip2 { padding-left: inherit }
#vf { padding-left: var(--nope, inherit) }
#vf2 { --y: var(--nope, inherit); padding-left: var(--y) }
#vf3 { padding-left: var(--y, var(--nope, inherit)) }
#s::before { content: "x" }
</style><body>
<div id=p><div id=c><span id=s>text</span><b id=g>g</b></div><span id=iw></span><span id=vw></span><span id=disp>d</span>
<div id=ip><div id=ip2></div></div><div id=vf></div><div id=vf2></div><div id=vf3></div></div>
<div class=under><span id=fp><span id=fc>x</span></span></div>
</body>`
	if err := p.SetContent(ctx, src); err != nil {
		t.Fatal(err)
	}
	// kept reports whether the styles of the elements stay the same
	// objects across js, and the parent's does not
	kept := func(js string, ids ...string) []bool {
		var out []bool
		p.Do(func(c *Context) {
			c.Evaluate(`p.className = ''; document.body.offsetWidth`)
			pn := findByID(c.doc, "p")
			pb := c.cssStyleOf(pn, "")
			var before []*cssElemStyle
			for _, id := range ids {
				before = append(before, c.cssStyleOf(findByID(c.doc, id), ""))
			}
			before = append(before, c.cssStyleOf(findByID(c.doc, "s"), "before"))
			c.Evaluate(js + `; document.body.offsetWidth`)
			if c.cssStyleOf(pn, "") == pb {
				t.Errorf("%s: the parent's style was reused", js)
			}
			for i, id := range ids {
				out = append(out, c.cssStyleOf(findByID(c.doc, id), "") == before[i])
			}
			out = append(out, c.cssStyleOf(findByID(c.doc, "s"), "before") == before[len(ids)])
		})
		return out
	}
	// a background, border, padding, width and outline: children keep
	// their styles (also the grandchildren, and pseudo-elements)
	if got := kept(`p.className = 'bg'`, "c", "s", "g"); got[0] != true || got[1] != true || got[2] != true || got[3] != true {
		t.Errorf("bg: children kept = %v, want all true", got)
	}
	// an inherited property restyles them
	if got := kept(`p.className = 'red'`, "c", "s"); got[0] || got[1] {
		t.Errorf("color: children kept = %v, want false", got)
	}
	cases := []struct{ src, want string }{
		{`p.className = 'red'; getComputedStyle(g).color`, "rgb(255, 0, 0)"},
		{`p.className = 'bg'; getComputedStyle(g).color`, "rgb(0, 0, 0)"},
		// explicitly inherited: inherit, var() falling back to inherit
		{`p.className = 'wide'; iw.offsetWidth`, "333"},
		{`p.className = 'bg'; iw.offsetWidth`, "300"},
		{`p.className = 'var'; vw.offsetWidth`, "44"},
		{`p.className = 'bg'; vw.offsetWidth`, "10"},
		// through a chain of inherit
		{`p.className = 'pad'; getComputedStyle(ip2).paddingLeft`, "5px"},
		{`p.className = 'bg'; getComputedStyle(ip2).paddingLeft`, "4px"},
		{`p.className = ''; getComputedStyle(ip2).paddingLeft`, "0px"},
		// inherit in the definition of --y inherits that variable. With
		// no --y on the parent, only the padding fallbacks inherit padding.
		{`p.className = 'pad'; [vf,vf2,vf3].map(e => getComputedStyle(e).paddingLeft).join(" ")`, "5px 0px 5px"},
		{`getComputedStyle(vf2).getPropertyValue('--y')`, ""},
		{`p.className = 'bg'; [vf,vf2,vf3].map(e => getComputedStyle(e).paddingLeft).join(" ")`, "4px 0px 4px"},
		{`p.style.setProperty("--y","7px"); [vf,vf2,vf3].map(e => getComputedStyle(e).paddingLeft).join(" ")`, "4px 7px 7px"},
		{`p.style.removeProperty("--y"); [vf,vf2,vf3].map(e => getComputedStyle(e).paddingLeft).join(" ")`, "4px 0px 4px"},
		// a flex container blockifies its children
		{`p.className = 'flex'; getComputedStyle(disp).display`, "block"},
		{`p.className = 'bg'; getComputedStyle(disp).display`, "inline"},
		// and the children lay out against the new box
		{`p.className = 'bg'; c.getBoundingClientRect().left - p.getBoundingClientRect().left`, "6"},
	}
	for _, tc := range cases {
		if got := eval(t, p, tc.src); got != tc.want {
			t.Errorf("%s = %q, want %q", tc.src, got, tc.want)
		}
	}
	// text decorations propagate into the children's layout styles
	underlined := func(id, js string) bool {
		var u bool
		p.Do(func(c *Context) {
			c.Evaluate(js + `; document.body.offsetWidth`)
			if e := c.ly.styles[findByID(c.doc, id)]; e.ls != nil {
				u = len(e.ls.Decorations) > 0
			}
		})
		return u
	}
	if underlined("c", `p.className = ''`) || !underlined("c", `p.className = 'under'`) || underlined("c", `p.className = 'bg'`) {
		t.Error("the text decoration of the parent does not follow its class")
	}
	// a floating or positioned element does not pass its parent's on
	if !underlined("fc", ``) || underlined("fc", `fp.style.float = 'left'`) || !underlined("fc", `fp.style.float = ''`) ||
		underlined("fc", `fp.style.position = 'absolute'`) {
		t.Error("the text decoration of the grandparent does not follow the parent's float or position")
	}
}

func findByID(n *html.Node, id string) *html.Node {
	if n.Type == html.ElementNode && attr(n, "id") == id {
		return n
	}
	for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
		if e := findByID(ch, id); e != nil {
			return e
		}
	}
	return nil
}

// The overflow of the body is the viewport's while the root has none: when
// the root gets some, the body's is its own, and its margins no longer
// collapse with those in it.
func TestLayoutBodyOverflow(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := p.SetContent(ctx, `<!DOCTYPE html><style>body { margin: 8px; overflow: hidden } p { margin: 20px 0; height: 10px }</style><body><p id=q></p></body>`); err != nil {
		t.Fatal(err)
	}
	for _, tc := range [][2]string{
		{`document.body.offsetHeight`, "10"},
		{`document.documentElement.style.overflow = 'hidden'; document.body.offsetHeight`, "50"},
		{`document.documentElement.style.color = 'red'; document.body.offsetHeight`, "50"},
		{`document.documentElement.style.overflow = ''; document.body.offsetHeight`, "10"},
		{`document.body.style.overflow = 'visible'; document.documentElement.style.overflow = 'hidden'; document.body.offsetHeight`, "10"},
	} {
		if got := eval(t, p, tc[0]); got != tc[1] {
			t.Errorf("%s = %s, want %s", tc[0], got, tc[1])
		}
	}
}

// TestLayoutKeptOnInertChange checks that changes no style and no layout
// reads keep the computed layout, and that the others recompute it.
func TestLayoutKeptOnInertChange(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	src := `<!DOCTYPE html><style>
.on { width: 50px }
[data-wide] { width: 70px }
.tip::before { content: attr(data-tip) }
div { display: block; width: 20px; height: 10px }
</style><body>
<div id=a></div>
<span class=tip id=tip data-tip=x></span>
<img id=img width=10 height=10>
<ol id=ol><li>a</li></ol>
</body>`
	if err := p.SetContent(ctx, src); err != nil {
		t.Fatal(err)
	}
	kept := func(js string) bool {
		var ok bool
		p.Do(func(c *Context) {
			c.Evaluate(`document.body.offsetWidth`)
			before := c.layoutTree()
			c.Evaluate(js)
			ok = c.layoutTree() == before
		})
		return ok
	}
	cases := []struct {
		js   string
		kept bool
	}{
		{`a.className = 'unused'`, true},
		{`const e = a; e.id = 'a2'; e.id = 'a'`, true},
		{`a.dataset.state = 'open'`, true},
		{`a.setAttribute('aria-expanded', 'true')`, true},
		{`a.title = 'hi'; a.tabIndex = 0; a.setAttribute('role', 'button')`, true},
		{`document.createElement('div').className = 'on'`, true},
		{`const d = document.createElement('div'); d.append('text'); d.id = 'x'`, true},
		// a selector reads it
		{`a.className = 'on'`, false},
		{`a.dataset.wide = ''`, false},
		// content: attr()
		{`tip.dataset.tip = 'longer text'`, false},
		// the layout reads it
		{`img.setAttribute('width', 30)`, false},
		{`ol.setAttribute('start', 5)`, false},
		{`a.hidden = true`, false},
		{`a.hidden = false; a.style.height = '5px'`, false},
		// text and children
		{`a.textContent = 'x'`, false},
		{`a.firstChild.data = 'xx'`, false},
	}
	for _, tc := range cases {
		if got := kept(tc.js); got != tc.kept {
			t.Errorf("%s: layout kept = %v, want %v", tc.js, got, tc.kept)
		}
	}
	for _, tc := range []struct{ js, want string }{
		{`delete a.dataset.wide; a.className = 'unused'; a.offsetWidth`, "20"},
		{`a.className = 'on'; a.offsetWidth`, "50"},
		{`a.className = ''; a.dataset.x = '1'; a.offsetWidth`, "20"},
		{`const w = tip.offsetWidth; tip.dataset.tip = 'a much longer text'; tip.offsetWidth > w`, "true"},
		{`img.setAttribute('width', 40); img.offsetWidth`, "40"},
	} {
		if got := eval(t, p, tc.js); got != tc.want {
			t.Errorf("%s = %q, want %q", tc.js, got, tc.want)
		}
	}
}

// TestCSSInlineStyleKeepsMatches checks that a style attribute change
// keeps the matched rules of the elements below (they inherit again only),
// and that what they inherit, and every other change, still restyles them.
func TestCSSInlineStyleKeepsMatches(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	src := `<!DOCTYPE html><style>
#v { width: var(--w, 10px); display: block }
#k.on::before { content: "on" }
#k::before { content: "k" }
[style*="lime"] .s { width: 77px }
.s { display: block }
</style><body>
<div id=p><span id=c>text</span><span id=v></span><div id=k>k</div><span class=s id=s></span></div>
</body>`
	if err := p.SetContent(ctx, src); err != nil {
		t.Fatal(err)
	}
	var kept bool
	p.Do(func(c *Context) {
		c.Evaluate(`document.body.offsetWidth`)
		c.Evaluate(`p.style.color = 'red'`)
		kept = c.css.matchKept[findByID(c.doc, "c")] && !c.css.matchKept[findByID(c.doc, "p")]
		c.Evaluate(`p.style.color = ''`)
	})
	if !kept {
		t.Error("the matched rules below the element are not kept")
	}
	for _, tc := range []struct{ js, want string }{
		{`getComputedStyle(c).color`, "rgb(0, 0, 0)"},
		{`p.style.color = 'rgb(1, 2, 3)'; getComputedStyle(c).color`, "rgb(1, 2, 3)"},
		{`p.style.setProperty('--w', '33px'); v.offsetWidth`, "33"},
		{`p.style.removeProperty('--w'); v.offsetWidth`, "10"},
		// a selector reads the style attribute
		{`s.offsetWidth > 77`, "true"},
		{`p.style.background = 'lime'; s.offsetWidth`, "77"},
		{`p.style.background = ''; s.offsetWidth > 77`, "true"},
		// a class change drops k (and ::before) to be matched again; its
		// style is computed again, not its ::before, before the parent's
		// style changes
		{`k.className = 'on'; getComputedStyle(k).color; p.style.color = 'red'; getComputedStyle(k, '::before').content`, `"on"`},
		{`getComputedStyle(k).color`, "rgb(255, 0, 0)"},
		// every style dropped (none cached), then a class change
		{`k.className = ''; getComputedStyle(k, '::before').content`, `"k"`},
		{`document.documentElement.style.color = 'blue'; k.className = 'on'; getComputedStyle(k, '::before').content`, `"on"`},
	} {
		if got := eval(t, p, tc.js); got != tc.want {
			t.Errorf("%s = %q, want %q", tc.js, got, tc.want)
		}
	}
}

func TestDetailsContentGeometry(t *testing.T) {
	_, p := newTestPage(t)
	loadHTML(t, p, `<!doctype html><style>
	body {margin:0; font:16px/24px Arial}
	details {width:320px} summary {padding:4px}
	#box, #tail {height:40px;background:red}
	#after {height:200px;background:blue}
	</style><details id=outer><div id=box tabindex=0>hidden</div>
	<summary>Summary</summary>
	<details id=child><summary>Child</summary><div id=tail>tail</div></details>
	</details><div id=after>After</div>`)
	const state = `(() => {
		const s = getComputedStyle(outer,"::details-content");
		const ys = [box, child, tail, after].map(el => el.getBoundingClientRect().y);
		box.focus();
		return [s.display, s.contentVisibility, outer.offsetHeight, box.offsetHeight, ...ys,
			document.elementFromPoint(10,50).id, box.checkVisibility(), document.activeElement === box, box.innerText].join('/');
	})()`
	for _, tc := range []struct{ change, want string }{
		{"", "block/hidden/32/40/32/72/104/32/after/false/false/"},
		{"outer.open = true;", "block/visible/104/40/32/72/104/104/box/true/true/hidden"},
		{"box.blur(); outer.open = false; box.style.height='70px';", "block/hidden/32/70/32/102/134/32/after/false/false/"},
		{"outer.open = child.open = true;", "block/visible/174/70/32/102/134/174/box/true/true/hidden"},
	} {
		if got := eval(t, p, tc.change+state); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.change, got, tc.want)
		}
	}
}

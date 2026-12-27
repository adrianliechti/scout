package browser

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

// A block image splits its inline picture. Its percentage height and
// thus its intrinsic width depend on the containing block above it.
func TestIncrementalLayoutPicture(t *testing.T) {
	_, p := newTestPage(t)
	loadHTML(t, p, `<!doctype html><style>
		#slide {width:max-content;height:100px}
		img {display:block;width:100%;height:100%;max-width:100%}
	</style><div id=slide><picture><img src="https://example.org/photo.png" loading=lazy width=300 height=200></picture></div>`)
	got := eval(t, p, `[slide.offsetWidth, (slide.style.height='200px', slide.offsetWidth),
		(slide.style.height='80px', slide.offsetWidth)].join(',')`)
	if got != "150,300,120" {
		t.Errorf("slide widths %s, want 150,300,120", got)
	}
}

func TestIncrementalLayoutHiddenSubtree(t *testing.T) {
	_, p := newTestPage(t)
	loadHTML(t, p, `<!doctype html><style>
	#panel { display: flex }
	#item::before { content: ""; display: block; height: 8px }
	#item.changed::before { height: 18px }
	</style><div id=panel><span id=item><b id=leaf>text</b></span></div>`)
	p.Do(func(c *Context) {
		item, leaf := findByID(c.doc, "item"), findByID(c.doc, "leaf")
		_, _, _, h := c.Box(item)
		if h == 0 || c.ly.styles[leaf].ls == nil || c.ly.pseudo[cssStyleKey{item, "before"}].ls == nil {
			t.Fatal("missing initial layout")
		}
		c.Evaluate(`panel.style.display = "none"`)
		c.layoutTree()
		_, styled := c.ly.styles[leaf]
		_, pseudo := c.ly.pseudo[cssStyleKey{item, "before"}]
		if styled || pseudo {
			t.Error("restyled a hidden descendant or its pseudo-element")
		}
		c.Evaluate(`item.className = "changed"; leaf.textContent = "updated"`)
		if got := c.cssComputedValue(item, "", "display"); got != "inline" {
			t.Errorf("hidden child's computed display = %s, want inline", got)
		}
		c.Evaluate(`panel.style.display = ""`)
		if _, _, _, after := c.Box(item); after != h+10 {
			t.Errorf("shown height = %g, want %g", after, h+10)
		}
		if !sameAsFresh(t, c) {
			t.Error("shown panel painted differently from a fresh layout")
		}
	})
}

// TestIncrementalLayoutRandom applies random changes to a page with most
// of what layout supports, and checks that each incremental layout is the
// layout computed anew (lyCheck): class toggles that change display,
// positioning, floats, sizes, fonts, generated content and paint-only
// properties; text edits; insertions, removals and moves; attributes that
// layout reads; control values; element scrolling.
func TestIncrementalLayoutRandom(t *testing.T) {
	seeds := 24
	if testing.Short() {
		seeds = 4
	}
	if n, err := strconv.Atoi(os.Getenv("SCOUT_INCR_SEEDS")); err == nil {
		seeds = n // a longer search
	}
	for seed := 1; seed <= seeds; seed++ {
		t.Run(fmt.Sprint(seed), func(t *testing.T) { incrementalRandom(t, seed, 120) })
	}
}

const incrRandomPage = `<!DOCTYPE html><html><head><style>
body { font: 14px Arial; margin: 8px; width: 700px }
.flex { display: flex; gap: 3px; align-items: baseline }
.grid { display: grid; grid-template-columns: repeat(3, 1fr); gap: 2px }
.ib { display: inline-block; vertical-align: middle }
.blk { display: block }
.none { display: none }
.contents { display: contents }
.abs { position: absolute; top: 5px; left: 7px }
.absauto { position: absolute }
.rel { position: relative; top: 3px }
.sticky { position: sticky; top: 0 }
.fixed { position: fixed; bottom: 0; right: 0 }
.fl { float: left; width: 40px }
.fr { float: right }
.clr { clear: both }
.w { width: 120px }
.wp { width: 50% }
.h { height: 30px }
.hp { height: 50% }
.pad { padding: 4px 6px }
.mar { margin: 10px 0 }
.mneg { margin-top: -5px }
.big { font-size: 22px }
.lh { line-height: 2 }
.nowrap { white-space: nowrap }
.pre { white-space: pre }
.ovh { overflow: hidden }
.ova { overflow: auto; max-height: 40px }
.ell { text-overflow: ellipsis; overflow: hidden; white-space: nowrap; width: 60px }
.grow { flex-grow: 1 }
.center { text-align: center }
.col { flex-direction: column }
.wrap { flex-wrap: wrap }
.red { color: red; background: #fee }
.vis { visibility: hidden }
.op { opacity: .5 }
.tf { transform: rotate(5deg) }
.bef::before { content: "[" attr(data-x) "]" }
.aft::after { content: counter(list-item) "!"; display: block }
.cnt::before { content: counter(list-item) ". " }
.ci { counter-increment: c }
.cr { counter-reset: c 2 }
.cu::before { content: counters(c, ".") open-quote }
.cu::after { content: close-quote; counter-increment: c }
.cs { contain: style }
.sib { width: calc(20px * sibling-index()) }
.atw { padding-left: attr(data-x px, 3px) }
.li { display: list-item; list-style: decimal inside }
.outside { list-style-position: outside }
.ratio { aspect-ratio: 2; width: 50px }
.minc { width: min-content }
.maxc { width: max-content }
.bb { box-sizing: border-box; border: 3px solid }
.span2 { grid-column: span 2 }
.ord { order: -1 }
.vam { vertical-align: middle }
.vat { vertical-align: top }
.legacy { display: -webkit-box; -webkit-box-orient: vertical; -webkit-line-clamp: 2; overflow: hidden }
.cq { container-type: inline-size }
@container (min-width: 200px) { .cqc { font-weight: bold; padding-left: 5px } }
.par > * { margin: 2px }
.par:hover { padding: 1px }
section > p:first-child { margin-top: 0 }
li:nth-child(odd) { background: #f4f4f4 }
</style></head><body>
<header class="sticky">Header <a href="#">link</a></header>
<section id="s1" class="par"><p>Paragraph with <b>bold</b>, <i>italic</i> and <a href="#">a link</a> that wraps around the
line at some point because it is long enough to do so in this column.</p><p class="bef" data-x="x">Second <span>span <em>em</em></span> text<br>after break</p></section>
<ol start="3"><li>one</li><li value="7">two</li><li>three <ul><li>nested</li><li>nested 2</li></ul></li></ol>
<div class="flex"><div>flex 1</div><div class="grow">flex 2 <span>inner</span></div><span>three</span> loose text <div class="ib">ib</div></div>
<div class="grid"><div>g1</div><div class="span2">g2</div><div>g3</div><div>g4</div><p>g5</p></div>
<table border="1"><tr><td>a</td><td colspan="2">b</td></tr><tr><td>c</td><td>d</td><td>e <div>block in cell</div></td></tr></table>
<div class="rel" style="height: 60px"><div class="abs">absolute</div><span class="absauto">abs auto</span><div class="fl">float</div>text next to a float that wraps around it for a while</div>
<details open><summary>Summary</summary><div>details content</div></details>
<div class="ova"><p>scroll 1</p><p>scroll 2</p><p>scroll 3</p><p>scroll 4</p></div>
<form><input value="input"> <select><option>a</option><option>bb</option></select> <textarea>text area</textarea> <button>Button</button> <input type="checkbox"></form>
<div id="host"><span slot="a">slotted a</span><span>default slot</span></div>
<p><span class="ib w">inline block with text</span> <img width="30" height="20" alt=""> <span class="contents">contents <b>child</b></span></p>
<div class="cq"><div class="cqc">container query</div></div>
<pre>pre
  formatted</pre>
<div class="legacy">legacy box line one and some more text to clamp in two lines of a narrow box</div>
<footer>Footer</footer>
</body></html>`

const incrRandomScript = `(() => {
let state = SEED >>> 0;
const rnd = () => { state |= 0; state = state + 0x6D2B79F5 | 0; let t = Math.imul(state ^ state >>> 15, 1 | state);
  t = t + Math.imul(t ^ t >>> 7, 61 | t) ^ t; return ((t ^ t >>> 14) >>> 0) / 4294967296; };
const pick = a => a[Math.floor(rnd() * a.length)];
const classes = ['flex','grid','ib','blk','none','contents','abs','absauto','rel','sticky','fixed','fl','fr','clr','w','wp','h','hp',
  'pad','mar','mneg','ci','cr','cu','cs','sib','atw','big','lh','nowrap','pre','ovh','ova','ell','grow','center','col','wrap','red','vis','op','tf','bef','aft','cnt',
  'li','outside','ratio','minc','maxc','bb','span2','ord','vam','vat','legacy','cq','cqc','par'];
const tags = ['div','span','p','b','a','li','section','em','button'];
const words = ['a','word','some longer words','x','text that is long enough to wrap in a narrow box','', ' ', '\n'];
const host = document.getElementById('host');
if (!host.shadowRoot) {
  const r = host.attachShadow({mode: 'open'});
  r.innerHTML = '<style>:host { display: block; border: 1px solid } .in { padding: 2px }</style><div class="in">shadow <slot name="a"></slot> | <slot></slot></div>';
}
const els = () => [...document.body.querySelectorAll('*')].filter(e => e.tagName != 'SCRIPT' && e.tagName != 'STYLE' && e.tagName != 'OPTION');
const texts = () => { const out = []; const w = document.createTreeWalker(document.body, NodeFilter.SHOW_TEXT); while (w.nextNode()) out.push(w.currentNode); return out };
const make = () => { const e = document.createElement(pick(tags)); if (rnd() < .5) e.className = pick(classes); e.textContent = pick(words);
  if (rnd() < .3) { const k = document.createElement(pick(tags)); k.textContent = pick(words); e.appendChild(k) } return e };
const ops = [
  () => { const e = pick(els()), c = pick(classes); e.classList.toggle(c); return 'toggle ' + c + ' on ' + e.tagName },
  () => { const e = pick(els()), c = pick(classes); e.classList.toggle(c); return 'toggle ' + c + ' on ' + e.tagName },
  () => { const t = pick(texts()); if (!t) return 'no text'; t.data = pick(words); return 'text of ' + (t.parentNode && t.parentNode.nodeName) },
  () => { const p = pick(els()); if (['INPUT','TEXTAREA','SELECT','IMG','BR'].includes(p.tagName)) return 'skip';
    const e = make(); const ref = rnd() < .5 ? null : pick([...p.childNodes, null]); p.insertBefore(e, ref); return 'insert ' + e.tagName + ' in ' + p.tagName },
  () => { const e = pick(els()); if (e.id == 'host' || e.tagName == 'HEADER') return 'skip'; e.remove(); return 'remove ' + e.tagName },
  () => { const e = pick(els()), p = pick(els()); if (e.contains(p) || ['INPUT','TEXTAREA','SELECT','IMG','BR'].includes(p.tagName)) return 'skip';
    p.appendChild(e); return 'move ' + e.tagName + ' to ' + p.tagName },
  () => { const e = pick(els()); const a = pick(['value','start','reversed','colspan','open','hidden','data-x','style','slot']);
    switch (a) {
    case 'reversed': case 'open': case 'hidden': e.toggleAttribute(a); break;
    case 'style': e.setAttribute('style', pick(['width: 80px', 'padding: 3px', 'display: inline', 'color: blue', 'margin-left: 4px', ''])); break;
    case 'slot': e.setAttribute('slot', pick(['a', 'b', ''])); break;
    default: e.setAttribute(a, String(Math.floor(rnd() * 4) + 1)) }
    return 'attr ' + a + ' on ' + e.tagName },
  () => { const f = document.querySelector('input'); if (f) f.value = pick(words); const s = document.querySelector('select'); if (s) s.selectedIndex = Math.floor(rnd() * 2);
    const ta = document.querySelector('textarea'); if (ta) ta.value = pick(words); const cb = document.querySelector('input[type=checkbox]'); if (cb) cb.checked = !cb.checked; return 'controls' },
  () => { const e = pick([...document.querySelectorAll('.ova, .ovh')]); if (!e) return 'no scroller'; e.scrollTop += 7; e.scrollLeft += 3; return 'scroll ' + e.tagName },
  () => { const e = pick(els()); if (['INPUT','TEXTAREA','SELECT','IMG','BR'].includes(e.tagName) || e.id == 'host') return 'skip';
    e.innerHTML = pick(['<b>bold</b> text', '<div class="ib">x</div><div>y</div>', '<li>i1</li><li>i2</li>', 'plain', '<span class="fl">f</span>after']); return 'innerHTML of ' + e.tagName },
  () => { const st = document.createElement('style'); st.textContent = pick(rules); document.head.appendChild(st); return 'add style' },
  () => { const ss = document.querySelectorAll('head style'); if (ss.length < 2) return 'skip'; const st = ss[ss.length - 1];
    if (rnd() < .5) { st.remove(); return 'remove style' } st.textContent = pick(rules); return 'style text' },
  () => { const sh = document.styleSheets[document.styleSheets.length - 1]; sh.insertRule(pick(rules), sh.cssRules.length); return 'insertRule' },
];
const rules = ['.par { font-size: 18px }', 'p { margin: 3px 0 }', 'li { padding-left: 4px }', 'div { line-height: 1.5 }', '.flex > * { flex: 1 }',
  'b { display: block }', 'td { padding: 5px }', 'span { color: green }', '* { box-sizing: border-box }', 'section { display: flex }',
  'a::after { content: " >" }', 'em { float: right }', 'p:first-child { color: blue }', 'ol { padding: 0 }'];
window.step = () => { const d = pick(ops)(); document.body.offsetHeight; const e = pick(els()); if (e) e.getBoundingClientRect(); return d };
})()`

func incrementalRandom(t *testing.T, seed, n int) {
	var failed string
	lyVerify, lyVerifyFailed = true, func(d string) {
		if failed == "" {
			failed = d
		}
	}
	defer func() { lyVerify, lyVerifyFailed = false, nil }()
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	if err := p.SetContent(ctx, incrRandomPage); err != nil {
		t.Fatal(err)
	}
	if got := eval(t, p, strings.Replace(incrRandomScript, "SEED", fmt.Sprint(seed*7919), 1)+`; document.body.offsetHeight > 0`); got != "true" {
		t.Fatal(got)
	}
	var log []string
	for i := 0; i < n; i++ {
		d := eval(t, p, `step()`)
		log = append(log, d)
		if strings.HasPrefix(d, "ERR") {
			t.Fatalf("step %d: %s", i, d)
		}
		if failed != "" {
			if len(log) > 8 && !testing.Verbose() {
				log = log[len(log)-8:]
			}
			t.Fatalf("seed %d step %d (%s): incremental layout differs: %s\nlast steps: %s", seed, i, d, failed, strings.Join(log, "; "))
		}
	}
}

const shadowRandomScript = `(() => {
let s = SEED;
const rnd = () => (s = (s * 1103515245 + 12345) & 0x7fffffff) / 0x7fffffff;
const pick = (a) => a[Math.floor(rnd() * a.length)];
const css = ['p { margin: 3px }', '.a { color: green; padding: 2px }', ':host { display: block; border: 1px solid }', ':host(.b) { color: navy; font-size: 18px }',
  '::slotted(*) { letter-spacing: 1px }', '::slotted(.a) { color: red; display: inline-block }', 'slot { color: purple }', 'slot[name=x] { font-weight: bold; display: block }',
  '.a + * { text-indent: 4px }', '* > :first-child { padding-left: 5px }', 'div { line-height: 1.5 }', '.b slot { font-style: italic }', 'span { font-size: 1.2em }',
  '.a { counter-increment: k }', '.b::before { content: counter(k) open-quote }', 'section::after { content: counters(k, "."); counter-reset: k 3 }'];
const roots = () => { const out = [document.body]; for (let i = 0; i < out.length; i++) for (const e of out[i].querySelectorAll('*')) if (e.shadowRoot) out.push(e.shadowRoot); return out; };
const els = () => roots().flatMap((r) => [...r.querySelectorAll('*:not(style)')]);
const make = (depth) => {
  const e = document.createElement(pick(['div', 'p', 'span', 'section', 'slot', 'slot']));
  if (rnd() < .5) e.className = pick(['a', 'b', 'a b']);
  if (rnd() < .3) e.slot = pick(['x', 'y']);
  if (e.localName == 'slot' && rnd() < .5) e.name = pick(['x', 'y']);
  if (rnd() < .6) e.append('text ' + Math.floor(rnd() * 100));
  if (depth < 3) for (let i = Math.floor(rnd() * 3); i > 0; i--) e.append(make(depth + 1));
  if (depth < 3 && rnd() < .4 && ['div', 'p', 'span', 'section'].includes(e.localName)) {
    const r = e.attachShadow({ mode: 'open' });
    if (rnd() < .6) r.append(style());
    r.append(make(depth + 1), make(depth + 1));
  }
  return e;
};
const style = () => Object.assign(document.createElement('style'), { textContent: pick(css) + pick(css) });
for (let i = 0; i < 6; i++) document.body.append(make(0));
const ops = [
  () => { pick([...roots(), ...els()]).append(make(1)); return 'append' },
  () => { const e = pick(els()); e.before(make(1)); return 'before' },
  () => { const e = pick(els()); if (e.parentNode != document.body) e.remove(); return 'remove ' + e.localName },
  () => { const a = pick(els()), b = pick(els()); try { b.append(a) } catch { return 'skip' } return 'move ' + a.localName + ' to ' + b.localName },
  () => { const e = pick(els()); e.slot = pick(['', 'x', 'y']); return 'slot=' },
  () => { const e = pick(els().filter((e) => e.localName == 'slot')); if (e) e.name = pick(['', 'x', 'y']); return 'name=' },
  () => { const e = pick(els()); e.className = pick(['', 'a', 'b', 'a b']); return 'class=' },
  () => { const e = pick(els()); e.style.color = pick(['', 'orange', 'teal']); return 'style=' + e.localName },
  () => { const e = pick(els().filter((e) => e.localName == 'slot')); if (e) e.style.fontSize = pick(['', '20px', '9px']); return 'style of slot' },
  () => { const e = pick(els()); if (!e.shadowRoot && ['div', 'p', 'span', 'section'].includes(e.localName)) e.attachShadow({ mode: 'open' }).append(make(2)); return 'attach' },
  () => { pick(roots()).append(style()); return 'add style' },
  () => { const e = pick(roots().flatMap((r) => [...r.querySelectorAll('style')])); if (e) { if (rnd() < .5) e.remove(); else e.textContent = pick(css) } return 'change style' },
];
const props = ['color', 'font-size', 'font-weight', 'font-style', 'display', 'letter-spacing', 'line-height', 'text-indent', 'margin-top', 'padding-left', 'border-top-width'];
window.dump = () => els().map((e) => e.localName + '.' + e.className + ' ' + (e.textContent || '').slice(0, 9) + ': ' + props.map((p) => getComputedStyle(e)[p]).join(' ')).join('\n');
window.step = () => { const d = pick(ops)(); const k = rnd(); if (k < .6) document.body.offsetHeight; else if (k < .8) { const e = pick(els()); if (e) getComputedStyle(e).color } return d };
})()`

// TestShadowTreesRandom checks that styles and layouts kept up to date
// across random changes of nested shadow trees, their slots and their style
// sheets are those computed from scratch.
func TestShadowTreesRandom(t *testing.T) {
	seeds, steps := 12, 60
	for seed := 1; seed <= seeds; seed++ {
		shadowRandom(t, seed, steps)
	}
}

func shadowRandom(t *testing.T, seed, n int) {
	var failed string
	lyVerify, lyVerifyFailed = true, func(d string) {
		if failed == "" {
			failed = d
		}
	}
	defer func() { lyVerify, lyVerifyFailed = false, nil }()
	_, p := newTestPage(t)
	defer p.Close()
	loadHTML(t, p, `<!DOCTYPE html><style>.a { color: maroon } p > .b { font-size: 15px }</style><body>`)
	eval(t, p, strings.Replace(shadowRandomScript, "SEED", fmt.Sprint(seed*7919), 1)+`; 0`)
	var log []string
	for i := 0; i < n; i++ {
		log = append(log, eval(t, p, `step()`))
		if len(log) > 8 {
			log = log[1:]
		}
		got := ""
		if i%4 == 3 {
			got = eval(t, p, `dump()`)
			_ = p.Do(func(c *Context) { c.cssChanged() })
			if want := eval(t, p, `dump()`); got != want {
				g, w := strings.Split(got, "\n"), strings.Split(want, "\n")
				for j := range w {
					if j >= len(g) || g[j] != w[j] {
						t.Fatalf("seed %d step %d: kept %q, computed anew %q\nlast steps: %s", seed, i, g[min(j, len(g)-1)], w[j], strings.Join(log, "; "))
					}
				}
			}
		}
		if failed != "" {
			t.Fatalf("seed %d step %d: incremental layout differs: %s\nlast steps: %s", seed, i, failed, strings.Join(log, "; "))
		}
	}
}

// TestSlotsMoved checks that a slot that takes over the nodes of another,
// or gives them back, has the other laid out again.
func TestSlotsMoved(t *testing.T) {
	_, p := newTestPage(t)
	loadHTML(t, p, `<!DOCTYPE html><body><div id=h><b id=b>light</b></div>`)
	eval(t, p, `const r = h.attachShadow({ mode: 'open' }); r.innerHTML = '<div id=one></div><div id=two style="padding-left: 50px"><slot></slot></div>'; const s0 = document.createElement('slot');
const at = () => [b.getBoundingClientRect().x, r.getElementById('two').offsetHeight > 0].join(); 0`)
	for _, c := range [][2]string{{`at()`, "58,true"}, {`r.getElementById('one').append(s0); at()`, "8,false"}, {`s0.remove(); at()`, "58,true"}} {
		if got := eval(t, p, c[0]); got != c[1] {
			t.Errorf("%s = %s, want %s", c[0], got, c[1])
		}
	}
}

// A full-height flex container below auto-height blocks uses the viewport in
// quirks mode. The cache must follow a change to the nearest definite height.
func TestQuirksPercentageHeight(t *testing.T) {
	const page = `<style>
		body { margin:8px; padding:2px }
		#wrapper { position:relative; padding:3px }
		#screen { display:flex; height:100% }
		#preview { position:relative; min-height:100%; width:100% }
		#dialog { position:absolute; inset:0; display:flex; padding:16px }
		#card { max-height:100%; height:850px }
	</style><div id=mount><div id=wrapper><div id=screen><div id=preview>
	<div id=dialog><div id=card></div></div></div></div></div></div>`
	_, p := newTestPage(t)
	p.SetViewport(800, 600)
	loadHTML(t, p, page)
	const check = `[screenEl.offsetHeight,preview.offsetHeight,card.offsetHeight].join(',')`
	const init = `window.screenEl=document.getElementById('screen');`
	if got := eval(t, p, init+check); got != "580,580,548" {
		t.Errorf("initial size %s", got)
	}
	p.SetViewport(800, 430)
	if got := eval(t, p, check); got != "410,410,378" {
		t.Errorf("resized %s", got)
	}
	if got := eval(t, p, `mount.style.height='200px';`+check); got != "200,200,168" {
		t.Errorf("definite ancestor %s", got)
	}
	if got := eval(t, p, `wrapper.style.position='absolute'; screenEl.offsetHeight`); got != "0" {
		t.Errorf("through an absolute block %s", got)
	}
	loadHTML(t, p, "<!doctype html>"+page)
	if got := eval(t, p, init+`screenEl.offsetHeight`); got != "0" {
		t.Errorf("standards mode height %s", got)
	}
}

// In quirks and limited-quirks modes only text on the current line
// gives an unpadded inline its font height. A br alone still has a line.
func TestLineHeightQuirks(t *testing.T) {
	const markup = `<style>div{font:20px/30px Arial}span{font:10px/10px Arial}i{font:30px/40px Arial}</style>
<div><span>X</span></div><div><i><span>X</span></i></div><div>X<i> </i></div>
<div><img width=4 height=5><br></div><div><br></div><div><span>X</span> <span>X</span></div>
<div>X<i style="padding-left:1px"></i></div><div><span style="vertical-align:50px">X</span></div>
<div><i><span>X</span><br></i></div><div><i><img width=4 height=5><br></i></div>`
	const quirks = "10 10 30 5 30 30 40 10 10 5 0"
	for _, tc := range []struct{ doctype, want string }{
		{"", quirks},
		{`<!DOCTYPE HTML PUBLIC "-//W3C//DTD HTML 4.01 Transitional//EN" "http://www.w3.org/TR/html4/loose.dtd">`, quirks},
		{`<!DOCTYPE html>`, "30 40 40 30 30 30 40 66 40 40 22"},
	} {
		_, p := newTestPage(t)
		if err := p.SetContent(context.Background(), tc.doctype+markup); err != nil {
			t.Fatal(err)
		}
		got := eval(t, p, `[...document.querySelectorAll("div"), document.querySelector("br")].map(el=>el.getBoundingClientRect().height).join(" ")`)
		if got != tc.want {
			t.Errorf("%q: heights %s, want %s", tc.doctype, got, tc.want)
		}
	}
}

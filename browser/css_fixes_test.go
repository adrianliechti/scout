package browser

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"
)

// TestCSSFixes covers CSS parsing and cascade fixes found comparing sites
// with Chrome (tools/pagecompare): the expected values are Chrome's.
func TestCSSFixes(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := p.SetContent(ctx, `<!DOCTYPE html><style>
:root{--w:4px;--c:red;--b:var(--w)solid;--k:unset}
body{margin:0;font:16px Arial}
#a{border-left:var(--w)solid var(--c);border-top:var(--b) var(--c)}
#g{display:grid;width:800px;grid-template-columns:minmax(0,1fr)max(340px,10px)}
#m{margin:calc(20px + 3px)calc(40px);background-position:50%0}
html{box-sizing:border-box}
*,::before,::after{box-sizing:inherit}
.b{all:unset;display:block;width:200px;height:40px;padding:20px}
.c{all:unset;display:block;width:200px;height:40px;padding:20px;border:5px solid red}
.r{direction:rtl;color:red;margin-left:7px}
.r2{all:initial}
.r3{all:inherit}
.v{all:var(--k)}
.f{all:foo}
.t2{margin-inline-start:9px}
.t3{all:unset}
.t4{all:unset;margin-inline-start:2px;margin-left:5px}
.t5{margin-left:5px;all:unset;margin-inline-start:2px}
.e1{padding-bottom:calc(env(safe-area-inset-bottom, 0) + 20px)}
.e2{padding-bottom:env(safe-area-inset-bottom, 20px)}
.e3{padding-bottom:env(foo-bar, 20px)}
.e4{padding-bottom:env(foo-bar)}
.e5{width:calc(env(preferred-text-scale) * 10px)}
.e6{padding-bottom:env(SAFE-AREA-INSET-TOP, 3px);--q:env(safe-area-inset-top)}
@keyframes k{from{background-color:red}to{background-color:blue}}
.p::after{content:"";animation:k 1s linear paused;animation-delay:-0.5s}
.p::before{animation:k 1s linear paused;animation-delay:-0.5s}
#w::after{content:"";opacity:.2}
</style>
<div id=a>a</div><div id=g><i>x</i><i>y</i></div><div id=m>m</div>
<button class=b id=b>all unset</button><div class=c id=c>div all unset</div>
<div class=r><div class="r r2" id=r2>x</div><div class=r3 id=r3>y</div></div>
<div class="r v" id=v>v</div><div class="r f" id=f>f</div>
<div class="t3 t2" id=t3>t</div><div class=t4 id=t4>t</div><div class=t5 id=t5>t</div>
<div class=e1 id=e1>e</div><div class=e2 id=e2>e</div><div class=e3 id=e3>e</div><div class=e4 id=e4>e</div><div class=e5 id=e5>e</div><div class=e6 id=e6>e</div>
<div class=p id=pa></div><div id=w></div>
<script>
window.cs = (e, p, ps) => getComputedStyle(e, ps).getPropertyValue(p);
window.size = (e) => { const r = e.getBoundingClientRect(); return r.width + 'x' + r.height };
</script>`); err != nil {
		t.Fatal(err)
	}
	cases := []struct{ src, want string }{
		// Minified CSS: words after a function need no whitespace, and a
		// var() substitutes tokens, not text.
		{`[cs(a, 'border-left-width'), cs(a, 'border-left-style'), cs(a, 'border-top-width'), cs(a, 'border-top-style')].join(' ')`, "4px solid 4px solid"},
		{`cs(g, 'grid-template-columns')`, "460px 340px"},
		{`cs(m, 'margin') + ' | ' + cs(m, 'background-position')`, "23px 40px | 50% 0px"},
		{`(() => { const d = document.createElement('div'); d.style.cssText = 'margin:calc(1px)calc(2px);grid-template-columns:1fr[b]2fr;--x:var(--w)solid'; return [d.style.margin, d.style.gridTemplateColumns, d.style.getPropertyValue('--x')].join(' | ') })()`,
			"calc(1px) calc(2px) | 1fr [b] 2fr | var(--w)solid"},
		// all: every longhand but direction and unicode-bidi, in
		// declaration order; only the CSS-wide keywords
		{`[size(b), cs(b, 'box-sizing'), cs(b, 'font-size'), cs(b, 'display')].join(' ')`, "240x80 content-box 16px block"},
		{`size(c) + ' ' + cs(c, 'box-sizing')`, "250x90 content-box"},
		{`[cs(r2, 'direction'), cs(r2, 'color'), cs(r2, 'margin-left'), cs(r2, 'display')].join(' ')`, "rtl rgb(0, 0, 0) 0px inline"},
		{`[cs(r3, 'direction'), cs(r3, 'color'), cs(r3, 'margin-left')].join(' ')`, "rtl rgb(255, 0, 0) 7px"},
		{`[cs(v, 'direction'), cs(v, 'color'), cs(v, 'margin-left'), cs(v, 'display')].join(' ')`, "rtl rgb(0, 0, 0) 0px inline"},
		{`[cs(f, 'direction'), cs(f, 'color'), cs(f, 'margin-left')].join(' ')`, "rtl rgb(255, 0, 0) 7px"},
		{`[t3, t4, t5].map(e => cs(e, 'margin-left')).join(' ')`, "0px 5px 2px"},
		{`'[' + cs(b, 'all') + ']'`, "[]"},
		// env(): the desktop values of the variables Chrome defines, else
		// the fallback (an invalid one is no matter when it is not used)
		{`[e1, e2, e3, e4, e6].map(e => cs(e, 'padding-bottom')).join(' ') + ' ' + cs(e5, 'width')`, "20px 0px 20px 0px 3px 10px"},
		{`cs(e6, '--q')`, "0px"},
		// CSS animations and Web Animations of ::before and ::after (when
		// they are generated)
		{`cs(pa, 'background-color', '::after') + ' | ' + cs(pa, 'background-color', '::before')`, "rgb(128, 0, 128) | rgba(0, 0, 0, 0)"},
		{`(() => { const a = w.animate({ opacity: [0, 1] }, { duration: 1000, pseudoElement: '::after' }); a.pause(); a.currentTime = 500; return [cs(w, 'opacity', '::after'), cs(w, 'opacity'), w.getAnimations().length, w.getAnimations({ subtree: true }).length].join(' ') })()`,
			"0.5 1 0 1"},
	}
	for _, tc := range cases {
		if got := eval(t, p, tc.src); got != tc.want {
			t.Errorf("%s = %q, want %q", tc.src, got, tc.want)
		}
	}
}

// TestPseudoAnimationEvents: the events of a pseudo-element's animation
// fire at its element, with its pseudoElement (css-animations-1 §4.2).
func TestPseudoAnimationEvents(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := p.SetContent(ctx, `<!DOCTYPE html><style>
@keyframes k { from { opacity: 0 } to { opacity: 1 } }
.q::after { content: "x"; animation: k .05s linear }
</style><div class=q id=q></div><script>
window.log = [];
for (const t of ['animationstart', 'animationend']) q.addEventListener(t, (e) => log.push(t + ':' + e.animationName + ':' + e.pseudoElement));
</script>`); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for eval(t, p, `log.length`) != "2" && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if got, want := eval(t, p, `log.join()`), "animationstart:k:::after,animationend:k:::after"; got != want {
		t.Fatalf("events = %q, want %q", got, want)
	}
}

// TestTextBoxTrimLineClamp: text-box-trim in a line clamp container; one
// whose lines end right at the clamp keeps its end (Chrome's values).
func TestTextBoxTrimLineClamp(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := p.SetContent(ctx, `<!DOCTYPE html><style>
body{margin:0;font:16px/24px Arial}
p{margin:0 0 8px;width:200px;text-box-trim:trim-both}
.c{overflow:hidden;display:-webkit-box;-webkit-box-orient:vertical}
</style>
<p class=c style="-webkit-line-clamp:1">clamped one line</p>
<p class=c style="-webkit-line-clamp:1">clamped one line with a lot more words so it wraps around</p>
<p class=c style="-webkit-line-clamp:2">two lines exactly here ok fine words</p>
<p class=c style="-webkit-line-clamp:3">clamped two lines with more words here to wrap around twice or more ok more words more</p>
<p class=c style="-webkit-line-clamp:3">short</p>
<p class=c style="-webkit-line-clamp:1;text-box-trim:trim-end">clamped one line</p>
<p>plain one line</p>`); err != nil {
		t.Fatal(err)
	}
	const src = `[...document.querySelectorAll('p')].map(e => e.getBoundingClientRect().height).join(' ')`
	if got, want := eval(t, p, src), "21 17 45 65 17 24 17"; got != want {
		t.Errorf("heights = %q, want %q", got, want)
	}
}

// TestLongClassLists covers matching classes of long class attributes
// (split into sets once): rules, querySelector and matches, after the
// attribute changes in place, and quirks mode's case-insensitive classes.
func TestLongClassLists(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var classes []string
	for i := range 20 {
		classes = append(classes, fmt.Sprintf("u-%d", i))
	}
	long := strings.Join(classes, " ") + " u-margin-2 u-flex" // distinct: classList keeps them
	if err := p.SetContent(ctx, `<!DOCTYPE html><style>.x{order:1} .u-flex.y{order:2} .z .x{order:3} .a\:b{order:4}</style>`+
		`<div id=o class="`+long+` z"><p id=e class="`+long+` x"></p><p id=f class="`+long+` a:b"></p></div>`); err != nil {
		t.Fatal(err)
	}
	got := eval(t, p, `(() => {
		const o = id => getComputedStyle(document.getElementById(id)).order;
		const e = document.getElementById("e"), out = [o("e"), o("f"), document.querySelectorAll(".u-flex.x").length, e.matches(".z > .u-margin-2")];
		e.classList.add("y"); out.push(o("e"));
		e.className = e.className.replace(/\bx\b/, "w") + " ".repeat(3); out.push(o("e"));
		e.className = e.className.replace("u-flex", "u-flexx"); out.push(o("e"));
		document.getElementById("o").classList.remove("z"); e.classList.add("x"); out.push(o("e"));
		return out.join(" ") })()`)
	if want := "3 4 1 true 3 2 0 1"; got != want {
		t.Errorf("got %s, want %s", got, want)
	}
	// quirks mode: classes match ASCII case-insensitively
	if err := p.SetContent(ctx, `<style>.ABC{order:5}</style><p id=q class="`+long+` abc"></p>`); err != nil {
		t.Fatal(err)
	}
	if got := eval(t, p, `getComputedStyle(document.getElementById("q")).order`); got != "5" {
		t.Errorf("quirks: got %s, want 5", got)
	}
}

// TestStyleSheetInInertDocument: a <style> in a document without a
// browsing context has a sheet, as in Chrome 158. google.com builds a
// style rule in one (createHTMLDocument, then style.sheet.insertRule) and
// threw "Cannot read properties of null (reading 'insertRule')".
func TestStyleSheetInInertDocument(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := p.SetContent(ctx, `<!DOCTYPE html><body>`); err != nil {
		t.Fatal(err)
	}
	cases := []struct{ src, want string }{
		{`(() => { const a = document.implementation.createHTMLDocument(''); const b = a.createElement('style'); a.head.appendChild(b);
			b.sheet.insertRule('.x{color:red}', 0); return b.sheet.cssRules[0].cssText + ' ' + a.styleSheets.length })()`, ".x { color: red; } 1"},
		{`new DOMParser().parseFromString('<style>p{}</style>', 'text/html').querySelector('style').sheet.cssRules.length`, "1"},
		{`(() => { const x = document.implementation.createDocument('http://www.w3.org/1999/xhtml', 'html');
			const s = x.createElementNS('http://www.w3.org/1999/xhtml', 'style'); x.documentElement.append(s); return String(s.sheet) })()`, "[object CSSStyleSheet]"},
		{`(() => { const t = document.createElement('template'); t.innerHTML = '<style>p{}</style>'; return t.content.querySelector('style').sheet })()`, "null"},
		{`document.createElement('style').sheet`, "null"},
		{`(() => { const a = document.implementation.createHTMLDocument(''); const l = a.createElement('link'); l.rel = 'stylesheet';
			l.href = 'data:text/css,p{}'; a.head.append(l); return l.sheet })()`, "null"},
		{`document.styleSheets.length`, "0"},
	}
	for _, tc := range cases {
		if got := eval(t, p, tc.src); got != tc.want {
			t.Errorf("%s = %q, want %q", tc.src, got, tc.want)
		}
	}
}

// TestCSSAuditFixes: values the CSS audit of tools/pagecompare found
// scout reading otherwise than Chrome 158 (whose results these are).
// WebKit's -webkit-min-device-pixel-ratio media feature was unknown to
// scout (ok.ru, zalando.ch, washingtonpost.com); it took -webkit-hyphens,
// which Chrome no longer has, so Tailwind's @supports test for Safari held
// (vercel.com, notion.com); and it kept any filter, IE's alpha(opacity=65)
// included (pushy.me), which gave elements a stacking context.
func TestCSSAuditFixes(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := p.SetContent(ctx, `<!DOCTYPE html><body>`); err != nil {
		t.Fatal(err)
	}
	mq := func(q string) string { return `matchMedia('` + q + `').media + ' ' + matchMedia('` + q + `').matches` }
	filter := func(v string) string {
		return `(() => { const d = document.createElement('div'); d.style.filter = '` + v + `'; return d.style.filter !== '' })()`
	}
	cases := []struct{ src, want string }{
		{mq(`(-webkit-min-device-pixel-ratio: 1)`), "(-webkit-min-device-pixel-ratio: 1) true"},
		{mq(`screen and (-webkit-min-device-pixel-ratio: 0)`), "screen and (-webkit-min-device-pixel-ratio: 0) true"},
		{mq(`(-webkit-max-device-pixel-ratio: 0.5)`), "(-webkit-max-device-pixel-ratio: 0.5) false"},
		{mq(`(-webkit-min-device-pixel-ratio: 1.5)`), "(-webkit-min-device-pixel-ratio: 1.5) false"},
		{mq(`(-webkit-device-pixel-ratio: 1)`), "(-webkit-device-pixel-ratio: 1) true"},
		{`CSS.supports('-webkit-hyphens', 'none') + ' ' + ('webkitHyphens' in document.body.style) + ' ' + CSS.supports('hyphens', 'none')`, "false false true"},
		{`CSS.supports('(((-webkit-hyphens:none)) and (not (margin-trim:inline))) or ((-moz-orient:inline) and (not (color:rgb(from red r g b))))')`, "false"},
		{`CSS.supports('-webkit-font-kerning', 'none') + ' ' + CSS.supports('-webkit-font-variant-ligatures', 'none')`, "false false"},
		{filter(`alpha(opacity=65)`), "false"},
		{filter(`progid:DXImageTransform.Microsoft.gradient(enabled = false)`), "false"},
		{filter(`blur(2px) foo(1)`), "false"},
		{filter(`blur(-1px)`), "false"},
		{filter(`drop-shadow(1px red 2px)`), "false"},
		{filter(`url(#x) blur() opacity(50%) hue-rotate(0) drop-shadow(red 1px 2px)`), "true"},
		{filter(`blur(calc(2px + 1px)) drop-shadow(0 0 2px rgba(0,0,0,.5))`), "true"},
		// at-rule() (airbnb.com tests @supports at-rule(@starting-style))
		{`['@starting-style', '@layer', ' @LAYER ', '@scope', '@-webkit-keyframes', '@swash', '@top-left', '@charset', '@foo', 'layer', '@custom-media']
			.map(n => CSS.supports('at-rule(' + n + ')')).join()`, "true,true,true,true,true,true,true,false,false,false,false"},
		{`CSS.supports('not at-rule(@scope)')`, "false"},
	}
	for _, tc := range cases {
		if got := eval(t, p, tc.src); got != tc.want {
			t.Errorf("%s = %q, want %q", tc.src, got, tc.want)
		}
	}
}

// TestNestedDeclarations: declarations after a nested rule form a
// CSSNestedDeclarations rule that comes after that rule in the cascade,
// as in Chrome 158 (whose CSSOM and colors these are); an invalid rule
// ends no run. scout put them with the rule's own declarations: fastly.com
// had 145 such rules.
func TestNestedDeclarations(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := p.SetContent(ctx, `<!DOCTYPE html><style>
.t { color: rgb(1, 0, 0); & { color: rgb(2, 0, 0) } color: rgb(3, 0, 0) }
.u { color: rgb(1, 0, 0); &.u { color: rgb(2, 0, 0) } color: rgb(3, 0, 0) }
</style><p class=t id=t>t</p><p class=u id=u>u</p>`); err != nil {
		t.Fatal(err)
	}
	eval(t, p, `window.dump = text => { const s = new CSSStyleSheet(); s.replaceSync(text);
		const d = rules => [...rules].map(x => x.constructor.name.replace(/^CSS|Rule$/g, '') + (x.selectorText ? '(' + x.selectorText + ')' : '') +
			(x.style ? '{' + x.style.cssText + '}' : '') + (x.cssRules && x.cssRules.length ? '[' + d(x.cssRules) + ']' : '')).join(',');
		return d(s.cssRules); }; ''`)
	cases := []struct{ src, want string }{
		{`dump('.t { color: red; & th { color: blue } color: green; & td {} width: 1px }')`,
			"Style(.t){color: red;}[Style(& th){color: blue;},NestedDeclarations{color: green;},Style(& td){},NestedDeclarations{width: 1px;}]"},
		{`dump('.t { color: red; @foo {} color: green }')`, "Style(.t){color: green;}"},
		{`dump('.t { color: red; @media screen { color: blue } color: green }')`,
			"Style(.t){color: red;}[Media[NestedDeclarations{color: blue;}],NestedDeclarations{color: green;}]"},
		{`dump('.t { & th {} ; }')`, "Style(.t){}[Style(& th){}]"},
		{`getComputedStyle(t).color + ' ' + getComputedStyle(u).color`, "rgb(3, 0, 0) rgb(2, 0, 0)"},
	}
	for _, tc := range cases {
		if got := eval(t, p, tc.src); got != tc.want {
			t.Errorf("%s\n got %s\nwant %s", tc.src, got, tc.want)
		}
	}
}

// TestFormControlDisplay: Chrome 158's computed display and overflow for
// form controls, legends and frames. A form control with a native
// appearance computes display: inline to inline-block (wikipedia.org's
// language button), list-item and table to block; a legend is
// blockified; iframe, embed and object clip their content whatever the
// page's overflow (corriere.it's iframe).
func TestFormControlDisplay(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := p.SetContent(ctx, `<!DOCTYPE html><button id=b1 style="display:inline">x</button>
<button id=b2 style="display:inline;appearance:none">x</button><button id=b3 style="display:table-row">x</button>
<button id=b4 style="display:list-item">x</button><button id=b5 style="display:contents">x</button>
<input id=i1 style="display:inline"><select id=s1 style="display:inline"></select><textarea id=t1 style="display:inline"></textarea>
<progress id=p1 style="display:inline"></progress><input id=h1 type=hidden style="display:inline">
<legend id=l1 style="display:inline">l</legend><fieldset><legend id=l2 style="display:inline-flex">l</legend></fieldset>
<iframe id=f1 style="overflow:hidden"></iframe><img id=m1 style="overflow:hidden"><video id=v1></video>`); err != nil {
		t.Fatal(err)
	}
	src := `['b1','b2','b3','b4','b5','i1','s1','t1','p1','h1','l1','l2'].map(id => getComputedStyle(document.getElementById(id)).display).join() +
		' ' + ['f1','m1','v1'].map(id => getComputedStyle(document.getElementById(id)).overflowX).join()`
	want := "inline-block,inline,inline-block,block,contents,inline-block,inline-block,inline-block,inline-block,none,block,flex clip,hidden,clip"
	if got := eval(t, p, src); got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

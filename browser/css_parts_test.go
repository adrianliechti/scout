package browser

import (
	"context"
	"strings"
	"testing"
	"time"
)

// ::part(), exportparts and ::slotted(), the values Chrome gives.
func TestCSSParts(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := p.SetContent(ctx, `<!DOCTYPE html><style>
x-a::part(p) { color: rgb(1, 2, 3); width: 40px } x-a::part(p)::before { content: "z" } x-a.k::part(q) { color: rgb(9, 9, 9) }
x-a::part(a b) { top: 5px } x-a::part(inline) { left: 3px; right: 3px !important } x-a::part(imp) { width: 9px; height: 9px !important }
x-a::part(out) { top: 8px } x-a::part(inner) { top: 9px } x-a::part(P2) { top: 1px } x-a::part(p2) { bottom: 1px }
#h::part(sp) { opacity: 0.5 } .c1.c2.c3::part(sp) { opacity: 0.7 } ::part(any) { opacity: 0.2 } x-a::part(sp):first-child { opacity: 0.1 }
b { font-size: 11px }
</style><x-a id=h class="c1 c2 c3"><b id=s class=a>text</b></x-a>
`); err != nil {
		t.Fatal(err)
	}
	want := strings.Split(`s color rgb(4, 4, 4)
s::before content "sb"
s marginLeft 0px
s::before marginLeft 1px
s fontSize 11px
s lineHeight 3px
p color rgb(1, 2, 3)
p width 40px
p::before content "z"
q color rgb(0, 0, 0)
pa top auto
pab top 5px
inl left 3px
inl right 3px
imp width 9px
imp height 1px
hp top 7px
p2 top 1px
p2 bottom auto
sp opacity 0.5
any opacity 0.2
any left auto
own left auto
i1 top 8px
i2 top auto
i3 color rgb(0, 0, 0)
i3 top auto
q color rgb(9, 9, 9)
q color rgb(9, 9, 9)
q width 40px
p color rgb(255, 0, 0)
i1 top auto
i2 top 8px
sp opacity 0.5
s color rgb(5, 5, 5)
s lineHeight normal`, "\n")
	got := strings.Split(eval(t, p, `(() => { const r = h.attachShadow({ mode: 'open' }); r.innerHTML = `+"`"+`<style>
p { color: red; width: 10px } ::slotted(.a) { color: rgb(4, 4, 4) } ::slotted(*) { color: rgb(5, 5, 5) } ::slotted(b)::before { content: "sb"; margin-left: 1px } ::slotted(b) { font-size: 22px }
#imp { width: 1px; height: 1px !important } :host::part(hp) { top: 7px } ::part(any) { left: 2px } ::part(own) { left: 6px }
::slotted(#s.a) { line-height: 3px } ::slotted(b.a) { line-height: 4px } </style>
<slot></slot><p part=p id=p>p</p><i part="q r" id=q>i</i><i part=a id=pa></i><i part="b x a" id=pab></i><i part=inline id=inl style="left: 1px; right: 1px"></i>
<i part=imp id=imp></i><i part=hp id=hp></i><i part=P2 id=p2></i><i part=sp id=sp></i><i part=any id=any></i><i part=own id=own></i>
<x-n id=n exportparts="inner: out, plain, a :q"></x-n>`+"`"+`;
const n = r.getElementById('n').attachShadow({ mode: 'open' }); n.innerHTML = '<style>:host::part(hp) { top: 1px }</style><i part=inner id=i1></i><i part=plain id=i2></i><i part=a id=i3></i>';
const out = [], g = (e, p, q) => out.push((e.id || e.localName) + (q || '') + ' ' + p + ' ' + getComputedStyle(e, q)[p]);
const $ = i => r.getElementById(i) || n.getElementById(i);
g(s, 'color'); g(s, 'content', '::before'); g(s, 'marginLeft'); g(s, 'marginLeft', '::before'); g(s, 'fontSize'); g(s, 'lineHeight');
g($('p'), 'color'); g($('p'), 'width'); g($('p'), 'content', '::before'); g($('q'), 'color'); g($('pa'), 'top'); g($('pab'), 'top'); g($('inl'), 'left'); g($('inl'), 'right');
g($('imp'), 'width'); g($('imp'), 'height'); g($('hp'), 'top'); g($('p2'), 'top'); g($('p2'), 'bottom'); g($('sp'), 'opacity'); g($('any'), 'opacity'); g($('any'), 'left'); g($('own'), 'left');
g($('i1'), 'top'); g($('i2'), 'top'); g($('i3'), 'color'); g($('i3'), 'top');
h.className = 'k'; g($('q'), 'color'); $('q').part.add('p'); g($('q'), 'color'); g($('q'), 'width'); $('p').removeAttribute('part'); g($('p'), 'color'); $('n').setAttribute('exportparts', 'plain: out'); g($('i1'), 'top'); g($('i2'), 'top'); g($('sp'), 'opacity');
s.className = ''; g(s, 'color'); g(s, 'lineHeight');
return out.join('\n') })()`), "\n")
	for i := range want {
		if i >= len(got) || got[i] != want[i] {
			t.Errorf("%s, got %v", want[i], got[min(i, len(got)-1)])
		}
	}
}

// The sizes and margins getComputedStyle gives: used values, but the computed
// ones for inline boxes, and margin-right without what is left of the
// containing block's width (Chrome's values).
func TestCSSResolvedSizes(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	for _, tc := range []struct{ page, js, want string }{
		{`<!DOCTYPE html><style>span { width: 40px; height: 10px } .f { display: flex }</style><span id=a>x</span><div><span id=b></span></div><div class=f><span id=c>x</span></div><span id=d style="display:none"></span><span id=e style="width: 10%; height: auto; margin-left: 5%; padding-left: 2em; margin-top: 3%">x</span><span id=f style="width: calc(1px + 50%); min-width: 3em"></span><div id=g style="display:contents; width: 20px">x</div><table><tr id=h style="width: 33px; height: 44px"><td>x</table><img id=i width=10 height=20 style="width: auto"><span id=j style="width: auto; left: 3px; top: 5%">x</span>`, `['a','b','c','d','e','f','g','h','i','j'].map(i => { const s = getComputedStyle(document.getElementById(i)); return i + ' ' + ['width','height','marginLeft','marginTop','paddingLeft','minWidth','left','top'].map(p => s[p]).join(' | ') }).join('\n')`, `a 40px | 10px | 0px | 0px | 0px | 0px | auto | auto
b 40px | 10px | 0px | 0px | 0px | 0px | auto | auto
c 40px | 10px | 0px | 0px | 0px | auto | auto | auto
d 40px | 10px | 0px | 0px | 0px | 0px | auto | auto
e 10% | auto | 5% | 3% | 32px | 0px | auto | auto
f calc(50% + 1px) | 10px | 0px | 0px | 0px | 48px | auto | auto
g 20px | auto | 0px | 0px | 0px | 0px | auto | auto
h 10px | 44px | 0px | 0px | 0px | 0px | auto | auto
i 10px | 20px | 0px | 0px | 0px | 0px | auto | auto
j auto | 10px | 0px | 0px | 0px | 0px | 3px | 5%`},
		{`<!DOCTYPE html><style>.x > * { margin: 5%; padding: 3%; width: 50%; height: 20px }</style><div class=x style="width: 400px"><span id=a>x</span><p id=b>x</p><b id=c style="display: inline-block">x</b><i id=d style="display: none">x</i><u id=e style="float: left; margin: auto">x</u><p id=f style="margin: auto; width: 100px"></p><span id=g style="position: relative; margin: auto"></span></div>
<style>#q::before { content: "x"; width: 9px; margin-left: 10%; }</style><p id=q></p>`, `['a','b','c','d','e','f','g','q'].map(i => { const s = getComputedStyle(document.getElementById(i), i == 'q' ? '::before' : undefined); return i + ' ' + ['width','height','marginLeft','marginTop','marginRight','marginBottom','paddingLeft','paddingTop','margin'].map(p => s[p]).join(' | ') }).join('\n')`, `a 50% | 20px | 5% | 5% | 5% | 5% | 3% | 3% | 5%
b 200px | 20px | 20px | 20px | 20px | 20px | 12px | 12px | 20px
c 200px | 20px | 20px | 20px | 20px | 20px | 12px | 12px | 20px
d 50% | 20px | 5% | 5% | 5% | 5% | 3% | 3% | 5%
e 200px | 20px | 0px | 0px | 0px | 0px | 12px | 12px | 0px
f 100px | 20px | 138px | 0px | 138px | 0px | 12px | 12px | 0px 138px
g 50% | 20px | auto | auto | auto | auto | 3% | 3% | auto
q 9px | auto | 10% | 0px | 0px | 0px | 0px | 0px | 0px 0px 0px 10%`},
	} {
		if err := p.SetContent(ctx, tc.page); err != nil {
			t.Fatal(err)
		}
		want, got := strings.Split(tc.want, "\n"), strings.Split(eval(t, p, tc.js), "\n")
		for i := range want {
			if got[i] != want[i] {
				t.Errorf("got  %s\nwant %s", got[i], want[i])
			}
		}
	}
}

// Elements become query containers and cease to be, change size, and have no
// box or an inline one: what the @container rules below give then (Chrome's
// values).
func TestCSSContainerChanges(t *testing.T) {
	b := New(Options{ViewportWidth: 1280, ViewportHeight: 720})
	t.Cleanup(b.Close)
	p := b.NewPage()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	for _, tc := range []struct{ page, js, want string }{
		{`<!DOCTYPE html><style>@container (min-width: 1px) { .x { color: rgb(1, 1, 1) } } .k { container-type: inline-size }</style><div id=o><p class=x id=x>t</p></div>`, `(() => { const g = () => getComputedStyle(x).color, r = [g()]; o.style.containerType = 'inline-size'; r.push(g()); o.style.containerType = ''; r.push(g()); o.className = 'k'; r.push(g()); o.className = ''; r.push(g()); const s = document.createElement('style'); s.textContent = 'div { container-type: inline-size }'; document.head.append(s); r.push(g()); s.remove(); r.push(g()); return r.join(' ') })()`, `rgb(0, 0, 0) rgb(1, 1, 1) rgb(0, 0, 0) rgb(1, 1, 1) rgb(0, 0, 0) rgb(1, 1, 1) rgb(0, 0, 0)`},
		{`<!DOCTYPE html><style>@container (min-width: 100px) { .x { color: rgb(1, 1, 1) } } @container (max-width: 99px) { .x { color: rgb(2, 2, 2) } } .k { container-type: inline-size }</style><div id=o style="width: 50px"><p class=x id=x>t</p></div>`, `(() => { const g = () => getComputedStyle(x).color, r = [g()]; o.className = 'k'; r.push(g()); o.style.width = '200px'; r.push(g()); o.style.width = '20px'; r.push(g()); document.body.className = 'k'; o.className = ''; r.push(g()); document.body.style.width = '90px'; r.push(g()); return r.join(' ') })()`, `rgb(0, 0, 0) rgb(2, 2, 2) rgb(1, 1, 1) rgb(2, 2, 2) rgb(1, 1, 1) rgb(2, 2, 2)`},
		{`<!DOCTYPE html><style>body { margin: 0 } .k { container-type: inline-size } @container (min-width: 100px) { p { color: rgb(1, 1, 1) } } @container (max-width: 99px) { p { color: rgb(2, 2, 2) } } @container not (max-width: 99px) { p { background-color: rgb(4, 4, 4) } } p { width: 10cqw }
.n { container-name: n } @container n { p { opacity: 0.5 } }</style>
<div style="display:none" id=h><div class="k n"><p id=a>a</p></div></div>
<span class="k n"><p id=b>b</p></span>
<div class="k n" style="display:none" id=own><p id=c>c</p></div>
<div class="k n" style="display:contents"><p id=d>d</p></div>
<div class="k n" style="width: 50px"><p id=e>e</p></div>
<div class="k n" style="width: 150px"><div style="display:none"><p id=f>e</p></div></div>`, `(() => { const g = () => [a, b, c, d, e, f].map(x => { const s = getComputedStyle(x); return x.id + ' ' + s.color + ' ' + s.backgroundColor + ' ' + s.opacity + ' ' + s.width }).join('\n'); const r = [g()]; h.style.display = 'block'; own.style.display = 'block'; r.push(g()); h.style.display = 'none'; r.push(g()); return r.join('\n\n') })()`, `a rgb(0, 0, 0) rgba(0, 0, 0, 0) 0.5 128px
b rgb(0, 0, 0) rgba(0, 0, 0, 0) 0.5 128px
c rgb(0, 0, 0) rgba(0, 0, 0, 0) 0.5 128px
d rgb(0, 0, 0) rgba(0, 0, 0, 0) 0.5 128px
e rgb(2, 2, 2) rgba(0, 0, 0, 0) 0.5 5px
f rgb(1, 1, 1) rgb(4, 4, 4) 0.5 15px

a rgb(1, 1, 1) rgb(4, 4, 4) 0.5 128px
b rgb(0, 0, 0) rgba(0, 0, 0, 0) 0.5 128px
c rgb(1, 1, 1) rgb(4, 4, 4) 0.5 128px
d rgb(0, 0, 0) rgba(0, 0, 0, 0) 0.5 128px
e rgb(2, 2, 2) rgba(0, 0, 0, 0) 0.5 5px
f rgb(1, 1, 1) rgb(4, 4, 4) 0.5 15px

a rgb(0, 0, 0) rgba(0, 0, 0, 0) 0.5 128px
b rgb(0, 0, 0) rgba(0, 0, 0, 0) 0.5 128px
c rgb(1, 1, 1) rgb(4, 4, 4) 0.5 128px
d rgb(0, 0, 0) rgba(0, 0, 0, 0) 0.5 128px
e rgb(2, 2, 2) rgba(0, 0, 0, 0) 0.5 5px
f rgb(1, 1, 1) rgb(4, 4, 4) 0.5 15px`},
	} {
		if err := p.SetContent(ctx, tc.page); err != nil {
			t.Fatal(err)
		}
		if got := eval(t, p, tc.js); got != tc.want {
			t.Errorf("got\n%s\nwant\n%s", got, tc.want)
		}
	}
}

// Sheets that change places decide the same elements in another order.
func TestCSSSheetsReordered(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := p.SetContent(ctx, `<!DOCTYPE html><p class="a b c" id=x>x</p>`); err != nil {
		t.Fatal(err)
	}
	got := eval(t, p, `(() => {
const sheets = ['.a { color: rgb(1, 1, 1); top: 1px }', '.b { color: rgb(2, 2, 2) }', '.c { color: rgb(3, 3, 3); left: 3px }'].map(t => { const s = new CSSStyleSheet(); s.replaceSync(t); return s });
const out = [];
for (const order of [[0, 1, 2], [2, 0, 1], [1, 2, 0], [0, 2, 1], [0, 1], [1, 0], [2, 1, 0, 1]]) {
	document.adoptedStyleSheets = order.map(i => sheets[i]);
	const s = getComputedStyle(x);
	out.push([s.color.slice(4, 5), s.top, s.left].join(' '));
}
return out.join(', ') })()`)
	if want := "3 1px 3px, 2 1px 3px, 1 1px 3px, 2 1px 3px, 2 1px auto, 1 1px auto, 2 1px 3px"; got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

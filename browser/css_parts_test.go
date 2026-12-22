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

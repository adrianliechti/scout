package browser

import (
	"context"
	"strings"
	"testing"
	"time"
)

// TestCSSScopeRules checks which rules Chrome keeps in @scope and in the
// rules nested in it (Chrome 158's CSSOM for the same text). notion.com
// declares its layer order with `@layer x;` inside `@scope`.
func TestCSSScopeRules(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := p.SetContent(ctx, `<!DOCTYPE html><body>`); err != nil {
		t.Fatal(err)
	}
	eval(t, p, `window.dump = text => {
		const s = new CSSStyleSheet(); s.replaceSync(text);
		const d = rules => [...rules].map(r => r.constructor.name.replace(/^CSS|Rule$/g, '') +
			(r.nameList ? ' ' + r.nameList.join(',') : r.name ? ' ' + r.name : '') +
			(r.selectorText !== undefined ? ' ' + r.selectorText : '') +
			(r.cssRules && r.cssRules.length ? ' [' + d(r.cssRules) + ']' : '')).join(', ');
		return d(s.cssRules);
	}; ''`)
	const at = `@font-face { font-family: x } @layer t; @keyframes k { to { opacity: 1 } } @position-try --t { top: 0 } @view-transition { navigation: auto } @layer b { .q { color: red } }`
	cases := []struct{ css, want string }{
		{`@layer outer { @scope (.x) { @layer inner; .y { color: red } } }`, "LayerBlock outer [Scope [LayerStatement inner, Style .y]]"},
		{`@scope (.x) { @layer a, b; @layer c { .y { color: red } } }`, "Scope [LayerStatement a,b, LayerBlock c [Style .y]]"},
		{`@scope (.x) { color: red; @layer q; .y { color: blue } }`, "Scope [NestedDeclarations, LayerStatement q, Style .y]"},
		// a top-level @scope holds rules of every kind
		{`@scope (.x) { ` + at + ` }`, "Scope [FontFace, LayerStatement t, Keyframes k [Keyframe], PositionTry --t, ViewTransition, LayerBlock b [Style .q]]"},
		// so do the group rules in it, without declarations
		{`@scope (.x) { @media screen { ` + at + ` } }`, "Scope [Media [FontFace, LayerStatement t, Keyframes k [Keyframe], PositionTry --t, ViewTransition, LayerBlock b [Style .q]]]"},
		{`@scope (.x) { @layer m { color: red } }`, "Scope [LayerBlock m]"},
		// an @scope in a style rule: nested group rules and @layer statements
		{`.a { @scope (.b) { ` + at + ` } }`, "Style .a [Scope [LayerStatement t, ViewTransition, LayerBlock b [Style .q]]]"},
		{`.a { @scope (.b) { @media screen { ` + at + ` } } }`, "Style .a [Scope [Media [FontFace, LayerStatement t, Keyframes k [Keyframe], PositionTry --t, ViewTransition, LayerBlock b [Style .q]]]]"},
		{`.a { @scope (.b) { @scope (.c) { @layer deep; } } }`, "Style .a [Scope [Scope [LayerStatement deep]]]"},
		// a style rule: no @layer statement, and no @font-face...
		{`.a { ` + at + ` }`, "Style .a [ViewTransition, LayerBlock b [Style & .q]]"},
		{`.a { @media screen { @layer z; } }`, "Style .a [Media]"},
		{`@scope (.x) { .y { @layer n; color: red } }`, "Scope [Style .y]"},
		// the selectors of an @scope's rules are not relative to a style rule around it
		{`.a { @scope (.b) { .c { color: red } & .d { color: blue } } }`, "Style .a [Scope [Style .c, Style & .d]]"},
		{`@scope (.x) { @import url(a.css); @namespace svg url(http://www.w3.org/2000/svg); }`, "Scope"},
		{`@position-try a { top: 0 } @font-palette-values --p { font-family: x } @font-palette-values p { font-family: x }`, "FontPaletteValues --p"},
	}
	for _, tc := range cases {
		src := "dump(" + jsQuote(tc.css) + ")"
		if got := eval(t, p, src); got != tc.want {
			t.Errorf("%s\n got %s\nwant %s", tc.css, got, tc.want)
		}
	}
}

// TestCSSScopeCascade checks how rules in @scope match (Chrome 158's
// computed values for the same page): :scope and & are the scoping root,
// other selectors are relative to it, the limits are relative to it, the
// nearer root wins over the order of appearance, and an @layer statement
// in @scope orders the layers.
func TestCSSScopeCascade(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var props strings.Builder
	for _, n := range strings.Fields("t1 t2 t3 t4 t5 t6 t7 t9 t10 t10b t11 t13 t15 t16 p q lay") {
		props.WriteString(`@property --` + n + ` { syntax: "*"; inherits: false }` + "\n")
	}
	page := `<!DOCTYPE html><style>` + props.String() + `
@scope (.a) { .a { --t1: y } }
@scope (.a) { :scope { --t2: y } }
@scope (.a) { & { --t3: y } }
@scope (.a) { > .b { --t4: y } }
@scope (.a) { --t5: y }
@scope (.a) to (.b) { * { --t6: y } }
@scope (.a) { .x .b { --t7: y } }
@scope (.a) { @scope (:scope > .b) { :scope { --t9: y } } }
@scope (.a) to (:scope > .b) { :scope .b { --t10: y } :scope * { --t10b: y } }
@scope (.a) { &.a > .b { --t11: y } }
@scope (.a) { :not(:scope) { --t13: y } }
.c1 { color: rgb(3, 0, 0) } @scope (.a) { :scope { color: rgb(4, 0, 0) } }
@scope (.a) { .p { --p: near } } @scope (.x) { .p { --p: far } }
@scope (.x) { .q { --q: far } } @scope (.a) { .q { --q: near } }
@layer L { @scope (.a) { @layer inner2, inner1; } }
@layer L.inner1 { #d { --lay: inner1 } }
@layer L.inner2 { #d { --lay: inner2 } }
</style>
<div class=x id=x>
<div class="a c1" id=r><div class="b p q" id=c><div class=a id=r2><span class="b p q" id=d></span><i id=e></i></div></div></div>
<div id=out><style>@scope { :scope { --t15: y } .k { --t16: y } }</style><b class=k id=k2></b></div>
</div>`
	if err := p.SetContent(ctx, page); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"x":   "color=rgb(0, 0, 0)",
		"r":   "t2 t3 t5 color=rgb(4, 0, 0)",
		"c":   "t4 t9 t11 t13 p=near q=near color=rgb(4, 0, 0)",
		"r2":  "t1 t2 t3 t5 t13 color=rgb(4, 0, 0)",
		"d":   "t4 t9 t11 t13 p=near q=near lay=inner1 color=rgb(4, 0, 0)",
		"e":   "t6 t10b t13 color=rgb(4, 0, 0)",
		"out": "t15 color=rgb(0, 0, 0)",
		"k2":  "t16 color=rgb(0, 0, 0)",
	}
	for id, w := range want {
		src := `(() => { const cs = getComputedStyle(document.getElementById('` + id + `')); const v = [];
			for (const p of ['--t1','--t2','--t3','--t4','--t5','--t6','--t7','--t9','--t10','--t10b','--t11','--t13','--t15','--t16','--p','--q','--lay']) {
				const x = cs.getPropertyValue(p).trim(); if (x) v.push(x == 'y' ? p.slice(2) : p.slice(2) + '=' + x); }
			v.push('color=' + cs.color); return v.join(' '); })()`
		if got := eval(t, p, src); got != w {
			t.Errorf("#%s: got %q, want %q", id, got, w)
		}
	}
}

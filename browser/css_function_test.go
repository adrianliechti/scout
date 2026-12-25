package browser

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestCSSFunctionCycles(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := p.SetContent(ctx, `<!doctype html><style>
		@function --a() { --x: --b(); result: var(--x, wrong) }
		@function --b() { result: if(style(--yes): --a()) }
		@function --by-attr() { --local: attr(data-cycle type(*)); result: var(--local) }
		@function --unused() { --x: --unused(); result: wrong }
		@function --default(--x: --default(test)) { result: wrong }
		@function --global() { --x: var(--outside); result: var(--x) }
		@function --locals() { --x: var(--y, wrong); --y: var(--x, wrong); result: var(--x, ok) }
		@function --id(--x) { result: var(--x) }
		body {
			--yes: true; --outside: --global();
			--one: --a(); --two: --by-attr(); --three: --unused();
			--four: --default(); --five: --global();
			--ok: --id(--id(--id(ok))); --local: --locals();
		}
	</style><body data-cycle="--by-attr()">`); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"one", "two", "three", "four", "five", "ok", "local"} {
		want := ""
		if name == "ok" || name == "local" {
			want = "ok"
		}
		if got := eval(t, p, `getComputedStyle(document.body).getPropertyValue("--`+name+`")`); got != want {
			t.Errorf("--%s = %q, want %q", name, got, want)
		}
	}
}

func TestCSSSubstitutionSize(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	var page strings.Builder
	page.WriteString(`<!doctype html><style>body { --v0: word;`)
	for i := 1; i <= 24; i++ {
		fmt.Fprintf(&page, "--v%d: var(--v%d) var(--v%d);", i, i-1, i-1)
	}
	fmt.Fprintf(&page, "--big: %s; --twice: var(--big) var(--big);", strings.Repeat("a", cssMaxSubstBytes/2+1))
	page.WriteString(`--small: var(--v9); --value: var(--v24, ok); --bounded: var(--twice, ok) }</style><body>`)
	if err := p.SetContent(ctx, page.String()); err != nil {
		t.Fatal(err)
	}
	expect(t, p, `getComputedStyle(document.body).getPropertyValue('--small').split(' ').length`, "512")
	expect(t, p, `getComputedStyle(document.body).getPropertyValue('--value')`, "ok")
	expect(t, p, `getComputedStyle(document.body).getPropertyValue('--bounded')`, "ok")
}

func TestCSSFunctionScopeAndInheritance(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := p.SetContent(ctx, `<!doctype html><style>
		@function --inner(--x: initial-value) {
			--x: local;
			result: if(style(--x:inherit): wrong; else: inherit(--x));
		}
		@function --outer() {
			--x: parent;
			result: --inner();
		}
		@function --fallback(--arg) { result: var(--arg, fallback); }
		@function --previous() { result: revert-layer; }
		@layer a { #child { --v: earlier; } }
		@layer b { #child { --v: --previous(); } }
		#parent { --x: outer; --y: attr(data-src); }
		#child {
			--x: nested;
			--a: --outer();
			--b: --fallback(var(--missing));
			--c: inherit(--x);
			--d: inherit(--other, {color, color});
			background-image: image-set(inherit(--y));
		}
	</style><div id=parent data-src="#example"><div id=child></div></div>`); err != nil {
		t.Fatal(err)
	}
	expect(t, p, `getComputedStyle(document.querySelector('#parent')).getPropertyValue('--y')`, `"#example"`)
	expect(t, p, `['a','b','c','d','v'].map(n=>getComputedStyle(document.querySelector('#child')).getPropertyValue('--'+n)).join('|')`, "parent|fallback|outer|color, color|earlier")
	expect(t, p, `getComputedStyle(document.querySelector('#child')).backgroundImage`, "none")
	expect(t, p, `document.querySelector('#parent').style.setProperty('--x','changed');getComputedStyle(document.querySelector('#child')).getPropertyValue('--c')`, "changed")
}

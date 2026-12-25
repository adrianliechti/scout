package browser

import (
	"reflect"
	"slices"
	"testing"
)

// TestExtendScope adds style sheets at the end of a document, one after the
// other: the rules compiled so must be those of all sheets compiled at
// once, and the styles kept those of a page that had the sheets all along.
func TestExtendScope(t *testing.T) {
	sheets := []string{
		`@layer a, b; .x { color: red } #i > .y { width: 10px } @layer b { .x { top: 1px } }`,
		`div.x:hover .y, .x + .y { width: 20px } @media (min-width: 100px) { .y { left: 1px } } @media (max-width: 10px) { .y { left: 2px } }`,
		`@layer c { .y { top: 3px } } @layer a.sub { .x { top: 2px } } @layer a { .x { bottom: 5px } }`,
		`section .deep { width: 30px } .x:has(.y) { right: 4px } :root { --v: 7px }`,
		`@keyframes k { to { left: 5px } } .y { animation: k 1s paused; right: var(--v) } ::before { content: "b" } .x::before { content: "a" }`,
		`@container (min-width: 1px) { .y { bottom: 9px } } .deep { container-type: inline-size }`,
		`@scope (.x) { :scope { z-index: 3 } .y { z-index: 4 } } .x { color: blue; & .y { color: green } }`,
		`@property --v { syntax: "<length>"; inherits: true; initial-value: 1px } #i .deep:not(.x) { height: 6px } [data-a="1"] { opacity: .5 }`,
		`.deep:nth-child(2) ~ p { width: 12px } p { width: 11px } @font-face { font-family: f; src: url(data:,) }`,
	}
	const body = `<div id=i class="x"><p class=y>a</p><section class=x><p class="deep y" data-a=1>b</p><p class=deep>c</p><p>d</p></section></div>`
	const styles = `JSON.stringify([...document.querySelectorAll('body, body *')].map(e => [getComputedStyle(e), getComputedStyle(e, '::before')].map(
		s => ['color', 'width', 'height', 'top', 'left', 'right', 'bottom', 'zIndex', 'opacity', 'content', 'animationName'].map(p => s[p]).join())))`
	_, p := newTestPage(t)
	loadHTML(t, p, `<!DOCTYPE html><style>* { position: relative }</style><body>`+body)
	all := `<style>* { position: relative }</style>`
	extended := 0
	for i, s := range sheets {
		all += "<style>" + s + "</style>"
		var before *cssScope
		if err := p.Do(func(c *Context) {
			c.Evaluate(styles)
			before = c.cssScopeFor(c.doc)
			before.refIndex()
		}); err != nil {
			t.Fatal(err)
		}
		eval(t, p, `{ const s = document.createElement('style'); s.textContent = `+"`"+s+"`"+`; document.body.append(s) }`)
		if err := p.Do(func(c *Context) {
			got := c.cssScopeFor(c.doc)
			if got != before && before.entries[0] == got.entries[0] {
				extended++
			}
			want := cssCompileScope(c, c.doc, got.sheets, false)
			sameScope(t, i, got, want)
		}); err != nil {
			t.Fatal(err)
		}
		_, fresh := newTestPage(t)
		loadHTML(t, fresh, `<!DOCTYPE html>`+all+`<body>`+body)
		got := eval(t, p, `document.body.querySelectorAll('style').forEach(s => s.style.display = 'none'); JSON.stringify(JSON.parse(`+styles+`).slice(0, 7))`)
		want := eval(t, fresh, `JSON.stringify(JSON.parse(`+styles+`).slice(0, 7))`)
		if got != want {
			t.Errorf("after sheet %d:\ngot  %s\nwant %s", i, got, want)
		}
	}
	if extended != len(sheets) {
		t.Errorf("%d of %d sheets extended the rules", extended, len(sheets))
	}
}

func sameScope(t *testing.T, i int, got, want *cssScope) {
	t.Helper()
	if len(got.entries) != len(want.entries) {
		t.Fatalf("sheet %d: %d entries, want %d", i, len(got.entries), len(want.entries))
	}
	for j, e := range got.entries {
		w := want.entries[j]
		if e.block != w.block || e.cssSelInfo != w.cssSelInfo || e.order != w.order || e.layer.rank != w.layer.rank || e.layer.name != w.layer.name || (e.cq == nil) != (w.cq == nil) || (e.scope == nil) != (w.scope == nil) {
			t.Errorf("sheet %d: entry %d differs", i, j)
		}
	}
	ix, wix := got.refIndex(), want.refIndex()
	for name, v := range map[string][2]any{
		"index":      {got.cssIndex, want.cssIndex},
		"pseudo":     {got.pseudoIdx, want.pseudoIdx},
		"anim":       {got.anim, want.anim},
		"animIdx":    {got.animIdx, want.animIdx},
		"features":   {got.features, want.features},
		"ancestors":  {got.ancFeat, want.ancFeat},
		"classes":    {got.refs.classes, want.refs.classes},
		"ids":        {got.refs.ids, want.refs.ids},
		"attributes": {got.refs.attrs, want.refs.attrs},
		"state":      {got.hasState, want.hasState},
		"containers": {got.containers, want.containers},
		"anchors":    {got.hasAnchors, want.hasAnchors},
		"references": {ix.refs, wix.refs},
		"wide":       {ix.wide, wix.wide},
		"media":      {got.media, want.media},
	} {
		if !reflect.DeepEqual(v[0], v[1]) {
			t.Errorf("sheet %d: other %s:\ngot  %v\nwant %v", i, name, v[0], v[1])
		}
	}
	if !slices.Equal(got.keyframes, want.keyframes) || !slices.Equal(got.properties, want.properties) || !slices.Equal(got.fontFaces, want.fontFaces) {
		t.Errorf("sheet %d: other at-rules", i)
	}
}

// The index folds ASCII for quirks matching. Non-ASCII letters must
// keep their case on both insertion and lookup.
func TestCSSIndexCase(t *testing.T) {
	for _, doctype := range []string{"<!doctype html>", ""} {
		_, p := newTestPage(t)
		loadHTML(t, p, doctype+`<style>
			.Étage { margin-top: 1px }
			#Ωa { margin-left: 2px }
			.Étage + .Ωmega { margin-right: 3px }
			:is(.Ωmega,.Étage) { margin-bottom: 4px }
			.étage, #ωa { padding-left: 5px }
		</style><div class="Étage" id="Ωa"></div><div class="Ωmega"></div>`)
		got := eval(t, p, `(() => {
			const [a,b] = document.querySelectorAll("div");
			const s = getComputedStyle(a), t = getComputedStyle(b);
			const values = [s.marginTop,s.marginLeft,t.marginRight,t.marginBottom,s.paddingLeft];
			a.className = "étage";
			return values.concat(t.marginRight,s.paddingLeft).join(" ");
		})()`)
		if got != "1px 2px 3px 4px 0px 0px 5px" {
			t.Errorf("doctype %q: %s", doctype, got)
		}
	}
}

package browser

import (
	"context"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestCSSInlinePropertyMutation(t *testing.T) {
	_, p := newTestPage(t)
	loadHTML(t, p, `<!doctype html><div id="box" style="opacity:.5; margin: 2px"></div>`)
	for _, tc := range []struct{ src, want string }{
		{`const style=box.style; style.opacity='0.50'; box.getAttribute("style")`, "opacity:.5; margin: 2px"},
		{`style.opacity='invalid'; box.getAttribute("style")`, "opacity:.5; margin: 2px"},
		{`style.setProperty("opacity", ".5", "important"); box.getAttribute("style")`, "opacity: 0.5 !important; margin: 2px;"},
		{`style.opacity='.5'; style.marginLeft='5px'; style.cssText`, "opacity: 0.5; margin: 2px 2px 2px 5px;"},
		{`style.setProperty("--n", "2"); style.setProperty("--n", "3"); style.cssText`, "opacity: 0.5; margin: 2px 2px 2px 5px; --n: 3;"},
		{`style.transform='translateX(3px)'; style.transform='translateX(6px)'; getComputedStyle(box).transform`, "matrix(1, 0, 0, 1, 6, 0)"},
	} {
		if got := eval(t, p, tc.src); got != tc.want {
			t.Fatalf("%s: got %q, want %q", tc.src, got, tc.want)
		}
	}
}

// Writing a style attribute drops the styles of the elements that read what
// it changes, no others.
func TestCSSInlineStyleDrops(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	src := `<!DOCTYPE html><style>
#b { width: var(--w, 10px) }
#c { color: var(--c, red) }
#e { --own: calc(var(--w) * 2) }
#f { height: var(--own, 5px) }
#g { padding: inherit }
#h { padding-left: inherit }
#i::before { content: var(--t, "x") }
#j { --w: 7px }
</style><body><div id=a><div id=b><p id=b1>b</p></div><div id=c><p id=c1>c</p></div><div id=d><p id=d1></p></div>
<div id=e><p id=f>f</p></div><div id=g><p id=h>h</p><p id=h1>h</p></div><div id=i>i</div><div id=j><p id=j1></p></div></div></body>`
	if err := p.SetContent(ctx, src); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ js, want string }{
		{`a.style.maxWidth = '500px'`, "a"},
		{`a.style.margin = '3px'`, "a"},
		{`a.style.setProperty('--x', '1px')`, "a"},
		{`a.style.setProperty('--w', '20px')`, "a b e f"},
		{`a.style.setProperty('--w', '20px')`, ""},
		{`a.style.setProperty('--w', '30px')`, "a b e f"},
		{`a.style.setProperty('--c', 'blue')`, "a c c1"},
		{`a.style.setProperty('--t', '"y"')`, "a i"},
		{`a.style.setProperty('--own', '9px')`, "a f"},
		{`a.style.paddingLeft = '9px'`, "a g h"},
		{`g.style.color = 'red'`, "g h h1"},
		{`a.removeAttribute('style')`, "a b c c1 e f g h i"},
	} {
		var got []string
		p.Do(func(c *Context) {
			c.Evaluate(`document.body.offsetWidth`)
			ids := strings.Fields("a b b1 c c1 d d1 e f g h h1 i j j1")
			for _, id := range ids {
				if c.css.styles[findByID(c.doc, id)] == nil {
					t.Fatalf("%s has no style", id)
				}
			}
			c.Evaluate(tc.js)
			for _, id := range ids {
				if c.css.styles[findByID(c.doc, id)] == nil {
					got = append(got, id)
				}
			}
		})
		if g := strings.Join(got, " "); g != tc.want {
			t.Errorf("%s drops %q, want %q", tc.js, g, tc.want)
		}
	}
}

// Styles and layouts kept up to date across random changes of style
// attributes equal those computed from scratch: with custom properties that
// elements declare from others, explicit inheritance, generated content,
// shadow trees and slots, elements that share their computed values.
func TestCSSInlineStyleRandom(t *testing.T) {
	rules := []string{
		`.a { width: var(--w, 40px); --q: calc(var(--w, 1px) + 1px) }`,
		`.b { color: var(--c, red); border: 1px solid }`,
		`.c { margin: inherit; border-width: inherit; border-style: inherit }`,
		`.d { --w: 11px; padding-left: var(--q, 2px) }`,
		`.e::before { content: var(--t, "e"); width: var(--w); padding: inherit; display: inline-block }`,
		`.f { font-size: var(--fs, 13px); height: 2em }`,
		`.g { --c: var(--c2, green); --t: "g" attr(id) }`,
		`.h { display: var(--d, block); overflow: inherit; background: var(--bg) }`,
		`.i { padding: var(--p, 1px 2px); --c2: inherit }`,
		`.x .y { margin-left: var(--w) } .y { --fs: initial }`,
		`.j { --w: var(--q); min-width: var(--w) }`,
		`section { position: relative; left: var(--w) }`,
	}
	decls := []string{"--w", "3px", "--w", "17px", "--q", "9px", "--c", "blue", "--c", "rgb(1, 2, 3)", "--c2", "lime", "--t", `"t"`, "--t", `"tt"`,
		"--fs", "19px", "--fs", "9px", "--d", "inline-block", "--d", "none", "--bg", "yellow", "--p", "4px", "--p", "inherit", "--none", "1",
		"margin", "5px", "margin-top", "2px", "margin-inline-start", "8px", "margin-left", "1px", "border", "2px solid red", "border-style", "dotted",
		"padding", "6px", "padding-left", "var(--w)", "overflow", "hidden", "max-width", "90px", "color", "purple", "color", "var(--c)", "font-size", "21px",
		"display", "flex", "--w", "var(--q, 5px)", "--w", "inherit", "width", "inherit", "background", "red", "opacity", "0.5"}
	names := []string{"a", "b", "c", "d", "e", "f", "g", "h", "i", "x", "y", "j"}
	tags := []string{"div", "section", "span", "x-s", "p"}
	props := []string{"--w", "--q", "--c", "--c2", "--t", "--fs", "--d", "--p", "--none", "width", "color", "margin-left", "margin-top", "border-top-width", "border-left-color",
		"padding-left", "padding-top", "font-size", "height", "display", "overflow-x", "background-color", "min-width", "left", "max-width", "opacity"}
	testCSSKept(t, rules, `:host { --c: var(--c2) } ::slotted(*) { padding-top: var(--w) }`, names, tags, props, decls,
		func(r *rand.Rand, el string) string { return "" })
}

// testCSSKept changes random pages styled by the rules at random and
// compares their styles and layouts with those computed from scratch.
// change returns more kinds of changes to the element el (or nothing; "hover"
// and an element moves the mouse there, "viewport" and a size resizes it).
func testCSSKept(t *testing.T, rules []string, shadowRules string, names, tags, props, decls []string, change func(r *rand.Rand, el string) string) {
	defer func(v bool) { lyVerify = v }(lyVerify)
	lyVerify = true
	dump := `(() => { const ps = ["` + strings.Join(props, `", "`) + `"], out = [];
const walk = (r) => { for (const e of r.querySelectorAll('*')) { if (e.localName == 'style') continue; for (const q of [undefined, '::before']) { const s = getComputedStyle(e, q); out.push(out.length + e.localName + '.' + e.className + (q || '') + ': ' + ps.map(p => p + '=' + s.getPropertyValue(p)).join(';') + (q ? '' : ';box=' + [e.offsetLeft, e.offsetTop, e.offsetWidth, e.offsetHeight])) } if (e.shadowRoot) walk(e.shadowRoot) } };
walk(document.documentElement); return out.join('\n') })()`
	seeds := uint64(60)
	if testing.Short() {
		seeds = 15
	}
	const shards = 4
	for shard := range uint64(shards) {
		t.Run(fmt.Sprint(shard), func(t *testing.T) {
			t.Parallel()
			_, p := newTestPage(t)
			for seed := shard + 1; seed <= seeds; seed += shards {
				r := rand.New(rand.NewPCG(seed, 11))
				pick := func(vs []string) string { return vs[r.IntN(len(vs))] }
				style := strings.Join(rules, "\n")
				var tree func(sb *strings.Builder, depth int)
				tree = func(sb *strings.Builder, depth int) {
					for range 1 + r.IntN(3) {
						tag := pick(tags)
						fmt.Fprintf(sb, `<%s class="%s %s"`, tag, pick(names), pick(names))
						if r.IntN(6) == 0 {
							i := r.IntN(len(decls)/2) * 2
							fmt.Fprintf(sb, ` style='%s: %s'`, decls[i], decls[i+1])
						}
						sb.WriteString(">")
						if depth < 5 && r.IntN(3) > 0 {
							tree(sb, depth+1)
						}
						fmt.Fprintf(sb, "t</%s>", tag)
					}
				}
				var body, shadow strings.Builder
				tree(&body, 0)
				tree(&shadow, 3)
				loadHTML(t, p, `<!DOCTYPE html><style>`+style+`</style><body>`+body.String()+`</body>`)
				setup := fmt.Sprintf(`globalThis.all = () => { const l = [document.documentElement, document.body], w = (r) => { for (const e of r.querySelectorAll('*')) { if (e.localName == 'style') continue; l.push(e); if (e.shadowRoot) w(e.shadowRoot) } }; w(document.body); return l };
for (const e of document.querySelectorAll('x-s')) e.attachShadow({ mode: 'open' }).innerHTML = %q; 0`, `<style>`+style+` `+shadowRules+`</style><div class=a><slot class=b></slot></div>`+strings.ReplaceAll(shadow.String(), "x-s", "p"))
				steps := []string{setup}
				run := func(c *Context, js string) string {
					v, err := c.Evaluate(js)
					if err != nil {
						t.Fatalf("seed %d: %s: %v", seed, js, err)
					}
					return v.String()
				}
				p.Do(func(c *Context) { run(c, setup) })
				for step := range 40 {
					var js string
					el := fmt.Sprintf(`all()[%d %% all().length]`, []int{r.IntN(3), r.IntN(1000)}[r.IntN(2)])
					if r.IntN(4) == 0 {
						// a host, or an element in its slots
						el = fmt.Sprintf(`((l) => l[%d %% l.length] || document.body)(document.querySelectorAll('%s'))`, r.IntN(1000), pick([]string{"x-s", "x-s > *", "x-s, x-s > *"}))
					}
					i := r.IntN(len(decls)/2) * 2
					js = change(r, el)
					switch k := r.IntN(16); {
					case js != "":
					case k < 9:
						js = fmt.Sprintf(`%s.style.setProperty(%q, %q)`, el, decls[i], decls[i+1])
					case k < 11:
						js = fmt.Sprintf(`%s.style.removeProperty(%q)`, el, decls[i])
					case k < 12:
						js = fmt.Sprintf(`%s.className = '%s %s'`, el, pick(names), pick(names))
					case k < 13:
						js = fmt.Sprintf(`{ const a = %s, b = all()[%d %% all().length]; if (a.parentNode.parentNode && a.localName != 'body' && a.localName != 'html' && !a.contains(b) && a.getRootNode() == b.getRootNode()) b.prepend(a) }`, el, 1+r.IntN(1000))
					case k < 14:
						js = fmt.Sprintf(`{ const e = document.createElement('p'); e.className = '%s %s'; e.append('n'); all()[1 + %d %% (all().length - 1)].append(e) }`, pick(names), pick(names), r.IntN(1000))
					case k < 15:
						js = `document.body.offsetWidth`
					default:
						js = fmt.Sprintf(`getComputedStyle(%s).getPropertyValue(%q)`, el, pick(props))
					}
					steps = append(steps, js)
					var inc, full string
					check := r.IntN(3) == 0 || step == 39
					p.Do(func(c *Context) {
						if el, ok := strings.CutPrefix(js, "hover "); ok {
							v, err := c.Evaluate(el)
							if err != nil {
								t.Fatal(err)
							}
							c.hovered = c.nodeArg(v)
						} else if size, ok := strings.CutPrefix(js, "viewport "); ok {
							fmt.Sscan(size, &c.page.viewportW, &c.page.viewportH)
						} else {
							run(c, js)
						}
						if !check {
							return
						}
						inc = run(c, dump)
						c.cssChanged()
						full = run(c, dump)
					})
					if inc == full {
						continue
					}
					il, fl := strings.Split(inc, "\n"), strings.Split(full, "\n")
					for i := range min(len(il), len(fl)) {
						if il[i] == fl[i] {
							continue
						}
						is, fs := strings.Split(il[i], ";"), strings.Split(fl[i], ";")
						for j := range is {
							if is[j] != fs[j] {
								t.Errorf("seed %d after step %d: %s: kept up to date %s, from scratch %s", seed, step, is[0], is[j], fs[j])
							}
						}
						break
					}
					t.Logf("steps:\n%s\npage:\n%s", strings.Join(slices.Clone(steps), "\n"), body.String())
					return
				}
			}
		})
	}
}

// So do those kept up to date across changes of classes, ids, attributes
// and places, with rules that read them in every position of a selector.
func TestCSSRulesRandom(t *testing.T) {
	rules := []string{
		`.a { width: 41px } .a.b { height: 13px } .a .b { margin-left: 2px } .a > .c { margin-top: 3px }`,
		`.b + .c { padding-left: 4px } .b ~ .d { padding-top: 5px } .a + .b .c { color: rgb(1, 2, 3) }`,
		`.d ~ .e > .f { border: 2px solid } .c + .d + .e { min-width: 60px }`,
		`:not(.a) > .g { left: 6px } .g:not(.b) { position: relative } .g:not(.a .h) { background: red }`,
		`:is(.a, .b .c) .h { font-size: 15px } :where(.e) .h { font-size: 17px } :is(.f + .g) { height: 21px }`,
		`#q { width: 70px } #q .a { color: blue } .b#r ~ div { opacity: 0.5 } [data-x] { max-width: 55px }`,
		`[data-x="1"] .c { overflow: hidden } [data-x~="2"] + * { display: flex } p[hidden] { display: block }`,
		`div:first-child { padding-left: 7px } p:last-child { padding-top: 8px } span:only-child { display: block }`,
		`:nth-child(2n+1) > .x { margin-left: 9px } .y:nth-last-child(2) { color: green } section:first-of-type { width: 88px }`,
		`p:last-of-type .c { font-size: 11px } :nth-child(2 of .e) { height: 31px } div:only-of-type { left: 3px } :nth-last-child(1 of .f) { max-width: 47px } :nth-last-child(2 of .c) > .d { left: 2px }`,
		`:has(> .j) { border-top: 3px solid } .x:has(.y) .a { color: orange } .y:has(+ .x) { margin-top: 6px } div:has(.i:empty) + p { width: 33px }`,
		`:empty { min-width: 12px } .i:empty + * { padding-top: 2px } .a::before { content: "a" } .b .d::before { content: "bd"; color: teal } .e:not(.f)::before { content: attr(class) }`,
		`.x .y { --w: 5px } .h { margin-left: var(--w, 1px) } .j { color: inherit; display: inline-block } .i { display: none } .i.a { display: block }`,
		`.c { .d & { width: 44px } &.e { height: 9px } > .f { opacity: 0.7 } }`,
		`.a:hover { outline: 1px solid } .b:hover > .c { height: 17px } .d:hover ~ .e { left: 4px } .f:has(.g:hover) .h { top: 3px } .x:focus-within { top: 1px } .y:focus { top: 2px } .i:not(:hover) + .j { top: 5px }`,
		`@scope (.f) to (.g) { .a { background: yellow } :scope { padding-left: 1px } .b { width: 20px } } @layer { .b { width: 99px !important } }`,
	}
	hosts := `:host(.a) .b { margin-top: 4px } :host(.b) { left: 8px } :host(:hover) .c { top: 6px } :host([data-x]) > .d { top: 7px } :host(.c.d) .e::before { content: "h" }
::slotted(.a) { height: 23px } ::slotted(:not(.b)) { opacity: 0.4 } ::slotted([data-x="1"]) { left: 9px } ::slotted(:first-child) { padding-left: 3px } .b::slotted(.c:hover) { top: 9px } ::slotted(:empty) { width: 66px }`
	names := []string{"a", "b", "c", "d", "e", "f", "g", "h", "i", "x", "y", "j"}
	tags := []string{"div", "section", "span", "x-s", "p"}
	props := []string{"top", "outline-style", "width", "height", "min-width", "max-width", "left", "position", "margin-left", "margin-top", "padding-left", "padding-top", "color",
		"background-color", "opacity", "overflow-x", "display", "font-size", "border-top-width", "content", "--w"}
	decls := []string{"color", "purple", "--w", "3px", "width", "50px", "display", "inline-block", "margin-top", "1px"}
	testCSSKept(t, rules, hosts, names, tags, props, decls, func(r *rand.Rand, el string) string {
		pick := func(vs ...string) string { return vs[r.IntN(len(vs))] }
		switch k := r.IntN(28); {
		case k >= 26:
			return "hover " + el
		case k >= 24:
			return fmt.Sprintf(`{ const e = %s; e.tabIndex = 0; e.focus() }`, el)
		case k < 9:
			return fmt.Sprintf(`%s.classList.toggle('%s')`, el, pick(names...))
		case k < 11:
			return fmt.Sprintf(`%s.id = '%s'`, el, pick("q", "r", "s", ""))
		case k < 13:
			return fmt.Sprintf(`%s.setAttribute('%s', '%s')`, el, pick("data-x", "data-x", "data-y", "hidden"), pick("1", "2", "1 2", ""))
		case k < 14:
			return fmt.Sprintf(`%s.removeAttribute('%s')`, el, pick("data-x", "hidden", "class", "id"))
		case k < 15:
			return fmt.Sprintf(`{ const e = %s; if (e.parentNode.parentNode && !e.matches('body, slot')) e.remove() }`, el)
		case k < 16:
			return fmt.Sprintf(`{ const e = %s; if (e.localName != 'html') e.textContent = '%s' }`, el, pick("", "x"))
		case k < 17:
			return fmt.Sprintf(`{ const e = %s, p = document.createElement('%s'); p.className = '%s %s'; if (e.parentNode.parentNode && e.localName != 'body') e.%s(p) }`, el, pick("p", "div", "span"), pick(names...), pick(names...), pick("before", "after", "replaceWith"))
		case k < 18:
			return fmt.Sprintf(`%s.append(' ')`, el)
		case k < 20:
			return `document.body.offsetWidth`
		}
		return ""
	})
}

// So do those kept up to date as sheets come, go, move and change, in the
// document and in shadow trees.
func TestCSSSheetsRandom(t *testing.T) {
	rules := []string{
		`.a { width: 41px } .a.b { height: 13px } .b + .c { padding-left: 4px } .d ~ .e > .f { border: 2px solid } :not(.a) > .g { left: 6px; position: relative }`,
		`.x .y { --w: 5px } .h { margin-left: var(--w, 1px) } .j { color: inherit; display: inline-block } .i { display: none } .e::before { content: "e" }`,
		`.a:hover { outline: 1px solid } .f:has(.g) .h { top: 3px } #q { width: 70px } [data-x] { max-width: 55px } .c { .d & { width: 44px } }`,
		`@layer one, two; @layer two { .b { width: 99px } .c { color: teal } } @layer one { .b { width: 98px } }`,
	}
	hosts := `:host(.a) .b { margin-top: 4px } :host(.b) { left: 8px } ::slotted(.a) { height: 23px }`
	more := []string{
		`.a { color: rgb(1, 1, 1) }`, `.b { color: rgb(2, 2, 2) } .a { width: 42px }`, `.c.d { margin-top: 5px } .e { opacity: 0.3 }`, `p { padding-top: 3px }`, `* { min-width: 4px }`,
		`.f .g { left: 7px } .x > * { height: 11px }`, `.h { --w: 9px } .g { --w: 8px }`, `.i { display: block } .j { display: flex }`, `.d::before { content: "d" } .e::before { width: 5px; display: block }`,
		`@layer two { .a { width: 97px } } .b { top: 1px }`, `@layer zero { .b { width: 96px } }`, `@layer one.sub { .c { color: olive } .b { width: 95px !important } }`, `@layer { .d { width: 94px } }`,
		`@media (min-width: 1px) { .c { font-size: 15px } }`, `@media (max-width: 1px) { .c { font-size: 16px } }`,
		`@scope (.f) { .a { background: yellow } :scope { padding-left: 1px } }`, `@scope { .h { margin-left: 3px } }`,
		`.k, .a { container-type: inline-size }`, `@container (min-width: 1px) { .b { padding-left: 13px } .c::before { content: "c" } }`,
		`:host { padding-top: 2px } :host(.c) > div { width: 30px }`, `::slotted(.b) { opacity: 0.6 } .b::slotted(*) { margin-top: 6px }`, `x-s::part(p) { width: 61px } ::part(q) { color: navy }`,
		`.a:hover { top: 4px } .b:focus { top: 5px }`, `.g { & .h { height: 7px } .i & { height: 8px } }`, `.y:has(> .a) { margin-top: 8px } :empty { height: 3px }`,
		`@property --w { syntax: "<length>"; inherits: false; initial-value: 2px }`, `@keyframes k { from { color: red } }`,
	}
	names := []string{"a", "b", "c", "d", "e", "f", "g", "h", "i", "x", "y", "j"}
	tags := []string{"div", "section", "span", "x-s", "p"}
	props := []string{"top", "outline-style", "width", "height", "min-width", "max-width", "left", "position", "margin-left", "margin-top", "padding-left", "padding-top", "color",
		"background-color", "opacity", "display", "font-size", "border-top-width", "content", "--w"}
	decls := []string{"color", "purple", "--w", "3px", "width", "50px", "display", "inline-block", "margin-top", "1px"}
	testCSSKept(t, rules, hosts, names, tags, props, decls, func(r *rand.Rand, el string) string {
		pick := func(vs ...string) string { return vs[r.IntN(len(vs))] }
		// the document, or a shadow root
		root := pick("document", "document", fmt.Sprintf(`((l) => l.length ? l[%d %% l.length].shadowRoot : document)(document.querySelectorAll('x-s'))`, r.IntN(1000)))
		style := fmt.Sprintf(`const R = %s, S = [...R.querySelectorAll('style')], s = S[%d %% S.length], o = S[%d %% S.length]; `, root, r.IntN(1000), r.IntN(1000))
		text := func() string {
			var l []string
			for range 1 + r.IntN(3) {
				l = append(l, pick(more...))
			}
			return strings.Join(l, "\n")
		}
		switch k := r.IntN(30); {
		case k < 5:
			return fmt.Sprintf(`{ %s const e = document.createElement('style'); e.textContent = %q; const at = S[%d %% (S.length + 1)]; if (at) at.before(e); else (R.head || R).append(e) }`, style, text(), r.IntN(1000))
		case k < 7:
			return `{ ` + style + ` if (S.length > 1) s.remove() }`
		case k < 9:
			return `{ ` + style + ` if (s && s != o) o.before(s) }`
		case k < 12:
			return fmt.Sprintf(`{ %s if (s) try { s.sheet.insertRule(%q, %d %% (s.sheet.cssRules.length + 1)) } catch (e) { } }`, style, pick(more...), r.IntN(1000))
		case k < 14:
			return fmt.Sprintf(`{ %s if (s && s.sheet.cssRules.length > 1) s.sheet.deleteRule(%d %% s.sheet.cssRules.length) }`, style, r.IntN(1000))
		case k < 15:
			return `{ ` + style + ` if (s) s.sheet.disabled = !s.sheet.disabled }`
		case k < 16:
			return fmt.Sprintf(`{ %s if (s) s.textContent = %q }`, style, text())
		case k < 18:
			return fmt.Sprintf(`{ %s const n = new CSSStyleSheet(); n.replaceSync(%q); R.adoptedStyleSheets = [%s] }`, style, text(), pick("n", "...R.adoptedStyleSheets, n", "n, ...R.adoptedStyleSheets", "...R.adoptedStyleSheets.slice(1)", "n, n", "...R.adoptedStyleSheets.reverse()", "...R.adoptedStyleSheets.reverse()"))
		case k < 19:
			return fmt.Sprintf(`{ %s if (s) s.media = '%s' }`, style, pick("", "print", "screen"))
		case k < 23:
			return fmt.Sprintf(`%s.classList.toggle('%s')`, el, pick(names...))
		case k < 24:
			return fmt.Sprintf(`%s.setAttribute('part', '%s')`, el, pick("p", "q", "p q"))
		case k < 25:
			return "hover " + el
		case k < 26:
			return fmt.Sprintf(`{ const e = %s; if (e.parentNode.parentNode && !e.matches('body, slot')) e.remove() }`, el)
		case k < 28:
			return `document.body.offsetWidth`
		}
		return ""
	})
}

// So do those kept as the viewport takes other sizes: what media queries,
// viewport units and what is computed from them decide changes.
func TestCSSViewportRandom(t *testing.T) {
	rules := []string{
		`.a { width: 41px } .a.b { height: 13px } .b + .c { padding-left: 4px } .d ~ .e > .f { border: 2px solid } :not(.a) > .g { left: 6px; position: relative }`,
		`.a { width: 10vw } .b { min-width: max(3vmin, 20px) } .c { margin-left: calc(1vw + 2px) } .d { font-size: 2vw } .e { padding-left: 2em; width: 5rem } .f { height: 3dvh }`,
		`.g { width: inherit } .h { margin-top: inherit; --w: 1vw } .i { padding-top: var(--w, 1px) } .j { --l: 3vw } .x { margin-left: var(--l) } .y { font-size: 80% } .y::before { content: "y"; padding-left: 2em; min-width: 1vh }`,
		`@media (min-width: 700px) { .a { height: 21px } .d { font-size: 14px } } @media (max-width: 699px) { .b { color: teal } .j { display: none } @media (min-height: 500px) { .c { width: 33px } } }`,
		`@media (orientation: portrait) { .e { opacity: 0.3 } html { font-size: 3vw } } @media (min-aspect-ratio: 2) { @layer l { .f { top: 5px } .a { width: 22px !important } } }`,
		`.k { animation: k 10s -5s paused } @keyframes k { from { margin-top: 1vw } to { margin-top: 5vw } } .f { transform: translateX(3vw); line-height: 1.5 } .g { line-height: 2vw } .h { animation: j 10s -5s paused } @keyframes j { to { padding-left: 50px } } .h, .h > * { padding-left: 2vw }`,
	}
	hosts := `:host(.a) .b { margin-top: 4vw } :host(.b) { left: 8px } ::slotted(.a) { height: 2vh } @media (min-width: 900px) { .c { width: 1vw } :host { padding-top: 1vw } }`
	more := []string{
		`@media (min-width: 800px) { .e { width: 31px } .g { padding-top: 1vh } }`, `html { font-size: 2vw }`, `.a { width: 5cqw } .f { container-type: inline-size } @container (min-width: 200px) { .b { width: 9cqw } }`,
		`@property --l { syntax: "<length>"; inherits: true; initial-value: 2px }`, `@property --w { syntax: "<length>"; inherits: false; initial-value: 2px }`, `:root { --w: 2vw } body { font-size: 1.5vw }`,
		`@media print { .a { width: 1px } } .b { width: 3vw }`, `.h { width: clamp(10px, 2vw + 1rem, 40px); background-color: currentcolor }`,
	}
	names := []string{"a", "b", "c", "d", "e", "f", "g", "h", "i", "x", "y", "j", "k"}
	tags := []string{"div", "section", "span", "x-s", "p"}
	props := []string{"top", "width", "height", "min-width", "left", "margin-left", "margin-top", "padding-left", "padding-top", "color", "transform", "line-height",
		"background-color", "opacity", "display", "font-size", "border-top-width", "content", "--w", "--l"}
	decls := []string{"width", "inherit", "--w", "2vw", "width", "50vw", "display", "inline-block", "margin-top", "1px", "font-size", "1.2em", "--l", "2vh", "--w", "2px", "font-size", "2vmax"}
	testCSSKept(t, rules, hosts, names, tags, props, decls, func(r *rand.Rand, el string) string {
		switch k := r.IntN(12); {
		case k < 5:
			return fmt.Sprintf("viewport %d %d", 300+100*r.IntN(9), 300+100*r.IntN(5))
		case k < 6:
			return fmt.Sprintf(`{ const e = document.createElement('style'); e.textContent = %q; document.head.append(e) }`, more[r.IntN(len(more))])
		case k < 7:
			return `{ const s = document.querySelectorAll('style'); if (s.length > 1) s[s.length - 1].remove() }`
		case k < 8:
			return "hover " + el
		}
		return ""
	})
}

// Mix frequently absent properties with more names than the small
// per-element cache holds. A declaration can change an inherited value
// without changing any of the rules matched by the descendant.
func TestCSSMissingCustomProperties(t *testing.T) {
	_, p := newTestPage(t)
	loadHTML(t, p, `<style>
		#leaf {width:var(--v0, 15px); height:var(--v64, 24px)}
		#leaf::before {content:var(--label,"missing")}
	</style><div id="outer"><div id="middle"><div id="leaf"></div></div></div>`)
	expect(t, p, `
		const outerStyle=document.querySelector("#outer").style;
		const middleStyle=document.querySelector("#middle").style;
		const leafEl=document.querySelector("#leaf");
		const style=getComputedStyle(leafEl), before=getComputedStyle(leafEl,"::before");
		const names=Array.from({length:65},(_,i)=>"--v"+i);
		const inspect=()=>[style.width,style.height,before.content,...names.map(n=>style.getPropertyValue(n)).filter(Boolean)].join("|");
		inspect()
	`, `15px|24px|"missing"`)
	expect(t, p, `outerStyle.setProperty("--v17","17px"); inspect()`, `15px|24px|"missing"|17px`)
	expect(t, p, `outerStyle.removeProperty("--v17"); inspect()`, `15px|24px|"missing"`)
	expect(t, p, `
		outerStyle.setProperty("--v0","32px");
		outerStyle.setProperty("--v17","19px");
		outerStyle.setProperty("--v64","41px");
		outerStyle.setProperty("--label",'"present"');
		inspect()
	`, `32px|41px|"present"|32px|19px|41px`)
	expect(t, p, `
		middleStyle.setProperty("--v0","initial");
		middleStyle.setProperty("--v64","54px");
		outerStyle.removeProperty("--v17");
		outerStyle.removeProperty("--label");
		inspect()
	`, `15px|54px|"missing"|54px`)
	expect(t, p, `outerStyle.cssText="";middleStyle.cssText="";inspect()`, `15px|24px|"missing"`)
	expect(t, p, `
		CSS.registerProperty({ name:"--v17", syntax:"<length>", inherits:true, initialValue:"12px" });
		inspect()
	`, `15px|24px|"missing"|12px`)
}

package browser

import (
	"context"
	"strings"
	"testing"
	"time"
)

// Sheets with the same text share their rules until a script changes those
// of one, which the others do not see (Chrome's values).
func TestCSSContentsShared(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := p.SetContent(ctx, `<!DOCTYPE html><div id=a></div><div id=b></div><div id=c></div>`); err != nil {
		t.Fatal(err)
	}
	want, got := strings.Split(`1 1px 1px, 1 1px 1px, 1 1px 1px
1 1px 1px, 2 1px 1px, 1 1px 1px
3 1px 1px, 2 1px 1px, 1 1px 1px
3 1px 1px, 2 1px 1px, 4 1px 1px
3 1px 1px, 2 5px 1px, 4 1px 1px
3 auto auto, 2 5px 1px, 4 1px 1px
3 auto auto, 2 5px 1px, 4 1px auto
3 auto auto, 0 5px 1px, 4 1px auto
3 auto auto, 0 5px 1px, 0 auto auto
p { color: rgb(3, 3, 3); }
2
4
true
true
true
3 auto 7px, 0 5px 7px, 0 auto auto
3 auto 8px, 0 5px 7px, 0 auto auto
3 auto 8px, 0 9px 7px, 0 auto auto
3 auto 7px, 0 9px 7px, 0 auto auto
3 auto 7px, 0 9px 7px, 1 1px 1px`, "\n"), strings.Split(eval(t, p, `(() => {
const css = 'p { color: rgb(1, 1, 1) } @media all { p { top: 1px } .n { & p { left: 1px } } } @keyframes k { from { color: red } to { color: blue } }';
const roots = [a, b, c].map(h => { const r = h.attachShadow({ mode: 'open' }); r.innerHTML = `+"`"+`<style>${css}</style><div class=n><p>x</p></div>`+"`"+`; return r });
const g = () => roots.map(r => { const s = getComputedStyle(r.querySelector('p')); return [s.color.replace(/^rgb\(|, .*/g, ''), s.top, s.left].join(' ') }).join(', ');
const sheet = i => roots[i].querySelector('style').sheet, out = [g()];
const step = (f) => { f(); out.push(g()) };
step(() => { sheet(1).cssRules[0].style.color = 'rgb(2, 2, 2)' });
step(() => { sheet(0).cssRules[0].style.setProperty('color', 'rgb(3, 3, 3)') });
step(() => { sheet(2).insertRule('p { color: rgb(4, 4, 4) }', 3) });
step(() => { sheet(1).cssRules[1].cssRules[0].style.cssText = 'top: 5px' });
step(() => { sheet(0).cssRules[1].media.mediaText = 'print' });
step(() => { sheet(2).cssRules[1].cssRules[1].cssRules[0].selectorText = '& q' });
step(() => { sheet(1).deleteRule(0) });
step(() => { sheet(2).disabled = true });
out.push(sheet(0).cssRules[0].cssText, sheet(1).cssRules.length, sheet(2).cssRules.length, sheet(0).cssRules[0].parentStyleSheet === sheet(0), sheet(1).cssRules[0].parentStyleSheet === sheet(1), sheet(1).cssRules[0].cssRules[0].parentRule === sheet(1).cssRules[0]);
// constructed sheets
const s1 = new CSSStyleSheet(), s2 = new CSSStyleSheet(); s1.replaceSync('p { left: 7px !important }'); s2.replaceSync('p { left: 7px !important }');
step(() => { roots[0].adoptedStyleSheets = [s1]; roots[1].adoptedStyleSheets = [s2] });
step(() => { s1.cssRules[0].style.setProperty('left', '8px', 'important') });
step(() => { s2.replaceSync('p { left: 7px !important } p { top: 9px }') });
step(() => { s1.replaceSync('p { left: 7px !important }') });
step(() => { roots[2].innerHTML = roots[0].innerHTML });
return out.join('\n') })()`), "\n")
	for i := range want {
		if i >= len(got) || got[i] != want[i] {
			t.Errorf("step %d: got %s, want %s", i, got[min(i, len(got)-1)], want[i])
		}
	}
	// what is not changed is shared
	eval(t, p, `for (const e of [a, b, c]) { const d = document.createElement('div'); document.body.append(d); d.attachShadow({ mode: 'open' }).innerHTML = '<style>i { top: 1px }</style><i>x</i>'; getComputedStyle(d.shadowRoot.lastChild).top }`)
	p.Do(func(c *Context) {
		var last *cssContents
		n := 0
		for _, sc := range c.css.scopes {
			for _, s := range sc.sheets {
				if ct := s.contents; ct != nil && ct.users == 3 && (last == nil || ct == last) {
					last = ct
					n++
				}
			}
		}
		if n != 3 || len(c.css.contents) == 0 {
			t.Errorf("%d of 3 sheets share their contents", n)
		}
	})
}

func TestCSSPreparedSheet(t *testing.T) {
	// Later rules overwrite the parser's scratch buffer. Selectors and
	// media features in earlier rules still need their original arguments.
	const first = `@media (min-width: 400px) {
		:is(.target,.other):not([hidden]) { color: red; animation-name: k; transition: color 1s }
		.third { background: blue }
	}`
	text := first + " .q { width: 42 } " + strings.Repeat(".next:nth-child(3) { padding: 20px; color: blue }\n", 700)
	prepared := prepareCSS(text, nil)
	if prepared == nil || len(prepared.rules) != 702 {
		t.Fatal("sheet was not prepared")
	}
	c := &Context{docState: &docState{}}
	s := &cssSheet{c: c}
	c.cssInstallText(s, text, prepared)
	if s.rules[0] != prepared.rules[0] || s.rules[0].children[0].sheet != s {
		t.Fatal("prepared children do not belong to the installed sheet")
	}
	if !c.css.animRules || !c.css.transRules {
		t.Fatal("lost animation or transition dependencies")
	}
	if got, want := s.rules[0].cssText(), cssParseSheetText(&cssSheet{}, first)[0].cssText(); got != want {
		t.Fatalf("first rule changed: got %q, want %q", got, want)
	}
	other := &cssSheet{c: c}
	c.cssSetText(other, text)
	if other.rules[0] != s.rules[0] || other.own()[0] == s.rules[0] {
		t.Fatal("prepared rules must still support copy on write")
	}
	quirks := &cssSheet{c: c, quirks: true}
	c.cssInstallText(quirks, text, prepared)
	if got := quirks.rules[1].cssText(); !strings.Contains(got, "42px") || strings.Contains(s.rules[1].cssText(), "42px") {
		t.Errorf("unexpected quirks mode rule %q", got)
	}
}

func TestCSSAtRuleReceiver(t *testing.T) {
	_, p := newTestPage(t)
	got := eval(t, p, `(() => {
		const sheet = new CSSStyleSheet()
		sheet.replaceSync("@media screen {} @supports (color: red) {} .x {}")
		const [media, supports, style] = sheet.cssRules
		const results = [media.media.mediaText, supports.conditionText]
		const illegal = f => {
			try { f(); return "accepted" } catch (e) { return e.name }
		}
		Object.setPrototypeOf(supports, CSSFunctionRule.prototype)
		results.push(illegal(() => supports.returnType), illegal(() => supports.getParameters()))
		Object.setPrototypeOf(style, CSSMediaRule.prototype)
		results.push(illegal(() => style.media))
		Object.setPrototypeOf(supports, CSSMediaRule.prototype)
		results.push(illegal(() => { supports.media = "print" }))
		return results.join("|")
	})()`)
	if want := "screen|(color: red)|TypeError|TypeError|TypeError|TypeError"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestCSSDetachedSheetOwner(t *testing.T) {
	_, p := newTestPage(t)
	if err := p.SetContent(t.Context(), `<!doctype html><link id="ls" rel="stylesheet" href="data:text/css,html%7Bcolor:red%7D" media="screen"><body>`); err != nil {
		t.Fatal(err)
	}
	if got := eval(t, p, `(() => {
	const ls = document.querySelector("link");
	const host = document.createElement("div");
	const shadow = host.attachShadow({mode:"open"});
	shadow.innerHTML = '<style media="screen">b {display:block}</style>';
	const box = document.body.appendChild(document.createElement("section"));
	box.appendChild(host);
	const style = shadow.firstChild, sheet = style.sheet, linked = ls.sheet;
	ls.remove();
	box.replaceChildren();
	sheet.media.mediaText = "print";
	linked.media.mediaText = "print";
	document.body.append(host);
	return [linked.ownerNode === null, sheet.ownerNode === null, sheet !== style.sheet, ls.media, style.media].join();
})()`); got != "true,true,true,screen,screen" {
		t.Fatal(got)
	}
}

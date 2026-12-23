package browser

import (
	"fmt"
	"math/rand/v2"
	"testing"
)

// Bursts of mutations that drop the same subtrees over and over (siblings,
// ancestors, the elements in slots), with a style read here and there, end
// with the styles computed from scratch: a subtree is only skipped as long
// as nothing in it has a style again (cssState.cleared).
func TestCSSInvalidationBurstRandom(t *testing.T) {
	rules := []string{
		`.x ~ .y { --a: 1 }`,
		`.x ~ * .y { --b: 1 }`,
		`[data-q=on] ~ * { --c: 1 }`,
		`.x + * { --d: 1 }`,
		`.k .z { --e: 1 }`,
		`.k > .y:not(:first-child) { --f: 1 }`,
		`:nth-last-child(2 of .x) { --g: 1 }`,
		`[data-q=on] { --h: 1 }`,
		`.p:has(.x) .z { --i: 1 }`,
		`x-h > .x { --j: 1 }`,
		// (an attribute of a control drops it and its siblings whole)
		`input:invalid ~ * { --m: 1 }`,
		`input:invalid + * .y { --p: 1 }`,
		`input[title] ~ .y { --q: 1 }`,
	}
	classes := []string{"", "x", "y", "z", "k", "p", "x y", "p k", "y z"}
	host := `x-h class=%s><template shadowrootmode=open><style>:host([data-q=on]) .w { --k: 1 } :host(.x) slot { --l: 1 } .m ~ .w { --n: 1 } ::slotted(.y) { --o: 1 }</style><i class=v></i><div class=w><b><slot></slot></b></div></template`
	// (the names of what the shadow tree sets are read too)
	rules = append(rules, `none { --k: 0 }`, `none { --l: 0 }`, `none { --n: 0 }`, `none { --o: 0 }`)
	testCSSRandom(t, rules, 40, func(r *rand.Rand, _ string) string {
		pick := func(vs []string) string { return vs[r.IntN(len(vs))] }
		js := ""
		for range 2 + r.IntN(9) {
			do := ""
			all := "*"
			switch r.IntN(18) {
			case 0, 1, 2:
				do = fmt.Sprintf(`e.className = %q`, pick(classes))
			case 3, 4:
				do = `e.dataset.q = e.dataset.q == 'on' ? 'off' : 'on'`
			case 5:
				do = fmt.Sprintf(`const n = document.createElement('div'); n.className = %q; n.innerHTML = '<i class=y></i><i class=z><b></b></i>'; e.%s(n)`,
					pick(classes), pick([]string{"append", "prepend", "after", "before"}))
			case 6:
				do = `const p = e.parentNode; e.remove(); p.append(e)`
			case 7:
				do = fmt.Sprintf(`e.shadowRoot && (e.shadowRoot.querySelector('i').className = %q)`, pick([]string{"m", "v"}))
			case 8:
				do = `e.shadowRoot && e.shadowRoot.querySelector('div').replaceChildren(document.createElement('slot'))`
			case 9, 10, 11, 12, 13:
				all = "input"
				do = fmt.Sprintf(`e.toggleAttribute(%q)`, pick([]string{"required", "title", "disabled"}))
			default:
				// a style is computed while others stay dropped
				do = `getComputedStyle(e).getPropertyValue('--a')`
			}
			js += fmt.Sprintf(`(() => { const all = document.body.querySelectorAll(%q), e = all[%d %% Math.max(all.length, 1)]; if (e) { %s } })();`, all, r.IntN(1000), do)
		}
		return js
	}, func(r *rand.Rand) string {
		class := classes[r.IntN(len(classes))]
		switch r.IntN(6) {
		case 0:
			return "<input>"
		case 1:
			return "<" + fmt.Sprintf(host, `"`+class+`"`) + ">"
		}
		return fmt.Sprintf(`<%s class="%s"%s>`, []string{"div", "section", "span"}[r.IntN(3)], class, []string{"", ` data-q=on`}[r.IntN(2)])
	})
}

package browser

import (
	"fmt"
	"math/rand/v2"
	"testing"
)

// The state of a control drops the styles that rules read it for, not
// every style.
func TestCSSInvalidationFormState(t *testing.T) {
	testCSSInvalidation(t, `<!DOCTYPE html><style>
:checked + .l { order: 1 }
.g:has(:checked) { order: 2 }
input:placeholder-shown { order: 3 }
form:invalid { order: 4 }
fieldset:invalid .m { order: 5 }
option:checked { order: 6 }
.r:indeterminate { order: 7 }
:user-invalid { order: 8 }
</style><body>
<div class=g id=g><input type=checkbox id=c><b class=l id=l></b><b id=l2></b></div>
<input id=p placeholder=x>
<form id=f><fieldset><input required id=q><i class=m id=m></i></fieldset></form>
<select id=s><option id=o1>a<option id=o2>b</select>
<input type=radio name=n class=r id=r1><input type=radio name=n class=r id=r2>
<p id=far>far</p>
</body>`, []cssDropCase{
		{"l", `c.checked = true`, false},
		{"l", `c.checked = true`, true}, // (as it was)
		{"g", `c.checked = false`, false},
		{"l2", `c.checked = true`, true},
		{"far", `c.checked = false`, true},
		{"p", `p.value = 'a'`, false},
		{"p", `p.value = 'b'`, true}, // (the placeholder is as hidden)
		{"far", `p.value = ''`, true},
		{"f", `q.value = 'a'`, false},
		{"m", `q.value = ''`, false},
		{"far", `q.value = 'a'`, true},
		{"m", `q.setCustomValidity('no')`, false},
		{"far", `q.setCustomValidity('')`, true},
		{"o1", `s.selectedIndex = 1`, false},
		{"o2", `s.value = 'a'`, false},
		{"far", `s.value = 'b'`, true},
		{"r2", `r1.checked = true`, false}, // (its group has a checked one)
		{"far", `r2.checked = true`, true},
		{"far", `f.reset()`, true},
	}, []cssEvalCase{
		{`c.checked = true; getComputedStyle(l).order + getComputedStyle(g).order`, "12"},
		{`c.checked = false; getComputedStyle(l).order + getComputedStyle(g).order`, "00"},
		{`q.value = 'v'; getComputedStyle(f).order + getComputedStyle(m).order`, "00"},
		{`q.setCustomValidity('no'); getComputedStyle(f).order + getComputedStyle(m).order`, "45"},
		{`q.setCustomValidity(''); getComputedStyle(f).order + getComputedStyle(m).order`, "00"},
		{`f.reset(); getComputedStyle(f).order + getComputedStyle(m).order`, "45"},
		{`s.value = 'a'; getComputedStyle(o1).order + getComputedStyle(o2).order`, "60"},
		// changed out of the document, and inserted
		{`(() => { const i = document.createElement('input'); i.type = 'checkbox'; i.checked = true; l2.before(i); l2.className = 'l'; return getComputedStyle(l2).order })()`, "1"},
	})
}

// Styles kept up to date across random changes of the state of controls,
// several at a time and with mutations between them, equal styles computed
// from scratch. (Radio buttons aren't among them: as in Chrome, removing a
// group's checked one does not restyle the others.)
func TestCSSInvalidationFormStateRandom(t *testing.T) {
	rules := []string{
		`:checked + .x { --a: 1 }`,
		`.c:checked ~ * .x { --b: 1 }`,
		`form:invalid .x { --c: 1 }`,
		`fieldset:valid { --d: 1 }`,
		`.x:has(:checked) { --e: 1 }`,
		`:not(:has(+ :indeterminate)) { --f: 1 }`,
		`input:placeholder-shown ~ .x { --g: 1 }`,
		`.c:out-of-range { --h: 1 }`,
		`:indeterminate { --i: 1 }`,
		`select:invalid > option:not(:checked) { --j: 1 }`,
		`:nth-child(2 of :checked) { --k: 1 }`,
		`form:has(:invalid) > .c:valid { --l: 1 }`,
		`:is(.x :checked, .c:user-invalid) { --m: 1 }`,
		`.c:not(:checked):default { --n: 1 }`,
	}
	opens := []string{`form class=c`, `fieldset class=c`, `div class=x`, `div class=x`, `select class=c required`,
		`textarea class=c required`, `input class=c placeholder=p`, `input class=c type=number min=1 max=5 value=3`,
		`input class=c type=checkbox required`, `input type=checkbox checked`, `option value=""`, `option value=v selected`,
		`span class=x`, `button class=c type=submit`}
	set := []string{`e.checked = !e.checked`, `e.checked = true`, `e.value = ''`, `e.value = '9'`, `e.value = 'v'`,
		`e.indeterminate = !e.indeterminate`, `e.setCustomValidity && e.setCustomValidity('no')`,
		`e.setCustomValidity && e.setCustomValidity('')`, `e.reset && e.reset()`, `e.selectedIndex = 0`, `e.selectedIndex = 1`,
		`e.selected = !e.selected`, `e.localName == 'input' && e.click()`, `e.className = 'x'`, `e.className = 'c'`,
		`e.remove()`, `e.append(document.createElement('option'))`, `e.required = !e.required`}
	// controls, which hold the state, more often than any element
	testCSSRandom(t, rules, 40, func(r *rand.Rand, el string) string {
		js := ""
		for range 1 + r.IntN(4) {
			js += fmt.Sprintf(`(() => { const all = document.body.querySelectorAll(%q), e = all[%d %% Math.max(all.length, 1)]; if (e) { %s } })();`,
				[]string{"input,select,textarea,option,form", "*"}[r.IntN(4)/3], r.IntN(1000), set[r.IntN(len(set))])
		}
		return js
	}, func(r *rand.Rand) string { return "<" + opens[r.IntN(len(opens))] + ">" })
}

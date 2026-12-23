package js

import (
	"fmt"
	"strings"
	"testing"
)

// TestCachedNamesOfBothTables accesses properties whose names have the same
// number in the global and in the runtime's table of atoms, by turns, with
// the same objects: the caches must not take one for the other.
func TestCachedNamesOfBothTables(t *testing.T) {
	compileAtOnce(t)
	jitCalls, jitLoops = 3, 2
	for _, interpret := range []bool{true, false} {
		r := New()
		r.SetInterpret(interpret)
		for i := len(r.atoms.entries); i < int(atomLastString); i++ {
			r.atoms.internGo(fmt.Sprint("local", i))
		}
		pairs := 0
		for a := atomLength; a < atomLastString; a++ {
			global, local := gatoms.entry(a), r.atoms.entry(a|atomLocalBit)
			if b, ok := gatoms.lookup(global.key()); !ok || b != a || local.str == nil {
				continue
			}
			g, l := global.key(), local.key()
			if g == "__proto__" || strings.ContainsAny(g+l, "* .<") {
				continue
			}
			pairs++
			v, err := r.RunScript("names.js", fmt.Sprintf(`(function () {
	const g = %q, l = %q, bad = [];
	const value = k => k === g ? 'global' : 'local';
	const own = (a, b) => ({ [a]: value(a), [b]: value(b) });
	const getters = (o, a, b) => {
		for (const k of [a, b]) Object.defineProperty(o, k, { get() { return value(k) } });
		return o;
	};
	const G = new Function('o', 'return o.' + g), L = new Function('o', 'return o.' + l);
	const PG = new Function('o', 'v', 'o.' + g + ' = v'), PL = new Function('o', 'v', 'o.' + l + ' = v');
	const make = [() => own(g, l), () => own(l, g), () => Object.create(own(g, l)), () => Object.create(getters({}, l, g))];
	const check = (x, want, what) => { if (x !== want) bad.push(what + ': ' + String(x)) };
	for (const m of make) {
		for (let i = 0; i < 6; i++) {
			const o = m();
			if (i %% 2) { check(G(o), 'global', 'get'); check(L(o), 'local', 'get local') }
			else { check(L(o), 'local', 'get local'); check(G(o), 'global', 'get') }
		}
	}
	for (let i = 0; i < 6; i++) {
		const o = own(g, l), n = Object.create(null);
		PG(o, 1); PL(o, 2); PG(n, 3); PL(n, 4);
		check(o[g], 1, 'put'); check(o[l], 2, 'put local');
		check(n[g], 3, 'add'); check(n[l], 4, 'add local');
		const m = Object.create(null);
		PL(m, 5); PG(m, 6);
		check(m[l], 5, 'add local first'); check(m[g], 6, 'add second');
	}
	return bad.join('; ');
})()`, g, l))
			if err != nil {
				t.Fatalf("%s, %s: %v", g, l, err)
			}
			if s := r.toString(v).String(); s != "" {
				t.Errorf("interpret %v: %s and %s: %s", interpret, g, l, s)
			}
		}
		if pairs < 50 {
			t.Errorf("only %d pairs of names", pairs)
		}
	}
}

// compileAtOnce has no goroutine compile, and jitCalls and jitLoops restored,
// until the test ends.
func compileAtOnce(t *testing.T) {
	calls, loops, aside := jitCalls, jitLoops, jitAside
	t.Cleanup(func() { jitCalls, jitLoops, jitAside = calls, loops, aside })
	jitAside = false
}

package js

import (
	"fmt"
	"runtime"
	"strings"
	"testing"
	"time"
	"weak"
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

// TestCachesKeepNoRealm has functions of one realm use objects of another in
// all ways that caches remember. They must not keep that realm.
func TestCachesKeepNoRealm(t *testing.T) {
	compileAtOnce(t)
	for _, interpret := range []bool{true, false} {
		jitCalls, jitLoops = 3, 2
		r := New()
		r.SetInterpret(interpret)
		// (this realm's objects have the same shapes, so that the caches change)
		const objects = `class A { m() { return 1 } get g() { return 2 } set g(v) {} } class B extends A { f = 3; #p = 4; p() { return this.#p } }
			var objects = [new A, new B, Object.create(new A), [1], function () {}, new Map, /x/, new Error('e'), {}, Object.create(null)]; objects`
		if _, err := r.RunScript("main.js", `function get(o) { return [o.m, o.g, o.f, o.none, o.toString, o.length, o.own] } function call(o) { return o.toString() }
			function put(o) { o.f = 5; o.g = 6; o.own = 7; o.own = 8; return o.own } function named(o, k) { return o[k] }
			class Base { constructor(o) { return o } } class Stamp extends Base { x = 1; #y = 2 }
			function use(list) { for (const o of list) for (let i = 0; i < 6; i++) { get(o); put(o); try { call(o) } catch {} for (const k of ['m', 'f', 'none2', 'constructor']) named(o, k);
				if (i == 5) { try { new Stamp(o) } catch {} get(o) } } }`); err != nil {
			t.Fatal(err)
		}
		use, err := r.RunScript("use.js", "use")
		if err != nil {
			t.Fatal(err)
		}
		other := func(re *Realm) (Value, weak.Pointer[Object]) {
			v, err := re.RunScript("objects.js", objects)
			if err != nil {
				t.Fatal(err)
			}
			end := v.obj()
			for end.proto != nil {
				end = end.proto
			}
			return v, weak.Make(end)
		}
		mine, _ := r.RunScript("mine.js", objects)
		w := func() weak.Pointer[Object] {
			v, w := other(r.NewRealm())
			for range 5 {
				for _, list := range []Value{v, mine, v} {
					if _, err := r.Call(use, Undefined, list); err != nil {
						t.Fatal(err)
					}
				}
			}
			return w
		}()
		r.runJobs(func(error) {}) // (which leaves nothing on the stacks)
		for i := 0; w.Value() != nil; i++ {
			if i == 20 {
				t.Errorf("the other realm stays (interpreted: %v)", interpret)
				break
			}
			runtime.GC()
			time.Sleep(5 * time.Millisecond)
		}
		runtime.KeepAlive(r)
	}
}

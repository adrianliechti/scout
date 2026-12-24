//go:build (amd64 || arm64) && (linux || darwin || windows)

package js

import (
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"
)

// Each script defines f(i), which is called often with small numbers, so
// that the functions that it calls are compiled in place, and then with what
// they were not compiled for. All must be as when it is interpreted.
var inlineScripts = []struct {
	name, src string
	n         int // of calls in place expected in f (at least)
}{
	{"results", `
		const yes = (x) => x > 3 || x === 1, int = (x) => x & 7, num = (x) => x / 2, any = (x) => x > 5 ? "s" : x, none = (x) => { x; }, mixed = (x) => x > 2 ? 1 : 0.5;
		const same = (x) => x, zero = (x) => x > 4 ? -0 : 0;
		function f(i) { const r = [yes(i), int(i), num(i), any(i), none(i), mixed(i), same(i), Object.is(zero(i), -0)]; if (yes(i)) r.push("yes"); if (!yes(i) && int(i)) r.push("int"); return r; }`, 10},
	{"other arguments", `
		const sum = (a, b) => a + b, less = (a, b) => a < b, prop = (o) => o.p, first = (a, b, c) => c === undefined ? a : b;
		const odd = [1, "a", null, undefined, { valueOf() { return 7; }, p: 3 }, 2n, NaN, true];
		function f(i) { const x = i < 60 ? i : odd[i % 8], y = i < 60 ? { p: i } : i % 8 === 2 || i % 8 === 3 ? 1 : x; return [String(sum(x, x)), less(x, x), prop(y), String(first(x)), String(first(1, x, 1, 2))]; }`, 5},
	{"other functions", `
		let g = (x) => x + 1; const h = (x) => g(x) * 2;
		function f(i) { if (i === 60) g = (x) => x - 1; if (i === 64) g = (x) => { throw new Error("no"); }; if (i === 66) g = 5; if (i === 68) g = Math.sqrt; if (i === 70) g = (x) => x + 1; return [h(i), g(i)]; }`, 2},
	{"captured variables", `
		let n = 0; const mk = (k) => ({ get: () => k + n, is: (x) => x === k }), a = mk(1), b = mk(2);
		function f(i) { n = i; const o = i % 2 ? a : b; return [a.get(), b.get(), o.get(), o.is(2), a.is(1)]; }`, 4},
	{"before they have a value", `
		const get = () => late; function f(i) { return i < 3 || i > 60 ? "" : get(); }
		let late = 4; function g() { const u = () => v; if (g.n = (g.n || 0) + 1, g.n % 50 === 0) return u(); const v = 3; return u(); }
		const f0 = f; f = (i) => [f0(i), g()];`, 0},
	{"this", `
		class P { constructor(x) { this.x = x; } get up() { return this.x + 1; } val() { return this.x; } far() { return this.val() + this.up; } }
		function sloppy() { return this === globalThis || typeof this; } function strict() { "use strict"; return this === undefined || typeof this; }
		const p = new P(3), q = { __proto__: P.prototype, y: 1, x: 9 };
		function f(i) { const o = i % 3 ? p : q; o.x = i; return [o.val(), o.far(), sloppy(), strict(), sloppy.call(i), strict.call(i), i > 60 ? P.prototype.val.call("s") : 0]; }`, 1},
	{"errors", `
		const deep = (o) => o.a.b, over = (o) => deep(o), check = (x) => { if (x > 70) throw new RangeError("x" + x); return x; };
		function f(i) { const r = []; for (const o of [{ a: { b: i } }, i > 60 && i % 5 === 0 ? {} : { a: { b: 2 } }]) try { r.push(over(o)); } catch (e) { r.push(e.name, e.message, e.stack.split("\n").slice(0, 4).map((l) => l.trim().split(" ").slice(0, 2).join(" ")).join()); }
			try { r.push(check(i)); } catch (e) { r.push(e.name + e.message, e.stack.split("\n")[1].trim().split(" ")[1]); } return r; }`, 1},
	{"getters and proxies", `
		let log = 0; const get = (o) => o.v, two = (o) => get(o) + get(o);
		const g = { get v() { log++; return 1; } }, x = new Proxy({}, { get() { log += 100; return 2; } }), plain = { v: 5 };
		function f(i) { log = 0; const o = i < 60 ? plain : i % 3 === 0 ? g : i % 3 === 1 ? x : plain; return [two(o), log]; }`, 1},
	{"strings and arrays", `
		const at = (s, i) => s.charCodeAt(i), at2 = (s, i) => at(s, i), len = (s) => s.length, el = (a, i) => a[i], isA = (x) => Array.isArray(x), code = (s, i) => s.codePointAt(i);
		const texts = ["hello", "schlüssel", "a" + "b".repeat(9), "x😀y"];
		function f(i) { const s = texts[i < 40 ? 0 : i % 4], a = [i, , "z", 0.5]; return [at2(s, i % 12), code(s, i % 4), len(s), len(a), String(el(a, i % 6)), el(s, i % 3), isA(a), isA(s), max(i), String(el(new Uint8Array([1, 2, 3]), i % 4))]; }
		const max = (x) => Math.max(x, 3, Math.floor(x / 3)) + Math.abs(-x);`, 8},
	{"parameters", `
		const put = (a, b) => { a = a + 1; b = b === undefined ? a : b; let c = a * 2; if (c > 9) { const d = c; c = d - b; } return c + a; };
		const swap = (a, b, c) => { const t = a; a = b; b = t; return a - b + (c ? 1 : 0); }, typ = (x) => typeof x === "number" ? "n" : typeof x;
		function f(i) { let k = i * 1.5; const r = [put(i), put(i, k), put(k, 1), swap(i, k), swap(k, i, i), typ(i), typ(k), typ(typ), typ()]; k = put(k); r.push(k, swap(k, k)); return r; }`, 9},
	{"branches", `
		const kind = (n) => { switch (n) { case 1: case 4: case 11: return "x"; case 7: return "y"; } return n > 20 && n < 30 || n === 61 ? "z" : null; };
		const pick = (a, b) => a ?? b, opt = (o) => o?.k ?? 7, not = (x) => !x, both = (a, b) => a && !b, tern = (a) => a ? a > 4 ? 1 : 2 : 3;
		function f(i) { let s = 0; for (let k = 0; k < 9; k++) if (tern(k) === 1 && !not(k)) s += k; return [kind(i), pick(null, i), pick(i, 1), opt(i % 2 ? { k: i } : null), not(i), not(""), both(i, i > 50), tern(i), s, i % 7 === 0 ? kind("1") : pick()]; }`, 8},
	{"numbers in registers", `
		const mul = (a, b) => a * b, half = (x) => mul(x, 0.5), add3 = (a, b, c) => a + b + c, bits = (x) => (x >>> 0) ^ 5, neg = (x) => -x;
		function f(i) { let a = i + 0.25, b = i * 3, c = 1.5, d = b - a; const t = mul(a, b) + half(c) * add3(a, half(b), mul(c, d)) - bits(b) + neg(d); return [t, a, b, c, d, add3(a, b, half(add3(c, d, neg(a)))), bits(-i), Object.is(neg(0), -0)]; }`, 9},
	{"recursion", `
		const fib = (n) => n < 2 ? n : fib(n - 1) + fib(n - 2), even = (n) => n === 0 ? true : odd(n - 1), odd = (n) => n === 0 ? false : even(n - 1);
		function f(i) { let d = 0; const down = () => { d++; down(); }; if (i === 65) try { down(); } catch (e) { d = e.name; } return [fib(i % 12), even(i % 9), odd(i % 9), d]; }`, 0},
	{"constructors as functions", `
		class C {} function g(x) { return x; } let h = g;
		function f(i) { if (i === 62) h = C; if (i === 66) h = g; try { return h(i); } catch (e) { return e.name + e.message; } }`, 1},
	{"stores", `
		const o = { x: 1, y: 2, last: 0 }, odd = { get p() { return o.x * 2; } }, cold = Object.freeze({ x: 1 }); let n = 0;
		const first = (v) => { o.x = v + 1; return v; }, both = (v, w) => { o.x = v; o.last = w.p; return o; }, next = (to) => { const id = n++; to.x = id; return id; };
		const more = (to) => { o.y = o.y + 1; return to.length; }, clear = (d, v) => { o.d = null; d.v = v; return d; }, twice = (x) => { next(o); return first(x) + o.x; };
		function f(i) { o.x = i; o.d = { v: 1 }; o.y = 0; const late = i > 60; let t; const r = [first(o.x), o.x, both(i, late && i % 3 === 0 ? odd : { p: i }).last, next(late && i % 5 === 0 ? cold : { x: 0 }), n];
			try { t = more(late && i % 4 === 0 ? null : "abc"); } catch (e) { t = e.name; } const d = clear(o.d, i); return r.concat(t, o.y, d.v, o.d, twice(i), n); }`, 3},
	{"stores of elements", `
		const a = [0, 0, 0], o = { a: 1 }, get = { get q() { return o.a; } };
		const swap = (i, j) => { const t = a[i]; a[i] = a[j]; a[j] = t; return a; }, push = (a, v) => { a[a.length] = v; return a; }, put = (r, i, j, v) => { r[i][j] = v; return r; };
		const name = (k, v, w) => { const was = o.a; o[k] = v; return was + w.q; };
		function f(i) { a[0] = i; a[1] = 2; a[2] = 3; a.length = 3; const b = [1]; for (let k = 0; k < 6; k++) push(b, k); o.a = 1; return [swap(0, i % (i > 60 ? 5 : 3)).join(), b, put([[1, 2], [3]], i % 2, i > 60 ? 3 : 0, i), name("a", i, i > 60 && i % 2 ? get : { q: 1 }), o.a]; }`, 2},
	{"stores of the method", `
		const o = {}, a = function () { this.m = b; return this.n + 1; }, b = function () { this.m = a; return this.n + 2; }; o.m = a;
		class V { constructor() { this.x = 0; this.y = 0; } setX(x) { this.x = x; return this; } setY(y) { this.y = y; return this; } set(x, y) { return this.setX(x).setY(y); } swap() { return this.set(this.y, this.x); } }
		class A { set v(x) { this.w = x * 2; } get v() { return this.w; } put(x) { this.v = x; return this; } }
		const v = new V(), w = new A(); function P() {} P.prototype.z = 1; P.prototype.set = function (v) { this.z = v; return this.z; };
		function f(i) { o.n = i; const p = new P(); v.set(i, i > 60 && i % 3 ? "s" : 2 * i).swap(); return [o.m(), v.x, v.y, w.put(i).v, p.z, p.set(i), p.z, Object.keys(p)]; }`, 3},
	{"changed objects", `
		const val = (o) => o.v; const os = [{ v: 1 }, { a: 1, v: 2 }, Object.create({ v: 3 }), { v: 4, b: 1 }, {}];
		function f(i) { if (i === 63) Object.getPrototypeOf(os[2]).v = 33; if (i === 66) Object.prototype.v = 6; if (i === 70) delete Object.prototype.v; if (i === 72) delete os[1].v; return os.map((o) => val(o)).concat(val(os[i % 5]), val("s")); }`, 2},
}

func TestJITInline(t *testing.T) {
	calls, loops, aside := jitCalls, jitLoops, jitAside
	defer func() { jitCalls, jitLoops, jitAside = calls, loops, aside }()
	jitCalls, jitLoops, jitAside = 20, 20, false
	defer func(was bool) { optOff = was }(optOff)
	optOff = true
	if !initJITStubs() {
		t.Skip("no compiled code")
	}
	for _, tc := range inlineScripts {
		t.Run(tc.name, func(t *testing.T) {
			run := func(interpret bool) (string, int) {
				r := New()
				r.SetInterpret(interpret)
				v, err := r.Realm().RunScript("t.js", tc.src+`
					;(() => { const out = []; for (let round = 0; round < 3; round++) for (let i = 0; i < 80; i++) { let s; try { s = JSON.stringify(f(i), (k, v) => Object.is(v, -0) ? "-0" : v === undefined ? "undefined" : v !== v ? "NaN" : v); } catch (e) { s = e.name + ": " + e.message; } out.push(round + "/" + i + " " + s); } return out.join("\n"); })()`)
				if err != nil {
					t.Fatal(err)
				}
				n := 0
				if g, err := r.Realm().RunScript("", "f"); err == nil && !interpret {
					for jc := g.obj().closure().code.jit.Load(); jc != nil; jc = jc.older {
						n = max(n, len(jc.sites))
					}
				}
				return v.String(), n
			}
			want, _ := run(true)
			got, n := run(false)
			if n < tc.n {
				t.Errorf("%d calls are compiled in place, want %d", n, tc.n)
			}
			if got != want {
				g, w := strings.Split(got, "\n"), strings.Split(want, "\n")
				for i := range w {
					if g[i] != w[i] {
						t.Fatalf("compiled    %s\ninterpreted %s", g[i], w[i])
					}
				}
			}
		})
	}
}

// Calls that turn out to be of other functions are compiled as such.
func TestJITInlineBails(t *testing.T) {
	calls, loops, aside := jitCalls, jitLoops, jitAside
	defer func() { jitCalls, jitLoops, jitAside = calls, loops, aside }()
	jitCalls, jitLoops, jitAside = 20, 20, false
	defer func(was bool) { optOff = was }(optOff)
	optOff = true
	if !initJITStubs() {
		t.Skip("no compiled code")
	}
	r := New()
	run := func(src string) string {
		v, err := r.Realm().RunScript("", src)
		if err != nil {
			t.Fatal(err)
		}
		return v.String()
	}
	sites := func() int {
		v, _ := r.Realm().RunScript("", "f")
		return len(v.obj().closure().code.jit.Load().sites)
	}
	run(`let g = (x) => x + 1; function f(x) { return g(x); } for (let i = 0; i < 100; i++) f(i);`)
	if n := sites(); n != 1 {
		t.Fatalf("%d calls in place, want 1", n)
	}
	if got := run(fmt.Sprintf(`g = (x) => x + 2; let s = 0; for (let i = 0; i < %d; i++) s += f(1); s`, 2*inlineBails)); got != fmt.Sprint(6*inlineBails) {
		t.Errorf("the sum is %s", got)
	}
	if n := sites(); n != 0 {
		t.Errorf("%d calls in place after it was another function, want none", n)
	}
}

// Random small functions that call each other do the same in place.
func TestJITInlineRandom(t *testing.T) {
	calls, loops, aside := jitCalls, jitLoops, jitAside
	defer func() { jitCalls, jitLoops, jitAside = calls, loops, aside }()
	jitCalls, jitLoops, jitAside = 12, 12, false
	if !initJITStubs() {
		t.Skip("no compiled code")
	}
	inPlace := 0
	for seed := *fuzzFirst; seed < *fuzzFirst+10**fuzzPrograms; seed++ {
		src := smallFunctions(rand.New(rand.NewPCG(uint64(seed), 2)))
		run := func(interpret bool) string {
			r := New()
			r.SetInterpret(interpret)
			v, err := r.Realm().RunScript("small.js", src)
			if err != nil {
				t.Fatalf("program %d: %v\n%s", seed, err, src)
			}
			if g, _ := r.Realm().RunScript("", "main"); !interpret {
				n := 0
				for jc := g.obj().closure().code.jit.Load(); jc != nil; jc = jc.older {
					n = max(n, len(jc.sites))
				}
				inPlace += n
			}
			return v.String()
		}
		if want, got := run(true), run(false); got != want {
			g, w := strings.Split(got, "\n"), strings.Split(want, "\n")
			for i := range w {
				if g[i] != w[i] {
					t.Fatalf("program %d:\n%s\ncompiled    %s\ninterpreted %s", seed, src, g[i], w[i])
				}
			}
		}
	}
	// (functions that store what they have read are often not)
	if n := 7 * *fuzzPrograms; inPlace < n {
		t.Errorf("%d calls in place in %d programs", inPlace, n)
	}
}

// smallFunctions returns a random program: main calls functions that change
// little, first with numbers and then with other values too.
func smallFunctions(p *rand.Rand) string {
	var b strings.Builder
	pick := func(s ...string) string { return s[p.IntN(len(s))] }
	b.WriteString(`var g = 3, text = "a z(9\u20ac", list = [1, 2.5, "x", , -0]; let limit = 40, count = 0; const cell = (() => { let v = 1, w = 2; return { get: () => v, set: (x) => { v = x; w++; return w; }, w: () => w }; })(); const objects = [{ a: 1, b: 2 }, { b: "s", a: 4 }, Object.create({ a: 5 }), { get a() { return g; } }, { a: { a: 6 } }];
const odd = [undefined, null, "7", "long text", 0.5, -0, NaN, 1e10, -1, true, 2147483647, list, 5n, objects[3], objects[4], Symbol.iterator];
const show = (v) => Object.is(v, -0) ? "-0" : typeof v === "object" && v ? "object" : typeof v === "function" ? "function" : String(v);
`)
	tame := p.IntN(3) > 0 // most values are numbers at first
	type fn struct {
		name string
		args int
	}
	var fns []fn
	var expr func(vars []string, n int) string
	expr = func(vars []string, n int) string {
		sub := func() string { return expr(vars, n-1-p.IntN(2)) }
		if n <= 0 || p.IntN(6) == 0 {
			if p.IntN(3) > 0 {
				return pick(vars...)
			}
			if tame {
				return pick("0", "1", "2", "10", "-1", "0.5", "-0", "g", "limit", "65")
			}
			return pick("0", "1", "2", "10", "-1", "0.5", "-0", "'s'", "true", "null", "undefined", "g", "limit", "text", "list", "65")
		}
		if p.IntN(40) == 0 {
			return pick("(count++)", "(++count)", "(objects[0].b = "+sub()+")", "(count = "+sub()+")")
		}
		kind := p.IntN(16)
		if tame && (kind == 10 || kind == 11 || kind == 4 && p.IntN(2) == 0) {
			return pick("objects[0].a", "objects[0].b", "text.length", "list.length", "list[1]")
		}
		switch kind {
		case 0, 1:
			return "(" + sub() + pick(" === ", " !== ", " == ", " < ", " >= ", " > ", " <= ") + sub() + ")"
		case 2, 3:
			return "(" + sub() + pick(" + ", " - ", " * ", " / ", " & ", " | ", " ^ ", " >> ", " >>> ", " << ") + sub() + ")"
		case 4:
			return "(" + sub() + pick(" && ", " || ", " ?? ") + sub() + ")"
		case 5:
			return "(" + sub() + " ? " + sub() + " : " + sub() + ")"
		case 6:
			return pick("!", "-", "+", "~", "typeof ") + "(" + sub() + ")"
		case 7:
			return "text.charCodeAt(" + sub() + ")"
		case 8:
			return pick("Math.max", "Math.min") + "(" + sub() + ", " + sub() + ")"
		case 9:
			return pick("Math.floor", "Math.abs", "isNaN", "Array.isArray", "Math.sqrt") + "(" + sub() + ")"
		case 10:
			return pick("(objects[", "(list[", "(text[") + sub() + "])" + pick("", "?.a", "?.b", "?.length")
		case 11:
			return "(" + pick(vars...) + ")" + pick("?.a", ".a", "?.length", "?.none")
		}
		if len(fns) == 0 {
			return sub()
		}
		f := fns[p.IntN(len(fns))]
		args := make([]string, max(0, f.args+[]int{0, 0, 0, 0, -1, 1}[p.IntN(6)]))
		for i := range args {
			args[i] = sub()
		}
		return f.name + "(" + strings.Join(args, ", ") + ")"
	}
	for i := range 3 + p.IntN(5) {
		f := fn{fmt.Sprint("f", i), 1 + p.IntN(3)}
		vars := []string{"x", "y", "z"}[:f.args]
		fmt.Fprintf(&b, "function %s(%s) { ", f.name, strings.Join(vars, ", "))
		if p.IntN(4) == 0 {
			b.WriteString("'use strict'; ")
		}
		if p.IntN(3) == 0 {
			fmt.Fprintf(&b, "%s v = %s; ", pick("let", "var", "const"), expr(vars, 2))
			vars = append(vars[:f.args:f.args], "v")
		}
		if p.IntN(4) == 0 {
			fmt.Fprintf(&b, "%s = %s; ", vars[p.IntN(f.args)], expr(vars, 1))
		}
		if p.IntN(6) == 0 {
			fmt.Fprintf(&b, "%s; ", pick("cell.set("+expr(vars, 1)+")", vars[0]+" = cell.get()", vars[0]+" = cell.w()"))
		}
		store := func() {
			if p.IntN(6) == 0 {
				to := pick("objects[0].a", "objects[0].b", "count", "g", "list[1]", "list[7 & "+expr(vars, 1)+"]", "objects[1].c", "objects["+pick(vars...)+"].a", "objects[4].a", "objects[3].n")
				fmt.Fprintf(&b, "%s = %s; ", to, expr(vars, 1))
			}
		}
		store()
		for range p.IntN(3) {
			fmt.Fprintf(&b, "if (%s) return %s; ", expr(vars, 1), expr(vars, 1))
			store()
		}
		fmt.Fprintf(&b, "return %s; }\n", expr(vars, 2))
		fns = append(fns, f)
	}
	vars := []string{"i", "k", "o", "h"}
	if tame {
		vars = []string{"i", "k", "o.a", "h"}
	}
	b.WriteString("function main(i, o) { let k = i * 2, h = i / 4; const out = []; for (let j = 0; j < 3; j++) { ")
	for range 3 {
		fmt.Fprintf(&b, "out.push(%s); ", expr(vars, 3))
	}
	fmt.Fprintf(&b, "k = %s; if (%s) h = %s; } return out.concat(k, h).map(show).join(); }\n", expr(vars, 2), expr(vars, 2), expr(vars, 2))
	b.WriteString(`const log = []; for (let i = 0; i < 90; i++) { let s; try { s = main(i < 50 ? i % 30 : i % 3 ? i : odd[i % 16], i < 50 ? objects[0] : i % 4 ? objects[i % 5] : odd[i % 13]); } catch (e) { s = e.name + e.message + e.stack.split("\n").slice(1, 5).map((l) => l.trim().split(" ")[1]); }
	log.push(i + " " + s + " " + [count, g, objects[0].a, objects[0].b, objects[1].c, cell.get(), cell.w(), list.length].map(show)); if (list.length > 99) list.length = 5; } log.join("\n");`)
	return b.String()
}

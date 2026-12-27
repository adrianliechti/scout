//go:build (amd64 || arm64) && (linux || darwin || windows)

package js

import (
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"
)

// The optimizer may read an inline cache long after the last access.
// Deleting an own getter can shrink the holder without changing the
// prototype epoch. Even if its slot is reused it belongs to another shape.
func TestFeedbackAfterGetterDeletion(t *testing.T) {
	r := New()
	v := mustRun(t, r.Realm(), `({a:1, b:2, c:3, get x() {return 4}})`)
	o, key := v.Object(), r.Atom("x")
	in := instr{op: OpGetField, a: int32(key)}
	var cache propCache
	for range getterReads + 1 {
		r.getFieldCached(o, key, v, &cache)
	}
	at, ok := r.accessOf(&in, &cache)
	if !ok || !at.own || at.getter != aGetter || at.idx != 3 {
		t.Fatal("expected cached own getter in slot 3")
	}
	if err := o.Delete("x"); err != nil {
		t.Fatal(err)
	}
	if at.refresh(r, &in) {
		t.Error("refreshed a deleted getter")
	}
	if _, ok := r.accessOf(&in, &cache); ok {
		t.Error("accepted a deleted getter")
	}
	if err := o.Set("y", Int(5)); err != nil {
		t.Fatal(err)
	}
	if _, ok := r.accessOf(&in, &cache); ok {
		t.Error("accepted a different property in the same slot")
	}
}

// optimizeAtOnce has functions optimized as soon as anything is known of
// them, while they wait.
func optimizeAtOnce(t *testing.T) {
	compileAtOnce(t)
	off, heat, sessions, fuel := optOff, optHeat, optSessions, optFuel
	t.Cleanup(func() { optOff, optHeat, optSessions, optFuel = off, heat, sessions, fuel })
	jitCalls, jitLoops, optOff, optHeat, optSessions, optFuel = 1, 0, false, 0, 2, 40
}

// TestOptimized compares optimized functions with interpreted ones, first
// with what they have seen and then with something else.
func TestOptimized(t *testing.T) {
	optimizeAtOnce(t)
	for name, body := range map[string]string{
		"catch": `
function f(a, n) { let s = 0, last = -1; for (let i = 0; i < n; i++) { try { s += a[i % a.length].x; last = i; } catch (e) { s += 1000; last = -i; } } return s + ':' + last; }
const a = [{ x: 1 }, { x: 2 }, { x: 3 }]; for (let i = 0; i < 100; i++) f(a, 50);
log(f(a, 50), f([{ x: 1 }, null, { x: 2 }], 50), f([{ x: 1 }, undefined, { get x() { throw 1; } }], 51), f(a, 50));`,
		"catch from a call": `
function g(v) { if (v > 40) throw new Error('v' + v); return v * 2; }
function f(n) { let s = 0, k = 0.5; for (let i = 0; i < n; i++) { let t = i * 3; try { k += 0.25; s += g(i); t = 7; } catch (e) { s -= t; k *= 2; s += e.message.length; } } return s + '/' + k; }
for (let i = 0; i < 100; i++) f(30); log(f(30), f(45), f(60), f(30));`,
		"finally": `
function f(n) { let s = 0; for (let i = 0; i < n; i++) { try { if (i % 7 === 3) continue; s += i; } finally { s += 0.5; } } return s; } for (let i = 0; i < 100; i++) f(30); log(f(30), f(3));`,
		"of an array": `
function f(a) { let s = 0; for (const x of a) { if (x === 77) break; if (x === 5) continue; s = s * 3 + x | 0; } return s; }
for (let i = 0; i < 500; i++) f([1, 2, 3, 4, 5, 6]);
log(f([1, 2, 3, 4, 5, 6]), f([1, 77, 3]), f([1.5, 2.5]), f([1, , 3]), f('123'), f(new Set([4, 5, 6])), f(new Map([[1, 2]]).keys()), f((function* () { yield 1; yield 2; })()), f([]));
const all = (at, end) => ({ [Symbol.iterator]() { let i = at; return { next() { return { value: i, done: i++ > end }; }, return() { log('closed'); return {}; } }; } });
log(f(all(0, 6)), f(all(76, 90)));
function grow(a) { let n = 0; for (const x of a) { if (x < 3) a.push(x + 1); n += x; } return n; } for (let i = 0; i < 300; i++) grow([0, 1]); log(grow([0, 1, 2]));`,
		"of a generator": `
function* gen(n) { for (let i = 0; i < n; i++) yield i; }
function f(n) { let s = 0; for (const x of gen(n)) { for (const y of gen(3)) { if (y == 2) break; s += x * y; } if (x > 6) return s; } return s; }
for (let i = 0; i < 300; i++) f(9); log(f(9), f(3), f(20));`,
		"of a map": `
function f(m) { let s = 0, t = ''; for (const [k, v] of m) { s += v; t += k; if (v === 77) break; } return s + t; } function g(m) { let s = 0; for (const e of m) s += e.length + e[1]; return s; } function h(m) { let s = 0; for (const v of m.values()) s += v; for (const k of m.keys()) s += k; return s; }
const m = new Map([[1, 2], [3, 4], [5, 6]]); for (let i = 0; i < 300; i++) { f(m); g(m); h(m); }
log(f(m), g(m), h(m), f(new Map()), f(new Map([['a', 77], ['b', 1]])), f(new Map([['a', 'b']])), f([[1, 2], [3]]), f(new Map([[1.5, 2.5]]).entries()));
function grow(m) { let n = 0; for (const [k, v] of m) { n += v; if (k < 9) { m.delete(k); m.set(k + 1, v + 1); m.set(k + 20, 1); } } return n + ':' + m.size; } for (let i = 0; i < 300; i++) grow(new Map([[1, 2], [4, 1]])); log(grow(new Map([[1, 2], [4, 1]])));
function set(s) { let n = 0; for (const x of s) { if (x === 3) s.clear(); if (x === 5) s.add(6); n = n * 2 + x; } return n; } for (let i = 0; i < 300; i++) set(new Set([1, 2, 4])); log(set(new Set([1, 5])), set(new Set([1, 3, 5])), set(new Set(['x'])), set([1, 2]));
const next = Object.getPrototypeOf(m.entries()).next; let calls = 0; Object.getPrototypeOf(m.entries()).next = function () { calls++; return next.call(this); }; log(f(m), g(m), calls);`,
		"swaps": `
function rev(a) { for (let i = 0, k = a.length - 1; i < k; i++, k--) [a[i], a[k]] = [a[k], a[i]]; return a; } function fib(n) { let a = 0, b = 1; for (let i = 0; i < n; i++) [a, b] = [b, a + b]; return a; } function turn(o, n) { for (let i = 0; i < n; i++) [o.x, o.y, o.z] = [o.y, o.z, o.x]; return o; }
for (let i = 0; i < 300; i++) { rev([1, 2, 3, 4, 5]); fib(20); turn({ x: 1, y: 2, z: 3 }, 4); } log(rev([1, 2, 3]), rev(['a', 1.5, null, 4]), rev([1, , 3]), rev(new Uint8Array([1, 2, 3])), fib(50), fib(100), JSON.stringify(turn({ x: 'x', y: 2, z: {} }, 2)), JSON.stringify(turn({ z: 1, get x() { return 5; }, set x(v) { this.z++; }, y: 4 }, 5)));
function first(p, n) { let s = 0; for (let i = 0; i < n; i++) { const [a, b = 7] = p; s += a + b; } return s; } const p = [1, 2]; for (let i = 0; i < 300; i++) first(p, 9); log(first(p, 9), first([1], 9), first([1, undefined], 3), first('ab', 2), first(new Set([4, 5]), 2), first([, 2], 2));
try { first(5, 1); } catch (e) { log(e.name); } Array.prototype[Symbol.iterator] = function* () { yield 40; yield 2; }; log(first(p, 9), fib(20));`,
		"destructured": `
function f(n) { let s = 0; for (const [k, v] of Object.entries({ a: n, b: 2, c: 3 })) s += v + k.length; const [x, , y = 5, ...z] = [n, 1, undefined, 8, 9]; return s + x + y + z.join(); }
for (let i = 0; i < 300; i++) f(i); log(f(1), f('q'));`,
		"adding elements": `
function fill(n, x) { const a = []; for (let i = 0; i < n; i++) a.push(x); return a; }
function next(n, x) { const a = []; for (let i = 0; i < n; i++) a[a.length] = i + x; return a; }
function count(a, n, x) { for (let i = 0; i < n; i++) a[i] = x; return a; }
function both(a, b, x) { let n = 0; for (let i = 0; i < 9; i++) { n += a.push(i); n += b.push(x); n += a.length * 100 + b.length; } return n; }
const s = o => { try { return JSON.stringify(o()); } catch (e) { return e.name + ': ' + e.message; } };
for (let i = 0; i < 300; i++) { fill(9, i); next(9, 1); count([], 9, i); count(new Array(5), 9, 's'); count([1, 2, 3], 9, i); both([], [], i); }
log(s(() => fill(20, 'x')), s(() => next(20, 'y')), s(() => fill(3)), s(() => count([], 12, null)), s(() => count(new Array(12), 9, 1.5)), s(() => count([1, , 3], 5, 2)));
{ const a = [1]; log(both(a, a, 'z'), s(() => a)); }
log(s(() => count(Object.freeze([1, 2]), 9, 3)), s(() => count(Object.preventExtensions([1, 2]), 4, 3)), s(() => both(Object.freeze([1]), [], 1)), s(() => { const a = [1, 2]; Object.defineProperty(a, 'length', { writable: false }); both(a, [], 1); }));
log(s(() => count({ 0: 1 }, 3, 2)), s(() => count('abc', 2, 2)), s(() => count(new Uint8Array(4), 6, 300)), s(() => both({ length: 5, push: [].push }, [], 2)), s(() => { class A extends Array {} const a = new A(); both(a, a, 1); return [a, a instanceof A, a.length]; }));
log(s(() => (function () { return [both(arguments, [], 1), arguments.length]; })(1, 2)), s(() => (function () { count(arguments, 4, 'q'); return [arguments.length, arguments[3]]; })(1, 2)));
Object.defineProperty(Array.prototype, 4, { set(v) { log('set', v); }, get() { return 'up'; }, configurable: true }); log(s(() => count([], 7, 'p')), s(() => count(new Array(6), 5, 'h')), s(() => count([1, 2, 3, 4, 5], 6, 'h'))); delete Array.prototype[4];
log(s(() => count([], 7, 'p'))); Array.prototype.push('proto'); log(s(() => count(new Array(2), 1, 'h')), Array.prototype.length, [,][0], Array.prototype.pop(), [,][0]);
{ const a = []; const p = Array.prototype.push; Array.prototype.push = function (x) { this[this.length] = x + 1; return -1; }; log(both(a, [], 1), s(() => a)); Array.prototype.push = p; log(s(() => fill(4, 4))); }`,
		"taking elements": `
function drain(a) { let s = '', x; while (a.length > 0) { x = a.pop(); s += x + ','; } return s + a.length; }
function until(a) { let n = 0, x; while ((x = a.pop()) !== undefined) n += x; return n + ':' + a.length; }
function stack(n) { const a = []; let s = 0; for (let i = 0; i < n; i++) { a.push(i, 1); a.push(i * 2); s += a.pop(); if (i % 3 == 0) s += a.pop(); if (i > 40) a.length = 0; } return s + '/' + a.length; }
const objects = n => { const a = []; for (let i = 0; i < n; i++) a.push({ i }); let s = 0; while (a.length) { const o = a.pop(); s += o.i; if (o.i % 5 == 4 && o.i > 3) a.push({ i: 1 }); } return s; };
for (let i = 0; i < 300; i++) { drain([1, 2, 3, i]); until([1, 2, 3]); stack(20); objects(12); }
log(drain([1, 'a', null, 2.5]), drain([1, , 3]), drain([undefined]), until([5]), until([]), until([1, 'x', 2]), until([1, , 2]), stack(60), objects(30));
log((() => { try { return drain(Object.freeze([1])); } catch (e) { return e.message; } })(), drain({ length: 2, 1: 'b', pop: [].pop }), (function () { return until(arguments); }).call.length, until({ pop() { return this.x--  || undefined; }, x: 4 }));
Array.prototype[1] = 'up'; log(drain([1, , 3]), drain([5, 6])); delete Array.prototype[1]; class A extends Array { pop() { return super.pop() + 1; } } log(drain(A.of(1, 2, 3)));`,
		"in an object": `
function f(o) { let s = ''; for (const k in o) s += k + o[k]; return s; }
for (let i = 0; i < 300; i++) f({ a: 1, b: 2 }); log(f({ x: 1, y: 2, z: 3 }), f([7, 8]), f('ab'), f(null), f(Object.create({ up: 1 }, { no: { value: 1 } })));`,
		"many shapes": `
function A(x) { this.k = 1; this.x = x; } function B(x) { this.x = x; this.y = 2; } function C(x) { this.q = 0; this.r = 1; this.x = x; } class D { constructor(x) { this.z = 1; this.x = x; } get w() { return 3; } }
A.prototype.m = function () { return this.x + 1; }; B.prototype.m = function () { return this.x * 2; }; C.prototype.m = function () { return -this.x; }; D.prototype.m = function () { return 0.5; };
function sum(os) { let s = 0; for (let i = 0; i < os.length; i++) { const o = os[i]; s += o.x; o.x = s % 7; s += o.m(); } return s; }
const os = []; for (let i = 0; i < 40; i++) os.push(new [A, B, C, D][i % 4](i)); for (let i = 0; i < 100; i++) sum(os); log(sum(os));
os.push({ x: 's', m() { return 't'; } }); log(sum(os)); os.pop(); os.push({ m() { return 1; } }); log(sum(os));
Object.defineProperty(os[3], 'x', { get() { return 100; }, set(v) { log('set', v); } }); log(sum(os)); B.prototype.m = () => 1000; log(sum(os)); Object.freeze(os[4]); log(sum(os));`,
		"the same object twice": `
function f(o, p) { let s = 0; for (let i = 0; i < 20; i++) { s += o.x; p.x = i; s += o.x; p.extra = i; s += o.extra | 0; } return s; } function A(x) { this.k = 1; this.x = x; }
for (let i = 0; i < 100; i++) { f(new A(1), { x: 2 }); const a = new A(3); f(a, a); } const a = { x: 4 }; log(f(a, a), f(new A(5), { x: 6 }));`,
		"added properties": `
function P(a, b) { this.a = a; this.b = b; if (a > 5) this.c = a + b; this.d = this.a; }
function f(n) { let s = 0; for (let i = 0; i < n; i++) { const p = new P(i, i * 0.5); s += p.a + p.b + p.d + (p.c || 0); } return s; }
for (let i = 0; i < 100; i++) f(12); log(f(12), JSON.stringify(new P(1, 2)), JSON.stringify(new P(9, 'x')));
function grow(o, n) { o.p1 = n; o.p2 = n + 1; o.p3 = 's'; o.p4 = null; o.p5 = o; o.p6 = true; o.p7 = 1.5; return o; } for (let i = 0; i < 300; i++) grow({}, i);
const keys = (o) => Object.keys(o).join(); let g = grow({}, 7); log(keys(g), g.p1, g.p2, g.p3, g.p4, g.p5 === g, g.p6, g.p7);
log(keys(grow(Object.freeze({}), 1)), keys(grow(Object.preventExtensions({ p1: 0 }), 5)));
Object.defineProperty(Object.prototype, 'p4', { set(v) { log('setter', v); }, configurable: true }); log(keys(grow({}, 8))); delete Object.prototype.p4; log(keys(grow({}, 9)));
const up = {}, heir = Object.create(up); heir.p1; grow(up, 3); log(heir.p1, heir.p3); for (let i = 0; i < 50; i++) grow([], i); log(keys(grow([1], 1)));`,
		"private members": `
class V { #x; #y = 2; constructor(x) { this.#x = x; } get x() { return this.#x; } add(o) { this.#x += o.#x; this.#y++; return this; } len() { return this.#sq(this.#x) + this.#y; } #sq(v) { return v * v; } static is(o) { return #x in o; } get #g() { return this.#y * 10; } g() { return this.#g; } }
let s = 0; function run(n) { const v = new V(1), w = new V(2.5); for (let i = 0; i < n; i++) { v.add(w); s += v.len() % 100 + v.g(); if (i % 9 == 0) v.add(new V(-20)); } return v.x; }
for (let i = 0; i < 100; i++) run(30); log(run(30), s, V.is(new V()), V.is({}));
for (const f of [() => V.prototype.len.call({}), () => V.prototype.add.call(new V(1), {})]) try { f(); } catch (e) { log(e.message); }
const make = () => class { #z = 1; inc(o) { return ++(o || this).#z; } }; const k1 = new (make())(), k2 = new (make())(); let q = 0; for (let i = 0; i < 1000; i++) q += k1.inc() + (i % 3 ? k2.inc() : 0); log(q);
try { k1.inc(k2); } catch (e) { log(e.message); }
class W extends V { #x = 5; own() { return this.#x + super.len(); } } let u = 0; for (let i = 0; i < 500; i++) u += new W(i).own(); log(u);`,
		"calls from functions in place": `
function leaf(x) { let s = x; for (let i = 0; i < 3; i++) s += i; return s; } function mid(x, y) { const a = leaf(x); return a * 2 + leaf(y) + x; } function top(o, y) { return mid(o.v, y) + o.v; }
function f(n) { let s = 0; const o = { v: 1.5 }; for (let i = 0; i < n; i++) { o.v = i; s += top(o, i + 1); } return s; } for (let i = 0; i < 100; i++) f(20); log(f(20), f(0), top({ v: 'a' }, 1), f(33));
function twice(g, x) { return g(g(x)); } function h(n) { let s = 0; for (let i = 0; i < n; i++) s += twice(i & 1 ? leaf : Math.abs, i) + twice(leaf, 1); return s; } for (let i = 0; i < 100; i++) h(20); log(h(21));
function fib(n) { return n < 2 ? n : fib(n - 1) + fib(n - 2); } function k(n) { let s = 0; for (let i = 0; i < n; i++) s += fib(i); return s; } for (let i = 0; i < 20; i++) k(12); log(k(14), fib(1.5));`,
		"a variable that is a number only later on": `
function f(n, u) { let a = 1, c = n, k2 = 0; for (let i1 = (n !== a); k2 < 7; k2++, i1++) { let j = 0; while (j < 1 && j < n) { j++; if (i1) { c = c + 3; } if ((0 || -0)) { i1 *= a; } } } return c; }
for (let i = 0; i < 60; i++) log(i, f(i));`,
		"prototypes that change": `
function A() { this.v = 1; } A.prototype.m = function (x) { return this.v + x; }; A.prototype.c = 5; function B() { this.v = 2; } B.prototype = Object.create(A.prototype); class C extends A { }
function f(o, n) { let s = 0; for (let i = 0; i < n; i++) s += o.m(i) + (o.c | 0) + (o.none === undefined ? 1 : 1000); return s; } function g(o, n) { let s = 0; for (let i = 0; i < n; i++) { const x = new o; x.w = i; s += x.w + (x.none | 0) + x.v; } return s; }
const make = () => [new A, new B, new C, Object.create(new B)], warm = (l) => { for (let i = 0; i < 60; i++) for (const o of l) f(o, 5); for (let i = 0; i < 60; i++) { g(A, 4); g(B, 4); } }; const show = (l) => log(l.map((o) => { try { return f(o, 7); } catch (e) { return e.message; } }), g(A, 5), g(B, 5));
const l = make(); warm(l); show(l);
const steps = [() => { A.prototype.c = 6; }, () => { B.prototype.c = 7; }, () => { delete B.prototype.c; }, () => { Object.defineProperty(A.prototype, 'c', { get() { return this.v * 100; }, configurable: true }); }, () => { Object.defineProperty(A.prototype, 'c', { value: 8, configurable: true }); },
	() => { Object.defineProperty(A.prototype, 'c', { get() { return 9; }, configurable: true }); }, () => { A.prototype.none = 1; }, () => { delete A.prototype.none; }, () => { Object.prototype.none = 2; }, () => { delete Object.prototype.none; }, () => { Object.setPrototypeOf(B.prototype, C.prototype); }, () => { C.prototype.m = (x) => x * 3; },
	() => { Object.setPrototypeOf(B.prototype, null); }, () => { Object.setPrototypeOf(B.prototype, A.prototype); }, () => { Object.defineProperty(A.prototype, 'w', { set(v) { this.v = v; }, get() { return 50; }, configurable: true }); }, () => { delete A.prototype.w; }, () => { Object.defineProperty(Object.prototype, 'w', { value: 3, writable: false, configurable: true }); }, () => { delete Object.prototype.w; },
	() => { for (let i = 0; i < 200; i++) A.prototype['p' + i] = i; }, () => { A.prototype.m = function (x) { return x; }; }, () => { delete A.prototype.m; }, () => { A.prototype.m = Math.sqrt; }, () => { Object.freeze(A.prototype); }];
for (const step of steps) { step(); show(l); show(make()); warm(l.filter((o) => typeof o.m === 'function')); show(l); }
const low = (x) => { let s = ''; for (let i = 0; i < 3; i++) s += x.toLowerCase() + x.at(i); return s; }; for (let i = 0; i < 100; i++) low('AbC'); log(low('XYz')); String.prototype.at = function (i) { return typeof this + i; }; log(low('XYz')); String.prototype.toLowerCase = () => '-'; log(low('XYz'), low(['a', 'b', 'c'].map(String)[0])); try { low(5); } catch (e) { log(e.message); }`,
		"-0 where there were only whole numbers": `
const show = (v) => Array.isArray(v) ? v.map(show).join() : Object.is(v, -0) ? '-0' : String(v);
function loop(i, n) { let h = i / 4; const out = []; for (let j = 0; j < n; j++) { out.push(h); h = i + 0; } return out.concat(h); }
function less(i, n) { let h = i / 4; const out = []; for (let j = 0; j < n; j++) { out.push(h); h = i - 0; } return out.concat(h); }
function add(i, k) { let h = k / 4; if (k & 1) h = i + 0; return [h, i, h * 1, -h]; }
let s = []; for (let k = 0; k < 400; k++) { const i = k > 300 && k % 3 == 0 ? -0 : k % 5; s.push(show(loop(i, 4)), show(less(i, 4)), show(add(i, k)), show(add(k, 1)), show(add(-0, k >> 8))); } log(s.join(' '));`,
		"traces of functions in place": `
const where = (e) => e.stack.split('\n').slice(1).map((l) => l.trim().replace(/\(.*:(\d+):(\d+)\)/, '$1:$2')).join(' ');
class P { constructor(v) { this.v = v; } get(d) { return this.up(d) + 1; } up(d) { return deep(this, d); } }
function deep(p, d) { if (d > 50) throw new Error('deep ' + d); let s = 0; for (let i = 0; i < 2; i++) s += p.v; if (d > 45) s += where(new Error('x')); return s; }
function outer(p, d) { return p.get(d); } function f(n, d) { const p = new P(2); let s = 0; for (let i = 0; i < n; i++) s += outer(p, i + d); return s; }
for (let i = 0; i < 100; i++) f(20, 0); log(f(20, 0), f(2, 45)); try { f(10, 48); } catch (e) { log(e.message, where(e)); }
function g(n) { let s = 0; for (let i = 0; i < n; i++) { try { s += f(3, i * 5); } catch (e) { s += where(e).length; } } return s; } log(g(3), g(12));
function call(o) { return o.m(1); } function not(o) { return call(o); } for (let i = 0; i < 200; i++) not({ m: leaf }); function leaf(x) { let s = 0; for (let i = 0; i < 3; i++) s += x; return s; }
for (const o of [{}, { m: 3 }, null, { m: class {} }, { m: null }]) try { not(o); } catch (e) { log(e.message, where(e)); }
const seen = {}; function mark() { Error.captureStackTrace(seen, inner); let i = 0; while (i < 2) i++; return i; } function inner() { return mark() + 1; } function out(n) { let s = 0; for (let i = 0; i < n; i++) s += inner(); return s; } for (let i = 0; i < 60; i++) out(5); log(where(seen));`,
		"natives and getters in place": `
class Q { #n = 1; get size() { let s = 0; for (let i = 0; i < 2; i++) s += this.#n; return s; } has(x) { return this.list.indexOf(x) >= 0; } constructor(l) { this.list = l; } add(x) { if (this.has(x)) return this.size; this.list.push(x); this.#n++; return this.make(x).x; } make(x) { return { x, y: [x, this.size] }; } }
function f(n) { const q = new Q([]); let s = 0; for (let i = 0; i < n; i++) s += q.add(i % 7) + q.size; return s + ' ' + q.list; } for (let i = 0; i < 100; i++) f(20); log(f(20), f(3));
Array.prototype.indexOf = function () { return -1; }; log(f(5));
const parse = (s) => parseInt(s, 10), low = (s) => s.toLowerCase(), both = (s) => low(s) + parse(s); function g(n) { let s = ''; for (let i = 0; i < n; i++) s += both(i + 'A'); return s; } for (let i = 0; i < 100; i++) g(10); log(g(12));
function get(o, k) { return o[k]; } function each(l) { let s = 0; for (let i = 0; i < l.length; i++) s += get(l[i], 'v') + get(l[i], 0); return s; }
for (let i = 0; i < 100; i++) each([{ v: 1, 0: 2 }, [3]]); log(each([{ v: 1, 0: 2 }, 'xy', [3], { get v() { return where.name; } }])); function where() {}`,
		"collections during calls": `
function make(i) { const a = []; for (let k = 0; k < 40; k++) a.push({ k: i + k, s: 'n' + k }); return a; } function wrap(i, o) { const m = make(i); return { m, o, n: m.length }; } function f(n) { let s = 0, last = null; for (let i = 0; i < n; i++) { last = wrap(i, last && last.m); s += last.m[i % 40].k + last.n + (last.o ? last.o[3].s.length : 0); } return s; }
let t = 0; for (let i = 0; i < 60; i++) t += f(100); log(t);`,
		"handlers around functions in place": `
function may(x) { let s = 0; for (let i = 0; i < 2; i++) { if (x === 13) throw { x }; s += x; } return s; } function mid(x) { return may(x) + 1; } function f(n, z) { let a = 0, b = z * 1.5, c = 'q'; for (let i = 0; i < n; i++) { a = i * 2; try { b += mid(i); c = 'r' + i; } catch (e) { b += e.x * a; c += '!'; } } return a + ' ' + b + ' ' + c; }
for (let i = 0; i < 100; i++) f(12, i); log(f(12, 1), f(14, 1), f(20, 2), f(13, 0));`,
		"class fields": `
class A { x = 1; y = this.x + 1; constructor(z) { this.z = z; } } class B extends A { w = 5; constructor() { super(9); this.v = this.w; } }
let o; for (let i = 0; i < 1000; i++) o = new B(); log(JSON.stringify(o), JSON.stringify(new A(2)));`,
	} {
		likeInterpreted(t, name, "const lines = [], log = (...v) => lines.push(v.map(String).join(' '));\n"+body+"\nlines.join('\\n');")
	}
}

// The last iteration updates a property that another branch added.
// Its slot does not exist on entry to the first iteration.
func TestFreshLoopShape(t *testing.T) {
	optimizeAtOnce(t)
	jitCalls, jitLoops, optFuel = 10, 20, 200
	likeInterpreted(t, "field added on another iteration", `
 function f(x,y) {
   const o={a:x};
   for (let i=5; i>0; --i) {
     if (i === 1) o.b = y;
     else o.b = x;
   }
   return o.a + o.b;
 }
 const out=[]; for (let i=0; i<200; i++) out.push(f(i,2)); out.join(',');`)
}

// TestUnmadeObjects has functions make objects that the optimizer leaves out,
// and then give up at every place: for a reason, and without one.
func TestUnmadeObjects(t *testing.T) {
	optimizeAtOnce(t)
	jitCalls, jitLoops, optFuel = 10, 50, 200
	defer func(lose int32) { optLose = lose }(optLose)
	before := unmadeCount.Load()
	for name, body := range map[string]string{
		"empty literals with late escape": `
function f(x, y) { const a = {}; a.x = x; a.link = a; a.y = y; return x === -1 ? a : a.link.x + a.y; }
for (let i = 0; i < 400; i++) warm([i, 3]); const a = F(-1, 'v');
log(F(4, 3), F('x', 8), a.link === a, a.x, a.y, Object.keys(a), Object.getPrototypeOf(a) === Object.prototype);`,
		"literals with added properties": `
function f(x, y) { const a = {}, b = { start: y }; a.x = x; a.y = y; b.other = a; b.z = x + 2; return b; }
for (let i = 0; i < 400; i++) warm([i, 3]); const a = F(1, 2), b = F('s', 5);
log(a !== b, a.other !== b.other, Object.keys(a), Object.keys(a.other), a.z, b.z, b.other.x, a.other.y);
Object.defineProperty(Object.prototype, 'y', { set(v) { this.redirect = v + 1; }, configurable: true });
const c = F(7, 9); log(c.other.y, c.other.redirect, Object.keys(c.other)); delete Object.prototype.y;`,
		"empty literal crossing the inline slot limit": `
function f(x, y) { const a = {}; a.a = x; a.b = y; a.c = 3; a.d = 4; a.e = 5; a.f = 6; a.g = 7; a.h = 8; a.i = 9; a.j = 10; a.k = 11; a.l = 12; a.m = 13; return a; }
for (let i = 0; i < 400; i++) warm([i, 3]); log(JSON.stringify(F(8, 'str')));`,
		"branches updating fields": `
function f(x, y) {
  const a = { x, y: 1 }, b = {};
  if (x & 1) { a.y = x + 1; b.p = y; } else { a.y = y; b.p = x + 3; }
  b.self = b;
  if (x === 999 || x === 1000) return [a, b];
  return a.y + b.self.p;
}
for (let i = 0; i < 400; i++) warm([i, 4]); log(F(1, 2), F(4, 1.5), F(5, 's'), F(2, undefined));
for (const x of [999,1000]) { const [a, b] = F(x, 'test'); log(a.x, a.y, b.p, b.self === b, Object.keys(b)); }`,
		"sharing across branches": `
let seen;
function f(x, y) {
  const a = { n: x }, b = { n: y }, out = { p: null };
  if (x & 1) out.p = a; else out.p = b;
  out.p.n = y + 2; seen = out; return [a.n, b.n].join();
}
for (let i = 0; i < 400; i++) warm([i, 4]); log(F(1, 2), seen.p.n, F(2, 3), seen.p.n, F(3, 's'), seen.p.n);`,
		"a nested object lost at a join": `
function f(x, y) {
  const a = { n: x }, out = { child: a };
  if (x & 1) out.flag = true;
  out.child.n = y;
  if (x === 999) return out;
  return a.n;
}
for (let i = 0; i < 400; i++) warm([i, 4]); log(F(1, 8), F(2, 'v'), F(999, 1.5).child.n);`,
		"objects read inside nested loops": `
function f(x, y) {
  const a = { n: x }, b = {};
  b.a = a; b.y = y;
  let sum = 0;
  for (let i = 0; i < 6; i++) {
    if (i === 4 && x === 999) return b;
    if ((i + x) % 3 === 1) continue;
    for (let j = 0; j < i; j++) sum += b.a.n + b.y;
  }
  return sum;
}
for (let i = 0; i < 400; i++) warm([i, 3]); const o = F(999, 'ok'); log(o.a.n, o.y, F(7, 1), F(1, 0.5), F(3, 's'));`,
		"objects changed through a loop variable": `
function f(x, y) {
  const a = { n: x }, b = { n: y }; let p = a, q = b, sum = 0;
  for (let i = 0; i < 5; i++) {
    q.n += i; sum += a.n + p.n;
    const t = p; p = q; q = t;
  }
  return sum + ':' + a.n + ':' + b.n;
}
for (let i = 0; i < 400; i++) warm([i, 3]); log(F(7, 1), F(1, 0.5), F(3, 's'));`,
		"objects escaping along the back edge": `
function f(x, y) {
  const a = { n: x }, b = { n: y }; let p = b, n = 0;
  for (let i = 0; i < 8; i++) {
    p.n += i; n += a.n;
    if (i === 1 || i === 4) { p = a; continue; }
    p = b;
  }
  return n + ':' + a.n + ':' + p.n;
}
for (let i = 0; i < 400; i++) warm([i, 3]); log(F(7, 1), F(1, 0.5), F(3, 's'));`,
		"local objects across calls": `
function g(x) { try { if (x < 0) throw x; return x + 1; } catch (e) { return -e; } }
function f(x, y) {
  const a = {}, b = { other: a }; a.n = x; a.y = y;
  const v = g(x);
  if (x < 0) return b;
  return v + b.other.n + a.y;
}
for (let i = 0; i < 400; i++) warm([i, 2]); const b = F(-1, 'test'); log(b.other.y, b.other.n, F(3, 0.5), F(5, 'v'));`,
		"objects reachable by the callee": `
function g(z, v) { try { z.a.n = v * 3; } finally { z.a.touched = true; } }
function f(x, y) { const a = { n: x }, b = { a }; g(b, y); return a.n + ':' + a.touched; }
for (let i = 0; i < 400; i++) warm([i, 2]); log(F(1, 3), F(5, '2'));`,
		"objects live in an exception handler": `
function g(x) { try { if (x < 0) throw x; } finally {} }
function f(x, y) { const a = { n: x }; a.y = y; try { g(x); } catch (e) { return a.n + ':' + a.y + ':' + e; } return a.n; }
for (let i = 0; i < 400; i++) warm([i, 2]); log(F(4, 3), F(-1, 'handled'), F(-3, 0.5));`,
		"loop carried fields on aliases": `
function f(x, y) {
  const a = { n: x, sum: 0 }, b = a;
  for (let i = 0; i < 7; i++) {
    a.n += y;
    if (i & 1) continue;
    b.sum += i * a.n;
    if (x === 999 && i === 4) return b;
  }
  return [a.n, b.sum].join();
}
for (let i = 0; i < 400; i++) warm([i, 3]); const a = F(999, 1.5);
log(a.n, a.sum, F(7, 1), F(1, 0.5), F(3, 's'), F(-0, -0));`,
		"nested loops modifying an empty literal": `
function f(x, y) {
  const a = {}; a.n = x; a.m = y;
  for (let i = 0; i < 4; i++) {
    a.n += i;
    for (let j = 0; j <= i; j++) {
      a.n += a.m;
      if (j & 1) a.m *= 2;
    }
  }
  return a.n - a.m;
}
for (let i = 0; i < 400; i++) warm([i, 2]); log(F(2, 3), F(4, 0.5), F('s', 3), F(4, 1e18));`,
		"loop field changes representation": `
function f(x, y) {
  const a = { n: x };
  for (let i = 0; i < 5; i++) {
    if (i === 3 && x === -1) a.n = y;
    else a.n = a.n + 1;
  }
  return a.n;
}
for (let i = 0; i < 400; i++) warm([i, 2]); log(F(-1, 'a'), F(-1, 2.5), F(3, 4), F(-1, {valueOf(){return 7}}));`,
		"identity of unmade literals": `
function f(x, y) {
  const a = { x }, b = { x }, same = a, c = {};
  c.p = a; c.q = b;
  return [a === same, a !== b, c.p == a, c.p == c.q, b != c, a === y, a == y].join();
}
for (let i = 0; i < 400; i++) warm([i, {}]); log(F(1, {}), F(2, 3), F(5, '[object Object]'));`,
		"objects not made": `
function P(a, b) { this.a = a; this.b = b; } P.prototype.sum = function () { return this.a + this.b; };
function f(x, y) { const p = new P(x, y), q = new P(p.sum(), p); return q.a + q.b.b * 2; }
for (let i = 0; i < 400; i++) warm([i, 2]); log(F(1, 2), F(0.5, 2), F('s', 2), F(1, { valueOf() { return 5; } }), F(undefined, null), F(1n, 2));
try { F(1n, 2n); } catch (e) { log(e); }`,
		"objects made late": `
let kept = []; function P(a, b) { this.a = a; this.b = b; }
function f(x, y) { const p = new P(x, 1), q = { p, n: x }; q.p.b = x * 2; const s = y.v; p.a = s; kept.push(s === 7 ? q : 0); return q.p === p && p.a + p.b + q.n; }
for (let i = 0; i < 400; i++) warm([i, { v: i }]); kept = []; log(F(1, { v: 7 }), F(2, { w: 1, v: 7 }), F(3, { get v() { return 7; } }), F(4, { v: 'x' }), F('5', { v: 7 }), JSON.stringify(kept)); log(kept[1].p === kept[1].p, kept[0].p instanceof P);`,
		"an object in itself": `
function f(x, y) { const o = { a: x, self: null, b: 1 }; o.self = o; const t = y + 1; return t === 8 ? o : o.self.self.a + t; }
for (let i = 0; i < 400; i++) warm([i, 1]); const o = F(3, 7); log(o.self === o, o.a, F(3, 'x'), F(2, 0.5));`,
		"objects of a branch": `
function P(a) { this.a = a; if (a > 5) this.big = true; else this.small = a; }
function f(x, y) { let p = new P(x); if (y) p = new P(y); else p.a++; const t = x + y; return [p.a, p.big, p.small, t].join(); }
for (let i = 0; i < 400; i++) warm([i % 9, i % 3]); log(F(1, 0), F(7, 0), F(1, 7), F(1.5, 0), F('6', 0), F(0, '7'), F(1, 1));`,
		"objects in a loop": `
function V(x, y) { this.x = x; this.y = y; } V.prototype.plus = function (o) { return new V(this.x + o.x, this.y + o.y); };
function f(n, d) { let v = new V(0, 0); const one = new V(d, 1); let s = 0; for (let i = 0; i < n; i++) { v = v.plus(one); const w = v.plus(v); s += w.x - w.y; if (i === 90) s = v; } return s === v ? v.x + ':' + v.y : s; }
for (let i = 0; i < 400; i++) warm([80, 2]); log(F(80, 2), F(10, 0.5), F(5, 's'), F(100, 1), F(91, 2), F(3, undefined));`,
		"constructors that return": `
function A(x) { this.x = x; return x > 40 ? { x: 'other' } : undefined; } function B(x) { this.x = x; return x; } class C { constructor(x) { this.x = x; if (x === 50) return [x]; } }
function f(x) { return new A(x).x + '' + new B(x).x + (new C(x).x ?? 'none'); }
for (let i = 0; i < 400; i++) warm([i % 40]); log(F(3), F(41), F(50), F({ x: 'mine' }), F('s'));`,
		"new.target and the function": `
function A() { this.t = new.target === A; this.f = arguments.length; } function plain() { return new.target; } const E = function me(n) { this.n = n && typeof me; };
function f(x) { const a = new A(x, x); return a.t + '' + a.f + plain() + new E(x).n; } for (let i = 0; i < 400; i++) warm([i]); log(F(1), F(0));`,
		"fields of new objects": `
let made = 0; class A { #p = 1; q = made++; static s = 5; [String('c')] = this.q * 2; constructor(p) { this.#p += p; } get p() { return this.#p; } static of(p) { return new A(p); } has(o) { return #p in o; } }
class None { x = 1; } class Empty {}
function f(x) { const a = A.of(x), b = new None(); return a.p + a.q + a.c + b.x + (a.has(a) ? 1 : 0) + typeof new Empty(); }
for (let i = 0; i < 400; i++) warm([i]); made = 5; log(F(1), F(0.5), F('s'), F(undefined)); try { F(1n); } catch (e) { log(e); } log(made, F(2));`,
		"errors in constructors": `
class A { constructor(x) { this.x = x.y.z; } } function wrap(x) { return new A(x); } function f(x) { return wrap(x).x; }
for (let i = 0; i < 400; i++) warm([{ y: { z: i } }]); for (const x of [{ y: { z: 1 } }, { y: null }, null, { y: 1 }]) try { log(F(x)); } catch (e) { log(e.stack.split('\n').slice(0, 5).join('|').replace(/\(.*?([^/]*)\)/g, '($1)')); }`,
		"a prototype that is replaced": `
function A(x) { this.x = x; } A.prototype.m = function () { return 'old' + this.x; }; function f(x) { const a = new A(x); return a.m() + (a instanceof A); }
for (let i = 0; i < 400; i++) warm([i]); log(F(1)); const was = A.prototype; A.prototype = { m() { return 'new' + this.x; } }; log(F(1), F(2)); for (let i = 0; i < 400; i++) warm([i]); log(F(3)); A.prototype = was; log(F(4)); A.prototype = 5; log(f.call(0, 5).slice(0, 3) === undefined);`,
		"setters and what is inherited": `
function A(x) { this.x = x; this.y = 1; } let set = 0; function f(x) { const a = new A(x); return a.x + a.y; }
for (let i = 0; i < 400; i++) warm([i]); log(F(1)); Object.defineProperty(A.prototype, 'y', { set(v) { set += v; }, get() { return 100; }, configurable: true }); log(F(1), F(2), set); delete A.prototype.y; log(F(3));
Object.defineProperty(Object.prototype, 'x', { value: 1, writable: false, configurable: true }); log(F(3)); delete Object.prototype.x; log(F(3));`,
		"many properties": `
function A(n) { this.a = n; this.b = n + 1; this.c = n + 2; this.d = n + 3; this.e = n + 4; this.f = n + 5; this.g = n + 6; this.h = n + 7; this.i = n + 8; this.j = n + 9; this.k = n; this.l = n; this.m = n; this.n = n; this.o = n; this.p = n; this.q = n; this.r = 'r'; }
function f(x) { const a = new A(x); a.r += x; return a.a + a.j + a.q + a.r; } for (let i = 0; i < 400; i++) warm([i]); log(F(1), F(0.5), F('s'), Object.keys(new A(1)).join(''));`,
		"objects over a catch": `
function P(a) { this.a = a; } function g(v) { if (v > 40) throw v; return v; }
function f(x) { const p = new P(x), q = { n: 1, p }; try { p.a += 1; q.n = 2; g(x); q.n = 3; } catch (e) { return q.n + ':' + q.p.a + e; } finally { p.a *= 2; } return q.n + ':' + p.a; }
for (let i = 0; i < 400; i++) warm([i % 40]); log(F(1), F(41), F(0.5), F('50'));`,
		"private methods": `
class V { #x; #y; constructor(x, y) { this.#x = x; this.#y = y; } #len() { return this.#x * 2 + this.#y; } get #half() { return this.#x / 2; } set #half(v) { this.#x = v * 2; } get #only() { return 7; }
  static #of(x, y) { return new V(x, y); } unit() { const l = this.#len(); return V.#of(this.#x + l, this.#y); } sum() { this.#half += 1; return this.#x + this.#y + this.#half; } same(o) { return o.#len === this.#len && #len in o; } wrong() { this.#only = 1; } bad() { this.#len = 1; } }
class W extends V { #len() { return 100; } constructor(x) { super(x, 1); this.z = this.#len(); } }
function f(x, y) { const v = new V(x, y), w = new W(x); return [v.unit().sum(), v.same(w), w.z + w.sum()].join(); }
for (let i = 0; i < 400; i++) warm([i, 2]); log(F(1, 2), F(0.5, 2), F('s', 2), F(1, { valueOf() { return 5; } }), F(undefined, null));
for (const g of [() => new V(1, 1).wrong(), () => new V(1, 1).bad(), () => new V(1, 1).same({}), () => f(1n, 2n)]) for (let i = 0; i < 60; i++) try { g(); } catch (e) { if (i === 0 || i === 59) log(e); }
let twice; class Back { constructor(o) { return o; } } class T extends Back { #m() { return 1; } static call(o) { return o.#m(); } }
function g(o) { return T.call(new T(o)); } for (let i = 0; i < 400; i++) g({}); const o = {}; log(g(o)); try { g(o); } catch (e) { log(e); } try { g(Object.preventExtensions({ a: 1 })); } catch (e) { log(e); }`,
		"regular expressions": `
function scan(s, re) { const m = s.match(re); return m ? m[0] + m.index : null; }
function f(s, y) { let r = /b+/.test(s) + '' + /(a)(b)?/.exec(s) + scan(s, /[0-9]+/) + scan(s, /[a-z]/g); r += s.replace(/a/g, 'x').replace(/x/, y) + s.search(/b/) + s.split(/,/).length + s.split(/b/, 1); return r; }
for (let i = 0; i < 400; i++) warm(['ab' + i + ',b', 'y']);
log(F('aabb12', 'z'), F('', ''), F('b,,', 5), F('gr\u00fc\u00dfe', '$&$&'), F('ab', (m) => m + /x/.test(m) + 'x'.replace(/x/g, 'q')), F('ab', { toString() { return 'obj'; } }), F('ab', Symbol.iterator.description));
try { F('ab', Symbol()); } catch (e) { log(e); } try { F({ match() { return null; } }, 1); } catch (e) { log(e); } try { F(null, 1); } catch (e) { log(e); }
log(RegExp.lastMatch, RegExp.$1);
const proto = RegExp.prototype, seen = [], exec = proto.exec; proto.exec = function (s) { seen.push(this); return exec.call(this, s); };
log(F('aabb12', 'z')); proto.exec = exec; log(seen.length, new Set(seen).size, seen.every((r) => r.lastIndex === 0 && r instanceof RegExp)); log(F('aabb12', 'z'));
const match = Object.getOwnPropertyDescriptor(proto, Symbol.match); let kept = []; Object.defineProperty(proto, Symbol.match, { value(s) { kept.push(this); this.own = 1; return null; }, configurable: true });
log(F('ab', 'z')); log(kept.length === new Set(kept).size, kept.length); Object.defineProperty(proto, Symbol.match, match); log(F('ab', 'z'), kept.map((r) => r.source + r.flags + r.own).slice(-2));
const species = Object.getOwnPropertyDescriptor(RegExp, Symbol.species); Object.defineProperty(RegExp, Symbol.species, { value: function (r, fl) { kept = r; return new RegExp(r, fl); }, configurable: true });
log(F('a,b', 'z')); const one = kept; F('a,b', 'z'); log(one !== kept, one.source); Object.defineProperty(RegExp, Symbol.species, species); String.prototype.match = function (r) { return [r === kept, (kept = r).source]; }; log(F('a,b', 'z'), kept.lastIndex);`,
		"regular expressions that are kept": `
let kept; function keep(r) { kept = r; return r; }
function f(s, y) { const re = /a(b)?/g, one = /b/; let r = ''; if (re.test(s)) r += re.lastIndex; if (re.test(s)) r += re.lastIndex; re.lastIndex = 1; r += re.exec(s) + ':' + re.lastIndex; one.lastIndex = y; r += one.test(s) + '' + one.lastIndex;
  const o = { re: /c/i, n: 1 }; r += o.re.test(s); if (y === 7) keep(o.re); const p = /d/y; r += p.test(s) + p.lastIndex + p.source + /e/.flags; one.exec = () => ['own']; return r + one.exec(s) + String(s.match(one)); }
for (let i = 0; i < 400; i++) warm(['abab', i % 5]);
log(F('abab', 1), F('xab', 7)); const k = kept; log(F('Cab', 7), k !== kept, kept.test('c'), kept.lastIndex, Object.getPrototypeOf(kept) === RegExp.prototype, F('abdab', 'x'), F('d', undefined));
function g(s, n) { let c = 0; const re = /a/g; for (let i = 0; i < n; i++) { while (re.test(s)) c++; c += /b/.exec(s) ? 1 : 0; } return c; } for (let i = 0; i < 300; i++) g('aab', 9); log(g('aab', 9), g('', 3), g('baa', 100));
function where(s) { return /x/.exec(s); } for (let i = 0; i < 3000; i++) where('x'); try { where({ toString() { throw new Error('mine'); } }); } catch (e) { log(e.stack.split('\n').slice(0, 5).join('|').replace(/\(.*?([^/]*)\)/g, '($1)')); }`,
		"operands that are a variable": `
class Q { constructor(l, n) { this.l = l; this.n = n; } get size() { let s = 0; for (let i = 0; i < this.n; i++) s += this.l; return s; } make(x) { return [x, this.size]; } count(x, y) { return x + y * this.size; } }
function f(l, n) { const q = new Q(l, n), r = q.make(n); return r[0] + ' ' + r[1] + ' ' + q.count(n, 2); }
for (let i = 0; i < 400; i++) warm([1, 2]); for (const n of [85, 86, 87, 88, 89, 90, 1000, 5000]) log(F(0.5, n), F('s', n).length, F(null, n), F(undefined, n), F(true, n));`,
	} {
		// (the last time around the loop, which has f in it, is another one)
		src := `const lines = [], log = (...v) => lines.push(v.map(String).join(' '));
function many(n, a, b) { let r; for (let i = 0; i < n; i++) { let x = a[0], y = a[1]; if (i === n - 1) { x = b[0]; y = b[1]; } r = f(x, y); } return r; }
let usual; function warm(a) { usual = a; many(20, a, a); } function F(...a) { return many(4, usual, a); }` + body + "\nlines.join('\\n');"
		for _, optLose = range []int32{0, 7, 50, 400} {
			likeInterpreted(t, fmt.Sprint(name, ", giving up every ", optLose), src)
		}
	}
	if n := unmadeCount.Load() - before; n < 1000 && !jitOff {
		t.Errorf("only %d objects were made where the code gave up", n)
	}
}

// TestOptimizedEnds has a program for which finding out how far away the next
// use of the variables is went on forever.
func TestOptimizedEnds(t *testing.T) {
	optimizeAtOnce(t)
	const seed = 30121
	likeInterpreted(t, fmt.Sprint("program ", seed), loopProgram(rand.New(rand.NewPCG(seed, 3))))
}

// TestLikeV8AtOnce is TestLikeV8 with everything compiled or optimized as soon
// as possible.
func TestLikeV8AtOnce(t *testing.T) {
	t.Run("compiled", func(t *testing.T) { compileAtOnce(t); TestLikeV8(t) })
	t.Run("optimized", func(t *testing.T) { optimizeAtOnce(t); TestLikeV8(t) })
}

// TestRopesCompiled joins and reads strings in optimized code.
func TestRopesCompiled(t *testing.T) {
	optimizeAtOnce(t)
	defer func(n int) { maxStringLength = n }(maxStringLength)
	maxStringLength = 5000
	defer func(on bool) { useMaker = on }(useMaker)
	const code = `
		const log = [], all = 'abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789';
		const part = (n, wide) => wide && n ? all.slice(0, n - 1) + '\u0416' : all.slice(0, n);
		function three(a, b, c) { return a + b + c; }
		function right(a, b, c) { return a + (b + c); }
		function template(a, b) { return ` + "`<${a} and ${b}> of a rather long template`" + `; }
		function sum(s) { let h = 0; for (let i = 0; i < s.length; i++) h = (h * 31 + s.charCodeAt(i)) | 0; return h; }
		function slow(...parts) { return parts.join(''); }
		function same(a, b) { return a === b; }
		function put(o, k, v) { o[k] = v; return o[k + '']; }
		let n = 0;
		for (let round = 0; round < 3; round++)
			for (let i = 0; i < 40; i += 1 + (round > 0))
				for (let j = 0; j < 40; j += 3)
					for (let wide = 0; wide < 8; wide++) {
						const a = part(i, wide & 1), b = part(j, wide & 2), c = part(9, wide & 4);
						const want = slow(a, b, c);
						const x = three(a, b, c), y = right(a, b, c), z = three(a, b, c);
						if (x.length !== want.length) log.push('length ' + [i, j, wide]);
						if (sum(x) !== sum(want)) log.push('sum ' + [i, j, wide]);
						if (!same(y, want) || !same(want, z) || same(y + 'long enough to be a rope', want + 'long enough to be A rope')) log.push('same ' + [i, j, wide]);
						if (!same(three(a, b, c), right(a, b, c))) log.push('both ' + [i, j, wide]);
						if (put({}, a + b, n) !== n++) log.push('key ' + [i, j, wide]);
						const tpl = template(a, b);
						if (sum(tpl) !== sum(slow('<', a, ' and ', b, '> of a rather long template'))) log.push('template ' + [i, j, wide]);
					}
		// one that gets longer and longer, up to too long
		function grow(by, times) { let s = ''; for (let i = 0; i < times; i++) s += by; return s; }
		for (let i = 0; i < 20; i++) {
			if (grow('0123456789', 500) !== '0123456789'.repeat(500)) log.push('grow');
			try { grow('0123456789', 501); log.push('no error'); } catch (e) { if (String(e) !== 'RangeError: Invalid string length') log.push(String(e)); }
		}
		// others than strings after all
		const text = v => typeof v === 'string' ? 'as text and a bit more of that: ' + v : 'as text and a bit more of that: ' + String(v);
		for (const v of ['x', 'y', 1, null, undefined, 1.5, true, { toString: () => 'obj' }, [1, 2]])
			for (let i = 0; i < 20; i++)
				if (!same(three('as text and a bit more ', 'of that: ', v), text(v))) log.push('other ' + text(v));
		log.slice(0, 5).join() + '|' + n`
	for _, useMaker = range []bool{false, true} {
		r := New()
		v, err := r.RunScript("ropes.js", code)
		if err != nil {
			t.Fatal(err)
		}
		if got := v.String(); !strings.HasPrefix(got, "|") || len(got) < 4 {
			t.Errorf("maker %v: %s", useMaker, got)
		}
	}
}

func TestOptimizedGlobalWrites(t *testing.T) {
	r := New()
	re := r.Realm()
	mustRun(t, re, `
        "use strict";
        var permanent=0; let lexical=0;
        globalThis.replaceable=0;
        function update(i){permanent=i; lexical=i+1; return permanent+lexical}
        function read(){return replaceable}
        function set(i){replaceable=i}
        for(let i=0;i<10000;i++){
            if(update(i)!==2*i+1)throw new Error("write");
            set(i);if(read()!==i)throw new Error("read");
        }
    `)
	// No shape transition is necessary to install a lexical binding over
	// a configurable property. The same compiled function must see it.
	if v := mustRun(t, re, `let replaceable=7; set(42);
        [globalThis.replaceable,replaceable,read()].join()`); v.String() != "9999,42,42" {
		t.Errorf("shadowed global: %s", v.String())
	}
	if v := mustRun(t, re, `
        Object.defineProperty(globalThis,"permanent",{writable:false});
        try {update(12)} catch(e){[e.name,permanent,lexical].join()}`); v.String() != "TypeError,9999,10000" {
		t.Errorf("frozen global: %s", v.String())
	}
	if v := mustRun(t, re, `
        globalThis.a=0;
        function write(a0){ "use strict"; a=a0 }
        for(let i=0;i<10000;i++)write(i)
        let saved;
        Object.defineProperty(globalThis,"a",{set(x){saved=x}});
        write(13);
        delete globalThis.a;
        try{write(42)}catch(e){[saved,e.name].join()}`); v.String() != "13,ReferenceError" {
		t.Errorf("reconfigured global: %s", v.String())
	}
}

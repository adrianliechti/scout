//go:build (amd64 || arm64) && (linux || darwin || windows)

package js

import (
	"fmt"
	"math/rand/v2"
	"testing"
)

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
		"destructured": `
function f(n) { let s = 0; for (const [k, v] of Object.entries({ a: n, b: 2, c: 3 })) s += v + k.length; const [x, , y = 5, ...z] = [n, 1, undefined, 8, 9]; return s + x + y + z.join(); }
for (let i = 0; i < 300; i++) f(i); log(f(1), f('q'));`,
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
		"class fields": `
class A { x = 1; y = this.x + 1; constructor(z) { this.z = z; } } class B extends A { w = 5; constructor() { super(9); this.v = this.w; } }
let o; for (let i = 0; i < 1000; i++) o = new B(); log(JSON.stringify(o), JSON.stringify(new A(2)));`,
	} {
		likeInterpreted(t, name, "const lines = [], log = (...v) => lines.push(v.map(String).join(' '));\n"+body+"\nlines.join('\\n');")
	}
}

// TestOptimizedEnds has a program for which finding out how far away the next
// use of the variables is went on forever.
func TestOptimizedEnds(t *testing.T) {
	optimizeAtOnce(t)
	const seed = 30121
	likeInterpreted(t, fmt.Sprint("program ", seed), loopProgram(rand.New(rand.NewPCG(seed, 3))))
}

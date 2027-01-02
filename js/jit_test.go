//go:build (amd64 || arm64) && (linux || darwin || windows)

package js

import (
	"errors"
	"flag"
	"fmt"
	"math/rand/v2"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

var (
	fuzzPrograms = flag.Int("programs", 30, "how many random programs TestCompiledLikeInterpreted runs")
	fuzzFirst    = flag.Int("first", 0, "the number of the first of them")
)

// TestCompiledLikeInterpreted runs random programs interpreted (without inline
// caches, which the interpreter shares with compiled code) and compiled,
// from the first call on and later, with the collector at work.
func TestCompiledLikeInterpreted(t *testing.T) {
	compileAtOnce(t)
	defer debug.SetGCPercent(debug.SetGCPercent(5))
	limit := time.Duration(0)
	defer func() { noCaches = false }()
	run := func(src string, interpret bool) string {
		r := New()
		r.SetInterpret(interpret)
		noCaches = interpret
		stop := time.AfterFunc(limit, func() { r.Interrupt("it takes too long") })
		defer stop.Stop()
		v, err := r.RunScript("random.js", src)
		if err != nil {
			return "error: " + err.Error()
		}
		return r.toString(v).String()
	}
	for seed := *fuzzFirst; seed < *fuzzFirst+*fuzzPrograms; seed++ {
		src := randomProgram(uint64(seed))
		limit = 100 * time.Millisecond
		want := run(src, true)
		limit = 20 * time.Second
		if strings.HasPrefix(want, "error: it takes too long") {
			continue // (a string that kept doubling)
		}
		for _, n := range []uint32{1, 3, 10} {
			jitCalls, jitLoops = n, n-1
			if got := run(src, false); got != want {
				t.Fatalf("program %d, compiled after %d calls:\n%s\n%s\nwant\n%s", seed, n, src, got, want)
			}
		}
	}
}

// edgeCases are scripts that log what is special about the instructions that
// compiled code performs itself for the usual values.
var edgeCases = map[string]string{
	"strings": `
function eq(a, b) { return a === b } function loose(a, b) { return a == b } function ne(a, b) { return a !== b }
function which(s) { switch (s) { case '': return 0; case 'abc': return 1; case 'abcdefghi': return 2; case 'gr\u00fc\u00dfe': return 3 } return 4 }
const make = n => { let s = ''; for (let i = 0; i < n; i++) s += String.fromCharCode(97 + i % 26); return s };
for (const n of [0, 1, 2, 3, 4, 5, 7, 8, 9, 12, 15, 16, 17, 23, 24, 40, 300]) for (const wide of ['', '\u00e9', '\u20ac']) {
	const s = make(n), all = [wide + s, s + wide, (wide + s).slice(0), make(n) + wide];
	for (let i = 0; i < n; i++) all.push(s.slice(0, i) + '#' + s.slice(i + 1) + wide);
	let bits = '';
	for (const x of all) for (const y of [all[0], all[1], all[all.length - 1]]) bits += eq(x, y) ? ne(x, y) ? 'x' : '1' : loose(x, y) || !ne(x, y) ? 'x' : '0';
	note(bits); note(which(s) + which(s + wide));
}
note(which('gr' + '\u00fc\u00dfe') + which('gr\u00fc\u00dff'));
const long = make(70000), long2 = make(69999) + '#'; for (let i = 0; i < 20; i++) note([eq(long, long2), eq(long, make(70000)), eq(1, '1'), loose(1, '1'), loose('a', null)]);`,

	"elements": `
function put(a, i, v) { a[i] = v } function strictPut(a, i, v) { 'use strict'; a[i] = v } function get(a, i) { return a[i] }
function fill(a, n) { for (let i = 0; i < n; i++) a[a.length] = i; return a }
class Sub extends Array {}
const kinds = {
	plain: () => [1, 2, 3], empty: () => [], holes: () => [1, , 3, , 5], room: () => new Array(5), sub: () => Sub.of(1, 2),
	frozen: () => Object.freeze([1, , 2]), sealed: () => Object.seal([1, , 2]), fixed: () => Object.preventExtensions([1, , 2]),
	fixedLength: () => Object.defineProperty([1, , 2], 'length', { writable: false }), args: () => (function () { return arguments })(1, 2),
	other: () => Object.setPrototypeOf([1, , 2], { 1: 'one', 3: 'three' }), none: () => Object.setPrototypeOf([1, , 2], null),
	object: () => ({ 1: 1, length: 1 }), typed: () => new Uint8Array(3), string: () => 'abc', slow: () => { const a = [1, 2]; a[100000000] = 1; return a },
};
const names = Object.keys(kinds), each = when => { for (const kind of names) for (const i of [0, 1, 2, 3, 4, 5, -1, 1.5, '1', -0, 4294967295, 4294967294, NaN, 'x']) for (const f of [put, strictPut]) {
	const a = kinds[kind](); let r = get(a, i);
	try { f(a, i, 'new') } catch (e) { r += e }
	if (typeof a === 'string') { note([when, kind, r]); continue }
	note([when, kind, i, r, get(a, i), a.length, Object.keys(a).join()]);
} };
each('usual');
note(fill([], 100).length); note(fill(new Array(3), 9)); note(fill([1], 5).concat(fill([], 3)));
switch (variant) { // (what has changed once is slow for good)
case 0: Array.prototype[1] = 'inherited'; each('inherited'); delete Array.prototype[1]; break;
case 1: Object.defineProperty(Array.prototype, 3, { set(v) { note('set ' + v) }, get() { return 'got' }, configurable: true }); each('setter'); break;
case 2: Object.prototype[2] = 'far'; each('far'); Object.defineProperty(Object.prototype, 2, { writable: false }); each('readonly'); delete Object.prototype[2]; break;
case 3: Object.setPrototypeOf(Array.prototype, { 1: 'between' }); each('between'); Object.setPrototypeOf(Array.prototype, Object.prototype); break;
}
each('again');`,

	"getters": `
let calls = 0;
class A { constructor(n) { this.n = n } get half() { return this.n / 2 } get fn() { calls++; return function (x) { return [this.n, x] } }
	get bad() { if (this.n % 3 == 0) throw new Error('bad ' + this.n); return this.n } get deep() { return this.n-- > 0 ? this.deep + 1 : 0 }
	get grow() { this['p' + this.n] = 1; return Object.keys(this).length } get me() { return this } set only(v) { } get args() { return arguments.length } }
class B extends A { get half() { return super.half + 1 } }
Object.defineProperty(Object.prototype, 'sloppy', { get: function () { return typeof this + (this === globalThis) }, configurable: true });
Object.defineProperty(Object.prototype, 'strict', { get: function () { 'use strict'; return typeof this }, configurable: true });
Object.defineProperty(Object.prototype, 'arrow', { get: () => typeof this, configurable: true });
Object.defineProperty(Object.prototype, 'bound', { get: function () { return this.b }.bind({ b: 'b' }), configurable: true });
function use(o, i) { let a = i * 2, b = i + 0.5, c = o.half; try { c += o.bad } catch (e) { c = e.message } finally { a++ } return [a + b, c, o.fn(i), o.me.me.n, o.args, o.only, a] }
function prims(v) { return [v.sloppy, v.strict, v.arrow, v.bound] }
function native(m, t, r) { return m.size + t.length + t.byteLength + r.flags }
function outer(o, i) { return (i + o.half) * (o.half + i) + o.me.half }
for (let i = 0; i < 40; i++) { const o = i % 5 == 4 ? new B(i) : new A(i); note(use(o, i)); note(prims([1, 'x', true, o, {}, Symbol(), 1n][i % 7])); note(outer(o, i)); note(o.grow); note(native(new Map([[1, 2]]), new Uint8Array(i), /a/g)) }
const f = new A(1); let sum = 0; for (let i = 0; i < 30000; i++) { const x = f.fn(i); sum += x[0] + x[1] + f.half } note(sum); // (while the collector marks too)
note(calls); note(new A(500).deep);
try { note(new A(1e9).deep) } catch (e) { note(e.name) }
let o = new A(4); function twice() { return o.half + o.half } for (let i = 0; i < 9; i++) note(twice());
Object.defineProperty(A.prototype, 'half', { get() { return 'changed' }, configurable: true }); note(twice());
Object.defineProperty(A.prototype, 'half', { value: 7 }); note(twice());
Object.defineProperty(o, 'half', { get() { return 'own' } }); note(twice());`,

	"builtins": `
const P = new Proxy([1], {}), S = class extends Array {}, tell = e => e.name + ': ' + e.message;
const all = () => [[], [1, 2], [1, , ], [, 1], new Array(3), new S(1, 2, 3), P, {}, { length: 2, 0: 'a', 1: 'b', pop: [].pop, push: [].push }, 'ab', 1, null, undefined, true, 1n, new Uint8Array(2), arguments_(1, 2),
	Object.freeze([1, 2]), Object.seal([1, 2]), Object.preventExtensions([1, 2]), Object.defineProperty([1, 2], 'length', { writable: false }), Object.create([1, 2]), Object.setPrototypeOf([1, , ], { 1: 'far', pop: [].pop })];
function arguments_() { return arguments }
function isArr(a) { return Array.isArray(a) } function isNot(a) { if (!Array.isArray(a)) return 'no'; return 'yes' }
function pop(a) { return a.pop() } function popped(a) { a.pop(); return a.length } function push(a, v) { return a.push(v) }
for (const f of [isArr, isNot, pop, popped]) for (let i = 0; i < all().length; i++) { const a = all()[i]; for (let k = 0; k < 4; k++) { let r; try { r = f(a) } catch (e) { r = tell(e) } note([f.name, i, k, String(r), a && a.length]) } }
for (let i = 0; i < all().length; i++) { const a = all()[i]; let r; try { r = push(a, 'v') } catch (e) { r = tell(e) } note([i, r, a && a.length]) }
const stack = []; let sum = 0; for (let i = 0; i < 30000; i++) { stack.push({ i }); stack.push('s' + i); if (i % 3) { sum += pop(stack).length; sum += pop(stack).i } } note(sum + ' ' + stack.length); // (while the collector marks too)
let checked = 0; while (stack.length) { const s = pop(stack), o = pop(stack); if (s === 's' + o.i) checked++ } note(checked);
switch (variant) { case 0: Array.prototype[1] = 'inherited'; note([pop([1, , ]), pop([1, 2, , ])]); delete Array.prototype[1]; break; case 1: Array.prototype.pop = function () { return 'mine' }; note(pop([1])); break; case 2: { const was = Array.isArray; Array.isArray = () => 'is'; const r = isArr(1) + isNot(1); Array.isArray = was; note(r); break } }
function from(n) { return String.fromCharCode(n) } function point(s, i) { return s.codePointAt(i) } function unit(s, i) { return s.charCodeAt(i) } function at(s, i) { return s[i] } function call(s, i) { return s[i](i) }
for (const n of [0, 65, 127, 128, 233, 255, 256, 0x20ac, 0xd83d, 65535, 65536, 65601, -1, 1.7, -0, NaN, Infinity, 1e20, '66', null, undefined, {}, true]) for (let k = 0; k < 2; k++) { const s = from(n); note([n, s.length, s.charCodeAt(0), s === from(n)]) }
try { from(1n) } catch (e) { note(tell(e)) } try { from(Symbol()) } catch (e) { note(tell(e)) }
for (const s of ['', 'abc', 'gr\u00fc\u00dfe', '\u20acx\ud83d\ude00y\ud83d', new String('box')]) for (const i of [0, 1, 2, 3, 4, 5, -1, 1.5, NaN, '1', undefined]) note([s, i, point(s, i), unit(s, i), at(s, i)].map(String).join('|'));
for (const n of [12, 40, 400, 4000]) for (const f of [at, point, unit]) { let rope = 'x'; for (let i = 0; i < n; i++) rope += 'y' + i; note(f(rope, 3) + f(rope, 20)) } function atRope(s, i) { return s[i] } for (let i = 0; i < 256; i++) from(i); for (let k = 0; k < 60; k++) { let rope = 'x'; for (let i = 0; i < 400; i++) rope += 'y' + i; note(atRope(rope, 16 + k % 8)) } try { call('abc', 1) } catch (e) { note(tell(e)) } note(at([1, 2], 1)); note(at({ 1: 'o' }, 1)); note([1, 'two', { valueOf() { return 1 } }].map(k => String(at('abc', k))));
String.prototype[7] = 'proto'; note([at('abc', 7), at('abcdefghi', 7)]); delete String.prototype[7];
'use strict';
function who(...a) { return [typeof this, this === globalThis, this && this.n, ...a].join() } function strictWho() { 'use strict'; return [typeof this, this && this.n, arguments.length, ...arguments].join() }
class C { constructor() { this.n = 'c' } m(x) { return super.toString.call(this) + this.n + x } static s() { return 1 } } function thrower() { throw new Error('thrown ' + arguments.length) } function* gen(x) { yield this.n; yield x } const arrow = (a, b) => a + '-' + b, bound = strictWho.bind({ n: 'b' }, 1);
function viaCall(f, t, a, b) { const x = a + 1; const r = [f.call(), f.call(t), f.call(t, a), f.call(t, a, b), f.call(t, a, b, x)]; return r.map(String).join(' / ') + x }
function viaCallKeep(f, t, i) { return 1 + i * 2 + f.call(t, i + 1, i * 3) + (i + 0.5) }
for (let round = 0; round < 3; round++) for (const f of [who, strictWho, C.prototype.m, arrow, bound, thrower, gen, C, Math.max, [].concat, Function.prototype.call, C.s, { call() { return 'own' + arguments.length } }, { call: who }, 5]) for (const t of [undefined, null, { n: 'o' }, 5, 'str']) { let r; try { r = viaCall(f, t, 1, 'b') } catch (e) { r = tell(e) } note(r); try { r = viaCallKeep(f, t, round) } catch (e) { r = tell(e) } note(r) }
function depth(n) { return n ? depth.call(this, n - 1) + 1 : 0 } note(depth.call({}, 300)); try { note(depth.call(1, 1e9)) } catch (e) { note(e.name) }
let total = 0; for (let i = 0; i < 20000; i++) total += strictWho.call({ n: i }, i, [i]).length; note(total);
try { (function inner() { thrower.call(1, 2, 3) })() } catch (e) { note(e.stack.split('\n').slice(0, 3).map(l => l.trim().split(' (')[0])) }`,

	"globals": `
var v = 0; let l = 0; const c = 0; globalThis.dyn = 0; Object.defineProperty(globalThis, 'ro', { value: 1, configurable: true });
Object.defineProperty(globalThis, 'acc', { get() { return 'acc' }, set(x) { note('set ' + x) }, configurable: true });
function setV(x) { v = x; return v } function setL(x) { l = x; return l } function setC(x) { c = x } function setDyn(x) { dyn = x; return dyn }
function setRo(x) { ro = x; return ro } function strictRo(x) { 'use strict'; ro = x } function setAcc(x) { acc = x; return acc }
function setLate(x) { late = x; return late } function strictNew(x) { 'use strict'; fresh = x }
const t = f => { try { note(f()) } catch (e) { note(e.name + ' ' + e.message) } };
for (let i = 0; i < 20; i++) { for (const x of [i, 'x' + i, {}]) { t(() => setV(x)); t(() => setL(x)); t(() => setC(x)); t(() => setDyn(x)); t(() => setRo(x)); t(() => strictRo(x)); t(() => setAcc(x)); t(() => setLate(x)); t(() => strictNew(x)) }
	if (i == 10) { delete globalThis.dyn; Object.defineProperty(globalThis, 'v', { writable: false }) } }
note(v); let late = 1; note(setLate(3)); note(late);`,

	"results": `
// (that are of another kind than before, of calls that are compiled in place and are made after all:
// they must not be made again. Each counts how often it is made for a string.)
let made = 0;
class P { constructor(x, y) { this.x = x; this.y = y } sum() { return this.x + this.y } get both() { return this.x + this.y } not() { return !(this.x < this.y) }
	seen() { made += typeof this.y === 'string' ? 1 : 0; return this.x + this.y } get got() { made += typeof this.y === 'string' ? 1 : 0; return this.x * 2 + this.y } }
function add(a, b) { return a + b } function Made(v) { this.v = v; if (v === 'ab') return { v: 'other' } }
function whether(v) { let n = 0; for (;;) { n++; if (new P(1, v).sum()) break; if (n > 5) return 'wrong' } return n }
function through(v) { let n = 0; for (;;) { n++; if (new P(1, v).both) break; if (n > 5) return 'wrong' } return n }
function plus(v) { const p = new P(1, v); return p.sum() + 1 } function minus(v) { const p = new P(1, v); return p.both - 1 }
function count(v) { let s = 0; const p = new P(1, v); for (let i = 0; i < 3; i++) s = p.seen() - s; return s } function count2(v) { let s = 0; const p = new P(1, v); for (let i = 0; i < 3; i++) s = p.got - s; return s }
function free(v) { let r = 0; for (let i = 0; i < 3; i++) r = add(add(1, v), i); return r } function fresh(v) { let s = 0; for (let i = 0; i < 3; i++) s = new Made(v).v; return s }
function keeps(a, b, c) { let r = 0; for (let i = 0; i < 3; i++) r = !(a < b) && c - i; return r } function either(a, b, c) { let r = 0; for (let i = 0; i < 3; i++) r = !(a < b) || !!(b < a) || c - i; return r }
const kinds = [2, 'ab', '', undefined, null, { valueOf() { made++; return 5 } }, { toString() { made++; return 'obj' } }, 1.5, NaN, true, [7], 3n];
for (let round = 0; round < 3; round++) for (const v of kinds) {
	for (const f of [whether, through, plus, minus, count, count2, free, fresh, x => keeps(1, x, x), x => either(1, x, x)]) {
		for (let i = 0; i < 12; i++) { made = 0; let r; try { r = f(i < 9 ? i % 4 : v) } catch (e) { r = e.name } if (i > 7) note([typeof r, r, made]) }
	}
}`,
	"typeof": `
function type(x) { return typeof x } function same(x, y) { return typeof x === typeof y } function num(x) { return typeof (x * 2) + typeof (x < 2) + typeof void x + typeof 'x' }
const all = [undefined, null, true, 1, 'x', Symbol(), 1n, {}, [], type, class {}, Math.max, new Proxy({}, {}), new Proxy(type, {}), /x/, new Date(0)];
for (let i = 0; i < 9; i++) for (const x of all) { note(type(x)); note(all.map(y => same(x, y) ? 1 : 0).join('')); if (typeof x === 'number') note(num(x)) }`,

	"names": `
function get(o, k) { return o[k] } function put(o, k, v) { return o[k] = v } function strictPut(o, k, v) { 'use strict'; o[k] = v } function add(o, k) { o[k] += 1; return o[k]++ } function call(o, k) { return o[k](1) }
let converted = 0; const costly = { toString() { return 'a' + (converted++ % 2 ? 'b' : '') } };
function once(o, key) { const k = key, before = converted; o[k] += 1; o[k]++; o[k] ??= 5; o[k] &&= 6; o[k] ||= 7; (o[k] = 1, o)[k] = 2; return converted - before }
for (let i = 0; i < 40; i++) note(once({ a: i }, costly) + once({ a: i }, i % 3 ? 'a' : i));
const sym = Symbol('s'), dict = {}; for (let i = 0; i < 40; i++) dict['k' + i] = i;
class P { constructor() { this.a = 1 } get g() { return 'got' + this.a } set s(v) { this.a = v } m(x) { return this.a + x } }
const make = [() => ({ a: 1, b: 2 }), () => new P, () => [1, 2, 3], () => Object.freeze({ a: 1 }), () => Object.create({ a: 'inherited', m: x => x }), () => Object.create(null), () => ({ ...dict }),
	() => new Proxy({ a: 1 }, { get: (t, k) => String(k) + 'p', set: () => true }), () => 'str', () => 5, () => null, () => undefined, () => function f(a) {}, () => ({ [sym]: 1, 1: 'one', m() { return this[sym] } }), () => new Uint8Array(3)];
const keys = ['a', 'b', 'g', 's', 'm', 'length', '1', '01', 'k' + 7, 'none', sym, 0, 1.5, null, { toString() { return 'a' } }, '__proto__', 'constructor', 'na' + 'me', '-1'];
for (let i = 0; i < 6; i++) for (const m of make) for (const k of keys) {
	const t = f => { try { const r = f(m()); return typeof r === 'function' ? 'f' : String(r) } catch (e) { return e.name + e.message } };
	note([t(o => get(o, k)), t(o => (put(o, k, 'v'), get(o, k))), t(o => (strictPut(o, k, 7), get(o, k) + Object.keys(o).join())), t(o => add(o, k)), t(o => call(o, k)), t(o => { put(o, k, 1); delete o[k]; return get(o, k) })]);
}`,

	"absent": `
function x(o) { return o.x } function nameless(o, k) { return o[k] } function callX(o) { return typeof o.x === 'function' ? o.x(1) : 0 } function len(o) { return o.length }
class A {} class B extends A {} class C extends Array {}
const proxy = new Proxy({}, { get: (t, k) => 'p' + String(k) }), make = [() => ({}), () => new A, () => new B, () => Object.create(null), () => proxy, () => Object.create(proxy), () => [], () => new C, () => x, () => new Uint8Array(2),
	() => new String('ab'), () => Object.create(String.prototype), () => Object.create(Uint8Array.prototype), () => (function () { return arguments })(1), () => Object.create(Object.create(null)), () => Object.create({}), () => 'str', () => 1, () => /x/, () => new Map];
const look = when => { for (let i = 0; i < 4; i++) for (const m of make) { const t = f => { try { return f(m()) } catch (e) { return e.name } };
	note([when, t(x), t(callX), t(o => nameless(o, 'x')), t(o => nameless(o, 'length')), t(o => nameless(o, 'NaN')), t(o => nameless(o, '1.5')), t(len), t(o => String(o.zz))]) } };
look('before');
const old = make.map(m => m());
A.prototype.x = v => 'A' + v; look('A'); note(old.map(o => typeof x(o)).join());
Object.prototype.x = function () { return typeof this }; look('Object'); note(old.map(o => typeof x(o)).join()); delete A.prototype.x; look('no A'); delete Object.prototype.x; look('none'); note(old.map(o => typeof x(o)).join());
Object.setPrototypeOf(A.prototype, { x: () => 'new' }); look('A proto'); note(old.map(o => typeof x(o)).join());
Object.defineProperty(Object.prototype, 'x', { get() { return () => 'got' }, configurable: true }); look('getter'); delete Object.prototype.x; look('end');
for (const o of old) if (typeof o === 'object') { try { o.x = 5; note(x(o)); delete o.x; note(x(o)); Object.defineProperty(o, 'x', { get: () => () => 6 }); note(callX(o)) } catch (e) { note(e) } }
const dict = {}; for (let i = 0; i < 50; i++) dict['k' + i] = i; for (let i = 0; i < 300; i++) { note(nameless(dict, 'n' + i % 70)); if (i % 3 == 0) dict['n' + i % 70] = i; if (i % 7 == 0) delete dict['n' + i % 50] }`,

	"numbers": `
const near = x => { const f = new Float64Array([x]), u = new BigInt64Array(f.buffer), r = []; for (let d = -2n; d <= 2n; d++) { u[0] += d; r.push(f[0], -f[0]); u[0] -= d } return r };
function sin(x) { return Math.sin(x) } function cos(x) { return Math.cos(x) } function both(x, y) { const a = x * 2; return Math.sin(x) * y + Math.cos(y) - a + Math.sin(a) * (y - x) }
function mod(x, y) { return x % y } function modKeep(x, y) { const a = x + 1, b = x % y; return a * b + x % 2.5 + (b - y) }
const show = v => Object.is(v, -0) ? '-0' : v, all = [0, NaN, Infinity, 5e-324, 1e300, 2 ** -27, 2 ** -28, 0.3, 0.78125, 1, 2 ** 31, 2 ** 32, 2 ** 53, 2 ** 63, 2 ** 64].flatMap(near);
for (const m of [1, 2, 3, 4, 5, 31, 32, 33, 1000, 65537, 2 ** 19, 2 ** 19 + 1]) all.push(...near(m * Math.PI / 4), ...near(m * Math.PI / 2)); all.push('1.5', null, undefined, {}, true);
for (const x of all) { note([show(sin(x)), show(cos(x)), show(both(x, 0.7)), show(both(3, x))]); for (const y of [0, -0, 1, -1, 0.1, 2.5, 2 * Math.PI, 1e-300, 3, 2 ** 32, 2 ** 53, 1e300, Infinity, NaN, '2.5', x, x / 3]) note([show(mod(x, y)), show(mod(y, x)), show(modKeep(x, y))]) }
try { sin(1n) } catch (e) { note(e.message) } try { mod(1n, 2) } catch (e) { note(e.message) } note(mod(7n, 4n)); note(sin({ valueOf() { return 2 } }));
const was = Math.sin; Math.sin = x => 'mine' + x; note(sin(1)); note(both(1, 2)); Math.sin = was; note(sin(1))`,

	"exceptions": `
function f(i, log) { try { try { if (i % 2) throw i; log.push('a') } catch (e) { log.push('c' + e); if (i % 3 == 0) throw 'again' } finally { log.push('f'); if (i % 5 == 0) return 'early' } return 'end' } catch { log.push('o') } finally { log.push('g') } }
function g(i) { for (const x of [1, 2, 3]) { try { if (x == i) continue; if (x + i == 5) break; if (i == 6) throw x } catch ({ length }) { return length } finally { i++ } } return i }
function h(i) { try { return i } finally { i = 'changed' } } function* gen(n) { try { for (let i = 0; i < n; i++) yield i } catch (e) { yield 'c' + e } finally { yield 'f' } }
for (let i = 0; i < 40; i++) { const log = []; note([f(i, log), log, g(i % 8), h(i)]); const it = gen(i % 4), r = []; for (const v of it) { r.push(v); if (i % 7 == 6) break } if (i % 5 == 4) { const x = gen(3); x.next(); r.push(x.throw(i).value, x.return(1).value, x.next().value) } note(r) }`,
}

func runEdgeCase(t *testing.T, src string, variant int, interpret bool) []string {
	r := New()
	r.SetInterpret(interpret)
	v, err := r.RunScript("edge.js", fmt.Sprintf("var variant = %d;", variant)+"var log = []; function note(v) { log.push(Array.isArray(v) ? v.map(String).join() : String(v)) }\n"+src+"\nlog.join('\\n')")
	if err != nil {
		t.Error(err)
	}
	return strings.Split(r.toString(v).String(), "\n")
}

// TestCompiledAside runs them while a goroutine compiles, several at once.
func TestCompiledAside(t *testing.T) {
	compileAtOnce(t)
	jitCalls, jitLoops, jitAside = 2, 1, true
	for name, src := range edgeCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			for variant := range 4 {
				if want, got := runEdgeCase(t, src, variant, true), runEdgeCase(t, src, variant, false); !slices.Equal(got, want) {
					for i := range min(len(got), len(want)) {
						if got[i] != want[i] {
							t.Errorf("line %d:\n%s\nwant\n%s", i, got[i], want[i])
							break
						}
					}
				}
			}
		})
	}
}

// TestReplacedCode runs a loop whose first code knows nothing of the types,
// and a function that takes long to be called again.
func TestReplacedCode(t *testing.T) {
	if !initJITStubs() {
		t.Skip("nothing is compiled here")
	}
	compileAtOnce(t)
	jitCalls, jitLoops, jitAside = 1, 0, true
	r := New()
	r.SetInterpret(false)
	before := jitReplaced.Load()
	v, err := r.RunScript("replaced.js", `function f(n) { const a = new Float32Array(8), s = ['a', 'b']; let sum = 0, t = '';
	for (let i = 0; i < n; i++) { a[i & 7] = i; sum += a[i & 7]; if (i % 50000 == 0) t += s[i & 1] } return sum + t }
f(3e6)`)
	if err != nil || r.toString(v).String() != "4499998500000"+strings.Repeat("a", 60) {
		t.Errorf("got %v, %v", r.toString(v), err)
	}
	if jitReplaced.Load() == before {
		t.Error("it stayed in the first code")
	}
}

// TestCodeReplacedAnyTime has a goroutine replace the code of functions all
// the time, by code that knows more or less, while they run and leave it.
func TestCodeReplacedAnyTime(t *testing.T) {
	if !initJITStubs() {
		t.Skip("nothing is compiled here")
	}
	compileAtOnce(t)
	r := New()
	r.SetInterpret(false)
	src := `function g(o, i) { return o.n + String(i).length } function f(n) { let s = 0, t = ''; const o = { n: 1 };
	for (let i = 0; i < n; i++) { s += g(o, i); if (i % 100 == 0) t += 'x' + (i & 1); s -= Math.trunc(i / 7) % 2 } return s + t.length }`
	if _, err := r.RunScript("f.js", src+"; for (let i = 0; i < 100; i++) f(3)"); err != nil {
		t.Fatal(err)
	}
	want, err := r.RunScript("want.js", "f(60000)")
	if err != nil {
		t.Fatal(err)
	}
	var jobs []jitJob
	for _, name := range []string{"f", "g"} {
		v, _ := r.RunScript("name.js", name)
		c := v.obj().closure()
		jobs = append(jobs, jitJob{c.code, slices.Clone(c.inst.seen), nil}, jitJob{c.code, nil, nil})
	}
	stop, done := make(chan bool), make(chan bool)
	go func() {
		defer close(done)
		for i := range 20000 {
			select {
			case <-stop:
				return
			default:
				jobs[i%len(jobs)].compile(false)
			}
		}
	}()
	for range 20 {
		if got, err := r.RunScript("got.js", "f(60000)"); err != nil || got != want {
			t.Errorf("got %v, %v, want %v", got, err, want)
			break
		}
	}
	close(stop)
	<-done
}

// A compiled f.call(receiver, ...) must return the promise of an async f,
// including when it suspends or rejects before returning a value.
func TestCompiledAsyncCall(t *testing.T) {
	compileAtOnce(t)
	jitCalls = 4
	r := New()
	_, err := r.RunScript("call.js", `
		let result = "pending";
		async function load(n) {
			await 0;
			if (n < 0) throw n;
			return this.offset + n;
		}
		async function run() {
			for (let i = 0; i < 20; i++) {
				const n = i % 2 ? -i : i;
				const data = await load.call({offset: 3}, n).catch(e => e);
				if (data !== (n < 0 ? n : n + 3)) throw Error("wrong result at " + i);
			}
			return "ok";
		}
		run().then(v => result = v, e => result = String(e));
	`)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := r.RunScript("result.js", "result"); err != nil || got.String() != "ok" {
		t.Fatalf("result %v, error %v", got, err)
	}
}

func TestCompiledEdgeCases(t *testing.T) {
	compileAtOnce(t)
	defer func() { noCaches = false }()
	run := func(src string, variant int, interpret bool) []string {
		noCaches = interpret
		return runEdgeCase(t, src, variant, interpret)
	}
	for name, src := range edgeCases {
		if name == "getters" || name == "builtins" { // (some paths are for when it marks)
			defer debug.SetGCPercent(debug.SetGCPercent(5))
		}
		for i, n := range []uint32{1, 5, 30, 10} {
			jitCalls, jitLoops = n, n-1
			want, got := run(src, i, true), run(src, i, false)
			for i := range want {
				if i >= len(got) || got[i] != want[i] {
					t.Errorf("%s, compiled after %d calls, line %d of %d:\n%s\nwant\n%s", name, n, i, len(want), got[min(i, len(got)-1)], want[i])
					break
				}
			}
		}
	}
}

// TestSharedCompiledCode runs a script in several runtimes at once, which
// share its code: some have compiled none of it themselves.
func TestSharedCompiledCode(t *testing.T) {
	script, err := Compile("shared.js", `function add(a, b) { return a + b; }
var o = { n: 0 }, s = '';
for (var i = 0; i < 5000; i++) { o.n = add(o.n, i); if (i % 1000 == 0) s = add(s, 'x'); }
s + o.n;`)
	if err != nil {
		t.Fatal(err)
	}
	run := func() {
		r := New()
		v, err := r.RunCompiled(script)
		if err != nil {
			t.Error(err)
		} else if got := r.toString(v).String(); got != "xxxxx12497500" {
			t.Errorf("got %s", got)
		}
	}
	run()
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(run)
	}
	wg.Wait()
}

// A programmer writes random programs that end.
type programmer struct {
	*rand.Rand
	b     strings.Builder
	depth int
	loops int // nested ones
	names int
	vars  []string // variables that can be assigned to
	objs  []string // variables with objects that have an a and a b
	funcs []string
	inFn  bool
}

func randomProgram(seed uint64) string {
	p := &programmer{Rand: rand.New(rand.NewPCG(seed, 1))}
	p.b.WriteString(`var log = [], budget = 1500;
function note(v) { if (log.length < 400) log.push(typeof v === 'object' && v ? JSON.stringify(v, function (k, x) { return typeof x === 'function' ? 'f' : x === undefined ? 'u' : typeof x === 'number' && !isFinite(x) ? String(x) : typeof x === 'bigint' ? x + 'n' : x; }) : Object.is(v, -0) ? '-0' : String(v).slice(0, 99)); }
function calm(v) { return typeof v === 'string' && v.length > 50 ? 's' : v; } // (they double)
function calmAll() { g0 = calm(g0); g1 = calm(g1); l0 = calm(l0); for (var i = 0; i < 9; i++) g2[i] = calm(g2[i]); for (var k in g3) g3[k] = calm(g3[k]); }
var list = [], dict = {}; for (var i = 0; i < 45; i++) dict['k' + i] = i;
function who(a, b) { 'use strict'; return typeof this + typeof a + typeof b + arguments.length; }
function loose(a) { return typeof this + (this === globalThis) + arguments.length; }
function Point(x, y) { this.x = x; this.y = y; }
Point.prototype.sum = function () { return this.x + this.y; };
Point.prototype.kind = 'point';
class Counter { constructor(n) { this.n = n; } next(d) { this.n += d; return this.n; } get twice() { return this.n * 2; } set twice(v) { this.n = v / 2; } }
class Loud extends Counter { constructor(n) { super(n); this.loud = true; } next(d) { return super.next(d) + 1; } }
var map0 = new Map([[1, 'one'], ['s', 2], [0.5, 'half'], [NaN, 3]]), set0 = new Set([1, 's', 2.5, 7]), pairs = [[1, 2], ['a', 'b'], [0.5, null, 3]];
var g0 = 1, g1 = 'g', g2 = [1, 2.5, 'x', null, , 7], g3 = { a: 1, b: { c: 'deep' }, length: 3 };
let l0 = 5; const l1 = -0;
var buf = new ArrayBuffer(40), i8 = new Int8Array(buf, 3, 9), u8 = new Uint8Array(buf), c8 = new Uint8ClampedArray(6), i16 = new Int16Array(buf, 2),
  u16 = new Uint16Array(buf), i32 = new Int32Array(buf, 4, 5), u32 = new Uint32Array(buf), f32 = new Float32Array(9), f64 = new Float64Array(5), f16 = new Float16Array(4);
var rab = new ArrayBuffer(8, { maxByteLength: 16 }), t8 = new Uint8Array(rab), gone = new Int32Array(4); gone.fill(7);
var all = [i8, u8, c8, i16, u16, i32, u32, f32, f64, f16, t8, gone, g2, 'abc'];
function get(a, i) { return a[i]; }
function put(a, i, v) { return a[i] = v; }
class Moody { constructor(n) { this.n = n; } get half() { if (this.n > 30) throw 'too much ' + this.n; return this.n++ / 2; } }
Object.defineProperty(Moody.prototype, 'self', { get: function () { return typeof this + this.n; } });
Object.defineProperty(Object.prototype, 'loosely', { get: function () { return typeof this + (this === globalThis); } });
var moody = new Moody(0), row = [], tag = Symbol('tag');
var names = ['a', 'b', 'zz', 'x', 'length', '1', 'n', 'twice', tag, 'k' + 7, 'gr\u00fc\u00dfe', 'gr\u00fc' + '\u00dfe', 'constructor', 'a long name of ' + 'something', 'a long name of something', 0];
var things = [g3, new Point(1, 2), new Counter(3), g2, dict, {}, { x: 1, a: 'a' }, { a: 1, x: 'x' }];
function named(o, k) { return o[k]; }
function rename(o, k, v) { return o[k] = v; }
function change(o, k, v) { return o[k] += v; }
function same(a, b) { return a === b ? 1 : a == b ? 2 : 3; }
function mood(m) { return m.half + 1; }
function Pair(a, b) { this.a = a; this.b = b; }
Pair.prototype.swap = function () { return new Pair(this.b, this.a); };
function Later(a, b) { this.a = a; if (a) this.c = typeof new.target; this.b = b; }
function Maybe(a, b) { this.a = a; this.b = b; if (a > 5) return { a: 'other', b: b }; if (b > 5) return 5; }
class Hidden { #a; #n = 1; b = 'b'; constructor(a, b) { this.#a = a; if (b !== undefined) this.b = b; } get a() { return this.#a; } set a(v) { this.#a = v; this.#n++; } swap() { return new Hidden(this.#two(), this.#half); } #two() { return this.b; } get #half() { return this.#n; } }
function mix(p, q) { return new Pair(calm(p.a + q.b), q.a); }
function wrap(p) { return { in: p, a: p.a, b: 1 }; }
function detach() { gone.buffer.transfer(); return gone.length + ' ' + gone[0]; }
`)
	p.vars = []string{"g0", "g1", "l0"}
	for i := range 2 + p.IntN(4) {
		p.function(fmt.Sprintf("f%d", i))
	}
	for range 3 {
		fmt.Fprintf(&p.b, "for (let i = 0; i < %d; i++) { try { note(%s); } catch (e) { note('caught ' + e); } }\n", 5+p.IntN(30), p.call("i"))
	}
	p.b.WriteString("note([].slice.call(u8)); note([].slice.call(c8)); note([].slice.call(f32)); note([].slice.call(f64)); note(t8.length);\n")
	p.b.WriteString("note(g0); note(g1); note(g2); note(g3); note(l0); note([...map0].join(';')); note([...set0].join());\nlog.join('\\n');\n")
	return p.b.String()
}

func (p *programmer) pick(s ...string) string { return s[p.IntN(len(s))] }

func (p *programmer) name() string {
	p.names++
	return fmt.Sprintf("v%d", p.names)
}

func (p *programmer) function(name string) {
	vars := p.vars
	a, b, c, o := p.name(), p.name(), p.name(), p.name()
	p.vars = append(append([]string(nil), vars...), a, b, c)
	star := ""
	if p.IntN(8) == 0 {
		star = "*"
	}
	p.inFn = star == ""
	fmt.Fprintf(&p.b, "function%s %s(%s, %s) {\n", star, name, a, b)
	if p.IntN(4) == 0 {
		p.b.WriteString("'use strict';\n")
	}
	p.b.WriteString("if (--budget < 0) return 0;\ncalmAll();\n")
	p.objs = nil
	fmt.Fprintf(&p.b, "%s %s = %s, %s = new %s(%s, 3);\n", p.pick("var", "let"), c, p.expr(2), o, p.pick("Point", "Counter", "Loud"), p.expr(1))
	p.block(3 + p.IntN(4))
	if star != "" {
		fmt.Fprintf(&p.b, "yield %s; %s;\n%s = %s + (yield %s);\nyield %s * 2;\n", a, p.assign(), c, c, p.expr(1), c)
	}
	fmt.Fprintf(&p.b, "note(%s);\nreturn %s;\n}\n", o, p.expr(3))
	p.inFn, p.objs = false, nil
	p.vars = vars
	if star == "" {
		p.funcs = append(p.funcs, name)
	} else {
		fmt.Fprintf(&p.b, "function s%s(a, b) { var s = ''; for (const v of %s(a, b)) s += v + ';'; return s; }\n", name, name)
		p.funcs = append(p.funcs, "s"+name)
	}
}

func (p *programmer) block(n int) {
	defer func(objs []string) { p.objs = objs }(p.objs)
	for range n {
		p.statement()
	}
}

func (p *programmer) assign() string {
	v := p.pick(p.vars...)
	switch p.IntN(10) {
	case 9:
		return p.typed() + "[" + p.pick(p.pick(p.vars...), p.expr(1), "3", "0") + "]" + p.pick(" = ", " = ", " += ", " |= ") + p.expr(2)
	case 0:
		return v + p.pick("++", "--")
	case 1:
		return p.pick("++", "--") + v
	case 2, 3:
		return v + p.pick(" += ", " -= ", " *= ", " /= ", " %= ", " |= ", " &= ", " ^= ", " <<= ", " >>= ", " >>>= ") + p.expr(2)
	case 4:
		return fmt.Sprintf("g2[%s %% 9] = %s", p.pick(p.vars...), p.expr(2))
	case 5:
		return fmt.Sprintf("g3.%s = %s", p.pick("a", "b", "zz", "n"), p.expr(2))
	case 6:
		return fmt.Sprintf("g2[%d]%s", p.IntN(6), p.pick("++", " += 1", " += "+p.expr(1)))
	}
	return v + " = " + p.expr(3)
}

func (p *programmer) statement() {
	if p.depth > 3 {
		p.b.WriteString(p.assign() + ";\n")
		return
	}
	p.depth++
	defer func() { p.depth-- }()
	switch p.IntN(20) {
	case 15, 16:
		o := p.name()
		fmt.Fprintf(&p.b, "let %s = %s;\n", o, p.object(2))
		p.objs = append(p.objs[:len(p.objs):len(p.objs)], o)
	case 17, 18:
		if len(p.objs) == 0 {
			break
		}
		o := p.pick(p.objs...)
		p.b.WriteString(p.pick(o+".a = calm("+p.expr(2)+");\n", o+".b = calm("+p.expr(1)+");\n", o+".c = calm("+p.expr(1)+");\n", o+".b = calm("+o+".b + 1);\n",
			o+" = "+p.object(1)+";\n", "note("+o+");\n", "g3.zz = "+o+".a;\n", "if ("+p.expr(1)+") note("+o+".a);\n"))
	case 12:
		if p.loops > 1 {
			break
		}
		p.loops++
		vars := p.vars
		x, y := p.name(), p.name()
		if p.IntN(2) == 0 {
			fmt.Fprintf(&p.b, "for (%s [%s, %s] of %s) {\n", p.pick("const", "let", "var"), x, y,
				p.pick("map0", "map0", "map0.entries()", "set0.entries()", "pairs", "Object.entries(g3)", "row.entries()", "new Map([["+p.expr(1)+", "+p.expr(1)+"], [3, 4]])"))
			p.vars = append(append([]string(nil), vars...), x, y)
		} else {
			fmt.Fprintf(&p.b, "for (%s %s of %s) {\n", p.pick("const", "let", "var"), x,
				p.pick("set0", "set0", "map0.keys()", "map0.values()", "set0.values()", "g2", "pairs", "map0", "'abc'", "i8", "g2.keys()", "new Set([1, "+p.expr(1)+"])"))
			p.vars = append(append([]string(nil), vars...), x)
		}
		p.b.WriteString("if (--budget < 0) break;\n")
		fmt.Fprintf(&p.b, "%s = calm(%s);\n", p.pick(vars...), p.expr(2))
		p.vars = vars // (x and y may be constants)
		p.block(1 + p.IntN(2))
		if p.IntN(3) == 0 {
			fmt.Fprintf(&p.b, "if (%s) %s;\n", p.expr(2), p.pick("break", "continue"))
		}
		p.b.WriteString("calmAll();\n")
		for _, v := range vars[3:] {
			fmt.Fprintf(&p.b, "%s = calm(%s);\n", v, v)
		}
		p.b.WriteString("}\n")
		p.loops--
	case 13:
		to := func() string {
			return p.pick(p.pick(p.vars...), p.pick(p.vars...), p.pick(p.vars...), "g2["+p.pick("1", "3", p.pick(p.vars...)+" % 9")+"]", "g3.a")
		}
		from := p.pick("["+p.expr(1)+", "+p.expr(1)+"]", "["+p.expr(1)+", "+p.expr(1)+"]", "g2", "pairs["+p.pick("0", "1", "2")+"]", "row", "set0", "'xy'", "["+p.expr(1)+"]", "["+p.expr(1)+", , "+p.expr(0)+"]")
		fmt.Fprintf(&p.b, p.pick("[%s, %s] = %s;\n", "[%s, %s] = %s;\n", "[%s = 5, %s = 'none'] = %s;\n", "[, %s, %s] = %s;\n", "[%s, ...[%s]] = %s;\n"), to(), to(), from)
	case 14:
		k, v := p.expr(1), p.expr(1)
		p.b.WriteString(p.pick("map0.set("+k+", calm("+v+"));\n", "set0.add("+k+");\n", "map0.delete("+k+");\n", "set0.delete("+k+");\n", "if (map0.size > 40) map0.clear();\n", "if (set0.size > 40) set0.clear();\n",
			"note(map0.get("+k+"));\n", "note(map0.has("+k+"));\n"))
	case 0, 1:
		fmt.Fprintf(&p.b, "if (%s) {\n", p.expr(2))
		p.block(1 + p.IntN(2))
		if p.IntN(2) == 0 {
			p.b.WriteString("} else {\n")
			p.block(1)
		}
		p.b.WriteString("}\n")
	case 2, 3:
		if p.loops > 1 {
			break
		}
		p.loops++
		i := p.name()
		switch p.IntN(4) {
		case 0:
			fmt.Fprintf(&p.b, "for (var %s = 0; %s < g2.length && --budget > 0; %s++) {\n", i, i, i)
		case 1:
			fmt.Fprintf(&p.b, "var %s = %d; while (%s-- > 0 && --budget > 0) {\n", i, p.IntN(20), i)
		default:
			fmt.Fprintf(&p.b, "for (%s %s = %d; %s < %d && --budget > 0; %s += %s) {\n", p.pick("let", "var"), i, p.IntN(3), i, 3+p.IntN(12), i, p.pick("1", "2", "0.5"))
		}
		vars := p.vars
		p.vars = append(append([]string(nil), vars...), i)
		p.vars = p.vars[:len(p.vars)-1] // (the counter is only read)
		p.block(1 + p.IntN(3))
		if p.IntN(3) == 0 {
			fmt.Fprintf(&p.b, "if (%s) %s;\n", p.expr(2), p.pick("break", "continue"))
		}
		fmt.Fprintf(&p.b, "%s = %s;\ncalmAll();\n", p.pick(vars...), p.binary(i, p.expr(1)))
		for _, v := range vars[3:] {
			fmt.Fprintf(&p.b, "%s = calm(%s);\n", v, v)
		}
		p.vars = vars
		p.b.WriteString("}\n")
		p.loops--
	case 4:
		p.b.WriteString("try {\n")
		p.block(1 + p.IntN(2))
		if p.IntN(2) == 0 {
			fmt.Fprintf(&p.b, "if (%s) throw %s;\n", p.expr(1), p.expr(1))
		}
		e := p.name()
		fmt.Fprintf(&p.b, "} catch (%s) {\nnote('' + %s);\n", e, e)
		p.block(1)
		if p.IntN(3) == 0 {
			p.b.WriteString("} finally {\n")
			p.block(1)
		}
		p.b.WriteString("}\n")
	case 5:
		v, w := p.name(), p.pick(p.vars...)
		fmt.Fprintf(&p.b, "let %s = %s; g2.forEach(function (x) { %s = %s; %s += 1; });\n", v, p.expr(1), v, p.binary(v, "x"), w)
		p.vars = append(p.vars, v)
		fmt.Fprintf(&p.b, "note(%s);\n", v)
		p.vars = p.vars[:len(p.vars)-1]
	case 6:
		fmt.Fprintf(&p.b, "switch (%s) { case %s: %s; case 1: %s; break; default: %s; }\n", p.expr(1), p.expr(0), p.assign(), p.assign(), p.assign())
	case 7:
		fmt.Fprintf(&p.b, "note(%s);\n", p.expr(3))
	case 8:
		if p.inFn && p.IntN(3) == 0 {
			fmt.Fprintf(&p.b, "if (%s) return %s;\n", p.expr(2), p.expr(2))
		}
	default:
		p.b.WriteString(p.assign() + ";\n")
	}
}

// object is an expression that makes an object, most often.
func (p *programmer) object(n int) string {
	a, b := p.expr(n-1), p.expr(n-1)
	if len(p.objs) > 0 {
		o := p.pick(p.objs...)
		switch p.IntN(6) {
		case 0:
			return "mix(" + o + ", " + p.pick(p.objs...) + ")"
		case 1:
			return "(" + o + ".swap ? " + o + ".swap() : " + o + ")"
		case 2:
			return "wrap(" + o + ").in"
		}
	}
	if p.IntN(3) == 0 {
		return "({ a: " + a + ", b: " + b + " })"
	}
	return p.pick("new Pair(", "new Pair(", "new Hidden(", "new Hidden(", "new Later(", "new Maybe(") + a + ", " + b + ")"
}

// typed is a typed array.
func (p *programmer) typed() string {
	return p.pick("i8", "u8", "c8", "i16", "u16", "i32", "u32", "f32", "f64", "f16", "t8", "gone")
}

// callback is a call of an array function that calls another.
func (p *programmer) callback(n int) string {
	of := p.pick("row", "g2", "row.slice(0, 20)", "[1, 2, 3]", "[1.5, , "+p.expr(0)+"]", "[]", "new Array(5)", "'ab'.split('')")
	vars := p.vars
	x, y := p.name(), p.name()
	p.vars = append(append([]string(nil), vars...), x)
	defer func() { p.vars = vars }()
	budget := "if (--budget < 0) return 1; "
	body := p.expr(n)
	if p.IntN(4) == 0 {
		body = "(" + p.pick("row", "g2") + p.pick(".length = 2", ".length", "[1] = 3") + ", " + body + ")"
	}
	switch p.IntN(7) {
	case 6:
		return "(" + p.pick("map0", "set0", "new Set(row)") + ".forEach((" + x + ", " + y + ") => { " + budget + p.pick(vars...) + " = calm(" + body + "); " + p.pick("", "map0.delete("+y+"); ", "if (set0.size < 40) set0.add("+y+" + 1); ") + "}), " + p.pick(vars...) + ")"
	case 0:
		return of + p.pick(".map", ".filter", ".flatMap") + "((" + x + ", " + y + ") => { " + budget + "return calm(" + body + "); })" + p.pick(".length", "[1]", "[0]")
	case 1:
		return of + p.pick(".some", ".every", ".find", ".findIndex", ".findLast", ".findLastIndex") + "((" + x + ", " + y + ") => { " + budget + "return " + body + "; })"
	case 2:
		return of + p.pick(".reduce", ".reduceRight") + "((" + x + ", " + y + ") => { " + budget + "return calm(" + body + "); }" + p.pick(", 0", ", 's'", ", "+p.pick(vars...), "") + ")"
	case 3:
		return "(" + of + ".forEach(function (" + x + ") { " + budget + p.pick(vars...) + " = calm(" + body + "); }, 1), " + p.pick(vars...) + ")"
	case 4:
		return "[3, 0.5, " + p.expr(0) + ", 7, 1].sort((" + x + ", " + y + ") => { " + budget + "return " + p.pick(x+" - "+y, x+" < "+y+" ? 1 : -1", body) + "; })" + p.pick("[0]", "[4]")
	}
	return p.pick("typeof ", "") + of + ".map(" + p.pick("Number", "String", "who", "loose", "Boolean", "parseInt", "Math.abs") + ")" + p.pick(".length", "[1]", "[0]")
}

func (p *programmer) binary(x, y string) string {
	return "(" + x + " " + p.pick("+", "-", "*", "/", "%", "&", "|", "^", "<<", ">>", ">>>", "<", ">", "<=", ">=", "==", "!=", "===", "!==", "&&", "||", "??", ",", "+", "-", "*", "<", "===") + " " + y + ")"
}

func (p *programmer) call(arg string) string {
	if len(p.funcs) == 0 {
		return arg
	}
	return fmt.Sprintf("calm(%s(%s, %s))", p.pick(p.funcs...), arg, p.expr(1))
}

func (p *programmer) expr(n int) string {
	if n <= 0 || p.IntN(5) == 0 {
		if p.IntN(2) == 0 {
			return p.pick(p.vars...)
		}
		return p.pick("0", "1", "-1", "2", "7", "0.5", "-0", "1e10", "4294967296", "2147483647", "NaN", "Infinity", "'s'", "'10'", "''", "true", "false", "null", "undefined", "l1", "g3", "g2", "10n")
	}
	switch p.IntN(44) {
	case 41, 42:
		re := p.pick("/a/", "/[0-9]+/", "/^(.)(b)?/", "/s|1/g", "/(\\d)\\.?/g", "/x*/", "/./gi")
		return p.pick(re+".test("+p.expr(n-1)+")", re+".exec("+p.expr(n-1)+")?.[0]", "(''+"+p.expr(n-1)+").match("+re+")?.length", "(''+"+p.expr(n-1)+").search("+re+")",
			"(''+"+p.expr(n-1)+").replace("+re+", "+p.pick("'<$&>'", p.expr(0), "(m) => "+re+".test(m) + '!'")+").length", "(''+"+p.expr(n-1)+").split("+re+").length")
	case 43:
		re := p.pick("/a/g", "/[0-9]/g", "/s/", "/./y")
		return "((r, s) => r.test(s) + '' + r.lastIndex + r.test(s)" + p.pick("", " + (g3.zz = 1)", " + r.source", " + (row = [r]).length") + ")(" + re + ", " + p.pick("'a1sa'", p.expr(n-1)) + ")"
	case 37, 38, 39:
		if len(p.objs) == 0 {
			return p.object(n-1) + p.pick(".a", ".b")
		}
		o := p.pick(p.objs...)
		return p.pick(o+".a", o+".b", o+".a", o+".c", "("+o+" === "+p.pick(p.objs...)+")", "mix("+o+", "+p.pick(p.objs...)+").a", "wrap("+o+").in.b", "typeof "+o,
			"("+o+" ? 1 : "+p.expr(0)+")")
	case 40:
		return p.object(n-1) + p.pick(".a", ".b", ".c")
	case 35:
		return p.pick("map0.get(", "map0.has(", "set0.has(") + p.expr(n-1) + ")"
	case 36:
		return p.pick("map0.size", "set0.size", "map0.set("+p.expr(0)+", 1).size", "set0.add("+p.expr(n-1)+").size")
	case 24, 25:
		return p.callback(n - 1)
	case 26:
		return p.pick("row.push(calm("+p.expr(n-1)+"))", "row.pop()", "g2.pop()", "list.pop()", "(row.length < 40 ? row.push("+p.pick(p.vars...)+") : row.length = 1)", "[1, 2].push("+p.expr(n-1)+")")
	case 28:
		return "(row[(" + p.expr(n-1) + ") & " + p.pick("3", "7", "15", "row.length") + "]" + p.pick("", "", " = calm("+p.expr(n-1)+")") + ")"
	case 29:
		return p.pick("(row[row.length] = "+p.pick(p.vars...)+")", "(row.length = 0)", "(row.length & 63)", "(row = new Array(9)).length", "(delete row[3])",
			"(Array.prototype[2] = 'inherited')", "(delete Array.prototype[2])", "Object.freeze(row).length", "(row = []).length", "(row = Object.preventExtensions([1, , 3])).length")
	case 30:
		return "typeof named(things[(" + p.expr(n-1) + ") & 7], names[(" + p.expr(n-1) + ") & 15])"
	case 31:
		return p.pick("rename", "change") + "(things[(" + p.expr(n-1) + ") & 7], names[(" + p.expr(n-1) + ") & 15], " + p.pick("1", "'s'", "0.5") + ")"
	case 32:
		return "same(" + p.pick("names[("+p.expr(n-1)+") & 15]", "typeof "+p.pick(p.vars...), "'' + g1") + ", " + p.pick("names[("+p.expr(n-1)+") & 15]", "typeof "+p.expr(n-1), "'s'") + ")"
	case 33:
		return p.pick("mood(moody)", "moody.self", "(moody = new Moody("+p.expr(n-1)+")).half", "moody?.half", "("+p.pick(p.vars...)+")?.loosely", "g3.loosely", "new Counter(1).loosely")
	case 0:
		return p.pick("-", "+", "~", "!", "!!", "typeof ", "void ") + p.expr(n-1)
	case 1:
		return "(" + p.expr(n-1) + " ? " + p.expr(n-1) + " : " + p.expr(n-1) + ")"
	case 2:
		return "g2[" + p.expr(n-1) + "]"
	case 3:
		return p.pick("g3.a", "g3.b.c", "g3.length", "g2.length", "g3.zz", "'abc'.length", "g1.length", "(g3.b && g3.b.c)", "g3?.b?.c")
	case 4:
		return p.call(p.expr(n - 1))
	case 5:
		return "new Point(" + p.expr(n-1) + ", " + p.expr(n-1) + ")." + p.pick("x", "y", "sum()", "kind")
	case 6:
		return "new " + p.pick("Counter", "Loud") + "(" + p.expr(n-1) + ")." + p.pick("next(1)", "twice", "n")
	case 7:
		return "(typeof " + p.expr(n-1) + p.pick(" === ", " !== ", " == ") + p.pick("'number'", "'string'", "'object'", "'function'", "'undefined'", "'boolean'", "'bigint'") + ")"
	case 8:
		return "(" + p.assign() + ")"
	case 9:
		return p.pick("Math.floor", "Math.abs", "Math.max", "String", "Number", "Math.round", "Math.sqrt", "Math.trunc", "Math.ceil", "Math.sin", "Math.cos", "isNaN", "Number.isFinite", "Number.isNaN") + "(" + p.expr(n-1) + ")"
	case 14:
		return p.pick("Math.max", "Math.min", "Math.pow", "Math.atan2") + "(" + p.expr(n-1) + ", " + p.expr(n-1) + ")"
	case 15:
		return p.pick("'abcdefghi'", "'\\u20acuro\\ud83d'", "String(g1)", "(g0 + 'xyz')") + ".charCodeAt(" + p.expr(n-1) + ")"
	case 16:
		return "list.push(calm(" + p.expr(n-1) + "))"
	case 17:
		return p.pick("who.call(", "loose.call(") + p.expr(n-1) + ", " + p.expr(n-1) + ")"
	case 18:
		return p.pick("who", "loose", "Math.max", "''.concat") + ".apply(" + p.expr(n-1) + ", [" + p.expr(n-1) + ", " + p.expr(n-1) + "])"
	case 19:
		return p.pick("dict.k7", "dict.k40", "dict.none", "dict.toString", "(delete dict.k7)", "(dict.k7 = 1)", "(dict.none = 2)", "(delete dict.none)", "(dict.k40 = "+p.pick(p.vars...)+")")
	case 20, 21:
		return p.typed() + "[" + p.pick(p.pick(p.vars...), p.expr(1), "1", "2") + p.pick("", "", " & 3", " | 0") + "]"
	case 22:
		if p.IntN(3) == 0 {
			return "put(all[(" + p.expr(1) + ") & 15] || u8, " + p.pick("3", p.expr(1)) + ", calm(" + p.expr(1) + "))"
		}
		return "get(all[(" + p.expr(1) + ") & 15] || u8, " + p.pick("0", "1", p.expr(1)) + ")"
	case 23:
		if p.IntN(9) == 0 {
			return p.pick("detach()", "rab.resize(12)", "rab.resize(3)")
		}
		return p.pick(p.typed(), "all[l0 & 15]?") + ".length"
	case 10:
		if p.IntN(4) == 0 { // (no values in it that are arrays: they would double)
			return "[typeof " + p.expr(n-1) + ", +(" + p.expr(n-1) + " < 1)]"
		}
		return "[" + p.expr(n-1) + ", " + p.expr(n-1) + "]" + p.pick(".length", "[0]", "[1]")
	case 11:
		return "({ a: " + p.expr(n-1) + ", b: 2 })" + p.pick(".a", ".b")
	case 12:
		return "(function () { return " + p.expr(n-1) + "; })()"
	case 13:
		return "(" + p.expr(n-1) + p.pick(" == null", " === null", " != undefined", " === undefined", " === 's'", " === true", " == 0", " === 1") + ")"
	}
	return p.binary(p.expr(n-1), p.expr(n-1))
}

// Loops end when they are interrupted, whatever they do.
func TestInterruptCompiled(t *testing.T) {
	compileAtOnce(t)
	jitCalls, jitLoops = 1, 0
	for _, body := range []string{
		"", "Date.now()", "Math.sin(1)", "Math.floor(1.5)", "f(1)", "f.call(null, 1)", "f.apply(null, [1])", "new F()", "new Date(0)",
		"o.x = o.x + 1", "o.g", "o['x' + 1]", "'abc'.charCodeAt(1)", "a.push(1); a.length = 0", "[1, 2].map(f)", "f(...a)", "String(1)",
		"try { throw 1 } catch (e) {}", "for (const k of a) f(k)", "(() => { while (true) Date.now() })()", "[0].map(() => { for (;;) f(1) })",
	} {
		r := New()
		time.AfterFunc(20*time.Millisecond, func() { r.Interrupt("stop") })
		done := make(chan error, 1)
		go func() {
			_, err := r.RunScript("loop.js", `const a = [], o = { x: 1, get g() { return 1 } }; function f(x) { return x } function F() {} while (true) { `+body+` }`)
			done <- err
		}()
		select {
		case err := <-done:
			if _, ok := errors.AsType[*InterruptedError](err); !ok {
				t.Errorf("%q: %v", body, err)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("a loop of %q was not interrupted", body)
		}
	}
}

// TestStaysCompiled runs functions and checks that they were compiled, and
// that compiled code goes on after each instruction that Go performed.
func TestStaysCompiled(t *testing.T) {
	if !initJITStubs() {
		t.Skip("nothing is compiled here")
	}
	for _, src := range []string{
		`function f(i) { const a = 'x' + i % 2; if (a === 'x1') return 1; if (a !== 'x0') return 2; return a == 'x0' || a < 'x' ? 3 : 4 }`,
		`function f(i) { let n = 0; for (const s of ['ab', 'b' + i, 'c']) { while (!(s === 'b' + i) && n < 2) n++; n += s === 'c' && 1 } return n }`,
		`function f(i) { try { if (i % 2) throw i; return 1 } catch (e) { return e } finally { i++ } }`,
		`function f(i) { try { try { throw i } catch { i += 2 } finally { i++ } } finally { i++ } return i }`,
		`function f(i) { for (const x of [1, 2]) try { if (x & 1) continue; i += x } catch (e) { i = e } finally { if (i > 1e6) break } return i }`,
		`function f(i) { let [a, , b = 'z', ...c] = 'x' + i; switch (a + b) { case 'x1': return 1; case 'x2': return c.length } return typeof b === 'string' ? i : b }`,
	} {
		compileAtOnce(t)
		r := New()
		r.SetInterpret(false)
		v, err := r.RunScript("f.js", src+"; let was = 0; for (let i = 0; i < 100; i++) was += f(i); f")
		if err != nil {
			t.Fatalf("%s: %v", src, err)
		}
		fc := v.obj().closure().code
		jc := fc.jit.Load()
		if jc == nil {
			t.Errorf("not compiled: %s", src)
			continue
		}
		for pc := 1; pc < len(fc.code); pc++ {
			// what follows an instruction that has strings here
			switch op := fc.code[pc-1].op; op {
			case OpStrictEq, OpStrictNe, OpEq, OpLt, OpAdd:
				// (these are never left: x === undefined, typeof x === 'string')
				if by := fc.code[pc-2].op; by == OpUndef || by == OpConst && fc.code[pc-3].op == OpTypeof {
					continue
				}
				if jc.entry[pc] < 0 {
					t.Errorf("no way back to %v at %d after %v: %s", fc.code[pc].op, pc, op, src)
				}
			}
		}
	}
}

// TestSharedSlots changes the properties that functions made of the same
// code begin with, which must not show on the others.
func TestSharedSlots(t *testing.T) {
	compileAtOnce(t)
	jitCalls, jitLoops = 3, 3
	changes := []string{
		"f.prototype = 7", "f.prototype.x = 7", "f.extra = 7", "f.length = 7", "f.name = 'n'",
		"Object.defineProperty(f, 'name', { value: 'n' })", "Object.defineProperty(f, 'name', { value: 'n', writable: true }); f.name = 'm'",
		"Object.defineProperty(f, 'length', { get() { return 7 } })", "Object.defineProperty(f, 'prototype', { writable: false })",
		"delete f.name", "delete f.length; f.length = 8", "Object.freeze(f)", "Object.freeze(f); f.prototype", "Object.assign(f, { a: 1, b: 2, c: 3 })",
		"Object.setPrototypeOf(f, null)", "f[0] = 1", "f.prototype; f.prototype = 8", "new f", "f.extra = 7; f.prototype = 9", "Reflect.set(f, 'prototype', 3)",
	}
	for _, kind := range []string{"function (a, b) { return a }", "(a, b) => a", "({ m(a, b) { return a } }).m", "function* (a, b) { yield a }", "class { constructor(a, b) {} }", "class { static name = 'own'; constructor(a, b) {} }"} {
		for _, change := range changes {
			src := fmt.Sprintf(`
				function make() { return %s }
				function change(f) { try { %s } catch (e) { return e.name } }
				function show(f) {
					var p = f.prototype;
					return Reflect.ownKeys(f).map(k => { var d = Object.getOwnPropertyDescriptor(f, k);
						return String(k) + (typeof d.value == 'object' ? '{' + Reflect.ownKeys(d.value).map(String) + '}' : d.value) + d.writable + d.enumerable + d.configurable }) +
						'/' + (p && p.constructor === f) + Object.isFrozen(f) + (Object.getPrototypeOf(f) == null) + f.length + f.name + typeof f.prototype + f.extra
				}
				var before = show(make()), all = [], log = [];
				for (var i = 0; i < 12; i++) { all.push(make()); all.push(make()); change(all[2 * i]); change(all[2 * i]) }
				for (var i = 0; i < 12; i++) {
					if (show(all[2 * i + 1]) != before) log.push('other ' + i + ': ' + show(all[2 * i + 1]) + ' not ' + before);
					if (show(all[2 * i]) != show(all[0])) log.push('changed ' + i + ': ' + show(all[2 * i]) + ' not ' + show(all[0]));
				}
				if (show(make()) != before) log.push('new: ' + show(make()) + ' not ' + before);
				log.concat(show(all[0])).join('\n')`, kind, change)
			var got [2]string
			for i, interpret := range []bool{true, false} {
				r := New()
				r.SetInterpret(interpret)
				noCaches = interpret
				v, err := r.RunScript("a.js", src)
				noCaches = false
				if err != nil {
					t.Fatal(err)
				}
				got[i] = v.String()
			}
			if got[0] != got[1] || strings.Contains(got[1], "\n") {
				t.Errorf("%s, %s:\n%s\nand without caches\n%s", kind, change, got[1], got[0])
			}
		}
	}
}

// TestClassIsNotCalled calls classes that have made an object just before.
func TestClassIsNotCalled(t *testing.T) {
	likeInterpreted(t, "calls of classes", `
class P { constructor() { this.a = 1; } } class Q { constructor() {} } class D extends P {}
function make(C) { return new C(1); } function call(C) { return C(1); }
const lines = [];
for (const C of [P, Q, D]) {
	const seen = {};
	for (let i = 0; i < 500; i++) { make(C); let s; try { s = 'returned ' + call(C); } catch (e) { s = e.message; } seen[s] = (seen[s] || 0) + 1; }
	lines.push(JSON.stringify(seen));
}
lines.join('\n');`)
}

func TestBackgroundCompilerFailure(t *testing.T) {
	fc := new(funcCode)
	fail := func(j *optJob) {
		defer recoverCompilation(fc, j)
		panic("compiler panic")
	}
	j := &optJob{fc: fc, code: new(optCode)}
	fail(j)
	if j.code != nil || j.why == "" || fc.jitTries.Load() != 0 {
		t.Fatal("failed optimization should discard only the new optimized code")
	}
	fail(nil)
	if fc.jitTries.Load() != -1 {
		t.Fatal("failed compilation should stop retries")
	}
}

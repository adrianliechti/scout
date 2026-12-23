// Builtin functions that compiled code does itself, given all kinds of
// values and replaced by others, and inline caches of objects in dictionary
// mode, next to what V8 says.
const out = [];
const show = (v) => Object.is(v, -0) ? '-0' : typeof v === 'string' ? JSON.stringify(v) : String(v);
const nums = [0, -0, 0.2, -0.2, 0.5, -0.5, 0.49999999999999994, 1, -1, 1.5, -1.5, 2.5, 3, 7.9, -7.9, 2 ** 31, -(2 ** 31) - 0.5, 2 ** 52 + 0.5, 2 ** 53, 1e300, NaN, Infinity, -Infinity];
const odd = [undefined, null, true, '3.5', 'x', '', { valueOf() { return -2.5; } }, [4]];
const calls = {
  floor: (x) => Math.floor(x), ceil: (x) => Math.ceil(x), round: (x) => Math.round(x), trunc: (x) => Math.trunc(x),
  abs: (x) => Math.abs(x), sqrt: (x) => Math.sqrt(x), sign: (x) => Math.sign(x), fround: (x) => Math.fround(x), clz32: (x) => Math.clz32(x),
  isNaN: (x) => isNaN(x), isFinite: (x) => isFinite(x), numIsNaN: (x) => Number.isNaN(x), numIsFinite: (x) => Number.isFinite(x),
  ifFinite: (x) => { if (Number.isFinite(x)) return 'yes'; return 'no'; },
};
const calls2 = {
  max: (x, y) => Math.max(x, y), min: (x, y) => Math.min(x, y), max3: (x, y) => Math.max(x, 1, y), min4: (x, y) => Math.min(3, x, y, -0),
  pow: (x, y) => Math.pow(x, y) === Math.pow(x, y) ? 1 : 0, sum: (x, y) => Math.floor(x) + Math.max(y, Math.abs(x)) * 2,
};
const twice = (f) => { for (let i = 0; i < 300; i++) f(i % 7); }; // (then it is compiled)
for (const [name, f] of Object.entries(calls)) {
  twice(f);
  out.push(name + ' ' + nums.map((x) => show(f(x))).join(' '), name + ' ' + odd.map((x) => show(f(x))).join(' '), name + ' ' + nums.map((x) => show(f(x))).join(' '));
}
for (const [name, f] of Object.entries(calls2)) {
  twice((i) => f(i, 3 - i));
  for (const x of nums) out.push(name + ' ' + show(x) + ': ' + nums.map((y) => show(f(x, y))).join(' '));
  out.push(name + ' ' + odd.map((x) => show(f(x, 1)) + show(f(1, x))).join(' '), show(f(2, 3)));
}

const at = (s, i) => s.charCodeAt(i);
twice((i) => at('abcdefgh', i));
for (const s of ['abc', 'aé', '€uro\ud83d\ude00', '', 'x'.repeat(200) + 'y'.repeat(200) + 'ü', new String('obj')]) out.push([-1, 0, 1, 2, 6, 400, 1.5, '1', NaN, undefined].map((i) => at(s, i)).join(' '));
try { at(null, 0); } catch (e) { out.push(e.constructor.name); }
const sum = (s) => { let h = 0; for (let i = 0; i < s.length; i++) h = (h * 31 + s.charCodeAt(i)) | 0; return h; };
let long = ''; for (let i = 0; i < 500; i++) long += String.fromCharCode(97 + i % 26);
out.push(sum(long), sum(long + '€'));

const push = (a, v) => a.push(v);
const arr = []; twice((i) => push(arr, i)); out.push(arr.length, arr.join('').slice(0, 20));
const frozen = Object.freeze([1]), readonly = Object.defineProperty([1, 2], 'length', { writable: false }), sealed = Object.preventExtensions([1]);
for (const a of [frozen, readonly, sealed]) { try { push(a, 1); out.push('?'); } catch (e) { out.push(e.constructor.name + ' ' + a.length); } }
const like = { length: 2, push: Array.prototype.push }; push(like, 'z'); out.push(JSON.stringify(like));
class List extends Array { push(v) { return super.push(v, v); } } const list = new List(); push(list, 1); out.push(list.length);
const holes = [, 1]; holes.length = 5; push(holes, 9); out.push(JSON.stringify(holes));
const kept = []; twice((i) => { push(kept, { i }); push(kept, 's' + i); }); out.push(kept[598].i, kept[599], kept.length);

const viaCall = (f, ...a) => f.call(...a), direct = (f, t, x, y) => f.call(t, x, y), apply = (f, t, a) => f.apply(t, a);
function who(a, b) { return [this === undefined ? 'undefined' : typeof this, a, b, arguments.length].join(); }
function strict(a, b) { 'use strict'; return [typeof this, a, b, arguments.length].join(); }
twice(() => { direct(who, 1, 2, 3); apply(strict, 1, [2, 3]); viaCall(who, 1); });
for (const f of [who, strict, String.prototype.concat, who.bind({}, 9), (a, b) => a + '/' + b]) out.push(direct(f, 's', 1, 2), apply(f, 's', [1, , 3]), apply(f, 's', null), apply(f, 's', { length: 1, 0: 'like' }), viaCall(f, 's'));
for (const f of [class {}, {}, 1, undefined]) { try { apply(f, 1, []); out.push('?'); } catch (e) { out.push(e.constructor.name); } }
try { apply(who, 1, 5); } catch (e) { out.push(e.constructor.name); }
const back = [1, 2, 3]; function drop(a = (back.length = 0), ...rest) { return a + ':' + rest.join(); } out.push(apply(drop, null, [undefined, 5, 6]), apply(drop, null, back.concat(back)));
function boom(n) { if (n === 0) throw new Error('boom'); return boom.call(null, n - 1); } try { boom(50); } catch (e) { out.push(e.message); }
const depth = (n) => n === 0 ? 0 : 1 + depth.apply(null, [n - 1]); out.push(depth(200));

// replaced
const floor = (x) => Math.floor(x), size = (s) => s.charCodeAt(0); twice(floor); twice(() => size('a'));
const real = Math.floor; Math.floor = (x) => 'mine ' + x; out.push(floor(1.5)); Math.floor = real; out.push(floor(1.5));
String.prototype.charCodeAt = function () { return 'code of ' + this; }; out.push(size('a')); delete String.prototype.charCodeAt; try { size('a'); } catch (e) { out.push(e.constructor.name); }

// dictionaries
const big = (n) => { const o = {}; for (let i = 0; i < n; i++) o['p' + i] = i; return o; };
for (const n of [20, 40, 200]) {
  const o = big(n), get = (o) => o.p7, get2 = (o) => o.extra, set = (o, v) => { o.p7 = v; }, has = (o) => o.toString !== undefined, up = (o) => o.inherited;
  const r = [], all = () => { let s = ''; for (let i = 0; i < 40; i++) s = [get(o), get2(o), up(o), has(o)].join(); r.push(s); };
  all(); set(o, 'a'); all(); for (let i = 0; i < 100; i++) set(o, i); all();
  delete o.p3; all(); o.extra = 'e'; all(); delete o.p7; all(); o.p7 = 'again'; all();
  Object.defineProperty(o, 'p7', { get() { return 'getter'; }, set(v) { this.extra = v; }, configurable: true }); all(); set(o, 'by setter'); all();
  Object.defineProperty(o, 'p7', { value: 'fixed', writable: false }); all(); set(o, 1); all();
  try { (function () { 'use strict'; o.p7 = 2; })(); } catch (e) { r.push(e.constructor.name); }
  Object.setPrototypeOf(o, { inherited: 1, extra: 'not this' }); all(); o.inherited = 2; all(); delete o.inherited; all(); delete o.extra; all();
  Object.setPrototypeOf(o, null); all(); Object.freeze(o); all();
  const p = big(n), q = Object.create(p), viaProto = () => q.p7; for (let i = 0; i < 40; i++) viaProto(); r.push(viaProto()); p.p7 = 'changed'; r.push(viaProto()); delete p.p7; r.push(viaProto()); q.p7 = 'own'; r.push(viaProto());
  out.push(r.join(' | '));
}
const map = big(50), seen = []; for (let i = 0; i < 3000; i++) { const k = 'p' + i % 60; if (map.hasOwnProperty(k)) delete map[k]; else map[k] = i; if (i % 300 === 0) seen.push(map.p1, map.p2, map.p59); }
out.push(seen.join());
out.join('\n');

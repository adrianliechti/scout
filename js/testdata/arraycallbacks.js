const out = []; const log = (...a) => { let s = ''; for (const x of a) { try { s += typeof x === 'object' && x ? JSON.stringify(x) : String(x); } catch (e) { s += '?'; } s += ' '; } out.push(s); };
const attempt = f => { try { return f(); } catch (e) { return e.name + ': ' + e.message; } };
const names = ['every', 'some', 'forEach', 'map', 'filter', 'find', 'findIndex', 'findLast', 'findLastIndex', 'flatMap', 'reduce', 'reduceRight', 'sort'];
for (const n of names) {
	const f = Array.prototype[n], d = Object.getOwnPropertyDescriptor(Array.prototype, n);
	log(n, f.name, f.length, d.writable, d.enumerable, d.configurable, Object.getOwnPropertyNames(f).join(), 'prototype' in f, Function.prototype.toString.call(f), attempt(() => new f(x => x)), attempt(() => Reflect.construct(Object, [], f)).slice(0, 9));
	log(attempt(() => f.call(null, x => x)), attempt(() => f.call(undefined, x => x)), attempt(() => [1, 2][n]({})), attempt(() => [1, 2][n](5)), attempt(() => [1, 2][n]('s')), attempt(() => [1, 2][n](Symbol('q'))));
	log(attempt(() => f.call('abc', (a, b, c) => typeof c === 'object' ? c.length : a < b ? -1 : 1)), attempt(() => f.call(7, x => x)), attempt(() => f.call({ length: 3, 0: 'x', 2: 'z' }, (a, b) => a + b)));
	log(attempt(() => [1, 2, 3][n](() => { throw new RangeError('mine'); })));
}
// holes, elements of the prototype
const seen = f => { const s = []; const r = f((...a) => { s.push(a.slice(0, a.length - 1).join('/')); return a[0]; }); return s.join(' ') + ' = ' + JSON.stringify(r); };
function holes(title) { const a = [1, , 3, , 5]; for (const n of names.slice(0, 12)) log(title, n, seen(g => a[n](g))); log(title, 'initial', seen(g => a.reduce(g, 9)), seen(g => a.reduceRight(g, 9)), seen(g => a.reduce(g, undefined))); log(a.map(x => x * 2).hasOwnProperty(1), 3 in a.filter(() => true)); }
holes('plain'); Array.prototype[1] = 'up'; holes('inherited'); delete Array.prototype[1];
log(attempt(() => [].reduce((a, b) => a)), attempt(() => [, ,].reduce((a, b) => a)), attempt(() => [].reduceRight((a, b) => a)), attempt(() => [, 4].reduce(() => 0)), attempt(() => [].reduce(() => 0, undefined)));
// this
log([1].map(function () { return typeof this; }, 5), [1].map(function () { 'use strict'; return typeof this; }, 5), [1].map(function () { return this === globalThis; }), [1].map(function () { 'use strict'; return this; }), [3].map(function (x) { return this.k + x; }, { k: 4 }));
// the array changes meanwhile
const change = (n, a, f) => { const s = []; const r = a[n]((x, i, o) => { s.push(x); f(x, o); return n === 'find' || n === 'findLast' ? false : x; }); log(n, s, r, a); };
for (const n of ['forEach', 'map', 'filter', 'find', 'findLast', 'flatMap']) {
	change(n, [1, 2, 3, 4], (x, o) => { o.push(x + 10); }); change(n, [1, 2, 3, 4], (x, o) => { o.length = 2; }); change(n, [1, 2, 3, 4], (x, o) => { o[3] = 's' + x; }); change(n, [1, 2, 3, 4], (x, o) => { delete o[2]; }); change(n, [1, 2, 3, 4], (x, o) => { o.pop(); });
}
// species
class L extends Array { constructor(...a) { super(...a); log('made', ...a); } }
const l = L.of(1, 2, 3); log(l.map(x => x + 1) instanceof L, l.filter(x => x > 1) instanceof L, l.flatMap(x => [x, [x]]).constructor.name, l.sort((a, b) => b - a) === l);
{ const a = [1, 2, 3]; a.constructor = { [Symbol.species]: function (n) { log('species', n); this.n = n; } }; log(a.map(x => x * 2), a.filter(x => x > 1)); a.constructor = undefined; log(a.map(x => x)); a.constructor = 5; log(attempt(() => a.map(x => x))); a.constructor = { [Symbol.species]: null }; log(a.map(x => x)); a.constructor = { [Symbol.species]: 1 }; log(attempt(() => a.map(x => x))); }
{ const a = [1, 2]; a.constructor = { [Symbol.species]: function () { return Object.freeze([]); } }; log(attempt(() => a.map(x => x))); a.constructor = { [Symbol.species]: function () { return Object.defineProperty([], 'length', { writable: false }); } }; log(attempt(() => a.filter(x => x)).slice(0, 9)); a.constructor = { [Symbol.species]: function () { return Object.defineProperty({}, 0, { set() { log('set'); }, configurable: true }); } }; log(a.map(x => x)); }
{ const d = Object.getOwnPropertyDescriptor(Array, Symbol.species); Object.defineProperty(Array, Symbol.species, { get() { return class extends Array {}; }, configurable: true }); { const m = [1, 2].map(x => x); log(m.constructor === Array, m); } Object.defineProperty(Array, Symbol.species, d); log([1, 2].map(x => x).constructor === Array); }
// proxies
{ const p = new Proxy([3, 1, 2], { get(t, k, r) { log('get', k); return Reflect.get(t, k, r); }, has(t, k) { log('has', k); return Reflect.has(t, k); }, set(t, k, v) { log('set', k, v); return Reflect.set(t, k, v); }, defineProperty(t, k, d) { log('define', k, d); return Reflect.defineProperty(t, k, d); } });
	log(p.map(x => x + 1)); log(p.filter(x => x > 1)); log(p.reduce((a, b) => a + b)); log(p.some(x => x === 1)); log(p.findLast(x => x > 5)); p.sort((a, b) => a - b); log(p.flatMap(x => p)); }
// large lengths, and those that are no numbers
log(attempt(() => Array.prototype.map.call({ length: 2 ** 32 }, x => x)), Array.prototype.forEach.call({ length: -5, 0: 1 }, () => log('never')), Array.prototype.map.call({ length: '2', 0: 1, 1: 2 }, x => x), Array.prototype.some.call({ length: Infinity, 0: 1 }, x => x === 1), Array.prototype.filter.call({ length: 1.9, 0: 1, 1: 2 }, () => 1), Array.prototype.findLastIndex.call({ length: 2 ** 53 + 10, 9007199254740990: 1 }, x => x === 1));
log(attempt(() => Array.prototype.forEach.call({ get length() { throw new Error('length'); } }, 5)), attempt(() => Array.prototype.forEach.call({ length: { valueOf() { log('valueOf'); return 1; } }, get 0() { log('get 0'); return 7; } }, x => log(x))));
// flatMap
log([1, 2].flatMap(x => [[x], [[x]]]), [1, 2].flatMap(x => x), [1].flatMap(() => [1, , 3]), [1, 2].flatMap(() => []), [1].flatMap(() => new Proxy([1, 2], {})), [1].flatMap(() => 'ab'));
// stacks, and calls of calls
const stack = f => { try { f(); } catch (e) { return e.stack.split('\n').map(l => l.trim().replace(/\(?[^ (]*:(\d+):(\d+)\)?/, '@')).slice(0, 4).join(' | '); } };
log(stack(() => [1].forEach(function inner() { throw new Error('a'); }))); log(stack(() => [1].map(x => x.y.z))); log(stack(() => [[1]].map(a => a.filter(() => { throw new Error('b'); })))); log(stack(() => [2, 1].sort(function cmp() { throw new Error('c'); }))); log(stack(() => [1].forEach(4)));
log([[1, 2], [3]].map(a => a.map(x => [x].map(y => y * 2))), [1, 2, 3].map([].concat, [0]).length, ['1', '2', '3'].map(parseInt), ['a', 'b'].map(String.prototype.toUpperCase.call, String.prototype.toUpperCase), [1, 2].map(Object).length, [3, 4].map(function () { return arguments.length; }), [1, 0, 2].filter(Boolean), [1, 2].forEach(x => x));
// sorting
const rnd = (n, m) => { let s = 42; return Array.from({ length: n }, () => (s = (s * 1103515245 + 12345) & 0x7fffffff) % m); };
for (const n of [0, 1, 2, 3, 7, 8, 9, 15, 16, 17, 31, 33, 100, 1000]) for (const m of [3, 100000]) {
	const a = rnd(n, m).map((v, i) => ({ v, i })), b = a.slice().sort((x, y) => x.v - y.v), c = a.toSorted((x, y) => y.v - x.v), ok = (l, s) => l.every((x, i) => i === 0 || s * (x.v - l[i - 1].v) > 0 || x.v === l[i - 1].v && x.i > l[i - 1].i);
	if (!ok(b, 1) || !ok(c, -1) || new Set(b).size !== n || new Set(c).size !== n) log('sorted wrongly', n, m);
	const t = new Float64Array(rnd(n, m)); const u = Array.from(t).sort((x, y) => x - y); if (Array.from(t.toSorted((x, y) => x - y)).join() !== u.join() || Array.from(t.sort((x, y) => x - y)).join() !== u.join() || u.join() !== Array.from(t.sort()).join()) log('typed wrongly', n);
}
log([3, , 1, undefined, 2].sort((a, b) => a - b), [3, 1, 2].sort(() => 0), [3, 1, 2].sort(() => undefined), [3, 1, 2].sort(() => NaN), [3, 1, 2].sort((a, b) => ({ valueOf: () => a - b })), [3, 1, 2].sort((a, b) => String(a - b)), [3, 1, 2].sort((a, b) => a > b), attempt(() => [3, 1, 2].sort(() => 1n)), attempt(() => [3, 1, 2].sort(() => Symbol())), [3, 1, 2].sort(undefined), attempt(() => [1].sort(null)), attempt(() => [1].toSorted({})), attempt(() => new Int8Array(2).sort(null)));
{ const a = [5, 4, 3, 2, 1]; a.sort((x, y) => { a.length = 0; return x - y; }); log(a); const b = [5, 4, 3]; log(attempt(() => b.sort((x, y) => { if (x === 3) throw new Error('stop'); return x - y; })), b); }
{ let n = 0; const big = rnd(5000, 1e6); big.sort((a, b) => (n++, a - b)); log(n < 60000, big.every((x, i) => i === 0 || big[i - 1] <= x)); }
// one builtin that is used for different things
const nums = rnd(300, 50), strs = nums.map(x => 's' + x), objs = nums.map(x => ({ x })), dbl = nums.map(x => x / 4), holey = nums.slice(); delete holey[17];
let sum = 0; for (let k = 0; k < 60; k++) { nums.forEach(x => { sum += x; }); strs.forEach(x => { sum += x.length; }); objs.forEach(o => { sum += o.x; }); dbl.forEach((x, i, a) => { sum += x + a[i]; }); holey.forEach(x => { sum += x; }); sum += nums.reduce((a, b) => a + b) + strs.reduce((a, b) => a + b.length, 0) + objs.filter(o => o.x > 9).length + dbl.map(x => x * 2).length + nums.map(x => x + '').join('').length + holey.map(x => x).length + (k === 57 ? nums.map((x, i, a) => { if (i === 30) a.length = 40; return x; }).filter(() => true).length : 0) + (nums.some(x => x > 1e9) ? 1 : 0) + (nums.every(x => x < 1e9) ? 1 : 0) + nums.findIndex(x => x < 0) + new Float32Array(nums).length; }
log(sum);
out.join('\n');

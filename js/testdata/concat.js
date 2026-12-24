const out = [], print = (...a) => { out.push(a.map(String).join(" ")); };
const show = v => Array.isArray(v) ? "[" + Array.from({ length: v.length }, (_, i) => i in v ? show(v[i]) : "hole").join() + "]" + (v.constructor === Array ? "" : v.constructor?.name) + (Object.keys(v).length) : String(v);
const tell = f => { try { return show(f()); } catch (e) { return e instanceof Error ? e.name + ": " + e.message : "thrown " + String(e); } };
class Sub extends Array {} const spread = Symbol.isConcatSpreadable;
const named = [1, 2]; named.name = 1; const no = [1, 2]; no[spread] = false; const yes = { length: 2, 0: "a", [spread]: true }; const long = []; long.length = 5; const frozen = Object.freeze([7, 8]);
const things = [[1, 2], [], [1, , 3], [, ], Sub.from([4, 5]), named, no, yes, long, frozen, new Proxy([1, 2], {}), "ab", 5, null, undefined, new Uint8Array(2), { length: 2 }, [[1], [2]], Array(12).fill(0), Object.setPrototypeOf([1], null), Object.setPrototypeOf([1, 2], { __proto__: Array.prototype, constructor: Sub })];
const all = () => { for (const a of things) { print(tell(() => [].concat(a)), tell(() => [9].concat(a, a)), tell(() => Array.prototype.concat.call(a)), tell(() => Array.prototype.concat.call(a, [1], 2, things[2]))); } };
all(); { const a = [1], b = a.concat(); b.push(2); print(a, b, a.concat([2, 3]).push(1), a.concat(a, a), b.concat([[b]])[2][0] === b); const c = [].concat(); c.push(1); c.push(2); print(c, [].concat([]).length); }
{ const r = []; for (let i = 0; i < 300; i++) { const x = [i].concat([i + 1, i + 2], i + 3); x.push(1); x[0]++; r.push(x.length + x[3]); } print(r.reduce((a, b) => a + b)); }
Array.prototype[1] = "proto"; print(tell(() => [1, , 3].concat([4, , 5])), [1, , 3].concat([4, , 5])[1]); delete Array.prototype[1];
Object.defineProperty(Object.prototype, spread, { configurable: true, get() { return this.length === 1 ? false : undefined; } }); all(); delete Object.prototype[spread];
Object.defineProperty(Array.prototype, spread, { configurable: true, value: false }); all(); delete Array.prototype[spread];
const of = Array.prototype.constructor; Array.prototype.constructor = Sub; all(); Array.prototype.constructor = of;
const proto = Object.getPrototypeOf(Array.prototype); Object.setPrototypeOf(Array.prototype, { __proto__: proto, [spread]: false }); print(tell(() => [1].concat([2]))); Object.setPrototypeOf(Array.prototype, proto); print(tell(() => [1].concat([2])));
for (const x of ["0", "7", "0012", "999999999999999", "9999999999999999", "123456789012345678901", "1_0", " 1", "1 ", "+1", "-0", "0x", "0x1", "08", "1n", "٣"]) print(JSON.stringify(x), Object.is(parseInt(x), -0) ? "-0" : parseInt(x), parseInt(x, 10), parseInt(x, 0), parseInt(x, 8), parseInt(x, "10"));
for (const x of [0.5, -0.5, 1e-5, 1e-6, 1e-7, 1.5e-7, -1e-7, .99999, -.99999, 2147483647.5, 2147483648, -2147483648.5, -2147483649, 4294967296.5, 1e20, 1e21, 1.5e300]) { const f = x => parseInt(x); let r; for (let i = 0; i < 400; i++) r = f(x); print(x, Object.is(r, -0) ? "-0" : r, parseInt(x, 10), parseInt(x, 16)); }
out.join("\n");

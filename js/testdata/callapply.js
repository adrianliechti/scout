const out = [], print = (...a) => { out.push(a.map(String).join(" ")); };
const tell = f => { try { return String(f()); } catch (e) { return e instanceof Error ? e.name + ": " + e.message : "thrown " + String(e); } };
function hot(name, use, args, change) {
  const r = []; for (let i = 0; i < 400; i++) r.push(tell(() => use(...args)));
  const was = new Set(r).size; if (change) change(args); const now = []; for (let i = 0; i < 100; i++) now.push(tell(() => use(...args)));
  print(name, r[0], r[399], was, "|", now[0], now[99], new Set(now).size);
}
const o1 = { k: 1 }, o2 = { k: 2, z: 1 };
function add(a, b, c) { return (this ? this.k : "-") + ":" + a + "," + b + "," + c; }
function strict(a, b) { "use strict"; return typeof this + ":" + a + "," + b; }
function count(a) { const t = a * 2; return t + ":" + arguments.length; }
function nth(a) { const t = a * 2; return t + ":" + arguments[1] + arguments[2]; }
function rest(a, ...r) { const t = a * 2; return t + "/" + r.length + "/" + r.join("."); }
function late(a, b = a * 2, ...r) { r.push(b); return b + ":" + r; }
const arrow = (...a) => a.length + ":" + a[0] + a[1];
function call(f, o, x, n = 20) { let t; for (let i = 0; i < n; i++) t = f.call(o, x, 2, 3); return t; }
function call0(f, n = 20) { let t; for (let i = 0; i < n; i++) t = f.call(); return t; }
function apply(f, o, l, n = 20) { let t; for (let i = 0; i < n; i++) t = f.apply(o, l); return t; }
function apply1(f, o, n = 20) { let t; for (let i = 0; i < n; i++) t = f.apply(o); return t; }
function plain(f, x, n = 20) { let t; for (let i = 0; i < n; i++) t = f(x, 2, 3); return t; }
function spread(f, l, n = 20) { let t; for (let i = 0; i < n; i++) t = f(...l); return t; }
const odd = [1.5, "7", { valueOf: () => 4 }, 2 ** 40, undefined];
for (const f of [add, strict, count, nth, rest, late, arrow, Math.max, Array.prototype.concat, String.prototype.at]) {
  print("--", f.name);
  for (const x of odd) {
    hot("call", call, [f, o1, 1], a => { a[2] = x; });
    hot("apply", apply, [f, o1, [1, 2, 3]], a => { a[2][0] = x; });
    hot("plain", plain, [f, 1], a => { a[1] = x; });
    hot("spread", spread, [f, [1, 2, 3]], a => { a[1][0] = x; });
  }
  hot("other this", call, [f, o1, 1], a => { a[1] = o2; }); hot("no this", call, [f, o1, 1], a => { a[1] = null; }); hot("number this", call, [f, o1, 1], a => { a[1] = 5; });
  hot("call()", call0, [f]); hot("apply(o)", apply1, [f, o1]); hot("other length", apply, [f, o1, [1, 2, 3]], a => { a[2].pop(); }); hot("longer", apply, [f, o1, [1]], a => { a[2] = Array(12).fill(1); });
  hot("null list", apply, [f, o1, [1, 2]], a => { a[2] = null; }); hot("undefined list", apply, [f, o1, undefined], a => { a[2] = [3, 4]; }); hot("a hole", apply, [f, o1, [1, 2, 3]], a => { a[2] = [1, , 3]; });
  hot("array-like", apply, [f, o1, { length: 2, 0: 5, 1: 6 }], a => { a[2] = [1]; }); hot("typed", apply, [f, o1, new Uint8Array([1, 2])], a => { a[2] = new Float64Array([.5]); });
  hot("no list", apply, [f, o1, [1, 2]], a => { a[2] = 5; }); hot("arguments", (function () { return apply(f, o2, arguments); }), [1, 2, 3]); hot("another", call, [f, o1, 1], a => { a[0] = add; });
}
hot("no function", call, [add, o1, 1], a => { a[0] = { call: () => "own" }; });
{ class C { m(x) { return this.k + x; } constructor() { this.k = 5; } } class D extends C { m(x) { return super.m.call(this, x) + C.prototype.m.apply(this, [x]) + 1; } } const d = new D(); hot("super.m.call", (d, x) => { let t = 0; for (let i = 0; i < 20; i++) t += d.m(x); return t; }, [d, 1], a => { a[1] = 1.5; }); }
hot("map.call", (l) => { let t = ""; for (let i = 0; i < 5; i++) t += [].map.call(l, x => x + i) + [].reduce.call(l, (a, b) => a + b) + [].reduce.apply(l, [(a, b) => a + b, 10]); return t; }, [[1, 2, 3]], a => { a[0] = { length: 2, 0: "a", 1: "b" }; });
hot("reduce", (l) => { let t = ""; const f = (a, b) => a + b, args = [f, 10], one = [f]; for (let i = 0; i < 5; i++) t += l.reduce(...args) + ":" + l.reduce(...one) + ","; return t; }, [[1, 2, 3]], a => { a[0] = ["x"]; });
hot("empty reduce", (l) => { const one = [(a, b) => a + b]; let t; for (let i = 0; i < 5; i++) t = l.reduce(...one); return t; }, [[1, 2, 3]], a => { a[0] = []; });
// what is made of the arguments is another array each time
{ const kept = []; const keep = (...r) => { kept.push(r); return r; }; function f(n) { for (let i = 0; i < n; i++) { const r = keep(i, i + 1); r[0]++; } } for (let i = 0; i < 100; i++) f(30); print(new Set(kept).size, kept[0], kept[31], kept[2999], Array.isArray(kept[5]), kept.every(r => r.length === 2 && r[0] === r[1])); }
{ const many = (...r) => r.length + r.reduce((a, b) => a + b); function f() { return many(1, 2, 3, 4, 5, 6, 7, 8) + many(1, 2, 3, 4, 5, 6, 7, 8, 9, 10); } let t; for (let i = 0; i < 2000; i++) t = f(); print(t); }
{ function none(a, b, ...r) { return r.length + "" + r; } let t; for (let i = 0; i < 2000; i++) t = none() + none(1) + none(1, 2) + none(1, 2, 3); print(t); }
function thrower(...r) { if (r[0] > 5) throw new RangeError("big " + r); return r[0]; }
function pos(x) { return thrower.call(null, x) + thrower.apply(null, [x]) + thrower(x, 1); }
for (let i = 0; i < 500; i++) pos(1); try { pos(9); } catch (e) { print(e.stack.split("\n").map(l => l.trim().replace(/\(?[^ (]*:(\d+):(\d+)\)?/, "@$1:$2")).slice(0, 3).join(" | ")); }
{ function deep(n, ...r) { return n ? deep.call(null, n - 1, ...r, n) : r.join(""); } let t; for (let i = 0; i < 500; i++) t = deep(5); print(t); }
out.join("\n");

const out = [], print = (...a) => { out.push(a.map(String).join(" ")); };
const tell = f => { try { return String(f()); } catch (e) { return e.name + ": " + e.message; } };
for (const [C, p] of [[Map, Map.prototype], [Set, Set.prototype]]) {
  const f = p.forEach, d = Object.getOwnPropertyDescriptor(p, "forEach"), g = Object.getOwnPropertyDescriptor(p, "size");
  print(f.name, f.length, d.writable, d.enumerable, d.configurable, "prototype" in f, Object.getOwnPropertyNames(f), Function.prototype.toString.call(f), tell(() => new f(() => 1)), g.get.name, g.set, tell(() => p.size));
  for (const o of [null, undefined, 5, "s", {}, [], C === Map ? new Set() : new Map(), new WeakMap(), p]) print(tell(() => f.call(o, () => 1)), tell(() => f.call(o, 5)), tell(() => g.get.call(o)));
  for (const x of [undefined, null, 5, "s", {}, [], /x/, Symbol("q")]) print(tell(() => new C().forEach(x)));
  const c = C === Map ? new Map([[1, "a"], [-0, "b"], ["k", undefined]]) : new Set([1, -0, "k"]);
  print(c.forEach(() => 5)); c.forEach(function (...a) { print(a.length, a[0], a[1], a[2] === c, typeof this, this === globalThis); });
  c.forEach(function (v, k) { "use strict"; print(typeof this, this, v, k); }, 7); c.forEach((v, k) => print(Object.is(k, 0), v));
  class D extends C { forEach(f) { return "mine"; } get size() { return "big " + super.size; } } const o = new D(); print(o.forEach(), o.size, tell(() => p.forEach.call(o, print)));
}
const stack = f => { try { f(); } catch (e) { return e.stack.split("\n").map(l => l.trim().replace(/\(?[^ (]*:(\d+):(\d+)\)?/, "@")).slice(0, 4).join(" | "); } };
print(stack(() => new Map([[1, 2]]).forEach(function inner() { throw new Error("a"); }))); print(stack(() => new Set([1]).forEach(x => x.y.z))); print(stack(() => new Map().forEach(3)));
// what changes meanwhile
function during(c, n, f) { const s = []; let i = 0; c.forEach((v, k) => { s.push(String(k)); if (i++ < n) f(c, k, i); }); return s.join() + "/" + c.size + "/" + [...c.keys()].join(); }
const map = n => new Map(Array.from({ length: n }, (_, i) => [i, i])), set = n => new Set(map(n).keys());
const put = (c, k) => c.add ? c.add(k) : c.set(k, k);
const changes = [(c, k) => c.delete(k), (c, k) => c.delete(k + 1), (c, k) => { c.delete(k); put(c, k); }, (c, k) => put(c, k + 100), (c, k) => { c.clear(); put(c, k + 1); }, (c, k, i) => { for (let j = 0; j < 30; j++) put(c, i * 100 + j); }, (c, k, i) => { for (let j = 0; j < 9; j++) c.delete(j * 2); }, (c, k) => c.clear(), (c, k) => { put(c, k + 50); c.delete(k); c.delete(k + 2); }];
for (let r = 0; r < 60; r++) { const s = []; for (const f of changes) for (const n of [1, 5, 40]) s.push(during(map(n), 6, f), during(set(n), 6, f)); const t = s.join("\n"); if (r == 0) { globalThis.first = t; print(t); } else if (t !== globalThis.first) { print(r, "differs", t); break; } }
// the callbacks, many and few
function sum(c) { let t = 0; c.forEach((v, k) => { t += v * 2 + k; }); return t; }
function count(c) { let n = 0; c.forEach(() => { n++; }); return n; }
function nested(a, b) { let t = 0; a.forEach((v, k) => b.forEach((w, l) => { t += v * w + k - l; })); return t; }
function group(c) { const g = new Map(); c.forEach((v, k) => { const l = g.get(k % 7); if (l) l.push(v); else g.set(k % 7, [v]); }); let s = ""; g.forEach((l, k) => { s += k + ":" + l.length + " "; }); return s + g.size; }
function thrower(c, n) { let t = 0; try { c.forEach((v, k) => { t += v; if (k == n) throw "stop" + k; }); } catch (e) { return t + e; } return t; }
function collect(c) { const l = []; c.forEach((v, k) => l.push(() => v + k)); return l.reduce((a, f) => a + f(), 0); }
function inner(l) { let t = 0; for (const x of l) for (const y of l) for (const z of x) t += z + y.size; return t; }
const mixed = new Map([[1, 1], [2, 2.5], [3, "x"], ["y", null]]), m = map(300), s = set(300);
for (let r = 0; r < 300; r++) {
  const t = [sum(m), sum(s), sum(mixed), count(m), count(new Set()), nested(map(9), set(8)), group(m), thrower(m, 200), thrower(s, 3), thrower(s, -1), collect(s), inner([set(1), set(3), new Set()]), sum(new Map([[1, r > 200 ? 1 : 1]]))].join(";");
  if (r == 0) { globalThis.first = t; print(t); } else if (t !== globalThis.first) { print(r, "differs", t); break; }
}
function sizes(l) { let t = 0; for (const x of l) t += x.size; return t; }
function grow(n) { const c = new Set(); let t = 0; for (let i = 0; i < n; i++) { t += c.size; c.add(i % 50); if (i % 7 == 0) c.delete(i % 50 - 3); t += c.size * 2; if (i == n - 5) c.clear(); } return t; }
let last; for (let r = 0; r < 300; r++) { last = [sizes([m, s, new Map(), mixed]), sizes([m, m]), grow(200), sizes([m, { size: 5 }]), sizes([s, new Set([1]), { __proto__: s, get size() { return 9; } }])].join(); if (r % 99 == 0) print(last); } print(last);
// patched
{ const it = Map.prototype[Symbol.iterator], ip = Object.getPrototypeOf(new Map().entries()), next = ip.next; Map.prototype[Symbol.iterator] = ip.next = () => { throw new Error("called"); }; Array.prototype[Symbol.iterator] = 5; const r = sum(m); const t = tell(() => { for (const x of m) return x; }); Map.prototype[Symbol.iterator] = it; ip.next = next; delete Array.prototype[Symbol.iterator]; print(r, t); }
function loop(c) { let t = 0; for (const x of c) t += typeof x === "number" ? x : x[0]; return t; }
Array.prototype[Symbol.iterator] = Array.prototype.values;
for (let r = 0; r < 200; r++) loop(m) + loop(s); print(loop(m), loop(s), loop(new Set())); { const v = Set.prototype.values, i = Set.prototype[Symbol.iterator]; Set.prototype[Symbol.iterator] = function* () { yield 1; yield 2; }; print(loop(m), loop(s)); Set.prototype[Symbol.iterator] = i; print(loop(s)); const q = new Set([1, 2]); q[Symbol.iterator] = function* () { yield 77; }; print(loop(q), loop(new (class extends Set { })([5, 6]))); }
Object.defineProperty(Map.prototype, "size", { get() { return 1000; }, configurable: true }); print(sizes([m, m]), sizes([s]));
out.join("\n");

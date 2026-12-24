const out = [], print = (...a) => { out.push(a.map(String).join(" ")); };
const tell = f => { try { return String(f()); } catch (e) { return e instanceof Error ? e.name + ": " + e.message : "thrown " + String(e); } };
function hot(name, use, args, change) {
  const r = []; for (let i = 0; i < 400; i++) r.push(tell(() => use(...args)));
  const was = new Set(r).size; if (change) change(args); const now = []; for (let i = 0; i < 100; i++) now.push(tell(() => use(...args)));
  print(name, r[0], r[399], was, "|", now[0], now[99], new Set(now).size);
}
const add = (a, b, c) => a + "," + b + "," + c;
function count() { return arguments.length + ":" + [].join.call(arguments, "."); }
function rest(a, ...r) { return a + "/" + r.length + "/" + r.join("."); }
function loop(f, l, n = 20) { let t; for (let i = 0; i < n; i++) t = f(...l); return t; }
function loop1(f, x, l, n = 20) { let t; for (let i = 0; i < n; i++) t = f(x, ...l); return t; }
function loop3(f, l, n = 20) { let t; for (let i = 0; i < n; i++) t = f(1, 2, 3, ...l); return t; }
for (const f of [add, count, rest, Math.max, (...a) => add(...a), (...a) => count(0, ...a)]) {
  hot("same length", loop, [f, [1, 2, 3]], a => { a[1] = [4, 5, 6]; });
  hot("other length", loop, [f, [1, 2, 3]], a => { a[1].push(7); });
  hot("shorter", loop, [f, [1, 2, 3]], a => { a[1].length = 1; });
  hot("empty", loop, [f, []], a => { a[1] = [1]; });
  hot("many", loop, [f, [1, 2, 3, 4, 5, 6, 7, 8]], a => { a[1].push(9); });
  hot("very many", loop, [f, Array.from({ length: 40 }, (_, i) => i)], a => { a[1].length = 2; });
  hot("hole", loop, [f, [1, 2, 3]], a => { a[1] = [1, , 3]; });
  hot("one first", loop1, [f, "x", [1, 2]], a => { a[1] = 5; });
  hot("three first", loop3, [f, [1, 2]], a => { a[1] = new Set([8, 9]); });
  hot("a string", loop, [f, "abc"], a => { a[1] = [1]; });
  hot("not iterable", loop, [f, [1]], a => { a[1] = 5; });
  hot("null", loop, [f, [1]], a => { a[1] = null; });
  hot("undefined", loop1, [f, 1, [1]], a => { a[2] = undefined; });
}
{ function n(a, b) { const t = a * 2; return t + ":" + arguments.length; } function nth(a, b) { const t = a * 2; return t + ":" + arguments[1]; } function late(a, b = a * 2, ...r) { return b + ":" + r; }
  for (const f of [n, nth, late]) for (const x of [1.5, "7", { valueOf: () => 4 }, 2 ** 40]) hot("reads arguments", loop, [f, [1, 2, 3]], a => { a[1][0] = x; }); }
hot("another function", loop, [add, [1, 2, 3]], a => { a[0] = (a, b, c) => a * b * c; });
hot("a class", loop, [add, [1, 2, 3]], a => { a[0] = class Q { }; });
const o = { k: 10, m(a, b) { return this.k + a * b; }, get g() { return this.m; } };
function meth(o, l) { let t = 0; for (let i = 0; i < 20; i++) t += o.m(...l) + o.g(...l) + o?.m(...l); return t; }
hot("method", meth, [o, [2, 3]], a => { a[0] = { __proto__: o, k: 1 }; });
function sloppy() { return typeof this; } hot("sloppy", loop, [sloppy, [1]]);
// constructors
class A { constructor(a, b, ...r) { this.a = a; this.b = b; this.n = r.length; this.t = new.target.name; } toString() { return [this.a, this.b, this.n, this.t].join("."); } }
class B extends A { } class C extends A { constructor(...x) { super(...x); this.c = 1; } } class D extends C { } class E extends D { constructor(x, l) { super(x, ...l); } }
function F(a, b) { this.a = a; if (b === 5) return { toString: () => "own" }; } F.prototype.toString = function () { return "F" + this.a; };
function make(K, l, n = 20) { let t; for (let i = 0; i < n; i++) t = new K(...l); return t; }
function make1(K, x, l, n = 20) { let t; for (let i = 0; i < n; i++) t = new K(x, ...l); return t; }
for (const K of [A, B, C, D, F, Date, Array, Set]) {
  hot("new", make, [K, [1, 2, 3].slice(0, K === Set ? 0 : 3)], a => { a[1] = K === Set ? [[7]] : [4, 5]; });
  hot("new with one", make1, [K, K === Set ? "s" : 3, [1, 2]], a => { a[2] = [1, 2, 3, 4, 5, 6, 7]; });
  hot("new with many", make, [K, K === Set ? [] : [1, 2, 3, 4, 5, 6, 7]], a => { a[0] = A; });
}
hot("E", (n, l) => { let t; for (let i = 0; i < n; i++) t = new E(9, l); return t; }, [20, [1, 2]], a => { a[1] = new Set([5]); });
{ class G extends A { } let g = () => String(new G(1, 2, 3, 4)); for (let i = 0; i < 300; i++) g(); print(g()); Object.setPrototypeOf(G, class { constructor(...a) { this.l = a.length; } toString() { return "l" + this.l; } }); print(g()); }
// arguments that change while they are read
function lazy(a, b = (src.length = 0, 7), ...r) { return a + ":" + b + ":" + r.join(); } let src;
hot("changed", () => { let t; for (let i = 0; i < 20; i++) { src = [1, undefined, 3, 4]; t = lazy(...src); } return t; }, []);
{ const seen = []; function rec(...a) { if (a.length > 6) return a.join(); const r = rec(0, ...a); seen.push(a.length); return r + a.length; } for (let i = 0; i < 300; i++) rec(1, 2); print(rec(1, 2), seen.length); }
// when what is iterated is another
{ const f = () => loop(count, [1, 2]); for (let i = 0; i < 300; i++) f(); const p = Object.getPrototypeOf([][Symbol.iterator]()), next = p.next; let n = 0; p.next = function () { n++; return next.call(this); }; print(f(), n); p.next = next; print(f());
  const it = Array.prototype[Symbol.iterator]; Array.prototype[Symbol.iterator] = function* () { yield 5; }; const got = f(); Array.prototype[Symbol.iterator] = it; print(got, f()); }
{ class L extends Array { } const l = new L(3, 4, 5); hot("subclass", loop, [add, l], a => { a[1][Symbol.iterator] = function* () { yield "own"; }; }); }
{ const f = function* () { yield* [1, 2]; }; hot("generator", (g) => { let t; for (let i = 0; i < 20; i++) t = add(...g()); return t; }, [f]); hot("generator function", (g) => { let t; for (let i = 0; i < 20; i++) t = [...g(...[1])].length; return t; }, [f]); }
function thrower(a) { if (a > 5) throw new RangeError("big " + a); return a; } hot("throws", loop, [thrower, [1]], a => { a[1][0] = 9; });
function pos(l) { return thrower(
  ...l); }
for (let i = 0; i < 300; i++) pos([1]); for (const l of [[9], null, 5]) try { pos(l); } catch (e) { print(e.stack.split("\n").map(l => l.trim().replace(/\(?[^ (]*:(\d+):(\d+)\)?/, "@$1:$2")).slice(0, 2).join(" | ")); }
hot("own arguments", (l) => { let t = 0; for (let i = 0; i < 20; i++) t += (function (a) { return ((b, c) => a + b + (c || 0))(...arguments); })(...l); return t; }, [[1, 2]], a => { a[0] = [1.5]; });
hot("bound", loop, [add.bind(null, "b"), [1, 2]]); hot("proxy", loop, [new Proxy(add, {}), [1, 2]]); hot("proxy of a list", loop, [add, new Proxy([1, 2], {})]);
hot("from apply", (l) => { let t; for (let i = 0; i < 20; i++) t = add.apply(null, l) + count.call(null, ...l); return t; }, [[1, 2]], a => { a[0] = [3]; });
print(tell(() => { const deep = (...a) => deep(...a); deep(1); }));
out.join("\n");

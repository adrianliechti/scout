const out = [], print = (...a) => { out.push(a.map(String).join(" ")); };
const tell = f => { try { return String(f()); } catch (e) { return e instanceof Error ? e.name + ": " + e.message : "thrown " + String(e); } };
const stack = f => { try { f(); } catch (e) { return e.stack.split("\n").map(l => l.trim().replace(/\(?[^ (]*:(\d+):(\d+)\)?/, "@$1:$2")).slice(0, 3).join(" | "); } };
// each is run often, with something that changes at the end
function hot(name, make, use, change) {
  const r = []; const o = make();
  for (let i = 0; i < 400; i++) r.push(tell(() => use(o, i, 20)));
  const was = r[r.length - 1]; change(o); const now = [];
  for (let i = 0; i < 120; i++) now.push(tell(() => use(o, i, 20)));
  print(name, r[0], r[399], new Set(r).size, "|", now[0], now[1], now[119], new Set(now).size);
}
class A { constructor(v) { this._v = v; } get v() { return this._v; } set v(x) { this._v = x; } get twice() { return this.v * 2; } set twice(x) { this.v = x / 2; } }
class B extends A { get v() { return super.v + 1; } set v(x) { super.v = x - 1; } }
class P { #x = 1; static #n = 5; get x() { return this.#x; } set x(v) { this.#x = v; } get n() { return P.#n; } }
function read(o, i, n) { let t = 0; for (let k = 0; k < n; k++) t += o.v; return t; }
function write(o, i, n) { for (let k = 0; k < n; k++) o.v = k + 1; return o.v; }
function both(o, i, n) { for (let k = 0; k < n; k++) { o.v += k; o.v = o.v - k; } return o.v; }
function kept(o, i, n) { let t = 0; for (let k = 0; k < n; k++) t += (o.twice = k) + o.twice; return t; }
function priv(o, i, n) { let t = 0; for (let k = 0; k < n; k++) { o.x = k; t += o.x + o.n; } return t; }
const one = () => new A(3);
hot("to a string", one, read, o => { o._v = "s"; });
hot("to a double", one, read, o => { o._v = 1.5; });
hot("to undefined", one, read, o => { delete o._v; });
hot("own data", one, read, o => { Object.defineProperty(o, "v", { value: 7, writable: true, configurable: true }); });
hot("own data, written", one, write, o => { Object.defineProperty(o, "v", { value: 7, writable: true, configurable: true }); });
hot("frozen", one, write, o => { Object.freeze(o); });
hot("another prototype", one, read, o => { Object.setPrototypeOf(o, { get v() { return 100; } }); });
hot("no prototype", one, both, o => { Object.setPrototypeOf(o, null); o.v = 1; });
hot("both", () => new B(2), both, o => { o._v = 2.25; });
hot("kept", one, kept, o => { o.more = 1; });
hot("private", () => new P(), priv, o => { o.x = "a"; o.y = 1; });
{ class C { get v() { return this.a; } set v(x) { this.a = x; } } C.prototype.a = 4;
  hot("another getter", () => new C(), read, () => { Object.defineProperty(C.prototype, "v", { get() { return this.a * 10; }, configurable: true }); });
  hot("no setter", () => new C(), write, () => 0); hot("no setter, strict", () => new C(), (o, i, n) => { "use strict"; return write(o, i, n) + (o.v = 1); }, () => 0);
  hot("data instead", () => new C(), read, () => { Object.defineProperty(C.prototype, "v", { value: 6, writable: true }); });
  hot("written over", () => new C(), write, () => { delete C.prototype.v; }); }
{ class C { set v(x) { this.a = x; } } hot("setter only", () => new C(), (o, i, n) => { let t = ""; for (let k = 0; k < n; k++) { o.v = k; t = o.v + ":" + o.a; } return t; }, () => 0); }
{ class C { get v() { return 5; } } hot("getter only", () => new C(), (o, i, n) => { for (let k = 0; k < n; k++) o.v = k; return o.v; }, () => 0); hot("getter only, strict", () => new C(), (o, i, n) => { "use strict"; for (let k = 0; k < n; k++) o.v = k; return o.v; }, () => 0); }
// exceptions, from inside and to a handler around
class T { constructor(at) { this.n = 0; this.at = at; } get v() { if (++this.n % this.at == 0) throw new RangeError("get " + this.n % 1000); return 1; } set v(x) { if (++this.n % this.at == 0) throw "set " + x; this.last = x; } get deep() { return this.v; } }
hot("throws", () => new T(1e9), read, o => { o.at = 7; });
hot("throws when set", () => new T(1e9), write, o => { o.at = 7; });
hot("caught", () => new T(50), (o, i, n) => { let t = 0, c = 0; for (let k = 0; k < n; k++) { try { t += o.v; o.v = k; } catch (e) { c++; t += typeof e === "string" ? 5 : 100; } } return t > 0 && c >= 0; }, o => { o.at = 3; });
function where(o) { let t = 0; for (let k = 0; k < 20; k++) t += o.deep; return t; }
{ const o = new T(1e9); for (let i = 0; i < 500; i++) where(o); o.at = 1; print(stack(() => where(o))); o.at = 1e9; print(where(o)); o.at = 1; print(tell(() => { o.v = 5; })); print(stack(() => where(null))); print(stack(() => read(undefined, 0, 1))); print(stack(() => { "use strict"; null.v = 1; })); }
// what this is
const sloppy = { get t() { return typeof this; } }, strict = { get t() { "use strict"; return typeof this; }, set u(x) { "use strict"; print("set u", typeof this, x); } };
Object.setPrototypeOf(Number.prototype, sloppy); hot("sloppy", () => 5, (o, i, n) => { let t; for (let k = 0; k < n; k++) t = o.t; return t; }, () => 0);
Object.setPrototypeOf(Number.prototype, strict); hot("strict", () => 5, (o, i, n) => { let t; for (let k = 0; k < n; k++) t = o.t; return t; }, () => 0); (5).u = 6; Object.setPrototypeOf(Number.prototype, Object.prototype);
// what accessors do to the object that has them
hot("adds itself", () => ({ __proto__: { get v() { Object.defineProperty(this, "v", { value: 9 }); return 1; } } }), read, () => 0);
class L { get v() { const v = (this.count = (this.count || 0) + 1); Object.defineProperty(this, "v", { value: v, configurable: true }); return v; } }
hot("lazy", () => 0, (_, i, n) => { let t = 0; for (let k = 0; k < n; k++) { const l = new L(); t += l.v + l.v + l.count; } return t; }, () => 0);
class R { constructor(n) { this.n = n; } get sum() { return this.n <= 0 ? 0 : this.n + new R(this.n - 1).sum; } get args() { return arguments.length; } set args(v) { this.n = arguments.length + v; } get self() { return this; } get fn() { return this.f; } f(x) { return x + this.n; } }
hot("recursion", () => new R(10), (o, i, n) => { let t = 0; for (let k = 0; k < n; k++) t += o.sum; return t; }, o => { o.n = 30; });
hot("arguments", () => new R(10), (o, i, n) => { let t = 0; for (let k = 0; k < n; k++) { o.args = k; t += o.args + o.n; } return t; }, o => 0);
hot("chained", () => new R(10), (o, i, n) => { let t = 0; for (let k = 0; k < n; k++) t += o.self.self.fn(k) + o.self.f(1); return t; }, o => { o.f = x => x; });
{ let count = 0; const log = []; const o = { get a() { count++; return { get b() { log.push(count); return count; }, set b(v) { log.push("=" + v); } }; } }; function f() { o.a.b = o.a.b + 1; o.a.b++; return log.splice(0).join(); } let r; for (let i = 0; i < 300; i++) { count = 0; r = f(); } print("order", r); }
{ const x = [new A(1), new B(2), new A("s"), { v: 4 }, { get v() { return 5; } }, new (class extends A { })(6), { v: 7, z: 1 }]; let s = ""; for (let i = 0; i < 300; i++) { let t = ""; for (const o of x) { t += o.v + ","; } for (const o of x) { const was = o.v; o.v = 1; t += o.v; o.v = was; } s = t; } print("many", s); }
{ class C { static get v() { return this.w; } static set v(x) { this.w = x; } } hot("static", () => C, both, o => { o.w = 1; }); }
{ let i = 0; const o = { get next() { return i++; } }; function f() { let t = 0; while (o.next < 1000) t++; return t; } for (let k = 0; k < 20; k++) { i = 0; f(); } i = 0; print("loop", f()); }
{ const e = document => document.v; const p = new Proxy(new A(5), {}); hot("proxy", () => p, both, () => { p._v = 2; }); }
{ function* g() { yield* [1, 2, 3]; } class C { get v() { return [...g()].length; } get w() { return (() => this.v)(); } get x() { let t = 0; for (const k of [1, 2]) try { t += k; if (k == 2) return t; } finally { t = 100; } } } hot("others", () => new C(), (o, i, n) => { let t = 0; for (let k = 0; k < n; k++) t += o.v + o.w + o.x; return t; }, () => 0); }
{ const o = { get v() { return 7; }, set v(x) { this.w = x; } }; const bad = []; // prototypes change while it gets hot
  for (let k = 0; k < 3000; k++) { if (k % 3 == 0) { const p = { q: 1 }; const c = Object.create(p); c.q; p["x" + k] = 1; delete p.q; } const r = read(o, 0, 40) + write(o, 0, 5); if (r !== 287) bad.push(k + ":" + r); }
  print("own", bad.length, bad.slice(0, 3), o.w); delete o.v; print(read(o, 0, 3)); o.__proto__ = { get v() { return 8; } }; print(read(o, 0, 3)); }
{ const o = {}; for (let k = 0; k < 6; k++) { let n = k; Object.defineProperty(o, "g" + k, { get() { return n++; }, configurable: true, enumerable: true }); } let s = 0; function f() { let t = 0; for (let k = 0; k < 10; k++) t += o.g0 + o.g3 + o.g5; return t; }
  for (let i = 0; i < 300; i++) s += f(); delete o.g0; delete o.g5; s += "," + f() + "," + o.g3; for (let i = 0; i < 300; i++) f(); print("deleted", s, f()); }
out.join("\n");

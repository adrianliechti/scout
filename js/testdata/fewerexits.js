// What compiled code does itself for operands of other kinds than usual.
// Every function runs often enough to be compiled, with all of its operands
// before and after.
const out = [];
function show(name, v) { out.push(name + ": " + v); }
function text(v) {
  if (Object.is(v, -0)) return "-0";
  return typeof v === "string" ? JSON.stringify(v) : typeof v === "bigint" ? v + "n" : String(v);
}
function run(name, f, lists) {
  let last = "";
  for (let i = 0; i < 12 + 400 / lists.length; i++) {
    let line = "";
    for (const args of lists) {
      let v;
      try { v = text(f(...args)); } catch (e) { v = e.name; }
      line += " " + v;
    }
    if (line !== last) show(name + " " + i, line);
    last = line;
  }
}
const values = [undefined, null, true, false, 0, -0, 1, 2.5, -7, NaN, Infinity, "", "1", "x", 1n,
  { valueOf() { return 3; } }, [], [2], Symbol.iterator];
const pairs = [];
for (const a of values) for (const b of values) pairs.push([a, b]);

// ---- numbers
run("add", (a, b) => a + b, pairs.filter(p => typeof p[0] !== "object" && typeof p[1] !== "object"));
run("sub", (a, b) => a - b, pairs);
run("mul", (a, b) => a * b, pairs);
run("div", (a, b) => a / b, pairs);
run("mod", (a, b) => a % b, pairs);
run("pow", (a, b) => a ** b, pairs);
run("square", a => a ** 2, values.map(v => [v]));
run("or", (a, b) => a | b, pairs);
run("and", (a, b) => a & b, pairs);
run("xor", (a, b) => a ^ b, pairs);
run("shl", (a, b) => a << b, pairs);
run("shr", (a, b) => a >>> b, pairs);
run("lt", (a, b) => a < b, pairs);
run("ge", (a, b) => a >= b, pairs);
run("not", a => ~a, values.map(v => [v]));
run("neg", a => -a, values.map(v => [v]));
run("plus", a => +a, values.map(v => [v]));
run("inc", a => { a++; return a; }, values.map(v => [v]));
run("if", (a, b) => { if (a > b) return "yes"; return "no"; }, pairs);
run("isNaN", a => isNaN(a) + "" + Number.isNaN(a), values.slice(0, 14).map(v => [v]));
// a key is no operand
run("key", (o, k) => o[k], [[[5, 6], null], [[5, 6], true], [[5, 6], undefined], [[5, 6], 1], [{ null: 1, true: 2 }, null], [{ null: 1, true: 2 }, true]]);

const nums = [0, -0, 1, -1, 5, -5, 5.5, -5.5, 0.1, 1e-300, 3, 360, 0.3, 1e15 + 0.5, -1e15 - 0.5, 2 ** 52, 2 ** 53 + 2, 1e300, 1048575, 1048576, 1048577, 4294967296 * 3 + 0.25, NaN, Infinity, -Infinity];
const numPairs = [];
for (const a of nums) for (const b of nums) numPairs.push([a, b]);
run("remainder", (a, b) => a % b, numPairs);

// ---- equality
run("eq", (a, b) => a == b, pairs);
run("ne", (a, b) => a != b, pairs);
run("same", (a, b) => a === b, pairs);
run("ifeq", (a, b) => a == b ? 1 : 2, pairs);
run("null", a => (a == null) + "" + (undefined != a) + (a === null), values.map(v => [v]));
run("true", a => (a == true) + "" + (a != false) + (a === true), values.map(v => [v]));
run("one", a => (a == 1) + "" + (a != 0) + (1 === a), values.map(v => [v]));
run("text", a => (a == "1") + "" + ("" != a) + (a === "x"), values.map(v => [v]));
run("bools", (a, b) => ((a > 1) == b) + "" + ((a > 1) === true) + ((a > 1) != false) + ((a > 1) == (b < 1)), pairs.filter(p => typeof p[0] === "number"));

// ---- instanceof
{
  class A {} class B extends A {} class C {}
  function F() {}
  const bound = F.bind(null);
  const odd = { [Symbol.hasInstance](v) { return v === 7; } };
  const proxy = new Proxy(new B(), { getPrototypeOf() { return C.prototype; } });
  const objs = [new A(), new B(), new C(), new F(), Object.create(null), proxy, 1, "s", null, undefined, F, []];
  const isA = v => v instanceof A;
  const is = (v, f) => v instanceof f;
  const all = [];
  for (const f of [A, B, C, F, bound, odd, Object, Array, Function, proxy, 1, {}, () => 1]) for (const o of objs.concat(7)) all.push([o, f]);
  run("isA", isA, objs.map(o => [o]));
  run("instanceof", is, all);
  const isF = v => v instanceof F ? "F" : "no";
  const old = new F();
  run("isF", isF, [[old]]);
  F.prototype = {};
  run("isF, other prototype", isF, [[old], [new F()]]);
  F.prototype = 5;
  run("isF, no prototype", isF, [[old], [1]]);
  F.prototype = Object.getPrototypeOf(old);
  Object.setPrototypeOf(F, { [Symbol.hasInstance]() { return true; } });
  run("isF, inherited", isF, [[1]]);
  Object.setPrototypeOf(F, Function.prototype);
  run("isF, again", isF, [[1], [old]]);
  Object.defineProperty(F, Symbol.hasInstance, { value: () => false });
  run("isF, own", isF, [[old]]);
  run("isA", isA, objs.map(o => [o]));
  Object.setPrototypeOf(objs[2], A.prototype);
  run("isA, moved", isA, objs.map(o => [o]));
}

// ---- length
{
  const len = o => o.length;
  const chars = o => { let n = 0; for (let i = 0; i < o.length; i++) n += i; return n; };
  let calls = 0;
  const objs = [{ length: 3 }, [1, 2], "abc", new Uint8Array(5), { get length() { return ++calls % 2; } }, function (a, b) {}, {}, Object.create([1]),
    Object.create({ length: 9 }), new String("four"), 5, true, "", [], new Array(1e6), new Proxy([1, 2, 3], {}), null, undefined, (function () { return arguments; })(1, 2)];
  const sparse = []; sparse[1e7] = 1; objs.push(sparse);
  run("length", len, objs.filter(o => !o || !Object.getOwnPropertyDescriptor(Object(o), "length")?.get).map(o => [o]));
  run("chars", chars, objs.slice(0, 4).concat(["", []]).map(o => [o]));
  run("calls", o => [len(o), len(o)].join(), [[objs[4]]]);
}

// ---- arrays that grow
run("grow", n => {
  const a = [];
  for (let i = 0; i < n; i++) a[i] = i;
  a.push(n); a[a.length] = -1; a[a.length + 2] = 1;
  let holes = 0;
  for (let i = 0; i < a.length; i++) if (!(i in a)) holes++;
  return a.join("") + holes + [...a.slice(0, 2), ...a].length;
}, [[0], [1], [2], [3], [4], [5], [9]]);

// ---- objects used as tables
run("table", n => {
  const o = {};
  let s = "";
  for (let i = 0; i < n; i++) o["k" + i] = i;
  for (let i = 0; i < n; i += 3) delete o["k" + i];
  for (let i = 0; i < n; i++) s += o["k" + i] === undefined ? "." : o["k" + i];
  o.k0 = "new"; o["k" + 1]++;
  const p = Object.create(o);
  s += p["k" + 0] + p["k" + 1] + p["k" + 3];
  o["k" + 3] = "set";
  s += p["k" + 3] + o["to" + "String"].name;
  delete o["k" + 3];
  s += p["k" + 3] + ("k" + 3 in p);
  Object.defineProperty(o, "k3", { get() { return this === p; } });
  return s + p["k" + 3] + o["k" + 3] + Object.keys(o).length;
}, [[4], [20], [90]]);

// ---- private methods and accessors
run("private", n => {
  class P {
    #a = n; static #count = 0;
    #m() { return this.#a; }
    get #g() { return this.#a * 2; }
    set #g(v) { this.#a = v; }
    set #s(v) { this.#a = v + 1; }
    get #r() { return 1; }
    static #sm() { return ++P.#count; }
    static has(o) { return #m in o; }
    run() { this.#g = this.#m() + 1; this.#s = this.#g; return this.#a + this.#r + P.#sm(); }
    bad() { this.#m = 1; }
    worse() { this.#r = 1; }
    other() { return this.#s; }
  }
  class Q extends P { #m() { return "Q"; } call() { return this.#m() + this.run(); } }
  let s = "";
  for (let i = 0; i < 3; i++) {
    const p = new P(), q = new Q();
    s += p.run() + q.call() + P.has(q) + P.has({}) + (new P().run === p.run);
    for (const k of ["bad", "worse", "other"]) try { p[k](); } catch (e) { s += e.name[0]; }
  }
  return s;
}, [[1], [2.5]]);

// ---- constructors that add more later
run("fields", n => {
  function T(k) { this.a = k; this.b = k; }
  T.prototype.c = null;
  let s = 0;
  for (let i = 0; i < 20; i++) {
    const t = new T(i);
    for (let j = 0; j < n; j++) t["p" + j] = j;
    t.c = i; t.d = t; t.e = 1; t.f = 2;
    s += t.a + t.c + t.d.e + Object.keys(t).length;
  }
  return s;
}, [[0], [3], [30]]);
out.join("\n");

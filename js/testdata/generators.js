// Generators stepped by loops, by yield* and by calls of next: what they
// yield, are sent, throw and return, often enough to be compiled.
var out = [], log = [];
function run(name, f, n) {
  var last, all = [];
  for (var i = 0; i < (n || 60); i++) {
    log = [];
    var r;
    try { r = f(i); } catch (e) { r = "threw " + (e && e.name ? e.name + ": " + e.message : String(e)); }
    var s = JSON.stringify([r, log]);
    if (s !== last) all.push(i + ":" + s);
    last = s;
  }
  out.push(name + " " + (all.length > 8 ? all.slice(0, 4).concat(all.slice(-4)) : all).join(" "));
}

function* count(n) { try { for (var i = 0; i < n; i++) yield i; return "end"; } finally { log.push("closed"); } }
function* twice(n) { yield* count(n); var r = yield* count(2); log.push(r); return r + "!"; }
function* nested(d, v) { if (d === 0) { var got = yield v; log.push(got); return d; } var r = yield* nested(d - 1, v + d); yield "at " + d; return r + d; }

run("loop", function () { var s = 0; for (var x of count(10)) s += x; return s; });
run("break", function (i) { var s = 0; for (var x of count(10)) { if (x === 5) break; s += x; } return s; });
run("return from the loop", function () { for (var x of count(10)) if (x === 3) return x; });
run("throw in the loop", function () { for (var x of count(10)) if (x === 3) throw new Error("x" + x); });
run("delegated", function () { var l = []; for (var x of twice(3)) l.push(x); return l; });
run("nested", function () { var l = []; for (var x of nested(6, 0)) l.push(x); return l; });
run("spread", function () { return [...twice(2), ...nested(2, 1)]; });
run("destructured", function () { var [a, b, ...c] = twice(3); var [d] = count(4); return [a, b, c, d]; });
run("sent", function () {
  var g = nested(3, 1), l = [], r;
  for (var i = 0; !(r = g.next("sent " + i)).done; i++) l.push(r.value);
  l.push(r.value, g.next().value === undefined, g.next(1).done);
  return l;
});
run("result objects", function () {
  var g = count(2), a = g.next(), b = g.next(), c = g.next(), d = g.next();
  return [a, b, c, d, a !== b, Object.keys(a).join(), Object.getPrototypeOf(a) === Object.prototype];
});
run("return", function () { var g = twice(5), l = [g.next().value]; l.push(g.return("r"), g.next()); return l; });
run("throw", function () {
  function* f() { for (;;) { try { yield* count(3); yield "more"; } catch (e) { log.push("caught " + e); yield "after " + e; } } }
  var g = f(), l = [g.next().value, g.next().value];
  l.push(g.throw("t"), g.next(), g.next(), g.return(7), g.next());
  return l;
});
run("throwing", function (i) {
  function* f(n) { yield 1; if (n % 2) throw new TypeError("odd"); yield 2; }
  function* h(n) { try { yield* f(n); } catch (e) { yield e.message; throw e; } finally { log.push("finally"); } }
  var g = h(i), l = [];
  try { for (var x of g) l.push(x); } catch (e) { l.push(e.name); }
  l.push(g.next().done);
  return l;
});
run("running", function () {
  var g, inner;
  function* f() { yield 1; try { g.next(); } catch (e) { yield e.name; } for (var x of g) yield x; }
  function* h() { yield* inner = f(); }
  g = h();
  var l = [];
  try { for (var x of g) l.push(x); } catch (e) { l.push(e.name); }
  l.push(g.next().done, inner.next().done);
  return l;
});
run("own iterators", function (i) {
  var n = 0, res = { get done() { log.push("done"); return n > 3; }, get value() { log.push("value"); return n; } };
  var it = { [Symbol.iterator]() { return this; }, next(v) { n++; log.push(v); return res; }, return(v) { log.push("return"); return { value: v, done: true }; } };
  function* f() { return yield* it; }
  function* h() { return yield* f(); }
  if (i % 3 === 0) { var l = []; for (var x of h()) l.push(x); return l; }
  if (i % 3 === 1) { var g = h(), a = g.next("a"), b = g.next("b"); return [a === res, b === res, g.return("c")]; }
  for (var y of h()) if (y === 2) break;
  return n;
});
run("bad result", function () { function* f() { yield* { [Symbol.iterator]() { return { next() { return 1; } }; } }; } for (var x of f()); });
run("arrays", function () { function* f() { yield* [1, 2]; yield* "ab"; yield* new Set([3]); return 4; } function* h() { yield yield* f(); } var l = []; for (var x of h()) l.push(x); return l; });
run("replaced next", function (i) {
  var g = count(3), l = [];
  if (i > 40) g.next = function () { return { value: "mine", done: l.length > 1 }; };
  for (var x of g) l.push(x);
  function* h() { yield* g; }
  for (var y of h()) { l.push(y); if (l.length > 4) break; }
  return l;
});
run("captured", function () {
  function* f(n) { for (let i = 0; i < n; i++) { yield () => i++; } }
  var l = [], s = "";
  for (const g of f(4)) l.push(g);
  for (const g of l) { g(); s += g(); }
  return s;
});
run("arguments", function () { function* f(a, b = a + 1, ...c) { yield* arguments; yield [this === undefined || typeof this, a, b, c]; } var l = []; for (var x of f(1, undefined, 3, 4)) l.push(x); return l; });
run("two at once", function () { var a = count(5), b = count(3), l = [], x, y; while (!(x = a.next()).done | !(y = b.next()).done) l.push(x.value, y.value); return l; });
run("the stack", function () {
  function* inner() { yield 1; yield new Error("here").stack.split("\n").slice(1, 6).map(function (s) { return s.trim().split(" (")[0]; }).join("|"); }
  function* outer() { yield* inner(); }
  var last;
  for (var x of outer()) last = x;
  return last;
});
run("too deep", function () {
  function* f() { yield* f(); }
  function* h(n) { if (n) yield* h(n - 1); else yield "bottom"; }
  var r;
  try { for (var x of f()); } catch (e) { r = e.name; }
  for (var y of h(200)) r += " " + y;
  return r;
}, 3);
run("dropped", function (i) { var g = nested(3, i), n = 0; for (var x of g) { n++; break; } return [n, g.next(), g.return(1)]; }, 40);
out.join("\n");

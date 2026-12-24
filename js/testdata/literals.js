// The objects of literals and of new Array(n), of which compiled code takes
// many that were made ahead: each is its own, and as it has to be.
var out = [], kept = [];
function run(name, f, n) {
  var last, all = [];
  for (var i = 0; i < (n || 200); i++) {
    var r;
    try { r = f(i); } catch (e) { r = "threw " + e.name + ": " + e.message; }
    var s = JSON.stringify(r);
    if (s !== last) all.push(i + ":" + s);
    last = s;
  }
  out.push(name + " " + (all.length > 6 ? all.slice(0, 3).concat(all.slice(-3)) : all).join(" "));
}
function shape(o) { return [Object.keys(o).join(), Object.getPrototypeOf(o) === (Array.isArray(o) ? Array.prototype : Object.prototype), Object.isExtensible(o), JSON.stringify(Object.getOwnPropertyDescriptors(o))]; }

run("empty", function (i) { var a = {}, b = {}; a.x = i & 1; b[i & 3] = 1; return [shape(a), shape(b), a !== b]; });
run("two", function (i) { var o = { a: 1, b: "x" }, p = { a: null, b: undefined }; o.c = p; p.a = 4; delete o.b; return [shape(o), shape(p)]; });
run("eight", function (i) { return shape({ a: 1, b: 2.5, c: "s", d: true, e: null, f: undefined, g: [], h: {} }); });
run("nine", function (i) { return shape({ a: 1, b: 2.5, c: "s", d: true, e: null, f: undefined, g: [], h: {}, i: 9 }); });
run("expressions", function (i) { var x = i | 0, y = i / 2, z = i > 100, o = { x, y, z, w: x < y, v: -x, u: x + y }; x = 7; return i % 50 ? 0 : [o, x]; });
run("computed", function (i) { return { ["k" + (i & 1)]: 1, get g() { return 2; }, m() { return 3; }, __proto__: { p: 4 } }; });
run("arrays", function (i) { var a = [], b = [1], c = [1, , 3], d = [a, b, c, "d"]; a.push(i & 1); b.push(2, 3); b[7] = 8; return [shape(a), b, 1 in c, d, a.length, b.length, d.length]; });
run("nine elements", function (i) { return [1, 2, 3, 4, 5, 6, 7, 8, i & 1]; });
run("spread", function (i) { return [...[1, 2], ...{ [Symbol.iterator]: function* () { yield 3; } }, { ...{ a: 1 }, b: 2 }]; });
run("changed", function (i) { var o = { a: 1 }, a = [1]; if (i & 1) { Object.freeze(o); Object.setPrototypeOf(a, null); } else { Object.preventExtensions(a); o.__proto__ = null; } "use strict"; o.a = 2; o.z = 1; a[1] = 2; return [Object.isFrozen(o), "toString" in o, Object.isExtensible(a), a.length, o.z, o.a]; });
run("kept", function (i) { kept.push({ i: i }, [i], {}, [], [i, { i: i }]); return 0; }, 3000);
run("still there", function () { var bad = 0; for (var i = 0; i < 3000; i++) { var o = kept[5 * i], a = kept[5 * i + 1], e = kept[5 * i + 2], f = kept[5 * i + 3], g = kept[5 * i + 4]; if (o.i !== i || a[0] !== i || a.length !== 1 || Object.keys(e).length || f.length || g[1].i !== i || g[0] !== i) bad++; } return [bad, new Set(kept).size]; }, 3);
run("new Array(n)", function (i) { var n = [0, 1, 4, 8, 9, 2.5, -1, "3", 4294967296, undefined][i % 10], a = new Array(n); a[1] = "b"; return [a.length, 0 in a, 1 in a, 2 in a, a.length < 20 && a.join("-"), Object.keys(a)]; });
run("new Array(4)", function (i) { var a = new Array(4), b = new Array(4); a[0] = a[1] = a[2] = a[3] = i & 1; a.push(5); return [a, b, 3 in b, b.indexOf(undefined), b.includes(undefined), b.length]; });
run("new C(n)", function (i) {
  function C(n) { this.n = n; }
  class D extends Array { }
  var c = i < 60 ? Array : i < 120 ? C : i < 150 ? D : Object, o = new c(3);
  return [o instanceof c, o.length, o.n, Object.getPrototypeOf(o) === c.prototype];
});
run("indices of the prototype", function (i) { if (i === 150) Array.prototype[1] = "proto"; var a = new Array(3), b = [1, , 3]; return [a[0] === undefined, a[1], b[1], [][1], ({})[1]]; });
delete Array.prototype[1];
run("eval's variables", function (i) { eval("var x = " + (i & 1)); return [x, typeof hasOwnProperty, typeof toString]; });
out.join("\n");

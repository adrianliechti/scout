// What the compiler takes to hold in loops: which variables are numbers, which
// of them are whole, and which have no value that matters when they begin.
const out = [];
const show = (v) => typeof v === "bigint" ? v + "n" : Object.is(v, -0) ? "-0" : typeof v === "string" ? JSON.stringify(v) : String(v);
const run = (f, ...args) => { try { return show(f(...args)); } catch (e) { return e.name; } };
// each is called with the first arguments until it is compiled, then with others
function each(name, f, usual, ...others) {
  let last;
  for (let i = 0; i < 300; i++) last = run(f, ...usual());
  out.push(name + ": " + last);
  for (let n = 0; n < 3; n++) for (const o of others) out.push(name + " " + n + ": " + run(f, ...o()) + " " + run(f, ...usual()));
}
const list = [10, 11, 12, 13, 14, 15, 16, 17];
list[-1] = "minus one"; list[1.5] = "one and a half"; list[NaN] = "nan"; list[Infinity] = "inf"; list[2 ** 31] = "2^31"; list[2 ** 32] = "2^32"; list[2 ** 53] = "2^53";
const half = { valueOf() { return 0.5; } }, one = { valueOf() { return 1; } };

// a variable that only the test reads before it is written
each("test", function (s) { var x = s, n = 0; for (; x;) { x = 0; if (++n > 3) break; } return n; }, () => ["a"], () => [0], () => [half], () => [""], () => [1n]);
each("test 2", function (s) { var x = s, n = 0; while (x !== 5 && n < 9) { x = n; n++; } return n + ":" + x; }, () => [undefined], () => ["5"], () => [5], () => [one]);
each("do", function (s) { var x = s, n = 0; do { n += x === s ? 1 : 100; x = n; } while (n < 1000); return n; }, () => ["a"], () => [1], () => [half]);

// one that is written in the loop, and read behind it or in the next round
each("after", function (n) { var last; for (var i = 0; i < n; i++) { last = i * 2; } return last; }, () => [9], () => [0], () => [1], () => ["3"]);
each("next", function (n) { var was, r = ""; for (var i = 0; i < n; i++) { if (i > 0) r += was; was = i; } return r; }, () => [6], () => [0], () => [half]);
each("skip", function (n) { var t, r = 0; for (var i = 0; i < n; i++) { if (i & 1) { t = i; continue; } r += t === undefined ? 100 : t; } return r; }, () => [8], () => [1]);
each("inner", function (n) { var j, k, r = 0; for (var i = 0; i < n; i++) { for (j = 0, k = 9; j < k; j++, k--) { var t = j * k; r += t; } } return r + ":" + j + ":" + k + ":" + t; }, () => [5], () => [0], () => [1]);
each("try", function (n) { var t, r = ""; for (var i = 0; i < n; i++) { try { if (i === 3) null.x; t = i; } catch (e) { r += t; } finally { r += t; } } return r; }, () => [6], () => [0], () => [4]);
each("throws", function (n, o) { var t, r = 0; try { for (var i = 0; i < n; i++) { r += t === undefined ? 1 : 0; o[i].x; t = i; } } catch (e) { return t + "," + i + "," + r; } return t; }, () => [3, [1, 2, 3]], () => [3, [1]], () => [3, []]);
each("label", function (n) { var t, r = 0; a: for (var i = 0; i < n; i++) { for (var j = 0; j < n; j++) { if (j === 2) continue a; if (i === 5) break a; t = i * j; r += t; } } return r + ":" + t; }, () => [9], () => [0], () => [2]);
each("switch", function (s) { var t, r = ""; for (var i = 0; i < s.length; i++) { switch (s[i]) { case 1: t = 5; break; case 2: r += t; break; default: t = "x"; } } return r; }, () => [[1, 2, 1, 2]], () => [[2, 1]], () => [[0, 2, 1, 2]]);
each("closure", function (n) { var t, f; for (var i = 0; i < n; i++) { if (i === 1) f = () => t; t = i; } return f ? f() : t; }, () => [5], () => [0], () => [1]);
each("eval", function (n) { var t; for (var i = 0; i < n; i++) { if (i === 2) t = eval("t") + 1; else t = i; } return t; }, () => [3], () => [0]);
each("arguments", function (a, n) { for (var i = 0; i < n; i++) { arguments[0] = "s"; a = i; } return a + ":" + arguments[0]; }, () => [1, 4], () => ["b", 0], () => ["b", 1]);
each("generator", function (n) { function* g() { var t; for (var i = 0; i < n; i++) { yield t; t = i; } } return [...g()].join(); }, () => [4], () => [0]);
each("for in", function (o) { var t, r = ""; for (var k in o) { r += t; t = o[k] * 2; } return r + t; }, () => [{ a: 1, b: 2 }], () => [{}], () => [{ a: "x", b: half }]);

// numbers that index
const at = function (i, d, n) { var r = ""; for (var k = 0; k < n; k++) { r += list[i] + " "; i += d; } return r; };
each("index", at, () => [0, 1, 8], () => [0, 0.5, 8], () => [0.5, 1, 3], () => [-1, 1, 3], () => [-0, 1, 2], () => [1.5, 0, 2], () => [NaN, 1, 2], () => [Infinity, 1, 2],
  () => [2 ** 31 - 1, 1, 3], () => [2 ** 32 - 1, 1, 3], () => [2 ** 53 - 1, 1, 3], () => [-Infinity, 1, 2], () => ["1", 1, 2], () => [half, 1, 3], () => [one, 1, 3], () => [undefined, 1, 2], () => [null, 1, 2], () => [0n, 1n, 2], () => [0n, 1, 2], () => [1e300, 1e300, 3]);
each("scaled", function (m, n) { var r = ""; for (var k = 0; k < n; k++) { var i = k * m; r += list[i] + " " + (i | 0) + " "; } return r; }, () => [2, 5], () => [0.5, 5], () => [-1, 3], () => [Infinity, 3], () => ["1.5", 3], () => [half, 4], () => [2n, 3]);
each("halved", function (i) { var r = ""; while (i >= 1) { r += list[i] + " "; i = i / 2; } return r; }, () => [4], () => [6], () => [3], () => ["6"], () => [Infinity * 0]);
each("rest", function (a, b, n) { var r = ""; for (var k = 0; k < n; k++) { a = a % b; r += list[a] + "," + show(a) + " "; a += 3; } return r; }, () => [7, 5, 5], () => [7, 0, 2], () => [7.5, 3, 3], () => [-6, 3, 3], () => [Infinity, 3, 2], () => [7, Infinity, 2], () => [2 ** 53, 7, 3]);
each("minus", function (i, n) { var r = ""; for (var k = 0; k < n; k++) { i = -i; r += list[i] + "," + show(i) + " "; } return r; }, () => [1, 3], () => [0, 2], () => [1.5, 2], () => [2 ** 31, 2], () => ["1", 2], () => [1n, 2]);
each("typed", function (a, n) { var r = ""; for (var k = 0; k < n; k++) { var i = a[k]; r += list[i] + " "; i -= a[k + 1]; r += list[i] + "," + show(i) + " "; } return r; }, () => [new Int32Array([1, 2, 3, 4]), 3], () => [new Uint32Array([1, 2 ** 32 - 1, 3, 4]), 3], () => [new Float64Array([1, 1.5, NaN, 4]), 3], () => [new Float32Array([-0, 0.5, Infinity, 4]), 3], () => [[1, "2", 1.5, null], 3], () => [new BigInt64Array([1n, 2n, 3n]), 2]);
each("text", function (s, i, d) { var r = 0; for (var k = 0; k < 4; k++) { r = r * 3 + (s.charCodeAt(i) || 7); i += d; } return r; }, () => ["abcdef", 0, 1], () => ["abcdef", 0, 0.5], () => ["abc", 1, 1], () => ["abc", NaN, 1], () => ["abc", -1, 1], () => ["abc", Infinity, -1], () => ["abc", "1", 1]);
each("store", function (i, d, n) { var a = [0, 0, 0, 0]; for (var k = 0; k < n; k++) { a[i] = k + 1; i += d; } return a.join() + Object.keys(a).slice(4); }, () => [0, 1, 4], () => [0, 0.5, 4], () => [3, -1, 5], () => [NaN, 1, 2], () => ["0", 1, 3], () => [-0, 1, 2]);

// that are whole when a loop begins, or were when they were used before
const few = [10, 11, 12, 13, 14, 15, 16, 17, 18, 19];
each("step", function (d, n) { var r = 0, l = few; for (var i = 0, k = 0; k < n; k++) { r = r * 3 + (l[i] === undefined ? 1 : 2); i += d; } return r + ":" + i; }, () => [1, 9], () => [0.5, 9], () => [-0.25, 5], () => ["1", 3], () => [half, 5], () => [NaN, 3]);
each("twice", function (i, d, n) { var r = 0, l = few; for (var k = 0; k < n; k++) { var x = l[i], y = l[i]; r = r * 3 + (x === y ? 1 : 0) + (y === undefined ? 1 : 0); i += d; } return r + ":" + i; }, () => [0, 1, 9], () => [0, 0.5, 9], () => [0.5, 1, 4], () => [1.5, 0.5, 5], () => [NaN, 1, 3], () => [-1, 0.5, 5]);
each("then inside", function (i, d, n) { var r = 0, l = few; for (var k = 0; k < n; k++) { var x = l[i]; for (var j = 0; j < 3; j++) { r = (r * 3 + (l[i] === undefined ? 1 : 2)) % 1000003; } i += d; } return r + ":" + i + ":" + x; }, () => [0, 1, 9], () => [0, 0.5, 9], () => [0.5, 1, 4], () => [1.5, 0.5, 5], () => [NaN, 1, 3], () => [-1, 0.5, 5]);
each("then moved", function (i, d, n) { var r = 0, l = few; for (var k = 0; k < n; k++) { var x = l[i], t = i; for (var j = 0; j < 4; j++) { r = (r * 3 + (l[t] === undefined ? 1 : 2)) % 1000003; t += d; } i++; } return r + ":" + i + ":" + t + ":" + x; }, () => [0, 1, 5], () => [0, 0.5, 5], () => [0.5, 0.5, 4], () => [1, NaN, 3], () => [0, -1, 3]);

// integers of 32 bits, and what is more
each("bits", function (a, b, n) { var h = a | 0; for (var k = 0; k < n; k++) { h = (h << 5) - h + b; h = h ^ (h >>> 3); } return h; }, () => [5, 7, 40], () => [2 ** 40 + 1, 7, 9], () => [5, 0.5, 9], () => [5, NaN, 3], () => [5, "7", 3], () => [5, 7n, 3], () => [half, half, 3]);
each("unsigned", function (a, n) { var r = 0; for (var k = 0; k < n; k++) { a = a >>> 0; r += a; a = ~a; r ^= a; } return r + ":" + a; }, () => [5, 9], () => [-5, 9], () => [2 ** 33 + 0.5, 3], () => [1n, 2]);
each("product", function (a, b, n) { var x = a | 0, y = b | 0; for (var k = 0; k < n; k++) { x = x * y; y = (x + y) | 0; } return show(x) + ":" + y; }, () => [3, 5, 6], () => [2 ** 30, 2 ** 30, 9], () => [0, -5, 1], () => [-1, 2 ** 31, 3]);
each("bigint", function (a, b, n) { for (var k = 0; k < n; k++) { a = (a | b) + b; b = b ^ a; } return typeof a + a; }, () => [3, 5, 6], () => [3n, 5n, 6], () => [3n, 5, 6], () => [-3, 0.5, 6]);

// what is taken for numbers when a loop begins
const sum = function (a, b, n) { var s = 0; for (var k = 0; k < n; k++) { s = s + a * b; b = b - 1; } return s; };
each("sum", sum, () => [2, 3, 5], () => ["2", 3, 5], () => [half, one, 4], () => [undefined, 3, 2], () => [2n, 3n, 1], () => [null, true, 3], () => [Symbol(), 3, 1], () => ["2", 3, 0], () => [Symbol(), 3, 0]);
each("add", function (a, n) { var s = ""; for (var k = 0; k < n; k++) { a = a + 1; } return a; }, () => [2, 5], () => ["2", 3], () => [half, 4], () => [[], 2], () => [undefined, 1], () => ["x", 0]);
each("nested", function (a, b, n) { var s = 0; for (var i = 0; i < n; i++) { for (var j = 0; j < n; j++) { s += a - j; if (j === 1) a = b; } } return s + ":" + a; }, () => [5, 4, 5], () => ["5", 4, 5], () => [5, "4", 5], () => [half, half, 3], () => [5, undefined, 2], () => ["q", "r", 0]);
each("later", function (a, n) { var r = 0; for (var i = 0; i < n; i++) { if (i > 5) r += a - 1; } return r + ":" + a; }, () => [3, 9], () => ["x", 5], () => [{}, 5], () => ["4", 9], () => [undefined, 9]);

// the same values by other ways: a function that is entered again and again
each("ways", function (n) {
  var r = "", a = [0.5, 1, "2", 3, NaN, -1, 1.5];
  function f(i, m) { for (var s = 0, k = 0; k < m; k++) { var j = i + k; s += (list[j] === undefined ? 1 : +list[j] || 2); } return s; }
  for (var q = 0; q < n; q++) r += f(a[q % a.length], q) + " ";
  return r;
}, () => [12], () => [30], () => [1]);

out.join("\n");

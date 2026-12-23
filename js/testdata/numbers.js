// All operations on numbers, on edge cases and random ones: what they result
// in is hashed for each operation. (TestNumbers has V8's hashes.)
var lines = [];
var seed = 12345;
function rnd() { seed = (seed * 16807) % 2147483647; return seed / 2147483647; }
var edge = [0, -0, 1, -1, 0.5, -0.5, 1.5, 2.5, -1.5, -2.5, 0.49999999999999994, NaN, Infinity, -Infinity, 2147483647, 2147483648, -2147483648, -2147483649,
  4294967295, 4294967296, 4294967297, 9007199254740991, 9007199254740992, 9007199254740994, 1e15, 999999999999999, 1000000000000001, 1e16, 12345678901234567, 4503599627370495.5, 4503599627370496.5,
  4611686018427387904, 9223372036854775807, 9223372036854774784, 18446744073709551616, -9223372036854775808, 1e19, 1e20, 1e21, 1.2345e25, 1e300, 5e-324, 1e-7, 123.456, -123.456, 3, 7, 10, 360, 0.1, 6.283185307179586, 1000, 16807];
function num() {
  var r = rnd();
  if (r < 0.3) return edge[Math.floor(rnd() * edge.length)];
  var v = rnd() * Math.pow(2, Math.floor(rnd() * 70));
  if (rnd() < 0.7) v = Math.floor(v);
  return rnd() < 0.3 ? -v : v;
}
function show(v) { return Object.is(v, -0) ? '-0' : String(v); }
var ops = {
  mod: function (a, b) { return a % b; }, shl: function (a, b) { return a << b; }, sar: function (a, b) { return a >> b; }, shr: function (a, b) { return a >>> b; },
  and: function (a, b) { return a & b; }, or: function (a, b) { return a | b; }, xor: function (a, b) { return a ^ b; }, not: function (a) { return ~a; }, neg: function (a) { return -a; },
  add: function (a, b) { return a + b; }, sub: function (a, b) { return a - b; }, mul: function (a, b) { return a * b; }, div: function (a, b) { return a / b; },
  inc: function (a) { return ++a; }, dec: function (a) { return --a; },
  lt: function (a, b) { return a < b; }, le: function (a, b) { return a <= b; }, gt: function (a, b) { return a > b; }, ge: function (a, b) { return a >= b; }, eq: function (a, b) { return a === b; }, eq2: function (a, b) { return a == b; },
  truthy: function (a) { return a ? 1 : 2; }, not2: function (a) { return !a; },
  floor: Math.floor, ceil: Math.ceil, round: Math.round, trunc: Math.trunc, sign: Math.sign, abs: Math.abs, sqrt: Math.sqrt, clz: Math.clz32, imul: Math.imul, fround: Math.fround,
  min: function (a, b) { return Math.min(a, b); }, max: function (a, b) { return Math.max(a, b); }, pow2: function (a) { return Math.pow(a, 2); }, powh: function (a) { return Math.pow(a, 0.5); }, 
  is: Object.is, isInt: Number.isInteger, isSafe: Number.isSafeInteger,
  str: function (a) { return '' + a; }, r2: function (a) { return a.toString(2); }, r16: function (a) { return a.toString(16); }, r36: function (a) { return a.toString(36); }, r7: function (a) { return a.toString(7); },
  fixed: function (a) { return a.toFixed(2); }, prec: function (a) { return a.toPrecision(5); }, exp: function (a) { return a.toExponential(); }, parse: function (a) { return parseInt(a) + '|' + parseFloat(String(a)); },
  arr: function (a) { return ['x', 'y', 'z'][a]; }, obj: function (a) { var o = {}; o[a] = 1; return Object.keys(o)[0]; }, chr: function (a) { return 'hello'.charAt(a) + 'hello'[a] + 'hello'.charCodeAt(a); },
  u8: function (a) { var t = new Uint8Array(1); t[0] = a; return t[0]; }, u8c: function (a) { var t = new Uint8ClampedArray(1); t[0] = a; return t[0]; }, i16: function (a) { var t = new Int16Array(1); t[0] = a; return t[0]; },
  u32: function (a) { var t = new Uint32Array(1); t[0] = a; return t[0]; }, slice: function (a, b) { return 'hello world'.slice(a, b) + '|' + 'hello world'.substring(a, b) + '|' + [1, 2, 3, 4].slice(a, b); },
};
var N = 1500;
for (var name in ops) {
  var f = ops[name], h = 0;
  for (var i = 0; i < N; i++) {
    var a = i < edge.length ? edge[i] : num(), b = num();
    var t = show(a) + ' ' + show(b) + ' = ' + show(f(a, b));
    for (var j = 0; j < t.length; j++) h = (h * 31 + t.charCodeAt(j)) | 0;
  }
  lines.push(name + ' ' + h);
}
lines.join('\n');

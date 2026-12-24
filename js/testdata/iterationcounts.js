const out = [], print = (...a) => { out.push(a.map(String).join(" ")); };
const m = new Map(), s = new Set(); for (let i = 0; i < 300; i++) { m.set(i, "v" + i); s.add(i * 2); }
function pairs(m) { let a = 0, b = ""; for (const [k, v] of m) { a += k; b = v; } return a + b; }
function set(s) { let a = 0; for (const v of s) a += v; return a; }
function three(m) { let a = 0; for (const [k, v, z] of m) { a += k; if (z !== undefined) print("bad"); } return a; }
function one(m) { let a = 0; for (const [k] of m) a += k; return a; }
function arrs(l) { let a = 0; for (const [x, y = 3, z] of l) a += x + y + (z || 0); return a; }
function del(m) { const c = new Map(m); let n = 0; for (const [k, v] of c) { n += k; c.delete(k); c.delete(k + 1); if (k == 100) c.set(1000, "x"); } return n + ":" + c.size; }
function delset(m) { const c = new Set(m); let n = 0; for (const k of c) { n += k; c.delete(k); c.delete(k - 2); if (k % 100 == 0 && k < 900) c.add(k + 1000 + n % 7); } return n + ":" + c.size; }
function inner(m) { let n = 0; for (const [k, v] of m) { if (k > 20) break; for (const [a, b] of m) { if (a > 3) break; n += a * k; } } return n; }
function thrower(m) { let n = 0; try { for (const [k, v] of m) { n += k; if (k == 50) throw v; } } catch (e) { return n + e; } }
function swaps(a) { for (let i = 0, j = a.length - 1; i < j; i++, j--) [a[i], a[j]] = [a[j], a[i]]; return a.join(); }
function gcd(a, b) { while (b) [a, b] = [b, a % b]; return a; }
function rot(a, b, c) { for (let i = 0; i < 10; i++) [a, b, c] = [c, a, b]; return a + "," + b + "," + c; }
function member(o) { [o.x, o.y] = [o.y, o.x]; return o.x * 10 + o.y; }
function dflt(a) { let [x = 1, y = "d", , w = null] = a; return [x, y, w].join(); }
function nested(a) { let n = 0; for (const [[p, q], r] of a) n += p * q + r; return n; }
function mix(l) { const r = []; for (const x of l) { let q = 0; for (const [k, v] of x) q += k; r.push(q); } return r.join(); }
function fib(n) { let [a, b] = [0, 1]; for (let i = 0; i < n; i++) [a, b] = [b, a + b]; return a; }
function kv(m) { let n = 0; for (const k of m.keys()) n += k; for (const v of m.values()) n += v.length; return n; }
function vals(m) { const r = []; for (const e of m) { r.push(e); if (r.length > 2) return r.join("|"); } }
const list = []; for (let i = 0; i < 100; i++) list.push(i % 3 ? [i, i + 1] : i % 2 ? [i] : [i, undefined, 4]);
const nest = []; for (let i = 0; i < 100; i++) nest.push([[i, 2], i]);
for (let r = 0; r < 400; r++) {
  const out = [pairs(m), set(s), three(m), one(m), arrs(list), del(m), delset(s), inner(m), thrower(m), swaps([1, 2, 3, 4, 5]), gcd(1071, 462), rot(1, 2, 3), member({ x: 1, y: 2 }),
    dflt([]), dflt([5, 6, 7, 8]), dflt([, 6, 7]), nested(nest), mix([m, new Map([[1, 2]]), new Map(), [[5, 6]]]), fib(50), kv(m), vals(m), pairs(new Map([[1, 2]]))].join(";");
  if (r == 0) globalThis.first = out, print(out); else if (out !== first) { print(r, out); break; }
}
print("done");
const big = new Map(); for (let i = 0; i < 1000; i++) big.set({ i }, [i]);
let t = 0; for (let r = 0; r < 300; r++) { for (const [k, v] of big) { t += k.i + v[0]; const o = [v, k]; const [a, b] = o; t += a[0] + b.i; } }
print(t);
out.join("\n");

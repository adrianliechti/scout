const out = [], print = (...a) => { out.push(a.map(String).join(" ")); };
const show = v => Object.is(v, -0) ? "-0" : typeof v === "string" ? JSON.stringify(v.length > 30 ? v.length + v.slice(0, 9) : v) : typeof v === "symbol" ? v.toString() : typeof v === "bigint" ? v + "n" : typeof v === "object" && v ? "{" + v.id + "}" : String(v);
const sym = Symbol("s"), objs = []; for (let i = 0; i < 40; i++) objs.push({ id: i });
const long = "x".repeat(70), fresh = s => (s + "!").slice(0, -1), rope = s => s.slice(0, s.length >> 1) + s.slice(s.length >> 1);
const get = (m, k) => m.get(k), has = (m, k) => m.has(k), set = (m, k, v) => m.set(k, v), add = (s, k) => s.add(k), hasS = (s, k) => s.has(k), del = (m, k) => m.delete(k), both = (m, k) => m.has(k) ? m.get(k) : "none", count = (m, k) => m.set(k, (m.get(k) || 0) + 1);
const kinds = [0, -0, NaN, 1, 1.5, -1, 2 ** 31, 2 ** 53, Infinity, -Infinity, 5e-324, 1e-310, "", "a", "0", "NaN", "gr\u00fc\u00dfe", "\u20ac", long, long + "y", "k" + 1, true, false, null, undefined, sym, Symbol.iterator, 1n, 0n, -1n, 2n ** 70n, objs[0], objs[1], print];
const more = [() => fresh("a"), () => fresh(long), () => rope(long + "y"), () => rope("gr\u00fc\u00dfe"), () => fresh("k1"), () => -0, () => 0 / 0, () => 1 / 2 + 1, () => 2n ** 70n, () => BigInt(1), () => "k" + 1, () => ({ id: 9 }), () => fresh("absent"), () => 77, () => Symbol("s")];
for (let round = 0; round < 3; round++) {
  const m = new Map(), s = new Set();
  for (let i = 0; i < kinds.length; i++) { const k = kinds[i]; if (set(m, k, "v" + i) !== m) print("not this"); if (add(s, k) !== s) print("not this"); }
  for (let n = 0; n < 60; n++) for (const k of kinds) if (!has(m, k) || !hasS(s, k) || both(m, k) !== get(m, k)) { print("lost", show(k)); n = 99; }
  print(m.size, s.size, kinds.map(k => show(get(m, k))).join(), more.map(f => show(get(m, f())) + has(m, f()) + hasS(s, f()) + show(both(m, f()))).join());
  for (let n = 0; n < 20; n++) for (const f of more) { const k = f(); count(m, k); count(m, k); add(s, k); add(s, f()); }
  print(m.size, s.size, more.map(f => show(get(m, f()))).join(), [...m].slice(0, 45).map(([k, v]) => show(k) + ":" + show(v)).join(), [...s].slice(0, 45).map(show).join());
  for (const k of kinds) if (typeof k !== "number") print(show(k), del(m, k), del(m, k), del(s, k), has(m, k), show(get(m, k)), m.size, s.size);
  print([...m.keys()].map(show).join().length, [...s].map(show).join().length);
}
// growing and shrinking, with loops at several places meanwhile
function churn(n, step) {
  const m = new Map(), its = []; let sum = 0;
  for (let i = 0; i < n; i++) {
    m.set(i, i * 2); if (i % 3 == 0) m.delete(i - step); if (i % 50 == 7) its.push(m.entries());
    if (i % 10 == 0) for (const it of its) { const r = it.next(); if (!r.done) sum = (sum * 31 + r.value[0] + r.value[1]) % 1e9; }
  }
  for (const it of its) for (const [k, v] of it) sum = (sum * 31 + k * v) % 1e9;
  let left = 0; for (const [k, v] of m) left = (left * 7 + k) % 1e9; for (let i = 0; i < n; i++) if (m.has(i)) left = (left + m.get(i)) % 1e9;
  return [sum, left, m.size].join();
}
for (let i = 0; i < 6; i++) print(churn(1000, 1), churn(1000, 40), churn(300, 0), churn(7, 2));
function drain(n) { const s = new Set(); let got = 0, i = 0; s.add(0); for (const x of s) { got += x; s.delete(x); if (i++ < n) { s.add(x + 1); s.add(x + 2); } } return got + ":" + s.size; }
function clears(n) { const m = new Map(); let r = ""; for (let i = 0; i < n; i++) m.set(i, i); let i = 0; for (const [k] of m) { r += k; if (++i == 3) m.clear(); if (i < 6) { m.set(k + 100, 1); m.set(k + 200, 1); } } return r + ":" + m.size; }
function worklist(n) { const s = new Set([1]); let c = 0; for (const x of s) { c += x; if (x < n) { s.add(x + 1); s.add(x * 2); s.add(x); } } return c + ":" + s.size; }
function lru(n, cap) { const m = new Map(); let h = 0; for (let i = 0; i < n; i++) { const k = (i * 7919 + (i >> 3)) % (cap * 2); if (m.has(k)) { const v = m.get(k); m.delete(k); m.set(k, v + 1); h++; } else { if (m.size >= cap) m.delete(m.keys().next().value); m.set(k, i); } } let t = 0; for (const [k, v] of m) t = (t * 13 + k + v) % 1e9; return h + ":" + t + ":" + m.size; }
for (let i = 0; i < 40; i++) { const r = [drain(300), clears(20), worklist(500), lru(2000, 50), lru(100, 3)].join(" "); if (i % 13 == 0) print(r); }
function words(text) { const m = new Map(); for (const w of text.split(" ")) m.set(w, (m.get(w) || 0) + 1); let r = []; for (const [w, n] of m) r.push(w + n); return r.sort().join(); }
const text = []; for (let i = 0; i < 500; i++) text.push("w" + (i * i) % 37, i % 5 ? "the" : "th\u00e9"); for (let i = 0; i < 20; i++) words(text.join(" ")); print(words(text.join(" ")));
// receivers that are none, and functions that are others
const tell = f => { try { return show(f()); } catch (e) { return e.name + ": " + e.message; } };
for (let i = 0; i < 2; i++) for (const o of [new Set([1]), new Map([[1, 2]]), new WeakMap(), {}, null, 5, "s", Map.prototype, new (class Own extends Map { get(k) { return "own " + super.get(k); } })([[1, 3]]), { get: k => "o" + k, has: () => "h", set: (a, b) => a + b, add: k => k }])
  print(tell(() => get(o, 1)), tell(() => has(o, 1)), tell(() => set(o, 1, 4) === o), tell(() => add(o, 1) === o), tell(() => hasS(o, 1)));
const has0 = Map.prototype.has; Map.prototype.has = function (k) { return "patched " + has0.call(this, k); }; print(has(new Map([[1, 1]]), 1), both(new Map([[1, 1]]), 1)); Map.prototype.has = has0; print(has(new Map([[1, 1]]), 1));
{ const m = new Map(); m.set(); m.set(1); print([...m].map(e => e.map(show)).join(";"), m.get(), m.has(), has(m), get(m)); const s = new Set(); s.add(); print([...s].map(show), s.has(), Object.is([...new Set([-0]).entries()][0][1], 0), Object.is([...new Set([-0])][0], 0), Object.is([...new Map([[-0, -0]])][0][1], -0)); for (const x of new Set([-0])) print(show(x)); }
// two maps with the same keys, and a value that is stored between lookups of one key
function twice(a, b, k) { const x = a.get(k); b.set(k, "new"); const y = a.get(k), z = b.get(k); a.set(k, x + 1); return [x, y, z, a.get(k), a.has(k), b.size].join(); }
{ const a = new Map([["p", 1]]), b = new Map(); let r; for (let i = 0; i < 300; i++) r = twice(a, b, "p"); print(r, twice(a, a, "p"), twice(b, b, "q")); }
function loops(m, n) { let c = 0; for (let i = 0; i < n; i++) { if (m.has(5)) c += m.get(5); if (i == n - 2) m.set(5, 1000); if (i == n - 1) m.delete(5); c += m.has(5) ? 1 : 0; } return c + ":" + m.size; }
{ let r; for (let i = 0; i < 200; i++) r = loops(new Map([[5, i]]), 20); print(r); }
{ const m = new Map(); for (let i = 0; i < 70000; i++) { m.set({ i }, i); m.set("s" + i, { i }); } let t = 0; for (const [k, v] of m) t += typeof k === "string" ? v.i : k.i - v; for (let i = 0; i < 70000; i += 7) t += m.get("s" + i).i; print(m.size, t); }
out.join("\n");

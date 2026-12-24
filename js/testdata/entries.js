// a pattern's loop that ends in one way, then one whose entries are kept, taking its record
const m = new Map(); for (let i = 0; i < 5; i++) m.set(i, i * 2);
function pattern(m, stop) { let t = 0; for (const [k, v] of m) { t += k + v; if (k === stop) m.set("x" + t, 1), m.delete("x" + t); } return t; }
function kept(m, odd) { const all = []; for (const e of m) { all.push(e); if (odd && e[0] === 1) m.delete(4), m.set(4, 8); } return all; }
function spreadOf(m) { return [...m]; }
let bad = 0, first = "";
for (let i = 0; i < 6000; i++) {
  pattern(m, i % 7); if (i % 3 == 0) for (const [k] of m) { if (k > 2) break; }
  for (const l of [kept(m, i % 5 == 0), spreadOf(m), [...m.entries()]]) { const s = l.map(e => e.join(":")).join(); if (new Set(l).size !== l.length || s !== "0:0,1:2,2:4,3:6,4:8") { bad++; first ||= i + " " + s; } }
}
"bad: " + bad + first;

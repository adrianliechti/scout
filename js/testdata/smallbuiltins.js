const out = [], print = (...a) => { out.push(a.map(String).join(" ")); };
const show = v => typeof v === "string" ? JSON.stringify(v) : Object.is(v, -0) ? "-0" : String(v);
const tell = f => { try { return show(f()); } catch (e) { return e instanceof Error ? e.name + ": " + e.message : "thrown " + String(e); } };
const log = []; const num = n => ({ valueOf() { log.push("v" + n); return n; }, toString() { log.push("s" + n); return "" + n; } });
const args = [0, 1, 2, 3, 4, -1, -3, -4, 1.5, -1.5, -0, NaN, Infinity, -Infinity, 2 ** 31, 2 ** 32 + 1, "1", "x", "", null, undefined, true, 5n, Symbol.iterator, num(1), num(-1), [2], {}];
// f is called with each of them, cold and after it was called often with one
function all(name, f, x, extra = []) {
  const g = n => { let t; for (let i = 0; i < n; i++) t = f(x, 1); return t; };
  const cold = args.map(a => tell(() => f(x, a))); for (let i = 0; i < 300; i++) g(20);
  const hot = args.map(a => { const r = tell(() => { let t; for (let i = 0; i < 3; i++) t = f(x, a); return t; }); g(20); return r; });
  print(name, cold.join(" "), cold.join() === hot.join() ? "" : "hot: " + hot.join(" "), log.splice(0).join().length);
}
const strings = ["abc", "", "a\u00e9\u20ac\u{1f600}z", "x".repeat(3) + "\u{1f600}".repeat(2), new String("boxed"), ("ab" + Date.length).concat("cd".repeat(20))];
for (const s of strings) {
  all("charAt", (s, i) => s.charAt(i), s); all("at", (s, i) => s.at(i), s); all("[]", (s, i) => s[i], s); all("codePointAt", (s, i) => s.codePointAt(i), s); all("charCodeAt", (s, i) => s.charCodeAt(i), s);
}
const lists = [[1, 2, 3], [], [1, , 3], ["1", 1, true, null, undefined, NaN, -0], [NaN], Array.from({ length: 20 }, (_, i) => i % 7), [1.5, 2, -0], [5n, "x", Symbol.iterator], { length: 3, 0: 1, 2: undefined }, "123", new Proxy([1, 2], {})];
for (const l of lists) {
  const { at, indexOf, includes } = Array.prototype;
  all("array at", (l, i) => at.call(l, i), l); all("indexOf", (l, x) => indexOf.call(l, x), l); all("indexOf from", (l, x) => indexOf.call(l, l[1], x), l);
  all("includes", (l, x) => includes.call(l, x), l); all("includes from", (l, x) => includes.call(l, l[0], x), l);
}
all("parseInt", (s, x) => parseInt(x), 0); all("parseInt 10", (s, x) => parseInt(x, 10), 0); all("parseInt radix", (s, x) => parseInt("101z", x), 0); all("parseInt number radix", (s, x) => parseInt(12, x), 0);
for (const s of ["12px", " 42", "0x1f", "-0", "1e3", ".5", 1e21, 1e-7, -5.9, 123456789012]) print("parseInt", s, show(parseInt(s)), show(parseInt(s, 10)), show(parseInt(s, 16)), show(parseInt(s, 36)));
// what is no string or array at all
for (const f of [String.prototype.charAt, String.prototype.at, String.prototype.codePointAt, Array.prototype.at, Array.prototype.indexOf, Array.prototype.includes]) {
  print(f.name, f.length, String(f), [undefined, null, 12, true, { toString: () => "own", length: 2, 0: 1 }, [1, 2]].map(t => tell(() => f.call(t, 1))).join(" "), tell(() => new f()), "prototype" in f, Object.getOwnPropertyNames(f));
}
print(parseInt.length, parseInt.name, Number.parseInt === parseInt, tell(() => new parseInt("1")));
// the order of what is observable
{ const seen = []; const p = new Proxy({ length: 2, 0: "a", 1: "b" }, { get(o, k) { seen.push("get " + String(k)); return o[k]; }, has(o, k) { seen.push("has " + String(k)); return k in o; } });
  const from = { valueOf() { seen.push("from"); return 0; } };
  for (const f of ["at", "indexOf", "includes"]) { print(f, tell(() => Array.prototype[f].call(p, f === "at" ? from : "b", from)), seen.splice(0)); print(f, tell(() => Array.prototype[f].call(p, f === "at" ? 1 : "b")), seen.splice(0)); } }
{ const a = [1, 2, 3], x = { valueOf() { a.length = 0; return 1; } }; print(a.at(x), a.indexOf(2, { valueOf() { a.push(5, 2); return 0; } })); }
// texts as scanners go through them
function scan(s) { let t = 0; const seen = {}; for (let i = 0; i < s.length; i++) { const c = s[i]; if (c === "a" || c >= "0" && c <= "9") t++; else if (s.charAt(i) !== c || s.at(i) !== c || s.at(i - s.length) !== c) t += 1000; seen[c] = (seen[c] || 0) + s.codePointAt(i); } return t + JSON.stringify(seen); }
for (const s of ["a1b2c3 ".repeat(9), "a\u20ac\u{1f600}\u00ff1", "a" + "b".repeat(30)]) { let r; for (let i = 0; i < 300; i++) r = scan(s); print(r, scan(s + "\u{1f600}\ud800x")); }
{ const e = tell(() => { "abc".charAt({ valueOf() { throw new Error("at"); } }); }); print(e); try { [1].at({ valueOf() { throw new Error("at"); } }); } catch (e) { print(e.stack.split("\n").slice(2, 3).join().trim()); } try { "a".charAt({ valueOf() { throw new Error("at"); } }); } catch (e) { print(e.stack.split("\n").slice(2, 3).join().trim()); } }
print(Object.getOwnPropertyNames(Array.prototype).slice(0, 12), Object.getOwnPropertyNames(String.prototype).slice(0, 16));
out.join("\n");

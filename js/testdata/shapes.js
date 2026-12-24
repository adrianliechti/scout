// Objects with many properties, dictionaries that settle, and own getters:
// what inline caches know of them must follow every change.
const out = [];
const names = Array.from({ length: 200 }, (_, i) => "p" + i);

// classes with more properties than a dictionary would begin with
const Big = new Function("n", names.slice(0, 100).map((p, i) => `this.${p} = n + ${i};`).join("\n"));
const Huge = new Function("n", names.map((p, i) => `this.${p} = n + ${i};`).join("\n"));
const literal = new Function("n", "return {" + names.slice(0, 90).map((p, i) => `${p}: n + ${i}`).join(", ") + "}");
const sum = new Function("o", "return o.p0 + o.p31 + o.p32 + o.p33 + o.p64 + o.p89");
function all(o) { let s = 0; for (const k in o) s = (s * 31 + o[k]) % 1000003; return s; }
for (let n = 0; n < 200; n++) {
  const a = new Big(n), b = new Huge(n), c = literal(n);
  const s = [sum(a), sum(b), sum(c)];
  if (n % 40 === 0) out.push(s.join(), all(a), all(b), all(c), Object.keys(a).length, Object.keys(b).length);
}

// two that part ways, and one that has a computed name added
{
  const a = new Big(1), b = new Big(1), c = new Big(1);
  a.x = 1; b.y = 2; c["z" + 1] = 3; c["z" + 2] = 4;
  a.y = 5; b.x = 6;
  out.push([a.x, a.y, b.x, b.y, c.z1, c.z2, a.z1, b.z1, c.x, c.y].join());
  out.push(Object.keys(a).slice(-3).join(), Object.keys(b).slice(-3).join(), Object.keys(c).slice(-3).join());
  out.push("p99" in a, "p100" in a, a.hasOwnProperty("y"), c.hasOwnProperty("y"));
}

// deleting from them, and adding again
{
  const o = new Big(7);
  const at = (o, k) => o[k];
  for (let i = 0; i < 100; i += 3) delete o["p" + i];
  out.push(o.p0, o.p1, o.p98, o.p99, Object.keys(o).length);
  for (let i = 99; i >= 60; i--) delete o["p" + i];
  o.p99 = "again"; o.q = "new"; o.p0 = "first";
  out.push(Object.keys(o).join(), at(o, "p99"), at(o, "q"), at(o, "p0"), at(o, "p98"));
  for (let round = 0; round < 40; round++) {
    for (let i = 0; i < 60; i++) o["r" + i] = round * i;
    for (let i = 0; i < 60; i++) if (i % 7 !== round % 7) delete o["r" + i];
  }
  out.push(Object.keys(o).join(), all(new Big(1)));
}

// a dictionary that changes often, and then does not
{
  const d = {}, read = o => o.a, miss = o => o.none;
  d.a = 0;
  for (let i = 0; i < 120; i++) {
    d["k" + i] = i; if (i % 2) delete d["k" + (i - 1)];
    d.a = i;
    if (read(d) !== i || miss(d) !== undefined) out.push("wrong at " + i);
  }
  let s = 0;
  for (let i = 0; i < 1000; i++) s += read(d) + (miss(d) === undefined ? 1 : 0);
  delete d.a; out.push(s, read(d));
  d.none = "there"; out.push(miss(d));
  d.a = "back"; out.push(read(d));
  for (let i = 0; i < 500; i++) { s += miss(d).length; if (i === 300) d.none = "longer than that"; }
  out.push(s);
  Object.setPrototypeOf(d, { other: 1 }); delete d.none; out.push(miss(d));
  Object.getPrototypeOf(d).none = "inherited"; out.push(miss(d));
}

// getters of the object itself
{
  let v = 1, calls = 0;
  const m = {};
  Object.defineProperty(m, "live", { enumerable: true, configurable: true, get() { calls++; return this === m ? v : "other this"; } });
  Object.defineProperty(m, "f", { enumerable: true, configurable: true, get: () => x => x + v });
  const live = o => o.live, call = o => o.f(1);
  let s = 0;
  for (let i = 0; i < 300; i++) { v = i; s += live(m) + call(m); }
  out.push(s, calls);
  const heir = Object.create(m); out.push(live(heir), call(heir), live(m));
  Object.defineProperty(m, "live", { get: () => "changed" }); out.push(live(m));
  for (let i = 0; i < 20; i++) live(m);
  Object.defineProperty(m, "live", { value: "data" }); out.push(live(m), live(heir));
  delete m.live; out.push(live(m), live(heir));
  m.live = "plain"; out.push(live(m), live(heir));
  Object.defineProperty(m, "live", { set() {} }); out.push(live(m));
  for (let i = 0; i < 20; i++) live(m);
  Object.defineProperty(m, "live", { get() { throw new Error("no"); } });
  try { live(m); } catch (e) { out.push(e.message); }
  Object.setPrototypeOf(m, { live: "from the prototype" }); delete m.live; out.push(live(m));
}

// many objects of a kind that have a getter each
{
  const make = i => ({ i, get twice() { return this.i * 2; }, set twice(v) { this.i = v; } });
  const l = Array.from({ length: 30 }, (_, i) => make(i));
  let s = 0;
  for (let round = 0; round < 20; round++) for (const o of l) { s += o.twice; o.twice = o.i + 1; }
  Object.freeze(l[3]); l[3].i = 1000; s += l[3].twice;
  out.push(s, Object.keys(l[5]).join(), JSON.stringify(l[3]));
}
out.join("\n");

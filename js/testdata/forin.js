(() => {
let s = 12345; const rnd = () => (s = (s * 1103515245 + 12345) & 0x7fffffff) / 0x7fffffff, pick = (a) => a[Math.floor(rnd() * a.length)];
const names = ['a', 'b', 'c', 'd', 'e', '0', '1', '7', '4294967295', 'length', 'x1', 'x2'];
const fill = (o, n) => { for (let i = Math.floor(rnd() * n); i > 0; i--) { const k = pick(names); const own = Object.getOwnPropertyDescriptor(o, k); if (own && !own.configurable) continue; if (rnd() < .3 && !(k >= 0)) Object.defineProperty(o, k, { value: i, enumerable: false, configurable: true, writable: true }); else if (rnd() < .2) Object.defineProperty(o, k, { get() { return 1 }, enumerable: true, configurable: true }); else o[k] = i; } if (rnd() < .2) o[Symbol('s')] = 1; return o; };
const out = [];
for (let t = 0; t < 400; t++) {
  s = t * 7919 + 1; let o = null; const chain = [];
  for (let d = 1 + Math.floor(rnd() * 3); d > 0; d--) {
    let p = rnd() < .2 ? [] : rnd() < .1 ? new String('hi') : {};
    if (o) Object.setPrototypeOf(p, o); fill(p, 7);
    if (rnd() < .1) for (let i = 0; i < 40; i++) p['m' + i] = i; // dictionary mode
   
    chain.push(o = p);
  }
  const seen = [], change = rnd() < .5; let n = 0;
  for (const k in o) {
    seen.push(k);
    if (change && n++ < 3) {
      const own = Object.keys(o).filter((x) => !seen.includes(x)); // one to come, that no prototype has
      const x = pick(own.length ? own : ['none']);
      if (chain.slice(0, -1).every((p) => !(x in p))) delete o[x];
      if (rnd() < .5) o['new' + n] = 1;
    }
  }
  out.push(t + ': ' + seen.join());
}
return out.join('\n');
})()

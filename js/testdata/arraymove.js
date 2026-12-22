(() => {
let s = 1; const rnd = (n) => (s = (s * 1103515245 + 12345) & 0x7fffffff) % n, out = [];
const show = (a) => { let r = a.length + ':'; for (let i = 0; i < a.length; i++) r += i in a ? (a[i] === undefined ? 'u' : a[i]) + ',' : '_,'; return r + Object.keys(a).filter((k) => !(k >= 0)) };
class Sub extends Array {}
for (let t = 0; t < 300; t++) {
  s = t * 7919 + 1;
  let a = t % 11 == 0 ? new Sub() : []; const n = rnd(12); for (let i = 0; i < n; i++) a[i] = i; if (rnd(4) == 0) { delete a[rnd(n + 1)]; a.length += rnd(3) }
  if (t % 13 == 0) Object.freeze(a); else if (t % 17 == 0) Object.preventExtensions(a); else if (t % 19 == 0) Object.defineProperty(a, 'length', { writable: false }); else if (t % 23 == 0) Object.setPrototypeOf(a, Object.assign(Object.create(Array.prototype), { 3: 'p' })); else if (t % 29 == 0) a = { length: n, ...a, __proto__: Array.prototype };
  const log = [];
  for (let i = 0; i < 8; i++) {
    const items = Array.from({ length: rnd(4) }, (_, j) => 'n' + i + j); let r;
    try {
      switch (rnd(6)) {
      case 0: r = a.shift(); break;
      case 1: r = a.unshift(...items); break;
      case 2: r = a.splice(rnd(8) - 2, rnd(5), ...items); break;
      case 3: r = a.splice(rnd(8) - 2); break;
      case 4: r = a.push(...items); break;
      case 5: r = a.splice({ valueOf() { a.push('v'); return 1 } }, 1, 'w'); break;
      }
      log.push(Array.isArray(r) ? r.constructor.name + show(r) : r);
    } catch (e) { log.push(e.name) }
    log.push(show(a));
  }
  out.push(t + ' ' + log.join(' '));
}
return out.join('\n');
})()

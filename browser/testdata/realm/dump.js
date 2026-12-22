// Lists every object that a script reaches from the global object through
// data properties, accessors' functions and prototypes: its own keys in
// order with their attributes and values. Run by TestLazyRealm.
(function () {
  const seen = new Map(), out = [], queue = [];
  const named = (k) => (typeof k === 'symbol' ? '@' + k.description : k);
  const show = (v, path) => {
    if (v === null || typeof v !== 'object' && typeof v !== 'function') return typeof v === 'symbol' ? 'symbol' : typeof v === 'number' ? 'number' : JSON.stringify(v) || String(v);
    if (seen.has(v)) return '->' + seen.get(v);
    seen.set(v, path);
    queue.push([v, path]);
    return typeof v;
  };
  show(globalThis, '');
  while (queue.length) {
    const [o, path] = queue.shift();
    if (path.split('.').length > 7) continue;
    const proto = Object.getPrototypeOf(o);
    out.push(`${path} : ${show(proto, path + '.<proto>')}${Object.isExtensible(o) ? '' : ' fixed'}${typeof o === 'function' ? ' ' + Function.prototype.toString.call(o) : ''}`);
    for (const k of Reflect.ownKeys(o)) {
      const d = Object.getOwnPropertyDescriptor(o, k), p = path + '.' + named(k);
      const flags = (d.writable ? 'w' : '') + (d.enumerable ? 'e' : '') + (d.configurable ? 'c' : '');
      out.push(`${p} ${flags} ${'value' in d ? show(d.value, p) : `${show(d.get, p + '.<get>')} ${show(d.set, p + '.<set>')}`}`);
    }
  }
  return out.join('\n');
})()

// Where a line may be broken: between any two of some characters, and in
// words made of them with word-break, line-break and a language.
(() => {
  const C = [];
  for (let i = 33; i < 127; i++) C.push(String.fromCharCode(i));
  C.push(...'é–—…«»’”“\u00a0•·€°¿¡漢かっ。、（！：々');
  const out = ['     ' + C.join('')];
  const heights = (cls, words) => {
    const h = document.createElement('div'), els = [];
    for (const w of words) {
      const e = document.createElement('i');
      e.textContent = w;
      els.push(e);
    }
    h.append(...els);
    const st = document.createElement('style');
    st.textContent = 'i { display: block; font-style: normal; }';
    h.className = cls;
    document.body.append(st, h);
    const r = els.map(e => Math.round(e.offsetHeight / 12));
    h.remove();
    st.remove();
    return r;
  };
  for (const [pre, post] of [['', ''], ['x', 'x'], ['1', '1']]) {
    const hs = heights('', C.flatMap(a => C.map(b => pre + a + b + post)));
    C.forEach((a, i) => out.push(`${pre}${a}.${post} `.padEnd(5) + hs.slice(i * C.length, (i + 1) * C.length).join('')));
  }
  // (a generator of its own, the same everywhere)
  let seed = 7;
  const rnd = n => (seed = (seed * 48271) % 2147483647) % n;
  const words = [];
  for (let i = 0; i < 60; i++) {
    let w = '';
    for (let k = 3 + rnd(8); k > 0; k--) w += rnd(3) ? C[94 + rnd(C.length - 94)] : C[rnd(94)];
    words.push(w);
  }
  const r = document.createRange();
  for (const [cls, lang] of [['', ''], ['', 'ja'], ['', 'zh'], ['ba', ''], ['ka', ''], ['lo', ''], ['lo', 'ja'], ['st', 'ja'], ['an', '']]) {
    out.push(`${cls || '-'} ${lang || '-'}`);
    for (const w of words) {
      const d = document.createElement('div');
      d.className = cls;
      d.lang = lang;
      d.textContent = w;
      document.body.append(d);
      let s = '', last = null;
      for (let i = 0; i < w.length; i++) {
        r.setStart(d.firstChild, i);
        r.setEnd(d.firstChild, i + 1);
        const q = r.getBoundingClientRect();
        if (last != null && q.top > last + 6) s += '|';
        last = q.top;
        s += w[i];
      }
      out.push('  ' + s);
      d.remove();
    }
  }
  return out.join('\n');
})()

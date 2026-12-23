// Where words that overflow their lines are broken, in and between
// elements, and the widths that gives their blocks.
(() => {
  const T = [
    'Donaudampf', 'an Donau und', 'mm', 'x<b>mm</b>y', 'fi ffi', 'A V', 'AVV', 'x<b class=p>yy</b>z',
    '<span class=o>Do</span>nau', 'Do<span class=o>nau</span>', 'ab<i class=i></i>cd', 'e\u0301e\u0301', '👍🏽👍🏽',
    'nau-e', '&nbsp;&nbsp;a', '漢字', 'a\u200bb', '<span class=n>Donau</span>a', 'مرحبا', 'Do.', '(D)',
  ];
  const out = [];
  for (const c of ['a', 'w', 'b']) {
    for (const t of T) {
      const d = document.createElement('div');
      d.className = c;
      d.innerHTML = t;
      document.body.append(d);
      d.style.width = 'min-content';
      const min = d.getBoundingClientRect();
      const mw = min.width, h = min.height;
      d.style.width = 'max-content';
      const max = d.getBoundingClientRect().width;
      const at = [];
      for (const w of [0, 15, 25, 30, 45, 60]) {
        d.style.width = w + 'px';
        const o = d.getBoundingClientRect(), r = document.createRange();
        let s = '', last = null;
        const walk = n => {
          for (const c of n.childNodes) {
            if (c.nodeType != 3) { walk(c); continue; }
            for (let i = 0, n; i < c.data.length; i += n) {
              n = c.data.codePointAt(i) > 0xffff ? 2 : 1;
              if (c.data[i] == ' ') continue;
              r.setStart(c, i);
              r.setEnd(c, i + n);
              const q = [...r.getClientRects()].pop();
              if (!q) continue;
              const line = Math.round((q.top - o.top) / 20);
              if (last != null && line > last) s += '|';
              last = line;
              s += c.data.slice(i, i + n);
            }
          }
        };
        walk(d);
        at.push(w + ':' + s);
      }
      out.push(`${c} ${t}: min ${mw.toFixed(0)} h${h} max ${max.toFixed(1)}  ${at.join('  ')}`);
      d.remove();
    }
  }
  return out.join('\n');
})()

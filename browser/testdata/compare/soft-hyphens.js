// Lines broken at soft hyphens: the characters of every line with their
// place, and the widths the hyphen gives the block.
(() => {
  const T = [
    ['', 'Donau&shy;dampf&shy;schiff'],
    ['', 'an Donau&shy;dampf&shy;schiff und'],
    ['', 'an Donau&shy;<b>dampf</b>&shy;schiff'],
    ['', 'an <b>Donau&shy;</b>dampf'],
    ['', 'Donau&shy; dampf'],
    ['', '&shy;Donau'],
    ['', 'Donau&shy;'],
    ['', 'Donau-&shy;dampf'],
    ['', 'Donau&shy;<i style="display:inline-block;width:20px;height:5px"></i>'],
    ['', 'Donau&shy;<br>dampf'],
    ['', '漢字&shy;漢字'],
    ['none', 'Donau&shy;dampf&shy;schiff'],
    ['auto', 'Donau&shy;dampf&shy;schiff'],
    ['char', 'Donau&shy;dampf&shy;schiff'],
    ['now', 'Donau&shy;dampf&shy;schiff'],
    ['r', 'Donau&shy;dampf&shy;schiff'],
    ['j', 'an der Donau&shy;dampf&shy;schiff und der Elbe'],
    ['bw', 'Donau&shy;damp'],
    ['ba', 'Donau&shy;damp'],
    ['pre', 'an  Donau&shy;dampf&shy;schiff'],
    ['', 'Do<span class=big>nau&shy;dampf</span>&shy;schiff'],
  ];
  const R = v => Math.round(v * 10) / 10, out = [];
  for (const [c, t] of T) {
    const d = document.createElement('div');
    d.className = c;
    d.innerHTML = t;
    document.body.append(d);
    const min = (d.style.width = 'min-content', d.getBoundingClientRect().width);
    const max = (d.style.width = 'max-content', d.getBoundingClientRect().width);
    out.push(`${c || '-'} ${t}: min ${R(min)} max ${R(max)}`);
    for (const w of [0, 55, 60, 66, 90, 110, 120, 130, 160]) {
      d.style.width = w + 'px';
      const o = d.getBoundingClientRect(), r = document.createRange();
      let s = '', last = null;
      const walk = n => {
        for (const c of n.childNodes) {
          if (c.nodeType == 3) {
            for (let i = 0; i < c.data.length; i++) {
              r.setStart(c, i);
              r.setEnd(c, i + 1);
              const q = [...r.getClientRects()].filter(q => q.width > 0).pop();
              if (c.data[i] == '\u00ad') {
                s += q ? `~${R(q.width)}` : '~';
                continue;
              }
              if (!q || c.data[i] == ' ') { s += c.data[i]; continue; }
              if (last == null || q.top > last + 12) s += (last == null ? '' : ' | ') + R(q.left - o.left) + ':';
              last = q.top;
              s += c.data[i];
            }
          } else walk(c);
        }
      };
      walk(d);
      out.push(`  ${w}: ${s}  h${R(o.height)} sw${d.scrollWidth}`);
    }
    const sel = getSelection();
    sel.selectAllChildren(d);
    out.push('  text ' + JSON.stringify(d.innerText) + ' sel ' + JSON.stringify(sel.toString()));
    d.remove();
  }
  return out.join('\n');
})()

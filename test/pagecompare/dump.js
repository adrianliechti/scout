// Describes every element of the page for pagecompare: its path from <body>
// (child indexes), tag and classes, border box in document coordinates, and
// the computed styles that decide layout. Runs unchanged in scout and Chrome.
(() => {
  const keys = [
    'display', 'position', 'float', 'box-sizing', 'width', 'height', 'min-width', 'max-width',
    'top', 'left', 'margin-top', 'margin-right', 'margin-bottom', 'margin-left',
    'padding-top', 'padding-right', 'padding-bottom', 'padding-left',
    'border-top-width', 'border-left-width',
    'grid-template-columns', 'grid-template-rows', 'grid-template-areas',
    'grid-column-start', 'grid-column-end', 'grid-row-start', 'grid-row-end',
    'flex-direction', 'flex-wrap', 'flex-grow', 'flex-shrink', 'flex-basis',
    'align-items', 'justify-content', 'gap', 'order',
    'font-family', 'font-size', 'font-weight', 'line-height', 'white-space',
    'overflow-x', 'overflow-y', 'transform', 'visibility', 'aspect-ratio',
  ];
  const skip = new Set(['SCRIPT', 'STYLE', 'LINK', 'META', 'NOSCRIPT', 'TEMPLATE', 'TITLE', 'BASE']);
  const sx = window.scrollX, sy = window.scrollY;
  const out = [];
  const walk = (el, path) => {
    const r = el.getBoundingClientRect();
    const cs = getComputedStyle(el);
    const st = {};
    for (const k of keys) st[k] = cs.getPropertyValue(k);
    const cls = (el.getAttribute('class') || '').trim().split(/\s+/).filter(Boolean).slice(0, 2);
    out.push({
      p: path,
      t: el.localName,
      s: el.localName + (el.id ? '#' + el.id : '') + cls.map(c => '.' + c).join(''),
      r: [r.x + sx, r.y + sy, r.width, r.height].map(v => Math.round(v * 10) / 10),
      st,
    });
    let i = 0;
    for (const c of el.children) {
      if (!skip.has(c.tagName.toUpperCase())) walk(c, path + '/' + i);
      i++;
    }
  };
  if (document.body) walk(document.body, '0');
  return JSON.stringify(out);
})()

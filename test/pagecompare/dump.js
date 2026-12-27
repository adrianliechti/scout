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
    'letter-spacing', 'vertical-align', 'text-indent', 'word-break',
    'font-family', 'font-size', 'font-weight', 'line-height', 'white-space',
    'overflow-x', 'overflow-y', 'transform', 'visibility', 'aspect-ratio',
  ];
  const skip = new Set(['SCRIPT', 'STYLE', 'LINK', 'META', 'NOSCRIPT', 'TEMPLATE', 'TITLE', 'BASE']);
  const sx = window.scrollX, sy = window.scrollY;
  const out = [];
  const walk = (el, path, hidden) => {
    const r = el.getBoundingClientRect();
    const cs = getComputedStyle(el);
    const st = {};
    for (const k of keys) st[k] = cs.getPropertyValue(k);
    hidden ||= cs.display === 'none' || cs.opacity === '0';
    const folded = el.localName === 'details' && !el.open;
    const summary = folded && [...el.children].find(c => c.localName === 'summary');
    // Count line fragments on simple text leaves only. A range spanning
    // child elements would count their boxes as additional lines.
    let lines = 0;
    if (!hidden && r.height && r.width && el.childNodes.length === 1 &&
        el.firstChild.nodeType === 3 && el.namespaceURI === 'http://www.w3.org/1999/xhtml') {
      const text = document.createRange();
      text.selectNodeContents(el.firstChild);
      const tops = new Set();
      for (const box of text.getClientRects()) if (box.width) tops.add(Math.round(box.y));
      lines = tops.size;
    }
    const cls = (el.getAttribute('class') || '').trim().split(/\s+/).filter(Boolean).slice(0, 2);
    out.push({
      p: path,
      t: el.localName,
      s: el.localName + (el.id ? '#' + el.id : '') + cls.map(c => '.' + c).join(''),
      r: [r.x + sx, r.y + sy, r.width, r.height].map(v => Math.round(v * 10) / 10),
      st, lines, hidden: hidden || cs.visibility !== 'visible',
      view: r.right > 0 && r.bottom > 0 && r.left < innerWidth && r.top < innerHeight && r.width > 0 && r.height > 0,
    });
    let i = 0;
    for (const c of el.children) {
      if (!skip.has(c.tagName.toUpperCase())) walk(c, path + '/' + i, hidden || folded && c !== summary || cs.contentVisibility === 'hidden');
      i++;
    }
  };
  if (document.body) walk(document.body, '0', false);
  return JSON.stringify(out);
})()

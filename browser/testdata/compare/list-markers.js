// Where the content of list items starts beside their markers, how high the
// items are, and the computed styles of ::marker.
(() => {
  const r = (e) => { const b = e.getBoundingClientRect(); return [b.x, b.y, b.width, b.height].map((v) => Math.round(v * 100) / 100).join(' ') };
  const range = (e) => { const g = new Range(); g.selectNodeContents(e); return r(g) };
  const out = [...document.querySelectorAll('span,li,summary')].map((e) => e.parentNode.className + ' ' + (e.id || e.localName) + ' ' + r(e) + (e.id ? ' | ' + range(e) : ''));
  for (const e of document.querySelectorAll('.f li, .m, .m li')) {
    const s = getComputedStyle(e, '::marker');
    out.push(e.className + ': ' + ['content', 'display', 'whiteSpace', 'textTransform', 'fontVariantNumeric', 'fontSize', 'unicodeBidi', 'color', 'textIndent', 'listStylePosition'].map((p) => s[p]).join(' | '));
  }
  return out.join('\n');
})()

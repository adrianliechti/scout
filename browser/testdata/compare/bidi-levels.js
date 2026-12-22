// Where each character of right-to-left and mixed text is.
(() => {
  const out = [];
  const w = document.createTreeWalker(document.body, NodeFilter.SHOW_TEXT);
  for (let n; (n = w.nextNode());) {
    if (n.parentNode.localName === 'style' || !n.data.trim()) continue;
    const xs = [];
    for (let i = 0; i < n.length; i++) {
      const r = new Range(); r.setStart(n, i); r.setEnd(n, i + 1);
      const b = r.getBoundingClientRect();
      xs.push(Math.round(b.x) + (b.y ? ',' + Math.round(b.y) : ''));
    }
    out.push(JSON.stringify(n.data) + ' ' + xs.join(' '));
  }
  return out.join('\n');
})()

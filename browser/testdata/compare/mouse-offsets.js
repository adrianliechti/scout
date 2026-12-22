// Where a mouse event is, relative to its target and to its layer: of a
// dispatched event, and of one read before it had a target.
(() => {
  const out = [], n = (v) => +v.toFixed(3), at = (e) => [e.offsetX, e.offsetY, e.layerX, e.layerY, e.pageX, e.pageY].map(n).join(' ');
  document.addEventListener('mousemove', (e) => out.push(e.target.id + ' ' + at(e)));
  for (const s of [0, 30]) {
    scrollTo(0, s);
    for (const id of 'abcdefghijk') {
      const e = document.getElementById(id), r = e.getBoundingClientRect(), x = r.x + Math.min(r.width / 2, 9.5), y = r.y + Math.min(r.height / 2, 11.25);
      e.dispatchEvent(new MouseEvent('mousemove', { bubbles: true, clientX: x, clientY: y }));
      const o = new MouseEvent('click', { bubbles: true, clientX: Math.round(x), clientY: Math.round(y) });
      out.push('before ' + at(o));
      e.dispatchEvent(o);
      out.push('after ' + at(o));
    }
  }
  return out.join('\n');
})()

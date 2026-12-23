// Floats between the words of a line narrow it while it is filled.
(() => { const o = [], E = document.getElementById('r');
 const F = (s, h = 30) => `<i style="float:${s};width:50px;height:${h}px"></i>`;
 for (const w of [150, 200, 260, 330, 400, 500]) for (const wrap of ['wrap', 'balance', 'pretty']) for (const t of [
   `the quick brown ${F('left')}fox jumps over the lazy dog`, `the quick brown ${F('right')}fox jumps over the lazy dog`,
   `the ${F('left')}quick ${F('right')}brown fox jumps over the lazy dog`, `the quick brown${F('left')} fox jumps over the lazy dog`,
   `the quick br${F('right')}own fox jumps over the lazy dog`, `${F('left', 60)}the quick brown fox jumps over the lazy dog`,
   `${F('left', 60)}${F('right', 100)}the quick brown fox jumps over the lazy dog`, `the quick brown fox jumps over the lazy dog${F('right')}`]) {
  E.innerHTML = `<div style="font:32px/40px Arial;width:${w}px;text-wrap:${wrap}">${t}</div>`;
  const d = E.firstChild, r = document.createRange(); r.selectNodeContents(d);
  const at = (b) => [b.left, b.top, b.right].map((x) => Math.round(x)).join(',');
  const ys = new Set([...r.getClientRects()].map(at));
  o.push([w, wrap, t.replace(/<i style="float:(\w)\w+;width:50px;height:(\d+)px"><\/i>/g, '[$1$2]'), d.offsetHeight, d.scrollWidth, [...ys].join(' ')].join(' ; ')); }
 return o.join('\n'); })()

// Where tables and boxes with a formatting context of their own go next to
// floats, or below them: their place and size and the section's height.
(() => {
  const out = [];
  const w = (n, h = 10) => `<b style="width:${n}px;height:${h}px"></b>`;
  const float = (cls, w, h) => `<div class="f ${cls}" style="width:${w}px;height:${h}px"></div>`;
  const boxes = {
    table: (a, b, h) => `<table class="X t"><tr><td>${w(a, h)}${w(b)}</table>`,
    'wide table': (a, b, h) => `<table class="X t" style="width:${a + b}px;height:${h}px"><tr><td>x</table>`,
    'table in %': (a, b, h) => `<table class="X t" style="width:80%"><tr><td>${w(a, h)}${w(b)}</table>`,
    hidden: (a, b, h) => `<div class="X t" style="overflow:hidden">${w(a, h)}${w(b)}</div>`,
    flex: (a, b, h) => `<div class="X t" style="display:flex">${w(a, h)}${w(b)}</div>`,
    grid: (a, b, h) => `<div class="X t" style="display:grid">${w(a, h)}${w(b)}</div>`,
    'fixed width': (a, b, h) => `<div class="X t" style="overflow:hidden;width:${a + b}px;height:${h}px">x</div>`,
    'min-width': (a, b, h) => `<div class="X t" style="overflow:hidden;min-width:${a}px;height:${h}px">x</div>`,
    'max-width': (a, b, h) => `<div class="X t" style="overflow:hidden;max-width:${a}px;height:${h}px">x</div>`,
    'min-content': (a, b, h) => `<div class="X t" style="overflow:hidden;width:min-content">${w(a, h)}${w(b)}</div>`,
    margins: (a, b, h) => `<div class="X" style="overflow:hidden;margin:0 20px;height:${h}px">x</div>`,
    'left margin auto': (a, b, h) => `<div class="X" style="overflow:hidden;margin:0 10px 0 auto;width:${a}px;height:${h}px">x</div>`,
    'negative margin': (a, b, h) => `<div class="X" style="overflow:hidden;margin:0 -30px;height:${h}px">x</div>`,
    'max-width centered': (a, b, h) => `<div class="X" style="overflow:hidden;margin:0 auto;max-width:${a}px;height:${h}px">x</div>`,
    svg: (a, b, h) => `<svg class="X t" style="display:block" width=${a} height=${h}></svg>`,
    button: (a, b, h) => `<button class="X t" style="display:block;padding:0;border:0">${w(a, h)}${w(b)}</button>`,
    fieldset: (a, b, h) => `<fieldset class="X" style="margin:0;padding:0;border:1px solid">${w(a, h)}${w(b)}</fieldset>`,
    hr: (a, b, h) => `<hr class="X" style="width:${a}px">`,
    'centered table': (a, b, h) => `<table class="X" style="margin:0 auto"><tr><td>${w(a, h)}${w(b)}</table>`,
    'rtl table': (a, b, h) => `<div dir=rtl><table class="X"><tr><td>${w(a, h)}${w(b)}</table></div>`,
    'rtl fixed width': (a, b, h) => `<div dir=rtl><div class="X" style="overflow:hidden;width:${a}px;height:${h}px;margin:0 15px">x</div></div>`,
    'in a block': (a, b, h) => `<div style="padding:0 20px"><div class="X t" style="overflow:hidden">${w(a, h)}${w(b)}</div></div>`,
    'auto margins': (a, b, h) => `<div class="X" style="overflow:hidden;margin:0 auto;width:${a}px;height:${h}px">x</div>`,
  };
  const floats = {
    left: float('', 250, 60),
    'margin-top': float('m', 250, 60),
    'both sides': float('', 100, 20) + float('r', 100, 60),
    'wide then narrow': float('', 300, 20) + float('c', 100, 60),
    'narrow then wide': float('', 100, 20) + float('c', 300, 60),
    right: float('r', 250, 60),
  };
  for (const [k, f] of Object.entries(boxes)) {
    for (const [fk, fl] of Object.entries(floats)) {
      const at = [];
      for (const [a, b, h] of [[60, 60, 10], [60, 60, 50], [160, 30, 10], [160, 160, 50], [300, 200, 10], [420, 10, 10]]) {
        for (const p of ['', '<p style="margin:0 0 8px">p</p>']) {
          const s = document.createElement('section');
          s.innerHTML = p + fl + f(a, b, h);
          document.body.append(s);
          const o = s.getBoundingClientRect(), q = s.querySelector('.X').getBoundingClientRect();
          at.push([q.x - o.x, q.y - o.y, q.width, q.height, o.height].join(' '));
          s.remove();
        }
      }
      out.push(`${k}, ${fk}: ${at.join(', ')}`);
    }
  }
  return out.join('\n');
})()

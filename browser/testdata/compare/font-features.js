(async () => {
  // widths of texts whose fonts have the OpenType features styles ask for
  const texts = { Mono: ['a -> b != c'], Work: ['1234567890 1/2 1st', 'fi 10:30 (A)', 'Hamburg AV'], Pro: ['Hamburg 1234 ffi', '1st 1/2 Text'] };
  await Promise.all(Object.keys(texts).map((f) => document.fonts.load('32px ' + f)));
  const out = [], round = (v) => Math.round(v * 5) / 5;
  const variant = (p, ...vs) => vs.map((v) => 'font-variant-' + p + ': ' + v);
  const settings = (...vs) => vs.map((v) => 'font-feature-settings: ' + v);
  const styles = ['', ...variant('numeric', 'tabular-nums', 'oldstyle-nums', 'lining-nums proportional-nums', 'diagonal-fractions', 'ordinal slashed-zero'),
    ...variant('ligatures', 'none', 'no-common-ligatures', 'discretionary-ligatures', 'historical-ligatures'),
    ...variant('caps', 'small-caps', 'all-small-caps', 'titling-caps'), ...variant('position', 'sub', 'super'),
    ...settings('"ss01"', '"tnum", "ss03" on', '"liga" 0, "calt" 0', '"smcp"', '"c2sc", "smcp"', '"dlig"', '"kern" 0', '"tnum" 0; font-variant-numeric: tabular-nums'),
    'letter-spacing: 1px', 'letter-spacing: 1px; font-variant-ligatures: discretionary-ligatures', 'letter-spacing: 1px; font-feature-settings: "dlig"',
    'letter-spacing: 1px; font-variant-ligatures: common-ligatures', 'text-rendering: optimizeSpeed', 'font-kerning: none',
    'font-variant-caps: small-caps; font-synthesis: none'];
  for (const style of styles) for (const font in texts) {
    const line = texts[font].map((text) => {
      const s = document.createElement('span');
      s.style.cssText = style + '; font-family: ' + font;
      s.textContent = text;
      document.body.append(s);
      const r = document.createRange(), left = s.getBoundingClientRect().left;
      const at = [3, 8, text.length].map((n) => (r.setStart(s.firstChild, 0), r.setEnd(s.firstChild, n), round(r.getBoundingClientRect().right - left)));
      s.remove();
      return at.join(' ');
    });
    out.push([style, font, ...line].join(' | '));
  }
  const c = document.createElement('canvas').getContext('2d');
  for (const style of [{}, { letterSpacing: '1px' }, { textRendering: 'optimizeSpeed' }, { textRendering: 'geometricPrecision' }, { fontKerning: 'none' }, { fontKerning: 'normal' },
    { fontVariantCaps: 'small-caps' }, { fontVariantCaps: 'all-small-caps' }, { fontVariantCaps: 'titling-caps' }, { fontVariantCaps: 'small-caps', letterSpacing: '2px' }]) {
    for (const font in texts) {
      c.reset();
      c.font = '32px ' + font;
      Object.assign(c, style);
      out.push(['canvas ' + JSON.stringify(style), font, ...texts[font].map((t) => round(c.measureText(t).width))].join(' | '));
    }
    // (Mono's arrow is lower than its hyphen and ">")
    c.reset();
    c.font = '32px Mono';
    Object.assign(c, style);
    const m = c.measureText('->');
    out.push(['canvas ' + JSON.stringify(style), '->', ...[m.actualBoundingBoxLeft, m.actualBoundingBoxRight, m.actualBoundingBoxAscent, m.actualBoundingBoxDescent].map(Math.round)].join(' | '));
  }
  return out.join('\n');
})()

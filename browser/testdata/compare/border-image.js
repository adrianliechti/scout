// border-image: how it parses, and its computed values
(() => {
  const e = document.getElementById('e'), out = [];
  const L = ['border-image-source', 'border-image-slice', 'border-image-width', 'border-image-outset', 'border-image-repeat'];
  const show = (p, v) => { e.style.cssText = ''; e.style.setProperty(p, v); const cs = getComputedStyle(e); out.push(p + ': ' + v + ' => ' + e.style.cssText + ' | ' + e.style.getPropertyValue(p) + ' | ' + L.map((l) => cs.getPropertyValue(l)).join(' ; ') + ' | ' + cs.getPropertyValue('border-image') + ' | ' + e.style.length); };
  for (const v of ['none', 'url(a.png)', 'linear-gradient(red, blue)', 'inherit', 'red', 'image-set("a.png" 1x)', 'conic-gradient(red, blue)', 'url(a.png) url(b.png)']) show(L[0], v);
  for (const v of ['1', '30%', '1 2', '1 2 3', '1 2 3 4', '1 fill', 'fill 1', 'fill', '1px', '-1', '1 2 fill 3', '10% 20 30% 40 fill', '0', 'calc(1 + 2)', '1 1 1 1', '10% 10%', '1.5']) show(L[1], v);
  for (const v of ['1', 'auto', '10px', '10%', '1 auto 10px 20%', '-1', '0', '1em', 'calc(1px + 10%)', '1 2 3 4 5', '2 2', 'thin']) show(L[2], v);
  for (const v of ['0', '1', '10px', '10%', '1 2px 3 4px', '-1', '1em', '2 2 2 2', 'auto']) show(L[3], v);
  for (const v of ['stretch', 'repeat', 'round', 'space', 'round space', 'stretch stretch', 'repeat repeat repeat', 'no-repeat']) show(L[4], v);
  for (const v of ['none', 'url(a.png) 30', 'linear-gradient(red, blue) 1', 'linear-gradient(to right, red, blue) 1 / 10px', 'url(a.png) 30 / 10px / 5px', 'url(a.png) 30 fill / 10px / 5px round', 'url(a.png) 30 / / 5px stretch space', '30 url(a.png) round', 'round 30 url(a.png)', 'url(a.png)', '30', 'url(a.png) / 10px', 'url(a.png) 30 round 20', 'initial', '1 linear-gradient(red, blue) fill', 'linear-gradient(red, blue) 1 1 0 0', 'url(a.png) 10% 20% fill / 1 2 / 3 4 round stretch', 'none 100% / 1 / 0 stretch']) { show('border-image', v); show('-webkit-border-image', v); }
  const s = document.createElement('style'); document.head.append(s);
  for (const css of ['#e{border-image:linear-gradient(red,blue) 1;border:5px solid red}', '#e{border:5px solid red;border-image:linear-gradient(red,blue) 1}', '#e{border-image-slice:2;border-image-source:url(x.png)}', '#e{border-image:url(x.png) 1;border-top:1px solid}', '#e{border-image:var(--x)}', '#e{border:1px solid;border-image-source:none}']) {
    s.textContent = css; e.style.cssText = ''; const cs = getComputedStyle(e); out.push(css + ' => ' + s.sheet.cssRules[0].cssText + ' | ' + cs.borderImage + ' | ' + cs.border); }
  for (const t of ['border-image: linear-gradient(red,blue) 1', 'border-image: 1', '-webkit-border-image: url(x) 1', 'border-image-outset: 1px']) out.push('supports ' + t + ' ' + CSS.supports(t));
  return out.join('\n').replaceAll(location.origin, '');
})()

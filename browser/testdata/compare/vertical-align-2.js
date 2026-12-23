// Boxes at the top and bottom of lines, nested.
(() => { const o = []; const R = (r) => [r.x, r.y, r.width, r.height].map((x) => +x.toFixed(1)).join(','); const T = document.getElementById('t');
 const X = (h, va, x = '') => `<u style="display:inline-block;width:4px;height:${h}px;vertical-align:${va};${x}"></u>`, I = (va, h, x = '') => `<i style="vertical-align:${va};${x}">${h}</i>`;
 const hs = [];
 for (const a of ['top', 'bottom']) for (const b of ['top', 'bottom', 'baseline', 'middle', 'super', 'text-top', 'text-bottom']) {
  hs.push('x' + I(a, 'a' + I(b, 'b', 'font-size:60%') + 'c'), 'x' + I(a, 'a' + I(b, 'b', 'font-size:200%') + 'c'), 'x' + I(a, 'a' + X(40, b)), X(50, 'baseline') + 'x' + I(a, 'a' + X(30, b) + 'k', 'font-size:70%') + 'x', X(60, a) + X(70, b) + 'x' + I(a, 'k'), 'x' + I(b, I(a, 'k', 'line-height:50px') + 'j'), I(a, 'one two three four five', 'font-size:60%') + ' x' + X(33, b), I(a, 'k', 'padding:5px;border:1px solid;background:red') + X(33, b)); }
 hs.push('x' + I('top', ''), I('top', ''), 'x' + I('top', '<br>') + 'y', 'x<sup>2</sup>' + I('top', 'a<sub>3</sub>'), 'x' + I('top', '\u4e00a'), 'x' + I('bottom', '\u4e00a\u0e01'), 'x' + I('top', '<b style="position:absolute">k</b>a'), 'x' + I('top', '<b style="float:left">k</b>a'));
 for (const st of ['', 'width:60px', 'width:60px;line-height:40px', 'direction:rtl;width:200px', 'font-size:30px;line-height:1'])
  for (const h of hs) { T.style.cssText = st; T.innerHTML = h; o.push(st + ' ' + h + ' => ' + [...T.querySelectorAll('i,u,b,sub,sup')].map((e) => [...e.getClientRects()].map(R).join(' ')).join(' / ') + ' ' + T.getBoundingClientRect().height); }
 return o.join('\n'); })()

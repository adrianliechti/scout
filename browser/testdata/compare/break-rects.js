// The rectangles of ranges with preserved line breaks.
(() => { const o = []; const T = document.getElementById('t'); const R = (r) => [r.x, r.y, r.width, r.height].map((x) => +x.toFixed(0)).join(',');
 const S = ['white-space:pre', 'white-space:pre-wrap', 'white-space:pre-line', 'white-space:pre-wrap;direction:rtl', 'white-space:pre;text-align:center', 'white-space:pre-wrap;width:40px', 'white-space:pre;writing-mode:vertical-rl', 'white-space:break-spaces'];
 const H = ['ab\ncd', 'ab\n', '\nab', 'ab\n\ncd', '\n', 'ab \n cd', 'ab<b>\n</b>cd', 'ab\n<b>cd</b>', 'ab cdefgh\nx', '\u05d0\u05d1\ncd', 'a\r\nb'];
 for (const s of S) for (const h of H) { T.innerHTML = `<div style="${s}">${h}</div>`; const w = document.createTreeWalker(T, 4); let n; const out = []; while (n = w.nextNode()) { const L = n.length; for (let i = 0; i <= L; i++) for (let j = i; j <= Math.min(L, i + 3); j++) { const r = document.createRange(); r.setStart(n, i); r.setEnd(n, j); out.push(i + '-' + j + ':' + [...r.getClientRects()].map(R).join(' ')); } } o.push(['html ' + s + ' ' + h.replaceAll('\n', '\\n').replaceAll('\r', '\\r'), '|', out.join(' / ')].join(' ')); }
 return o.join('\n'); })()

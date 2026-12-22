// Which elements of SVGs are at a point.
(() => { const out = []; for (let y = 5; y < 360; y += 5) { let l = ''; for (let x = 5; x < 400; x += 5) { const e = document.elementFromPoint(x + .3, y + .4); l += (e ? e.id || e.localName : '-') + ' '; } out.push(y + ' ' + l.replace(/(\S+ )\1+/g, (m, a) => a.trim() + '*' + m.length / a.length + ' ')); }
for (const [x, y] of [[25, 175], [30, 30], [280, 130], [80, 130], [120, 125], [230, 170]]) out.push(document.elementsFromPoint(x, y).map(e => e.id || e.localName).join()); return out.join('\n'); })()

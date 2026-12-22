// Lengths of paths, points on and in them, matrices, and where the characters
// of texts are.
(() => { const r = v => Math.round(v * 20) / 20, out = []; const P = p => r(p.x) + ',' + r(p.y); const Q = q => [q.x, q.y, q.width, q.height].map(r).join(' '); const M = m => m ? [m.a, m.b, m.c, m.d, m.e, m.f].map(r).join(' ') : String(m); const B = s => { try { return BigInt("0b" + s).toString(36); } catch { return s.slice(0, 60); } }; const T = f => { try { return f(); } catch (e) { return e.name + ': ' + e.message; } };
for (const e of document.querySelectorAll('svg [id]')) { if (e.getTotalLength) { const L = e.getTotalLength(); out.push(e.id + ' len ' + r(L) + ' ' + [0, .1, .3, .5, .77, 1, 1.5, -1].map(f => T(() => P(e.getPointAtLength(L * f)))).join(' ')); 
 let f = '', s = ''; for (let y = 0; y < 100; y += 9.7) for (let x = 0; x < 100; x += 9.3) { f += T(() => e.isPointInFill({ x, y }) ? 1 : 0); s += T(() => e.isPointInStroke({ x, y }) ? 1 : 0); } out.push(e.id + ' in ' + B(f) + ' ' + B(s)); }
 if (e.id[0] == 'g') out.push(e.id + ' box ' + Q(e.getBBox())); }
for (const id of ['S','in','ing','inr','ctmr','ctmcss','sy','syr','dn','q','gA','xr','X','zr','Z','br','B']) { const e = document.getElementById(id); out.push(id + ' ctm ' + T(() => M(e.getCTM())) + ' | ' + T(() => M(e.getScreenCTM()))); }
for (const e of document.querySelectorAll('text[id],tspan[id],textPath[id]')) { const n = e.getNumberOfChars(); out.push(`${e.id} text ${n} ${r(e.getComputedTextLength())} ${T(() => r(e.getSubStringLength(1, 2)))} ${T(() => r(e.getSubStringLength(1, 100)))} | ${Q(e.getBBox())}`);
 for (let i = 0; i <= n; i++) out.push('  ' + i + ' ' + T(() => P(e.getStartPositionOfChar(i))) + ' ' + T(() => P(e.getEndPositionOfChar(i))) + ' ' + T(() => Q(e.getExtentOfChar(i))) + ' ' + T(() => r(e.getRotationOfChar(i)))); 
 out.push('  at ' + [[12, 118], [60, 118], [75, 122], [15, 145], [40, 100], [230, 215], [500, 500]].map(([x, y]) => { const p = S.createSVGPoint(); p.x = x; p.y = y; return e.getCharNumAtPosition(p); })); }
return out.join('\n'); })()

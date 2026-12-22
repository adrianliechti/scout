// The boxes of the elements of SVGs: what getBoundingClientRect and getBBox
// say, and how many rectangles getClientRects returns.
(() => { const r = v => Math.round(v * 10) / 10, out = []; for (const e of document.querySelectorAll('svg [id], svg[id]')) { const b = e.getBoundingClientRect(); let bb = '-'; try { const q = e.getBBox(); bb = [q.x, q.y, q.width, q.height].map(r).join(' '); } catch (x) { bb = e.getBBox ? x.name : 'none'; } out.push(e.id.padEnd(6) + [b.x, b.y, b.width, b.height].map(r).join(' ') + ' | ' + bb + ' | ' + e.getClientRects().length); } return out.join('\n'); })()

// Where grid items and absolutely positioned boxes are whose placement names
// lines, lines there are none of, and areas.
(() => { return [...document.querySelectorAll('.g')].map((g, i) => { const o = g.getBoundingClientRect(); return [...g.querySelectorAll('p')].map((e, j) => { const b = e.getBoundingClientRect(), s = getComputedStyle(e); return [i, j, b.x - o.x, b.y - o.y, b.width, b.height, s.inset].join(' ') }).join('\n') }).join('\n') })()

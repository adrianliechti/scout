(() => { const o = []; for (const p of document.querySelectorAll('.t')) { const i = p.querySelector('img'), b = i.getBoundingClientRect(), q = p.getBoundingClientRect(), c = getComputedStyle(i);
 o.push([i.outerHTML.replace('data:image/png;base64,AAAA', 'bad'), (c.display === 'none' ? [] : [b.left - q.left, b.top - q.top, b.width, b.height]).map((x) => Math.round(x * 100) / 100), c.width, c.height, c.display, i.width, i.height, i.offsetWidth, p.offsetHeight].join(' ; ')); }
 return o.join('\n'); })()

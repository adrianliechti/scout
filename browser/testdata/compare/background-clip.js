(() => { const out = []; const e = document.getElementById('a'); const cs = getComputedStyle(e);
for (const p of ['background-clip', '-webkit-background-clip', 'background-origin', 'mask-clip', 'mask-origin', '-webkit-mask-clip', 'background'])
 for (const v of ['text', 'border-area', 'border-area text', 'text border-area', 'text,border-box', 'text padding-box', 'content-box', 'red text', 'red border-area', 'red padding-box text', 'red text padding-box', 'red border-area padding-box', 'red padding-box content-box', 'no-clip', 'stroke-box', 'content', 'border', 'none text', 'url(x) 0 0 / 1px text', 'text red url(x) padding-box'])
 { e.style.cssText = ''; e.style.setProperty(p, v); out.push(p + ': ' + v + ' -> ' + e.style.cssText + ' | ' + cs.backgroundClip + ' | ' + cs.backgroundOrigin + ' ' + CSS.supports(p, v)); }
 return out.join('\n') })()

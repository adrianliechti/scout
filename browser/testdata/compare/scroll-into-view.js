(() => { const o = [], de = document.scrollingElement; const s1 = document.getElementById('s'), s2 = document.getElementById('s2'), t = document.getElementById('t');
const run = (n, where, rect, init, opt, css) => { t.style.cssText = `left:${rect[0]}px;top:${rect[1]}px;width:${rect[2]}px;height:${rect[3]}px;` + (css || ''); where.append(t); de.scrollTo(init[0], init[1]); s1.scrollTo(init[2] || 0, init[3] || 0); s2.scrollTo(init[4] || 0, init[5] || 0); if (opt === 'needed') t.scrollIntoViewIfNeeded(); else if (opt === 'needed0') t.scrollIntoViewIfNeeded(false); else t.scrollIntoView(opt); o.push(n + ': ' + [de.scrollLeft, de.scrollTop, s1.scrollLeft, s1.scrollTop, s2.scrollLeft, s2.scrollTop].join()); };
const near = { block: 'nearest', inline: 'nearest' };
// one axis cases in the page
const b = document.getElementById('o');
for (const [k, r] of Object.entries({ inside: [1100, 1100, 50, 50], before: [900, 900, 50, 50], after: [3000, 3000, 50, 50], overStart: [980, 980, 50, 50], overEnd: [2390, 1690, 100, 200], bigStart: [500, 500, 1600, 1000], bigEnd: [1500, 1500, 1700, 1000], bigBoth: [900, 900, 2000, 1500], bigBefore: [0, 0, 900, 900], bigFarAfter: [2600, 2000, 1400, 1100], bigFarBefore: [0, 0, 990, 990] })) { run('near ' + k, b, r, [1000, 1000], near); run('needed ' + k, b, r, [1000, 1000], 'needed'); run('needed0 ' + k, b, r, [1000, 1000], 'needed0'); }
// in scrollers
for (const [n, opt] of [['start', undefined], ['near', near], ['center', { block: 'center', inline: 'center' }], ['end', { block: 'end', inline: 'end' }], ['needed', 'needed']]) {
  run('s wide ' + n, s1, [100, 300, 900, 900], [0, 0], opt); run('s small ' + n, s1, [600, 600, 20, 20], [0, 0], opt); run('s2 small ' + n, s2, [600, 600, 20, 20], [0, 0], opt); run('s2 wide ' + n, s2, [100, 100, 900, 900], [0, 0], opt); run('s part ' + n, s1, [150, 80, 100, 50], [0, 0], opt); run('s margin ' + n, s1, [600, 600, 20, 20], [0, 0], opt, 'scroll-margin:30px'); }
return o.join('\n'); })()

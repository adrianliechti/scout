// Fractional line heights, in 1/64 px.
(() => { const o = []; const q = (e) => { const r = e.getBoundingClientRect(); return (r.y * 64).toFixed(2) + '+' + (r.height * 64).toFixed(2); };
 for (const fs of ['14.08px', '13.3px', '13.333px', '12.8px', '14.4px', '15.2px', '17.6px', '13px', '11.7px', '14.7px', '16px']) for (const lh of ['1.5', '1.5em', '1.6', '1.4', '1.25', '1.43', '1.3333', '150%', 'normal', '21.12px', '20.7px', '1.1', '.9']) {
  document.body.innerHTML = `<div style="font:${fs} Arial;line-height:${lh}"><ul style="margin:0"><li>one</li><li>two <a>x</a></li><li>a<br>b<br>c<br>d</li><li><b style="display:inline-block">k</b></li></ul></div>`;
  o.push([fs, lh, [...document.querySelectorAll('ul,li,a,b')].map(q).join(' ')].join(' ')); }
 return o.join('\n'); })()

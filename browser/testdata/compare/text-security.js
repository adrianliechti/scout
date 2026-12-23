// -webkit-text-security: every character is shown as a disc, circle or square
(() => {
  const out = [];
  const add = (h, sel = 'span') => { const d = document.createElement('div'); d.innerHTML = h; document.body.append(d); const e = d.querySelector(sel); const rs = [...e.getClientRects()].map((r) => +r.width.toFixed(1) + 'x' + +r.height.toFixed(1)).join(' '); out.push(h.slice(0, 90) + ': ' + rs + ' | ' + d.offsetHeight + ' ' + e.innerText + ' ' + e.scrollWidth); d.remove(); };
  for (const t of ['', 'a', 'ab', 'a b', 'a  b', ' a ', 'a\nb', 'a\n\n  b', 'e\u0301', '\u{1f600}', '\u{1f468}\u200d\u{1f469}\u200d\u{1f467}', '\u{1f1e8}\u{1f1ed}', 'a\u00adb', 'a\u200bb', 'a\tb', 'ABC', '\u05d0\u05d1', '\u4e00\u4e8c', '&nbsp;', ' ', 'a<br>b', 'a <b>b</b> c']) {
    add(`<span>${t}</span>`);
    add(`<span style="white-space:pre">${t}</span>`);
    add(`x <span style="white-space:pre-wrap">${t}</span> x`);
  }
  for (const v of ['circle', 'square', 'none', 'disc']) add(`<span style="-webkit-text-security:${v}">abc def</span>`);
  add('<span>' + 'word '.repeat(40) + '</span>');
  add('<span style="overflow-wrap:anywhere">' + 'word '.repeat(40) + '</span>');
  add('<span style="text-transform:uppercase;letter-spacing:2px;word-spacing:9px">a b c</span>');
  add('<span style="font-weight:bold;font-size:30px">a b c</span>');
  add('<span style="font-family:serif">a b c</span>');
  const f = (h) => { const d = document.createElement('div'); d.innerHTML = h; document.body.append(d); const e = d.firstChild; e.style.fieldSizing = 'content'; out.push(h + ': ' + e.getBoundingClientRect().width + ' ' + e.offsetHeight + ' ' + getComputedStyle(e).webkitTextSecurity); d.remove(); };
  for (const s of ['disc', 'circle', 'square', 'none']) { f(`<input style="-webkit-text-security:${s}" value="ab cd">`); f(`<input type=password style="-webkit-text-security:${s}" value="ab cd">`); f(`<textarea style="-webkit-text-security:${s}">ab cd\nx</textarea>`); f(`<input style="-webkit-text-security:${s}" placeholder="ab cd">`); if (s !== 'none') f(`<input style="-webkit-text-security:${s}" value="e\u0301\u{1f600}">`); }
  const p = document.createElement('p'); p.textContent = 'abcdef'; document.body.append(p);
  const r = document.createRange(); r.setStart(p.firstChild, 1); r.setEnd(p.firstChild, 3); out.push('range ' + r.getBoundingClientRect().x.toFixed(1) + ' ' + r.getBoundingClientRect().width.toFixed(1));
  const sel = getSelection(); sel.setBaseAndExtent(p.firstChild, 1, p.firstChild, 4); out.push('selected ' + sel.toString() + ' ' + p.innerText + ' ' + p.textContent);
  return out.join('\n');
})()

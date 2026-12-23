// Arabic text: joined letters, marks, ligatures' carets, spacing, text of several elements.
(async () => { await document.fonts.load('62.5px naskh', 'س'); const o = [], E = document.getElementById('r'), R = (v) => +v.toFixed(2);
 const T = { words: 'السلام عليكم', marks: 'بِسْمِ اللَّهِ', pashto: 'پښتو کوردی', digits: 'كتاب 0123 (نص) ٠١٢٣', quotes: '«نص»، نص؟', zwnj: 'کت\u200cاب', bold: '<b>كت</b>اب كتاب <b>نص</b> نص', object: 'كت<img>اب' };
 const S = ['', 'letter-spacing:5px', 'letter-spacing:-1px', 'word-spacing:9px', 'font-weight:700', 'width:200px;word-break:break-all', 'width:420px;text-align:justify'];
 for (const s of S) for (const dir of ['rtl', 'ltr']) for (const k in T) { E.innerHTML = `<p dir=${dir} style="${s}">${T[k]}</p>`; const w = document.createTreeWalker(E, 4), r = document.createRange(), out = []; let n;
  while (n = w.nextNode()) for (let i = 0; i < n.length; i++) { r.setStart(n, i); r.setEnd(n, i + 1); const b = r.getBoundingClientRect(); out.push(R(b.x) + '+' + R(b.width)); }
  o.push([s, dir, k, '|', E.firstChild.offsetHeight, out.join(' ')].join(' ')); }
 const x = document.createElement('canvas').getContext('2d'); x.font = '62.5px naskh';
 for (const k of ['words', 'marks', 'pashto', 'quotes']) o.push('canvas ' + k + ' ' + R(x.measureText(T[k]).width));
 return o.join('\n'); })()

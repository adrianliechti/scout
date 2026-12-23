// field-sizing: content on controls
(() => {
  const out = [];
  const add = (h) => { const d = document.createElement('div'); d.innerHTML = h; document.body.append(d); const e = d.querySelector('.x'), r = e.getBoundingClientRect(); out.push(h + ': ' + +r.width.toFixed(1) + ' ' + +r.height.toFixed(1) + (h.includes('60px') ? '' : ' ' + e.scrollWidth)); d.remove(); };
  for (const t of ['text', 'search', 'password', 'email', 'url', 'tel', 'number']) for (const a of ['', 'value=12345', 'placeholder="a placeholder"', 'placeholder="a placeholder" value=1', 'size=40 value=12', 'value=123 style="width:300px"', 'value=123 style="min-width:80px;max-width:90px"', 'value=123 style="padding:0;border:0"', 'min=1 max=100 value=3', 'value=123 style="text-align:right;letter-spacing:3px"'])
    add(`<input class=x type=${t} ${a}>`);
  for (const t of ['date', 'checkbox', 'range', 'color', 'submit', 'file']) add(`<input class=x type=${t}>`);
  for (const a of ['', 'multiple', 'size=2', 'style="width:100px"']) add(`<select class=x ${a}><option>a<option selected>second<option>a much longer third option</select>`);
  add('<select class=x></select>'); add('<select class=x><option></select>');
  for (const a of ['', 'rows=4 cols=50', 'placeholder="a placeholder"', 'style="max-width:60px"']) for (const v of ['', 'text', 'two\nlines', 'a longer line of text here']) add(`<textarea class=x ${a}>${v}</textarea>`);
  const d = document.createElement('div'); d.innerHTML = '<input class=x>'; document.body.append(d); const i = d.firstChild;
  for (const v of ['a', 'abc def', '', 'wide wide wide']) { i.value = v; out.push(v + ' ' + i.getBoundingClientRect().width.toFixed(1)); }
  i.placeholder = 'hold'; i.value = ''; out.push('placeholder ' + i.getBoundingClientRect().width.toFixed(1));
  return out.join('\n');
})()

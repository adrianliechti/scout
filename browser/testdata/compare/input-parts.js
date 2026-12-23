(() => {
  const out = [], kinds = ['type=number value=5', 'type=number value=5 max=10 min=0', 'type=number value=5 max=10 min=0 list=l', 'type=search value=abc', 'type=search value=abc list=l', 'type=text list=l value=abc', 'type=text list=nope value=abc', 'type=date value=2024-03-05', 'type=time value=12:30', 'type=month value=2024-03', 'type=week value=2024-W05', 'type=datetime-local value=2024-03-05T12:30', 'type=date readonly', 'type=color value=#ff8800', 'type=password list=l value=abc'];
  for (const k of ['', ...'abcdefghijklmn']) {
    const d = document.createElement('div'); d.className = k; document.body.append(d);
    d.innerHTML = kinds.map((s) => `<input ${s}>`).join('') + '<span>x</span>';
    const top = d.lastChild.getBoundingClientRect().top;
    [...d.querySelectorAll('input')].forEach((e, i) => { const r = e.getBoundingClientRect(); out.push([k || '-', kinds[i].slice(5), r.width.toFixed(1), r.height.toFixed(1), (r.top - top).toFixed(1), e.scrollWidth, e.clientWidth].join(' ')); });
    const w = [...d.querySelectorAll('input')].map((e) => e.getBoundingClientRect().width); d.className = k + ' d'; d.innerHTML = kinds.map((s) => `<input ${s}>`).join('');
    [...d.querySelectorAll('input')].forEach((e, i) => { if (/date|time|month|week|color/.test(kinds[i])) return; const x = out.length - w.length + i, v = out[x].split(' '), r = e.getBoundingClientRect(), col = k == 'n'; v.splice(-2); if (col) v.splice(-2); else v.splice(-3, 1, (w[i] - r.width).toFixed(1)); out[x] = v.join(' '); });
    d.remove();
  }
  return out.join('\n');
})()

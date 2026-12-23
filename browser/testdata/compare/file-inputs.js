// File inputs: their button's style, their size with it, and as it changes.
(() => {
  const out = [];
  const props = 'display,width,height,color,backgroundColor,borderTopWidth,borderTopStyle,borderTopColor,paddingLeft,paddingTop,marginLeft,marginRight,fontSize,fontWeight,letterSpacing,lineHeight,textTransform,textAlign,textWrapMode,boxSizing,overflowX,cursor,userSelect,appearance'.split(',');
  for (const e of document.querySelectorAll('input')) {
    const cs = getComputedStyle(e, '::file-selector-button');
    out.push(e.id + ' button: ' + props.map((k) => k + ' ' + cs[k].replace(/^[\d.]+(?=px$)/, (n) => Math.round(n))).join('; '));
  }
  const s = document.createElement('style'); document.head.append(s);
  for (const css of ['', '.x::file-selector-button{margin-right:50px}', '.x::file-selector-button{width:300px}', '.x{letter-spacing:3px}', '.x::file-selector-button{width:300px;margin:0 20px}', '.x::file-selector-button{display:none}', '.x::file-selector-button{padding:10px 20px}',
    '.x::file-selector-button{height:80px}', '.x{font-size:30px}', '.x{padding:10px;border:3px solid}', '.x{height:100px}', '.x{width:100px}', '.x{width:min-content}', '.x{width:max-content}', '.x{line-height:60px}', '.x::file-selector-button{position:absolute}', '.x{field-sizing:content}', '.x{display:block}', '.x{display:flex}', '.x{display:grid}','.x{display:inline}', '.x{display:flex;align-items:center;height:80px}', '.x{appearance:none}', '.x::file-selector-button{appearance:none}', '.x{writing-mode:vertical-rl}', '.x::file-selector-button{vertical-align:top;height:60px}', '.x::file-selector-button{display:block}','.x{overflow:visible;white-space:normal;text-align:right;width:120px}', '.x::before{content:"before"}']) {
    s.textContent = css;
    const at = [];
    for (const h of ['<input type=file class=x>', '<input type=file class=x multiple>', '<input type=file class=x disabled>']) {
      const d = document.createElement('div'); d.innerHTML = 'xy' + h + 'z<span></span>'; document.body.append(d);
      const o = d.getBoundingClientRect(), q = d.children[0].getBoundingClientRect(), e = d.children[1].getBoundingClientRect(), cs = getComputedStyle(d.children[0]);
      at.push([q.x - o.x, q.y - o.y, Math.round(q.width), q.height, o.height, e.y - o.y, cs.display, cs.overflowX, cs.whiteSpace, cs.textAlign, d.children[0].scrollHeight].join(' '));
      d.remove();
    }
    out.push('size ' + css + ': ' + at.join(', '));
  }
  // what changes later
  s.textContent = '';
  const d = document.createElement('div'); d.innerHTML = '<input type=file class=x style="field-sizing:content">'; document.body.append(d);
  const x = d.firstChild, w = (k) => out.push(k + ' ' + Math.round(x.getBoundingClientRect().width));
  w('none'); x.multiple = true; w('multiple'); x.multiple = false; w('one');
  const dt = new DataTransfer(); dt.items.add(new File(['a'], 'a file with a long name.txt')); x.files = dt.files; w('chosen');
  dt.items.add(new File(['b'], 'b')); x.multiple = true; x.files = dt.files; w('two'); x.value = ''; w('emptied');
  x.type = 'text'; w('text'); x.type = 'file'; w('file'); x.className = ''; s.textContent = '.y::file-selector-button{padding:20px}'; w('sheet'); x.className = 'y'; w('class');
  const r = x.getBoundingClientRect(); out.push('at the button ' + (document.elementFromPoint(r.x + 5, r.y + 10) === x) + ', at the text ' + (document.elementFromPoint(r.right - 5, r.y + r.height / 2) === x));
  return out.join('\n');
})()

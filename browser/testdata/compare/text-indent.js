// The widths text-indent gives floats, min-content (m) and max-content (x)
// ones, and its values.
(() => {
  const widths = [...document.querySelectorAll('div')].map(d => d.className + ' ' + [...d.children].map(e => Math.round(e.getBoundingClientRect().width * 10) / 10).join(' ')).join('\n');
  const values = ['20px hanging','hanging 20px','20px each-line hanging','each-line 20px','hanging each-line -2em','hanging','20px 20px','10%','20px foo','20px HANGING','hanging 20px each-line'].map(v => { document.body.style.textIndent = ''; document.body.style.textIndent = v; return v + ' → ' + document.body.style.textIndent + ' | ' + getComputedStyle(document.body).textIndent }).join('\n');
  return widths + '\n' + values;
})()

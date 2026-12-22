// What the cases of cases.json look at: loaded into each one's page, in
// Chrome (chrome.mjs) and in the tests (TestEditingAsChrome).
window.L = [];
var kind = document.documentElement.dataset.kind;
// where to click for @id or @x,y
window.AT = (at) => {
  if (/^\d/.test(at)) return at.split(',').map(Number);
  const r = document.getElementById(at).getBoundingClientRect();
  return [r.x + Math.min(5, r.width / 2), r.y + r.height / 2];
};
// a text field: its selection as ^anchor and |focus, and its events
if (kind === 'field') {
  for (const t of ['beforeinput', 'input', 'select', 'change'])
    addEventListener(t, (e) => L.push((e.type === 'beforeinput' ? 'b:' : e.type === 'input' ? '' : e.type) + (e.inputType || '') + (e.data != null ? '=' + e.data : '')), true);
  var S = () => {
    const e = document.activeElement, v = e.value;
    if (v == null) return e.nodeName;
    const s = e.selectionStart, n = e.selectionEnd, m = e.selectionDirection === 'backward' ? ['|', '^'] : ['^', '|'];
    return (e.id + ' ' + (s === n ? v.slice(0, s) + '|' + v.slice(s) : v.slice(0, s) + m[0] + v.slice(s, n) + m[1] + v.slice(n))).replace(/\n/g, '/') + '  [' + L.splice(0).join(' ') + ']';
  };
}
// an editing host: its markup with the selection in it (~ no-break space,
// ¶ line feed), and its events
if (kind === 'rich') {
  for (const t of ['beforeinput', 'input'])
    addEventListener(t, (e) => L.push((e.type === 'beforeinput' ? 'b:' : '') + (e.inputType || '') + (e.data != null ? '=' + e.data : '')), true);
  var S = () => {
    const s = getSelection(), host = document.getElementById('e');
    if (!s.rangeCount) return 'none';
    const mark = (n, o) => (!s.isCollapsed && n === s.anchorNode && o === s.anchorOffset ? '^' : '') + (n === s.focusNode && o === s.focusOffset ? '|' : '');
    const show = (n) => {
      let r = '';
      if (n.nodeType === 3) {
        for (let i = 0; i <= n.data.length; i++) r += mark(n, i) + (n.data[i] ?? '');
        return r.replace(/\u00a0/g, '~').replace(/\n/g, '¶');
      }
      for (let i = 0; i <= n.childNodes.length; i++) r += mark(n, i) + (n.childNodes[i] ? show(n.childNodes[i]) : '');
      if (n === host) return r;
      return n.cloneNode().outerHTML.replace(/<\/.*/, '') + (/^(BR|IMG|HR|INPUT)$/.test(n.nodeName) ? '' : r + '</' + n.localName + '>');
    };
    return (document.activeElement === host ? '' : document.activeElement.nodeName + ' ') + show(host) + '  [' + L.splice(0).join(' ') + ']';
  };
  var P = (path, o) => [path.reduce((n, i) => n.childNodes[i], document.getElementById('e')), o];
  var sel = (a, b = a) => getSelection().setBaseAndExtent(...a, ...b);
}
// all events of the keys, in order (keyup and selectionchange, whose times
// differ, aside), with their target ranges, and the content
if (kind === 'events') {
  window.no = '';
  const name = (n) => n.nodeType === 3 ? '"' + n.data.replace(/\u00a0/g, '~') + '"' : n.localName + (n.id ? '#' + n.id : '');
  for (const t of ['keydown', 'keypress', 'beforeinput', 'textInput', 'input', 'paste', 'cut']) document.addEventListener(t, (e) => {
    if (/^(Control|Shift|Alt|Meta)$/.test(e.key)) return;
    if (t === no) e.preventDefault();
    let s = t + '@' + name(e.target);
    if (t === 'beforeinput' || t === 'input') s += ' ' + e.inputType + ' ' + JSON.stringify(e.data) + (e.dataTransfer ? ' text=' + JSON.stringify(e.dataTransfer.getData('text/plain')) : '') + (e.cancelable ? ' cancelable' : '') +
      ' ' + e.getTargetRanges().map((r) => [name(r.startContainer), r.startOffset, name(r.endContainer), r.endOffset]).join(' ');
    if (t === 'textInput') s += ' ' + e.constructor.name + ' ' + JSON.stringify(e.data) + (e.cancelable ? ' cancelable' : '') + (e.composed ? ' composed' : '') + (e.bubbles ? ' bubbles' : '') + ' ' + e.which;
    L.push(s.trim());
  }, true);
  var sel = (a, ao, b, bo) => getSelection().setBaseAndExtent(a, ao, b || a, b ? bo : ao);
  var S = () => L.splice(0).join('; ') + ' → ' + JSON.stringify(e.value ?? e.innerHTML);
}
// where the focus is, through frames and shadow trees (+ :focus-visible),
// the focus events, with the page's scroll position as they came, and how
// far the page and its scrollers (data-s) are scrolled
if (kind === 'focus') {
  const name = (n) => n === window ? 'window' : n.id || n.nodeName;
  for (const t of ['focus', 'blur']) addEventListener(t, (e) => L.push(t + '@' + name(e.target) + (scrollY ? ':' + Math.round(scrollY) : '')), true);
  var S = () => {
    const at = [], far = [[scrollX, scrollY], ...[...document.querySelectorAll('[data-s]')].map((s) => [s.scrollLeft, s.scrollTop])];
    for (let e = document.activeElement; e;) {
      at.push(name(e) + (e.matches(':focus-visible') ? '+' : ''));
      e = e.shadowRoot ? e.shadowRoot.activeElement : e.contentDocument ? e.contentDocument.activeElement : null;
    }
    return at.join('/') + (far.flat().some((x) => x) ? ' at ' + far.map((p) => p.map(Math.round)).join(' ') : '') + '  [' + L.splice(0).join(' ') + ']';
  };
}
// date and time fields: where the focus is, each one's segments (§id, which
// chrome.mjs and the tests fill in) and value, and the events
if (kind === 'date') {
  for (const t of ['beforeinput', 'input', 'change', 'focus', 'blur', 'invalid', 'submit', 'select'])
    addEventListener(t, (e) => { L.push(t + (e.target.id === 'd' ? '' : '@' + e.target.id) + (e.inputType ? '=' + e.inputType : '')); if (t === 'submit') e.preventDefault(); }, true);
  var S = () => (document.activeElement.id || document.activeElement.nodeName) + ' ' + [...document.querySelectorAll('input')].map((d) =>
    (/^(date|time|month|week)/.test(d.type) ? '§' + d.id + ' ' : d.id + ' ') + JSON.stringify(d.value) + (d.validity.badInput ? ' bad' : '')).join(' ') + '  [' + L.splice(0).join(' ') + ']';
}

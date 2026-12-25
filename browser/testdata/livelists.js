// Changes a tree at random and checks live lists, ids and queries against
// plain walks. Returns the first differences.
((seed, steps) => {
  let s = seed; const rnd = (n) => (s = (s * 1103515245 + 12345) & 0x7fffffff) % n, pick = (a) => a[rnd(a.length)], bad = [];
  document.body.innerHTML = '<div id="top"></div>';
  const top = document.getElementById('top'), tags = ['div', 'p', 'option', 'select', 'optgroup', 'b', 'table', 'tr', 'td'], ids = ['a', 'b', 'c', 'd', 'e', 'A'];
  const outside = document.createElement('div'), frag = document.createDocumentFragment();
  const make = () => { const e = document.createElement(pick(tags)); if (rnd(3) == 0) e.id = pick(ids); if (rnd(3) == 0) e.className = pick(ids); return e };
  const walk = (n, f) => { for (let c = n.firstChild; c; c = c.nextSibling) { if (c.nodeType == 1) f(c); walk(c, f) } };
  const all = (n, f) => { const r = []; walk(n, (e) => f(e) && r.push(e)); return r };
  const kids = (n, els) => { const r = []; for (let c = n.firstChild; c; c = c.nextSibling) if (!els || c.nodeType == 1) r.push(c); return r };
  const same = (what, got, want) => { got = [...got]; if (got.length != want.length || got.some((x, i) => x !== want[i])) bad.push(what + ': ' + got.length + ' nodes, want ' + want.length) };
  const live = document.getElementsByTagName('p'), liveIn = top.getElementsByTagName('b'), cls = document.getElementsByClassName('a'), docAll = document.all;
  const pool = [top, outside, frag];
  const up = (e, f) => { for (let p = e.parentNode; p; p = p.parentNode) if (p.nodeType == 1 && f(p)) return true; return false };
  for (let i = 0; i < steps && bad.length < 5; i++) {
    const n = pick(pool), p = pick(pool);
    try {
      switch (rnd(17)) {
      case 0: case 1: case 2: p.appendChild(n === top ? make() : n); break;
      case 3: case 4: { const e = make(); pool.push(e); p.insertBefore(e, p.firstChild); break }
      case 5: if (n !== top) n.remove && n.remove(); break;
      case 6: if (n.setAttribute) n.id = pick(ids); break;
      case 7: if (n.removeAttribute) n.removeAttribute('id'); break;
      case 8: if (n.setAttribute) n.className = pick(ids); break;
      case 9: if (n !== top && p !== top) rnd(2) ? p.replaceChildren(n) : p.replaceChildren(n, make(), 'x'); break;
      case 10: if (n.innerHTML !== undefined && rnd(3) == 0) n.innerHTML = '<p id="' + pick(ids) + '"><b id="' + pick(ids) + '">x</b></p>t'; break;
      case 11: if (n !== top && p !== top && p.parentNode) p.parentNode.replaceChild(n, p); break;
      case 12: if (n.setAttribute) n.setAttribute('data-x', i); break;
      case 13: p.append(n === top ? 'x' : n, 'y', make()); break;
      case 14: if (n !== top && n.outerHTML && n.parentNode && rnd(3) == 0) n.outerHTML = '<div id="' + pick(ids) + '"><p></p></div>'; break;
      case 15: if (n.cloneNode && n !== top) p.appendChild(n.cloneNode(true)); break;
      case 16: { const r = document.createRange(); r.selectNodeContents(n); if (n !== top && rnd(2)) r.deleteContents(); else if (n !== top) p.appendChild(r.extractContents()) }
      }
    } catch (e) { if (e.name != 'HierarchyRequestError' && e.name != 'NotFoundError' && e.name != 'NoModificationAllowedError') bad.push(String(e.stack || e)) }
    if (pool.length > 40) pool.splice(3 + rnd(30), 5);
    if (!top.isConnected) document.body.append(top);
    const q = pick(pool), id = pick(ids), id2 = pick(ids);
    if (rnd(3) == 0) {
      same(i + ' childNodes', q.childNodes, kids(q)); same(i + ' children', q.children, kids(q, true));
      if (q.childElementCount != kids(q, true).length) bad.push(i + ' childElementCount');
    }
    for (const x of [top, outside, frag]) if (rnd(3) == 0) same(i + ' childNodes', x.childNodes, kids(x));
    if (rnd(4) == 0) same(i + ' getElementsByTagName', live, all(document, (e) => e.localName == 'p'));
    if (rnd(4) == 0) same(i + ' within', liveIn, all(top, (e) => e.localName == 'b'));
    if (rnd(4) == 0) same(i + ' class', cls, all(document, (e) => e.classList.contains('a')));
    if (rnd(8) == 0) same(i + ' all', docAll, all(document, () => true));
    const byId = all(document, (e) => e.id == id);
    const named = window[id];
    if (byId.length > 1) same(i + ' window.' + id, named, byId);
    else if (named !== byId[0]) bad.push(i + ' window.' + id);
    if (document.getElementById(id) !== (byId[0] || null)) bad.push(i + ' getElementById ' + id);
    if (rnd(3) == 0) {
      const f = frag.getElementById(id), w = all(frag, (e) => e.id == id)[0] || null;
      if (f !== w) bad.push(i + ' in a fragment');
      for (const root of [document, q]) {
        same(i + ' #id', root.querySelectorAll('#' + id), all(root, (e) => e.id == id));
        if (root.querySelector('p#' + id) !== (all(root, (e) => e.localName == 'p' && e.id == id)[0] || null)) bad.push(i + ' p#id');
        same(i + ' #id p', root.querySelectorAll('#' + id + ' p'), all(root, (e) => e.localName == 'p' && up(e, (p) => p.id == id)));
        same(i + ' #id > *', root.querySelectorAll('#' + id + ' > *'), all(root, (e) => e.parentNode.id == id));
        same(i + ' #id #id', root.querySelectorAll('#' + id2 + ' #' + id), all(root, (e) => e.id == id && up(e, (p) => p.id == id2)));
        same(i + ' #id ~ *', root.querySelectorAll('#' + id + ' ~ *'), all(root, (e) => { for (let p = e.previousElementSibling; p; p = p.previousElementSibling) if (p.id == id) return true; return false }));
        same(i + ' #id + * b', root.querySelectorAll('#' + id + ' + * b'), all(root, (e) => e.localName == 'b' && up(e, (p) => p.previousElementSibling && p.previousElementSibling.id == id)));
        same(i + ' :not(#id)', root.querySelectorAll('b:not(#' + id + ')'), all(root, (e) => e.localName == 'b' && e.id != id));
        same(i + ' #id, p', root.querySelectorAll('#' + id + ', p'), all(root, (e) => e.localName == 'p' || e.id == id));
      }
    }
  }
  return bad.slice(0, 5).join('\n');
})

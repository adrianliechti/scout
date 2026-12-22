// Which records mutation observers get, in which order.
(async () => {
  const out = [];
  const tick = () => new Promise(r => setTimeout(r));
  const name = n => n && (n.id || n.nodeName);
  const show = who => recs => out.push(who + ': ' + recs.map(r => [r.type, name(r.target), [...r.addedNodes].map(name).join('+'), [...r.removedNodes].map(name).join('+'), r.attributeName, r.oldValue].join('/')).join(' '));
  const step = async (label, f) => { out.push('# ' + label); f(); await tick(); };
  const el = (id, ...kids) => { const e = document.createElement('div'); e.id = id; e.append(...kids); return e; };
  const c = el('c', 'text'), b = el('b', c), a = el('a', b), root = el('root', a);
  document.body.append(root);

  const all = { childList: true, attributes: true, characterData: true, subtree: true };
  const m2 = new MutationObserver(show('m2')), m1 = new MutationObserver(show('m1')), m3 = new MutationObserver(show('m3'));
  m1.observe(root, all);
  m2.observe(b, { attributes: true, attributeOldValue: true });
  await step('attribute seen by two', () => b.setAttribute('x', '1'));
  await step('old value for one', () => b.setAttribute('x', '2'));
  await step('order of making, not of observing', () => { m3.observe(root, all); m3.observe(b, all); b.setAttribute('x', '3'); });
  await step('no record twice', () => c.setAttribute('y', '1'));
  m3.disconnect();
  await step('changes in a tree just removed', () => { a.remove(); c.setAttribute('z', '1'); c.firstChild.data = 'q'; b.append(el('d')); });
  await step('not after the call', () => { c.setAttribute('z', '2'); });
  root.append(a);
  await tick();
  await step('removed twice', () => { b.remove(); c.remove(); c.setAttribute('z', '3'); });
  a.append(b); b.append(c);
  await tick();
  await step('disconnect ends it', () => { b.remove(); m1.disconnect(); c.setAttribute('z', '4'); });
  a.append(b);
  m1.observe(root, { attributes: true, subtree: true });
  await step('no childList record, but the attribute', () => { b.remove(); c.setAttribute('z', '5'); });
  await step('and not later', () => { c.setAttribute('z', '6'); });
  a.append(b);
  await step('observing again ends the transient ones', () => { b.remove(); m1.observe(root, { attributes: true }); c.setAttribute('z', '7'); });
  a.append(b);
  m1.observe(root, all);
  await step('replaced', () => { a.replaceChild(el('e'), b); c.setAttribute('z', '8'); });
  await step('replaceChildren', () => { a.replaceChildren(b); c.setAttribute('z', '9'); a.replaceChildren(); c.setAttribute('z', '10'); });
  await step('innerHTML', () => { a.innerHTML = '<i id=i>t</i>'; const i = a.firstChild; a.textContent = ''; i.firstChild.data = 'u'; });
  await step('filter', () => { m1.disconnect(); m1.observe(root, { attributeFilter: ['p'], subtree: true }); a.setAttribute('o', '1'); a.setAttribute('p', '1'); });
  await step('empty filter', () => { m1.disconnect(); m1.observe(root, { attributeFilter: [] }); root.setAttribute('p', '1'); });
  await step('takeRecords', () => { m1.disconnect(); m1.observe(root, all); a.setAttribute('p', '2'); show('taken')(m1.takeRecords()); });
  await step('made in a callback', () => {
    new MutationObserver((r, o) => { out.push('first ' + r.length + ' ' + (o instanceof MutationObserver)); if (r.length < 3) { a.setAttribute('p', 'x'); a.setAttribute('p', 'y'); a.setAttribute('p', 'z'); } else o.disconnect(); }).observe(a, { attributes: true });
    a.setAttribute('p', '3');
  });
  for (const opts of [undefined, {}, { attributes: false, attributeOldValue: true }, { attributes: false, attributeFilter: ['a'] }, { characterData: false, characterDataOldValue: true }, { attributeOldValue: true }, { characterDataOldValue: true }, { attributeOldValue: false }, { childList: 0 }]) {
    try { new MutationObserver(() => {}).observe(a, opts); out.push('ok ' + JSON.stringify(opts)); } catch (e) { out.push(e.name + ': ' + e.message); }
  }
  for (const f of [() => new MutationObserver(), () => new MutationObserver(1), () => MutationObserver(() => {}), () => new MutationObserver(() => {}).observe(1, all), () => MutationObserver.prototype.observe.call({}, a, all)])
    try { f(); out.push('ok'); } catch (e) { out.push(e.name + ': ' + e.message); }
  return out.join('\n');
})()

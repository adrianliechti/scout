(async () => {
  const a = [...F], out = [], W = (n) => new Promise((r) => setTimeout(r, n));
  const part = async (name, f) => { ev.length = 0; await f(); await F.ready; out.push(name + ': ' + ev.join('; ')); };
  document.body.offsetHeight;
  while (a[0].status !== 'loaded' || a[1].status !== 'error') await W(5);
  await F.ready;
  out.push(ev.join('; '));
  out.push(a.map((f) => [f.family, f.weight, f.style, f.stretch, f.unicodeRange, f.display, f.ascentOverride, f.status].join('/')).join('; '));
  out.push([[...F][0] === a[0], F.has(a[0]), F.add(a[0]) === F, F.delete(a[0]), F.size, a[0].load() === a[0].loaded, F.entries()].join());
  await part('load', async () => { const p = a[2].load(); ev.push(a[2].status, F.status, p === a[2].loaded); await p; ev.push('p'); await F.ready; ev.push('ready'); });
  await part('set', async () => { const l = await F.load('16px Good One', 'ab'); ev.push(l.length, l[0] === a[0]);
    ev.push((await F.load('16px Nothing')).length); await F.load('16px Bad').catch((e) => ev.push(e.name)); await F.load('nope').catch((e) => ev.push(e.name)); });
  await part('add', async () => { const m = new FontFace('New', 'url(good.woff2?2)'); F.add(m); m.load().then(() => ev.push('m')); ev.push(F.status, [...F].map((f) => f.family).join()); });
  await part('fail', async () => { const q = new FontFace('New2', 'url(none.woff2?2)'); F.add(q); q.load().catch((e) => ev.push(e.name)); });
  const r = document.styleSheets[0].cssRules[1];
  out.push('rule: ' + [r.style.getPropertyValue('src'), r.style.length, r.cssText].join());
  r.style.setProperty('font-weight', 'x');
  r.style.setProperty('font-weight', '900');
  out.push([[...F][1] === a[1], [...F][1].weight].join());
  F.clear();
  out.push(F.size);
  document.styleSheets[0].deleteRule(1);
  out.push([F.size, F.has(a[1])].join());
  return out.join('\n');
})()

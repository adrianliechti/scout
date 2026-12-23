// ::before, ::after and the parts of controls run transitions of their own:
// their values, events and Animation objects.
(async () => {
  const out = [], events = [];
  for (const t of ['transitionrun', 'transitionstart', 'transitionend', 'transitioncancel'])
    document.addEventListener(t, (e) => events.push([t, e.target.className, e.propertyName, e.elapsedTime, e.pseudoElement].join(' ')));
  const q = (s) => document.querySelector(s);
  q('dialog').showModal();
  const frame = () => new Promise((r) => requestAnimationFrame(() => setTimeout(r)));
  await frame(); await frame();
  const what = { u: ['::after', 'transform,background-color,width'], c: ['::before', 'color'], d: ['::before', 'color'], e: ['::before', 'color'], g: ['::before', 'opacity,content'], h: ['::before', 'opacity,display'],
    p: ['::placeholder', 'color'], f: ['::file-selector-button', 'background-color'], m: ['::marker', 'color'], s: ['::selection', 'color'], b: ['::backdrop', 'background-color'], a: ['::before', 'margin-left'] };
  const names = (k) => what[k][1].split(',').map((p) => p + ' ' + getComputedStyle(q('.' + k), what[k][0]).getPropertyValue(p)).join('; ');
  const desc = (a) => [a.constructor.name, a.transitionProperty || a.animationName, a.effect.target.className, a.effect.pseudoElement, a.effect.getComputedTiming().duration, a.playState, a.effect.getKeyframes().map((f) => Object.keys(f).filter((k) => !/offset|omposite/i.test(k)).map((k) => k + ':' + f[k]).join(',')).join(' > ')].join(' ');
  const all = () => document.getAnimations().map(desc);
  for (const k in what) out.push('before ' + k + ': ' + names(k));
  for (const k in what) {
    const e = q('.' + k);
    e.classList.add('on');
    getComputedStyle(e, what[k][0]).color;
    const as = all(); out.push(k + ' animations: ' + as.length); out.push(...as.map((s) => '  ' + s));
    out.push('  own ' + e.getAnimations().length + ', subtree ' + e.getAnimations({ subtree: true }).length);
    for (const a of document.getAnimations()) { a.pause(); a.currentTime = 400; }
    out.push('  at 400: ' + names(k));
    for (const a of document.getAnimations()) a.currentTime = 700;
    out.push('  at 700: ' + names(k) + ' / ' + document.getAnimations().length);
    // back: reversed ones
    e.classList.remove('on'); names(k);
    out.push('  back: ' + document.getAnimations().map((a) => (a.transitionProperty || a.animationName) + ' ' + Math.round(a.effect.getComputedTiming().duration)).join(', '));
    for (const a of document.getAnimations()) a.finish();
    out.push('  finished: ' + names(k) + ' / ' + document.getAnimations().length);
    await frame(); await frame();
    out.push('  events: ' + events.splice(0).sort().join(', '));
  }
  // cancelled by display: none
  const u = q('.u'); u.classList.add('on'); getComputedStyle(u, '::after').width; out.push('shown ' + document.getAnimations().length);
  u.style.display = 'none'; getComputedStyle(u, '::after').width; out.push('hidden ' + document.getAnimations().length);
  u.style.display = ''; getComputedStyle(u, '::after').width; out.push('shown again ' + document.getAnimations().length + ' ' + names('u'));
  u.classList.remove('on'); getComputedStyle(u, '::after').width; out.push('off ' + document.getAnimations().length); u.remove(); out.push('removed ' + document.getAnimations().length);
  return out.join('\n');
})()

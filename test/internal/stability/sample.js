// Runs in both engines before page scripts. Compare the same nodes on
// consecutive animation frames, not whichever element now has the same
// DOM path. Sample landmarks first so a long menu cannot hide the headline.
(selector => {
  if (window !== top) return;
  if (selector) document.querySelector(selector); // validate before installing the sampler
  const groups = selector ? [[selector, 128]] : [
    ['h1,main,article,header,footer,nav,form', 20],
    ['h2,h3,p,figure,iframe,img,video', 56],
    ['button,input,a', 24]
  ];
  let dirty = true, nodes = [], last = new Map(), x, y, raf;
  const watch = groups.map(([query]) => query).join(",");
  const empty = () => ({frames: 0, pairs: 0, seen: 0, moves: 0, resizes: 0, displacement: {px: 0}});
  let stats = empty();
  const observer = new MutationObserver(() => { dirty = true; });
  observer.observe(document, {childList: true, subtree: true});
  const name = el => (el.localName + (el.id ? '#' + el.id : '') +
    (el.getAttribute('class') || '').trim().split(/\s+/).slice(0, 2)
        .map(c => c ? '.' + c : '').join('')).slice(0, 120);
  const visible = {opacityProperty:true, visibilityProperty:true, contentVisibilityAuto:true};
  function sample(now) {
    const scroll = x !== scrollX || y !== scrollY;
    if (scroll || dirty) {
      dirty = false;
      const chosen = new Set();
      for (const [query, limit] of groups) {
        const all = document.querySelectorAll(query);
        for (let i = 0; i < Math.min(limit, all.length); ++i) chosen.add(all[i]);
      }
      // A long navigation can exhaust the limits above. Include a
      // few landmarks in the current viewport after scrolling down.
      if (scrollY || scrollX) {
        for (const fy of [.1,.3,.5,.7,.9]) for (const fx of [.2,.5,.8]) {
          const el = document.elementFromPoint(fx*innerWidth, fy*innerHeight)?.closest(watch);
          if (el) chosen.add(el);
        }
      }
      nodes = [...chosen];
    }
    // A scroll can change every viewport coordinate, including sticky
    // elements. Re-establish a baseline at the new scroll position.
    if (scroll) last.clear();
    x = scrollX; y = scrollY;
    const next = new Map();
    const w = innerWidth, h = innerHeight;
    let paired = false, moved = false, resized = false;
    for (const el of nodes) {
      const r = el.getBoundingClientRect();
      if (r.width <= 0 || r.height <= 0 || r.right <= 0 || r.bottom <= 0 ||
          r.left >= w || r.top >= h || !el.checkVisibility(visible)) continue;
      const to = [r.x, r.y, r.width, r.height];
      const track = last.get(el);
      if (!track) {
        next.set(el, {first: to, rect: to});
        continue;
      }
      const {first, rect: from} = track;
      track.rect = to;
      next.set(el, track);
      paired = true;
      // Two font swaps can move an element in one frame in one engine
      // and in two in another. Also compare against its first position
      // in this uninterrupted sequence of visible, unscrolled frames.
      const offset = Math.max(Math.abs(to[0]-first[0]), Math.abs(to[1]-first[1]));
      if (offset > 2 && offset > stats.displacement.px)
        stats.displacement = {px:offset, at:now, node:name(el), from:first, to};
      const move = Math.max(Math.abs(to[0]-from[0]), Math.abs(to[1]-from[1]));
      // Ignore growth past the viewport, e.g. an article gaining
      // paragraphs several screens down.
      const dw = r.right >= w && from[0]+from[2] >= w ? 0 : Math.abs(to[2]-from[2]);
      const dh = r.bottom >= h && from[1]+from[3] >= h ? 0 : Math.abs(to[3]-from[3]);
      const size = Math.max(dw, dh);
      if (move <= 2 && size <= 2) continue;
      if (move > 2) {
        moved = true;
        if (!stats.move || stats.move.px < move)
          stats.move = {px:move, at:now, node:name(el), from, to};
      }
      if (size > 2) {
        resized = true;
        if (!stats.resize || stats.resize.px < size)
          stats.resize = {px:size, at:now, node:name(el), from, to};
      }
    }
    if (paired) ++stats.pairs;
    if (moved) ++stats.moves;
    if (resized) ++stats.resizes;
    if (next.size) ++stats.frames;
    stats.seen = Math.max(stats.seen, next.size);
    last = next;
    raf = requestAnimationFrame(sample);
  }
  Object.defineProperty(window, '__scoutLayoutSamples', {value: keep => {
    const result = JSON.stringify(stats);
    if (keep) {
      stats = empty();
      last.clear();
    } else {
      cancelAnimationFrame(raf);
      observer.disconnect();
    }
    return result;
  }});
  raf = requestAnimationFrame(sample);
})

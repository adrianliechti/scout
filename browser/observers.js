(function (N) {
  'use strict';
  // Intersection Observer (https://w3c.github.io/IntersectionObserver/) and
  // Resize Observer (https://drafts.csswg.org/resize-observer/). observe.go
  // measures, and calls observeIntersections, gatherResizes and
  // deliverResizes in the frames after a change of the layout.
  const G = globalThis;
  const define = (obj, name, value) =>
    Object.defineProperty(obj, name, { value, writable: true, configurable: true, enumerable: false });
  const defineGlobal = (name, value) => define(G, name, value);
  const tag = (cls, name) =>
    Object.defineProperty(cls.prototype, Symbol.toStringTag, { value: name, configurable: true });
  const isObject = (v) => v !== null && (typeof v === 'object' || typeof v === 'function');
  const setTimeout_ = G.setTimeout;
  const reportError_ = G.reportError;
  const report = (e) => {
    if (typeof reportError_ === 'function') reportError_.call(G, e);
    else setTimeout_(() => { throw e; }, 0);
  };
  // (of any realm of the page)
  const isElement = (v) => N.isNode(v) && v.nodeType === 1;
  const now = () => (G.performance ? G.performance.now() : Date.now());
  const ctorName = "Failed to construct 'IntersectionObserver': ";

  // A margin: one to four <length>s in px or <percentage>s, expanded like
  // the margin shorthand. Returns [[value, unit] x4].
  const numRe = /^([+-]?(?:\d+(?:\.\d+)?|\.\d+)(?:[eE][+-]?\d+)?)(px|%)$/i;
  function parseMargin(value, what) {
    const s = String(value).replace(/\/\*[\s\S]*?(?:\*\/|$)/g, ' ');
    const toks = s.split(/[\t\n\f\r ]+/).filter(Boolean);
    const bad = () => new DOMException(`${ctorName}${what} must be specified in pixels or percent.`, 'SyntaxError');
    if (toks.length > 4) throw bad();
    const vals = toks.map((t) => {
      const m = numRe.exec(t);
      if (!m) throw bad();
      const v = Number(m[1]);
      return [v === 0 ? 0 : v, m[2] === '%' ? '%' : 'px'];
    });
    if (vals.length === 0) return [[0, 'px'], [0, 'px'], [0, 'px'], [0, 'px']];
    if (vals.length === 1) return [vals[0], vals[0], vals[0], vals[0]];
    if (vals.length === 2) return [vals[0], vals[1], vals[0], vals[1]];
    if (vals.length === 3) return [vals[0], vals[1], vals[2], vals[1]];
    return vals;
  }
  const marginString = (m) => m.map(([v, u]) => v + u).join(' ');
  const restrictedDouble = (v) => {
    const n = Number(v);
    if (!Number.isFinite(n)) throw new TypeError(`${ctorName}The provided double value is non-finite.`);
    return n;
  };

  // ---------------------------------------------------------------- entries
  const ES = new WeakMap();
  const entryRec = (o) => ES.get(o) || (() => { throw new TypeError('Illegal invocation'); })();
  const rectOf = (r) => (r == null ? null : N.global('DOMRectReadOnly').fromRect(r));
  class IntersectionObserverEntry {
    constructor(init) {
      if (arguments.length < 1) throw new TypeError("Failed to construct 'IntersectionObserverEntry': 1 argument required, but only 0 present.");
      if (!isObject(init)) throw new TypeError("Failed to construct 'IntersectionObserverEntry': The provided value is not of type 'IntersectionObserverEntryInit'.");
      for (const k of ['boundingClientRect', 'intersectionRect', 'rootBounds', 'target', 'time']) {
        if (!(k in init)) throw new TypeError(`Failed to construct 'IntersectionObserverEntry': required member ${k} is undefined.`);
      }
      const ratio = init.intersectionRatio === undefined ? 0 : Number(init.intersectionRatio);
      ES.set(this, {
        time: Number(init.time), rootBounds: rectOf(init.rootBounds), boundingClientRect: rectOf(init.boundingClientRect),
        intersectionRect: rectOf(init.intersectionRect), isIntersecting: !!init.isIntersecting,
        isVisible: !!init.isVisible, intersectionRatio: ratio, target: init.target,
      });
    }
  }
  for (const k of ['time', 'rootBounds', 'boundingClientRect', 'intersectionRect', 'isIntersecting', 'isVisible', 'intersectionRatio', 'target']) {
    Object.defineProperty(IntersectionObserverEntry.prototype, k, { get() { return entryRec(this)[k]; }, enumerable: true, configurable: true });
  }
  tag(IntersectionObserverEntry, 'IntersectionObserverEntry');
  const newEntry = (r) => { const e = Object.create(IntersectionObserverEntry.prototype); ES.set(e, r); return e; };

  // ---------------------------------------------------------------- observers
  const OS = new WeakMap();
  const obs = (o) => OS.get(o) || (() => { throw new TypeError('Illegal invocation'); })();
  const live = []; // observers with targets, in creation order
  const resizers = []; // the same of ResizeObservers
  const created = new WeakMap();
  let seq = 0;
  let taskQueued = false;
  const register = (list, o) => {
    if (!list.includes(o)) {
      let i = list.length;
      while (i > 0 && created.get(list[i - 1]) > created.get(o)) i--;
      list.splice(i, 0, o);
    }
    N.observeLayout(true);
  };
  const unregister = (list, o) => {
    const i = list.indexOf(o);
    if (i >= 0) list.splice(i, 1);
    if (!live.length && !resizers.length) N.observeLayout(false);
  };

  const rectAt = (m, i) => N.global('DOMRectReadOnly').fromRect({ x: m[i], y: m[i + 1], width: m[i + 2], height: m[i + 3] });
  N.observeIntersections = () => {
    let queued = false;
    const time = now();
    for (const o of live.slice()) {
      const s = OS.get(o);
      for (const [target, reg] of s.targets) {
        // (a target out of view that was out of view needs no measures)
        const m = N.intersect(s.area, target, reg.index !== 0 || reg.intersecting);
        if (m === undefined) continue;
        const ratio = m[0];
        let index = 0;
        if (ratio >= 0) for (const th of s.thresholds) { if (ratio < th) break; index++; }
        const isIntersecting = index > 0;
        if (index === reg.index && isIntersecting === reg.intersecting) continue;
        reg.index = index;
        reg.intersecting = isIntersecting;
        s.queue.push(newEntry({
          time, rootBounds: m.length > 9 ? rectAt(m, 9) : null, boundingClientRect: rectAt(m, 1),
          intersectionRect: isIntersecting ? rectAt(m, 5) : new (N.global('DOMRectReadOnly'))(), isIntersecting,
          isVisible: false, intersectionRatio: isIntersecting ? ratio : 0, target,
        }));
        queued = true;
      }
    }
    if (queued) queueTask();
  };
  function queueTask() {
    if (taskQueued) return;
    taskQueued = true;
    setTimeout_(() => {
      taskQueued = false;
      const list = live.filter((o) => OS.get(o).queue.length);
      const notify = (o) => {
        const s = OS.get(o);
        if (!s.queue.length) return;
        const entries = s.queue;
        s.queue = [];
        s.cb.call(o, entries, o);
      };
      // (microtasks run after each callback)
      for (const o of list.slice(1)) setTimeout_(notify, 0, o);
      if (list.length) notify(list[0]);
    }, 0);
  }

  class IntersectionObserver {
    constructor(callback, options) {
      if (arguments.length < 1) throw new TypeError(ctorName + '1 argument required, but only 0 present.');
      if (typeof callback !== 'function') throw new TypeError(ctorName + "The callback provided as parameter 1 is not a function.");
      if (options !== undefined && options !== null && !isObject(options)) throw new TypeError(ctorName + "The provided value is not of type 'IntersectionObserverInit'.");
      const o = options || {};
      // dictionary members, in order: delay, root, rootMargin, scrollMargin, threshold, trackVisibility
      let delay = o.delay === undefined ? 0 : Math.trunc(Number(o.delay)) || 0;
      let root = o.root === undefined ? null : o.root;
      if (root !== null && !(N.isNode(root) && (root.nodeType === 1 || root.nodeType === 9))) throw new TypeError(ctorName + "The provided value is not of type '(Element or Document)'.");
      const rootMargin = o.rootMargin === undefined ? '0px' : String(o.rootMargin);
      const scrollMargin = o.scrollMargin === undefined ? '0px' : String(o.scrollMargin);
      let thresholds;
      const th = o.threshold;
      if (th === undefined) thresholds = [0];
      else if (isObject(th) && typeof th[Symbol.iterator] === 'function') thresholds = Array.from(th, restrictedDouble);
      else thresholds = [restrictedDouble(th)];
      const trackVisibility = !!o.trackVisibility;
      const margin = parseMargin(rootMargin, 'rootMargin');
      const sMargin = parseMargin(scrollMargin, 'scrollMargin');
      for (const t of thresholds) if (t < 0 || t > 1) throw new RangeError(ctorName + 'Threshold values must be numbers between 0 and 1');
      thresholds.sort((a, b) => a - b);
      if (!thresholds.length) thresholds.push(0);
      if (trackVisibility && delay < 100) delay = 100;
      OS.set(this, {
        cb: callback, root, margin, sMargin, thresholds: Object.freeze(thresholds), delay, trackVisibility,
        targets: new Map(), queue: [], area: N.observerRoot(root, margin, sMargin),
      });
      created.set(this, seq++);
    }
    get root() { return obs(this).root; }
    get rootMargin() { return marginString(obs(this).margin); }
    get scrollMargin() { return marginString(obs(this).sMargin); }
    get thresholds() { return obs(this).thresholds; }
    get delay() { return obs(this).delay; }
    get trackVisibility() { return obs(this).trackVisibility; }
    observe(target) {
      const s = obs(this);
      if (!isElement(target)) throw new TypeError("Failed to execute 'observe' on 'IntersectionObserver': parameter 1 is not of type 'Element'.");
      if (s.targets.has(target)) return;
      s.targets.set(target, { index: -1, intersecting: false });
      register(live, this);
    }
    unobserve(target) {
      const s = obs(this);
      if (!isElement(target)) throw new TypeError("Failed to execute 'unobserve' on 'IntersectionObserver': parameter 1 is not of type 'Element'.");
      s.targets.delete(target);
      if (!s.targets.size) unregister(live, this);
    }
    disconnect() {
      const s = obs(this);
      s.targets.clear();
      s.queue = [];
      unregister(live, this);
    }
    takeRecords() {
      const s = obs(this);
      const out = s.queue;
      s.queue = [];
      return out;
    }
  }
  tag(IntersectionObserver, 'IntersectionObserver');
  defineGlobal('IntersectionObserver', IntersectionObserver);
  defineGlobal('IntersectionObserverEntry', IntersectionObserverEntry);

  // ---------------------------------------------------------------- ResizeObserver
  const BOXES = ['content-box', 'border-box', 'device-pixel-content-box'];
  const RS = new WeakMap(); // observer -> { cb, targets: element -> { box, inline, block } }
  const resizer = (o) => RS.get(o) || (() => { throw new TypeError('Illegal invocation'); })();
  const SIZES = new WeakMap();
  const sizeRec = (o) => SIZES.get(o) || (() => { throw new TypeError('Illegal invocation'); })();
  class ResizeObserverSize {
    constructor() { throw new TypeError("Failed to construct 'ResizeObserverSize': Illegal constructor"); }
    get inlineSize() { return sizeRec(this)[0]; }
    get blockSize() { return sizeRec(this)[1]; }
  }
  tag(ResizeObserverSize, 'ResizeObserverSize');
  const RE = new WeakMap(); // entry -> { target, m: what N.resized measured, and the objects made of it }
  const resizeRec = (o) => RE.get(o) || (() => { throw new TypeError('Illegal invocation'); })();
  const sizes = (entry, key, i) => {
    const r = resizeRec(entry);
    if (!r[key]) {
      const s = Object.create(ResizeObserverSize.prototype);
      SIZES.set(s, [r.m[i], r.m[i + 1]]);
      r[key] = Object.freeze([s]);
    }
    return r[key];
  };
  class ResizeObserverEntry {
    constructor() { throw new TypeError("Failed to construct 'ResizeObserverEntry': Illegal constructor"); }
    get target() { return resizeRec(this).target; }
    get contentRect() { const r = resizeRec(this); return r.rect || (r.rect = rectAt(r.m, 6)); }
    get contentBoxSize() { return sizes(this, 'content', 0); }
    get borderBoxSize() { return sizes(this, 'border', 2); }
    get devicePixelContentBoxSize() { return sizes(this, 'device', 4); }
  }
  tag(ResizeObserverEntry, 'ResizeObserverEntry');

  // An element of an SVG drawing is as large as its bounding box.
  const measure = (el, reg) => {
    const m = N.resized(el, reg.box, reg.inline, reg.block);
    if (m !== null) return m;
    let b;
    try { b = el.getBBox(); } catch (e) { /* not rendered */ }
    const w = b ? b.width : 0, h = b ? b.height : 0;
    const dpr = G.devicePixelRatio, px = reg.box === 2 ? dpr : 1;
    return w * px === reg.inline && h * px === reg.block ? undefined : [w, h, w, h, w * dpr, h * dpr, 0, 0, w, h];
  };
  let active = []; // the observers with active observations, and those: [observer, [[target, reg, measures]]]
  N.gatherResizes = (depth) => {
    active = [];
    let shallowest = Infinity, skipped = false;
    for (const o of resizers) {
      const list = [];
      for (const [target, reg] of RS.get(o).targets) {
        const m = measure(target, reg);
        if (m === undefined) continue;
        const d = N.treeDepth(target);
        if (d <= depth) { skipped = true; continue; }
        if (d < shallowest) shallowest = d;
        list.push([target, reg, m]);
      }
      if (list.length) active.push([o, list]);
    }
    return [active.length, shallowest, skipped];
  };
  N.deliverResizes = (i) => {
    const [o, list] = active[i];
    const s = RS.get(o), entries = [];
    for (const [target, reg, m] of list) {
      if (s.targets.get(target) !== reg) continue; // no longer observed
      reg.inline = m[2 * reg.box];
      reg.block = m[2 * reg.box + 1];
      const e = Object.create(ResizeObserverEntry.prototype);
      RE.set(e, { target, m });
      entries.push(e);
    }
    if (entries.length) s.cb.call(o, entries, o);
  };
  N.resizeLoop = () => {
    active = [];
    N.dispatchTrusted(G, new ErrorEvent('error', {
      message: 'ResizeObserver loop completed with undelivered notifications.', filename: G.location.href, cancelable: true,
    }));
  };

  const resizeTarget = (op, args) => {
    const what = `Failed to execute '${op}' on 'ResizeObserver': `;
    if (args.length < 1) throw new TypeError(`${what}1 argument required, but only 0 present.`);
    if (!isElement(args[0])) throw new TypeError(`${what}parameter 1 is not of type 'Element'.`);
    return what;
  };
  class ResizeObserver {
    constructor(callback) {
      const what = "Failed to construct 'ResizeObserver': ";
      if (arguments.length < 1) throw new TypeError(`${what}1 argument required, but only 0 present.`);
      if (typeof callback !== 'function') throw new TypeError(`${what}parameter 1 is not of type 'Function'.`);
      RS.set(this, { cb: callback, targets: new Map() });
      created.set(this, seq++);
    }
    disconnect() {
      resizer(this).targets.clear();
      unregister(resizers, this);
    }
    observe(target, options = undefined) {
      const { targets } = resizer(this);
      const what = resizeTarget('observe', arguments);
      let box = 0;
      if (options !== undefined && options !== null) {
        if (!isObject(options)) throw new TypeError(`${what}The provided value is not of type 'ResizeObserverOptions'.`);
        const v = options.box;
        if (v !== undefined && (box = BOXES.indexOf(String(v))) < 0) {
          throw new TypeError(`${what}Failed to read the 'box' property from 'ResizeObserverOptions': The provided value '${v}' is not a valid enum value of type ResizeObserverBoxOptions.`);
        }
      }
      const reg = targets.get(target);
      if (reg && reg.box === box) return;
      targets.delete(target);
      // (no size is reported yet, so that any is: 0 x 0 too)
      targets.set(target, { box, inline: -1, block: -1 });
      register(resizers, this);
    }
    unobserve(target) {
      const { targets } = resizer(this);
      resizeTarget('unobserve', arguments);
      targets.delete(target);
      if (!targets.size) unregister(resizers, this);
    }
  }
  tag(ResizeObserver, 'ResizeObserver');
  defineGlobal('ResizeObserver', ResizeObserver);
  defineGlobal('ResizeObserverEntry', ResizeObserverEntry);
  defineGlobal('ResizeObserverSize', ResizeObserverSize);
})

(function (N) {
  'use strict';
  // Standalone web APIs implemented in JS: Web Animations (timing model only),
  // Prioritized Task Scheduling, Web Locks, Cookie Store, HTML Sanitizer,
  // WebMCP (document.modelContext) and Payment Request.
  const G = globalThis;
  const define = (obj, name, value) =>
    Object.defineProperty(obj, name, { value, writable: true, configurable: true, enumerable: false });
  const defineGlobal = (name, value) => define(G, name, value);
  const tag = (cls, name) =>
    Object.defineProperty(cls.prototype, Symbol.toStringTag, { value: name, configurable: true });
  const getter = (obj, name, get, set) =>
    Object.defineProperty(obj, name, { get, set, configurable: true, enumerable: true });
  const illegal = () => { throw new TypeError('Illegal constructor'); };
  // Instances are created internally by passing this key to the constructor.
  const KEY = N.hiddenSymbol('internal');
  // Methods the animation classes call on each other, out of pages' sight.
  const HID = {};
  for (const k of ['origin', 'setTiming', 'activeDuration', 'endTime', 'frames', 'timingChanged', 'framesChanged', 'sync', 'pull', 'back', 'backed', 'adopt', 'name']) HID[k] = N.hiddenSymbol(k);
  const fire = (target, ev) => N.dispatchTrusted(target, ev);
  // Event handler IDL attributes (onfoo): the handler takes its place among
  // the listeners when first set, as the HTML spec requires.
  const handlerStore = new WeakMap();
  const handlers = (cls, names) => {
    for (const type of names) {
      Object.defineProperty(cls.prototype, 'on' + type, {
        configurable: true, enumerable: true,
        get() { const m = handlerStore.get(this); const h = m && m.get(type); return h ? h.fn : null; },
        set(v) {
          let m = handlerStore.get(this);
          if (!m) { m = new Map(); handlerStore.set(this, m); }
          let h = m.get(type);
          if (typeof v !== 'function') {
            if (h) { EventTarget.prototype.removeEventListener.call(this, type, h.listener); m.delete(type); }
            return;
          }
          if (h) { h.fn = v; return; }
          const self = this;
          h = { fn: v, listener(e) { const r = h.fn.call(self, e); if (r === false && e.cancelable) e.preventDefault(); } };
          m.set(type, h);
          EventTarget.prototype.addEventListener.call(this, type, h.listener);
        },
      });
    }
  };
  const domErr = (msg, name) => new DOMException(msg, name);
  const task = (fn, ms = 0) => setTimeout(fn, ms);
  const nowMs = () => performance.now();
  const isObj = (v) => v !== null && (typeof v === 'object' || typeof v === 'function');
  // Whether this realm's document is gone (navigated away from or discarded):
  // its APIs then stop doing work and calling back.
  const realmGone = () => typeof N.realmGone === 'function' && N.realmGone();
  const notActive = (method, iface) => domErr(`Failed to execute '${method}' on '${iface}': The document is not fully active.`, 'InvalidStateError');
  // Another realm's object of class iface, with a method of ours borrowed
  // onto it: the call happens in that realm.
  const foreignOf = (o, iface) => typeof N.foreignBrand === 'function' && N.foreignBrand(o) === iface;

  // ---------------------------------------------------------------- Web Animations
  // The timing model runs here; N.animSync hands each animation's
  // keyframes and timing to the style engine (css_anim.go), which applies
  // its values whenever styles are read.
  const docTimelines = new WeakMap();
  const timelineDoc = new WeakMap();
  const docActive = (doc) => !!doc && (doc === document || doc.defaultView != null);

  const timelineOrigin = new WeakMap(); // DocumentTimeline -> originTime
  class AnimationTimeline {
    constructor() { if (new.target === AnimationTimeline) illegal(); }
    // a document timeline's time (Chrome has currentTime here only)
    get currentTime() {
      if (!timelineOrigin.has(this) || !docActive(timelineDoc.get(this))) return null;
      const now = typeof N.animNow === 'function' ? N.animNow() : nowMs();
      return Math.round((now - timelineOrigin.get(this)) * 1000) / 1000;
    }
    get duration() { return null; }
  }
  tag(AnimationTimeline, 'AnimationTimeline');
  class DocumentTimeline extends AnimationTimeline {
    constructor(opts = {}) {
      super();
      timelineOrigin.set(this, Number((opts && opts.originTime) || 0));
      timelineDoc.set(this, (opts && opts[KEY]) || document);
    }
    [HID.origin]() { return timelineOrigin.get(this); }
  }
  tag(DocumentTimeline, 'DocumentTimeline');
  const timelineFor = (doc) => {
    let t = docTimelines.get(doc);
    if (!t) { t = new DocumentTimeline({ [KEY]: doc }); docTimelines.set(doc, t); }
    return t;
  };
  getter(Document.prototype, 'timeline', function () { return timelineFor(this); });

  const timingDefaults = { delay: 0, direction: 'normal', duration: 'auto', easing: 'linear', endDelay: 0, fill: 'auto', iterationStart: 0, iterations: 1 };
  const fillModes = ['none', 'forwards', 'backwards', 'both', 'auto'];
  const directions = ['normal', 'reverse', 'alternate', 'alternate-reverse'];
  const validEasing = (e) => typeof N.easingAt !== 'function' || !Number.isNaN(N.easingAt(e, 0, false));
  const easingErr = (e) => new TypeError(`'${e}' is not a valid value for easing`);
  function normalizeTiming(base, input) {
    const t = Object.assign({}, base);
    if (input === undefined || input === null) return t;
    if (typeof input === 'number' || (typeof input === 'string' && input !== 'auto' && !isObj(input))) {
      t.duration = Number(input);
    } else if (input === 'auto') {
      t.duration = 'auto';
    } else if (isObj(input)) {
      for (const k of Object.keys(timingDefaults)) {
        if (input[k] !== undefined) t[k] = input[k];
      }
    }
    for (const k of ['delay', 'endDelay', 'iterationStart']) {
      t[k] = Number(t[k]);
      if (!isFinite(t[k])) throw new TypeError(`${k} must be a finite number`);
    }
    if (t.duration !== 'auto') {
      t.duration = Number(t.duration);
      if (isNaN(t.duration) || t.duration < 0) throw new TypeError('duration must be non-negative or auto');
    }
    t.iterations = Number(t.iterations);
    if (isNaN(t.iterations) || t.iterations < 0) throw new TypeError('iterations must be non-negative');
    if (t.iterationStart < 0) throw new TypeError('iterationStart must be non-negative');
    if (!fillModes.includes(t.fill)) throw new TypeError(`invalid fill mode '${t.fill}'`);
    if (!directions.includes(t.direction)) throw new TypeError(`invalid direction '${t.direction}'`);
    t.easing = String(t.easing);
    if (!validEasing(t.easing)) throw easingErr(t.easing);
    return t;
  }

  const effectAnimation = new WeakMap();
  // A keyframe property name as CSS spells it.
  const cssProp = (p) => (p === 'cssFloat' ? 'float' : p === 'cssOffset' ? 'offset' : p.startsWith('--') ? p : p.replace(/[A-Z]/g, (m) => '-' + m.toLowerCase()));
  const frameSkip = new Set(['offset', 'computedOffset', 'easing', 'composite']);
  // The keyframes as the style engine takes them: {offset, easing, decls}.
  const framesForEngine = (kfs) => kfs.map((k) => {
    let decls = '';
    for (const p of Object.keys(k)) {
      if (frameSkip.has(p)) continue;
      const v = k[p];
      if (v === undefined || v === null) continue;
      const sv = String(v);
      if (/[;{}]|!\s*important/i.test(sv)) continue;
      decls += cssProp(p) + ': ' + sv + '; ';
    }
    return { offset: k.computedOffset, easing: k.easing, decls };
  });
  class AnimationEffect {
    #timing = Object.assign({}, timingDefaults);
    constructor() { if (new.target === AnimationEffect) illegal(); }
    [HID.setTiming](t) { this.#timing = t; }
    getTiming() { this[HID.pull](); return Object.assign({}, this.#timing); }
    updateTiming(t = {}) { this[HID.pull](); this.#timing = normalizeTiming(this.#timing, t); const a = effectAnimation.get(this); if (a) a[HID.timingChanged](); }
    // [HID.pull] takes what the style changed of a CSS animation's effect.
    [HID.pull]() { const a = effectAnimation.get(this); if (a) a[HID.pull](); }
    [HID.activeDuration]() {
      const t = this.#timing; const d = t.duration === 'auto' ? 0 : t.duration;
      if (d === 0 || t.iterations === 0) return 0;
      return d * t.iterations;
    }
    [HID.endTime]() { const t = this.#timing; return Math.max(t.delay + this[HID.activeDuration]() + t.endDelay, 0); }
    getComputedTiming() {
      const a = effectAnimation.get(this);
      const local = a ? a.currentTime : null;
      const t = this.#timing;
      const duration = t.duration === 'auto' ? 0 : t.duration;
      const active = this[HID.activeDuration]();
      const out = Object.assign({}, t, { duration, fill: t.fill === 'auto' ? 'none' : t.fill, activeDuration: active, currentIteration: null, endTime: this[HID.endTime](), localTime: local, progress: null });
      if (local !== null) {
        const before = Math.max(Math.min(t.delay, out.endTime), 0);
        const after = Math.max(Math.min(t.delay + active, out.endTime), 0);
        const fill = out.fill;
        let activeTime = null;
        if (local < before || (local === before && a && a.playbackRate < 0 && before > 0)) {
          if (fill === 'backwards' || fill === 'both') activeTime = Math.max(local - t.delay, 0);
        } else if (local > after || (local === after && !(a && a.playbackRate < 0))) {
          if (fill === 'forwards' || fill === 'both') activeTime = Math.max(Math.min(local - t.delay, active), 0);
          else if (local === after && active === Infinity) activeTime = null;
        } else activeTime = local - t.delay;
        if (activeTime !== null) {
          let overall = duration === 0 ? t.iterationStart + (local < before ? 0 : t.iterations) : t.iterationStart + activeTime / duration;
          if (!isFinite(overall)) overall = t.iterationStart + t.iterations;
          let simple = overall === Infinity ? t.iterationStart % 1 : overall % 1;
          let iter = Math.floor(overall);
          if (simple === 0 && (activeTime === active && t.iterations !== 0) && overall !== 0) { simple = 1; iter -= 1; }
          if (t.iterations === Infinity) iter = Infinity;
          let forwards = true;
          if (t.direction === 'reverse') forwards = false;
          else if (t.direction === 'alternate') forwards = iter % 2 === 0;
          else if (t.direction === 'alternate-reverse') forwards = iter % 2 !== 0;
          let progress = forwards ? simple : 1 - simple;
          if (t.easing !== 'linear' && typeof N.easingAt === 'function') {
            const beforeFlag = local < before || (a && a.playbackRate < 0 && local === before);
            const eased = N.easingAt(t.easing, progress, !!beforeFlag);
            if (!Number.isNaN(eased)) progress = eased;
          }
          out.progress = progress;
          out.currentIteration = iter;
        }
      }
      return out;
    }
  }
  tag(AnimationEffect, 'AnimationEffect');

  class KeyframeEffect extends AnimationEffect {
    #target = null; #keyframes = []; #pseudo = null; #composite = 'replace'; #iterationComposite = 'replace';
    constructor(target, keyframes = null, options = undefined) {
      super();
      if (target instanceof KeyframeEffect) {
        const src = target;
        this.#target = src.target; this.#keyframes = src.getKeyframes(); this.#pseudo = src.pseudoElement; this.#composite = src.composite;
        this[HID.setTiming](normalizeTiming(timingDefaults, src.getTiming()));
        return;
      }
      if (target !== null && !(target instanceof Element)) throw new TypeError("Failed to construct 'KeyframeEffect': parameter 1 is not of type 'Element'.");
      this.#target = target;
      this.setKeyframes(keyframes);
      this[HID.setTiming](normalizeTiming(timingDefaults, options));
      if (isObj(options)) {
        if (options.pseudoElement !== undefined && options.pseudoElement !== null) this.#pseudo = String(options.pseudoElement);
        if (options.composite !== undefined) this.#composite = String(options.composite);
        if (options.iterationComposite !== undefined) this.#iterationComposite = String(options.iterationComposite);
      }
    }
    get target() { return this.#target; }
    set target(v) { this.#target = v === null || v === undefined ? null : v; this.#changed(); }
    get pseudoElement() { return this.#pseudo; }
    set pseudoElement(v) { this.#pseudo = v === null ? null : String(v); this.#changed(); }
    #changed() { const a = effectAnimation.get(this); if (a) a[HID.sync](); }
    [HID.frames]() { return this.#keyframes; }
    get composite() { return this.#composite; }
    set composite(v) { this.#composite = String(v); }
    getKeyframes() { this[HID.pull](); return this.#keyframes.map((k) => Object.assign({}, k)); }
    // [HID.adopt] sets the keyframes of a CSS animation or transition.
    [HID.adopt](frames, pseudo) { this.#keyframes = frames; if (pseudo !== undefined) this.#pseudo = pseudo; }
    #framesChanged() { const a = effectAnimation.get(this); if (a) { a[HID.framesChanged](); a[HID.sync](); } }
    setKeyframes(kf) {
      this[HID.pull]();
      if (kf === null || kf === undefined) { this.#keyframes = []; this.#framesChanged(); return; }
      if (!isObj(kf)) throw new TypeError('keyframes must be an object or null');
      let frames;
      if (typeof kf[Symbol.iterator] === 'function') frames = Array.from(kf, (k) => Object.assign({}, k));
      else {
        // property-indexed keyframes
        const props = Object.keys(kf).filter((k) => !['offset', 'easing', 'composite'].includes(k));
        const n = Math.max(1, ...props.map((p) => (Array.isArray(kf[p]) ? kf[p].length : 1)));
        frames = [];
        for (let i = 0; i < n; i++) {
          const f = {};
          for (const p of props) { const v = Array.isArray(kf[p]) ? kf[p][i] : (i === 0 ? kf[p] : undefined); if (v !== undefined) f[p] = String(v); }
          if (Array.isArray(kf.easing)) { if (kf.easing.length) f.easing = String(kf.easing[i % kf.easing.length]); } else if (kf.easing !== undefined) f.easing = String(kf.easing);
          if (Array.isArray(kf.offset)) { if (kf.offset[i] !== undefined) f.offset = kf.offset[i]; } else if (kf.offset !== undefined && i === 0) f.offset = kf.offset;
          frames.push(f);
        }
      }
      const n = frames.length;
      frames.forEach((f, i) => {
        if (f.offset !== undefined && f.offset !== null) {
          f.offset = Number(f.offset);
          if (!(f.offset >= 0 && f.offset <= 1)) throw new TypeError('Offsets must be null or in the range [0,1].');
        } else f.offset = null;
        f.computedOffset = f.offset !== null ? f.offset : (n === 1 ? 1 : i / (n - 1));
        if (f.easing === undefined) f.easing = 'linear';
        else { f.easing = String(f.easing); if (!validEasing(f.easing)) throw easingErr(f.easing); }
        if (f.composite === undefined) f.composite = 'auto';
      });
      this.#keyframes = frames;
      this.#framesChanged();
    }
  }
  tag(KeyframeEffect, 'KeyframeEffect');

  const allAnimations = new Set();
  const finishedOf = new WeakMap();
  class AnimationPlaybackEvent extends Event {
    #currentTime = null; #timelineTime = null;
    constructor(type, init = {}) {
      super(type, init);
      if (isObj(init)) {
        if (init.currentTime !== undefined && init.currentTime !== null) this.#currentTime = Number(init.currentTime);
        if (init.timelineTime !== undefined && init.timelineTime !== null) this.#timelineTime = Number(init.timelineTime);
      }
    }
    get currentTime() { return this.#currentTime; }
    get timelineTime() { return this.#timelineTime; }
  }
  tag(AnimationPlaybackEvent, 'AnimationPlaybackEvent');

  const newDeferred = () => {
    let resolve, reject;
    const promise = new Promise((a, b) => { resolve = a; reject = b; });
    return { promise, resolve, reject, settled: false };
  };

  class Animation extends EventTarget {
    #id = ''; #effect = null; #timeline = null;
    #startTime = null; #holdTime = null; #rate = 1; #pendingRate = null;
    #pendingPlay = false; #pendingPause = false; #pendingTimer = 0;
    #ready; #finished; #previousTime = null; #finishMicrotask = false; #finishTimer = 0;
    #replaceState = 'active';
    // The style engine runs the animation of a CSSAnimation or CSSTransition
    // (backed): pull takes its times where it changed them (the gen of what
    // was taken last), and sync tells it what a script did.
    #backed = false; #gen = 0; #quiet = false; #controls = false; #retimed = false; #reframed = false; #own = false;
    constructor(effect = null, timeline = undefined) {
      super();
      this.#ready = newDeferred(); this.#ready.resolve(this); this.#ready.settled = true;
      this.#finished = newDeferred();
      this.#effect = effect;
      if (effect) effectAnimation.set(effect, this);
      this.#timeline = timeline === undefined ? document.timeline : timeline;
    }
    get id() { return this.#id; }
    set id(v) { this.#id = String(v); }
    get effect() { return this.#effect; }
    set effect(e) {
      if (e === this.#effect) return;
      this.#touch();
      this.#unback();
      if (this.#effect) effectAnimation.delete(this.#effect);
      this.#effect = e;
      if (e) { const old = effectAnimation.get(e); if (old && old !== this) old.effect = null; effectAnimation.set(e, this); }
      this.#updateFinished(false, false);
    }
    get timeline() { return this.#timeline; }
    set timeline(t) {
      if (t !== null && !(t instanceof AnimationTimeline)) throw new TypeError("Failed to set the 'timeline' property on 'Animation': The provided value is not of type 'AnimationTimeline'.");
      if (t === this.#timeline) return;
      this.#touch();
      this.#unback();
      const prev = this.currentTime;
      this.#timeline = t;
      if (this.#startTime !== null) this.#holdTime = null;
      this.#silentSeek(prev);
      this.#updateFinished(false, false);
    }
    get replaceState() { return this.#replaceState; }
    get pending() { this.#pull(); return this.#pendingPlay || this.#pendingPause; }
    get ready() { this.#pull(); return this.#ready.promise; }
    get finished() { this.#pull(); return this.#finished.promise; }
    get playbackRate() { this.#pull(); return this.#rate; }
    set playbackRate(r) {
      this.#touch();
      r = Number(r); this.#pendingRate = null;
      const prev = this.currentTime;
      this.#rate = r;
      if (prev !== null) this.currentTime = prev;
      else this[HID.sync]();
    }
    get startTime() { this.#pull(); return this.#startTime; }
    set startTime(v) {
      this.#touch();
      const t = v === null || v === undefined ? null : Number(v);
      const tt = this.#timelineTime();
      if (tt === null && t !== null) this.#holdTime = null;
      const prev = this.currentTime;
      this.#applyPendingRate();
      this.#startTime = t;
      if (t !== null) { if (this.#rate !== 0) this.#holdTime = null; } else this.#holdTime = prev;
      if (this.#pendingPlay || this.#pendingPause) {
        this.#pendingPlay = this.#pendingPause = false; clearTimeout(this.#pendingTimer);
        this.#resolveReady();
      }
      this.#updateFinished(true, false);
    }
    get currentTime() {
      this.#pull();
      if (this.#holdTime !== null) return this.#holdTime;
      return this.#unheldTime();
    }
    set currentTime(v) {
      if (v === null || v === undefined) {
        if (this.currentTime !== null) throw new TypeError("Failed to set the 'currentTime' property on 'Animation': currentTime may not be changed from resolved to unresolved");
        return;
      }
      this.#touch();
      this.#silentSeek(Number(v));
      if (this.#pendingPause) {
        this.#holdTime = Number(v); this.#applyPendingRate(); this.#startTime = null;
        this.#pendingPause = false; clearTimeout(this.#pendingTimer); this.#resolveReady();
      }
      this.#updateFinished(true, false);
    }
    get playState() {
      const ct = this.currentTime;
      if (ct === null && this.#startTime === null && !this.pending) return 'idle';
      if (this.#pendingPause || (this.#startTime === null && !this.#pendingPlay)) return 'paused';
      if (ct !== null && ((this.#effRate() > 0 && ct >= this.#end()) || (this.#effRate() < 0 && ct <= 0))) return 'finished';
      return 'running';
    }
    [HID.back](gen) { this.#backed = true; this.#gen = gen; this.#pull(); }
    [HID.backed]() { return this.#backed; }
    [HID.pull]() { this.#pull(); }
    [HID.framesChanged]() { this.#touch(); this.#reframed = true; }
    #pull() {
      if (!this.#backed || this.#quiet) return;
      const s = N.cssAnimState(this, this.#gen, this.#own);
      if (s === undefined) return;
      const [gen, start, hold, rate, pending, gone, timing, frames] = s;
      this.#gen = gen;
      this.#quiet = true;
      if (timing) { this.#effect[HID.setTiming](timing); this.#effect[HID.adopt](frames); }
      if (gone) this.#backed = false;
      if (gone === 1) {
        // (its style has it no more)
        this.cancel();
        this.#quiet = false;
        return;
      }
      clearTimeout(this.#pendingTimer);
      if (gone) {
        if (this.#startTime === null) this.#startTime = this.#timelineTime() - this.#end() / this.#rate;
        this.#holdTime = this.#end();
        this.#pendingPlay = this.#pendingPause = false;
      } else {
        this.#rate = rate; this.#pendingRate = null;
        this.#startTime = start === null ? null : start - timelineOrigin.get(this.#timeline);
        this.#holdTime = hold;
        this.#pendingPlay = pending === 1; this.#pendingPause = pending === 2;
        const ct = this.#unheldTime();
        if (hold === null && ct !== null && rate > 0 && ct >= this.#end()) this.#holdTime = this.#end();
      }
      if (pending) {
        this.#newReady();
        this.#pendingTimer = task(() => this.#pull());
      } else this.#resolveReady();
      this.#updateFinished(false, false);
      this.#quiet = false;
    }
    // #touch is called where a script changes the animation: the engine
    // starts one that is pending by itself no more.
    #touch() {
      if (!this.#backed) return;
      this.#pull();
      this.#own = true;
      if (this.pending) this.#schedulePending();
    }
    #unback() {
      if (!this.#backed) return;
      N.cssAnimSync(this, null, null, 1, true, null, null);
      this.#backed = false;
    }
    #effRate() { return this.#pendingRate !== null ? this.#pendingRate : this.#rate; }
    #end() { return this.#effect ? this.#effect[HID.endTime]() : 0; }
    #timelineTime() { return this.#timeline ? this.#timeline.currentTime : null; }
    #unheldTime() {
      const tt = this.#timelineTime();
      if (tt === null || this.#startTime === null) return null;
      return (tt - this.#startTime) * this.#rate;
    }
    #applyPendingRate() { if (this.#pendingRate !== null) { this.#rate = this.#pendingRate; this.#pendingRate = null; } }
    #silentSeek(seek) {
      if (seek === null) return;
      const tt = this.#timelineTime();
      if (this.#holdTime !== null || this.#startTime === null || tt === null || this.#rate === 0) this.#holdTime = seek;
      else this.#startTime = tt - seek / this.#rate;
      if (tt === null) this.#startTime = null;
      this.#previousTime = null;
    }
    #resolveReady() { if (!this.#ready.settled) { this.#ready.settled = true; this.#ready.resolve(this); } }
    #newReady() { if (this.#ready.settled) this.#ready = newDeferred(); }
    #schedulePending() {
      clearTimeout(this.#pendingTimer);
      this.#pendingTimer = task(() => this.#commitPending());
    }
    #commitPending() {
      const ready = this.#timelineTime();
      if (ready === null && this.#timeline) { this.#pendingTimer = task(() => this.#commitPending(), 16); return; }
      if (this.#pendingPlay) {
        this.#pendingPlay = false;
        const readyTime = ready === null ? 0 : ready;
        if (this.#holdTime !== null) {
          this.#applyPendingRate();
          this.#startTime = this.#rate === 0 ? readyTime : readyTime - this.#holdTime / this.#rate;
          if (this.#rate !== 0) this.#holdTime = null;
        } else if (this.#startTime !== null && this.#pendingRate !== null) {
          const cur = (readyTime - this.#startTime) * this.#rate;
          this.#applyPendingRate();
          this.#startTime = this.#rate === 0 ? readyTime : readyTime - cur / this.#rate;
        }
        this.#resolveReady();
        this.#updateFinished(false, false);
      } else if (this.#pendingPause) {
        this.#pendingPause = false;
        if (this.#startTime !== null && this.#holdTime === null) this.#holdTime = (ready - this.#startTime) * this.#rate;
        this.#applyPendingRate();
        this.#startTime = null;
        this.#resolveReady();
        this.#updateFinished(false, false);
      }
    }
    #scheduleFinishCheck() {
      clearTimeout(this.#finishTimer);
      if (this.pending || this.#startTime === null || this.#holdTime !== null || this.#rate === 0) return;
      const ct = this.currentTime; if (ct === null) return;
      const end = this.#end();
      let wait;
      if (this.#rate > 0) { if (end === Infinity) return; wait = (end - ct) / this.#rate; } else wait = ct / -this.#rate;
      this.#finishTimer = task(() => {
        this.#pull();
        const q = this.#quiet;
        this.#quiet = true; // (nothing a script did)
        this.#updateFinished(false, false);
        this.#quiet = q;
      }, Math.max(0, wait) + 1);
    }
    #updateFinished(didSeek, sync) {
      const unconstrained = didSeek ? this.currentTime : this.#unheldTime();
      if (unconstrained !== null && this.#startTime !== null && !this.pending) {
        const end = this.#end();
        if (this.#rate > 0 && unconstrained >= end) {
          this.#holdTime = didSeek ? unconstrained : (this.#previousTime === null ? end : Math.max(this.#previousTime, end));
        } else if (this.#rate < 0 && unconstrained <= 0) {
          this.#holdTime = didSeek ? unconstrained : (this.#previousTime === null ? 0 : Math.min(this.#previousTime, 0));
        } else if (this.#rate !== 0 && this.#timelineTime() !== null) {
          if (didSeek && this.#holdTime !== null) this.#startTime = this.#timelineTime() - this.#holdTime / this.#rate;
          this.#holdTime = null;
        }
      }
      this.#previousTime = this.currentTime;
      this[HID.sync]();
      const finishedNow = this.playState === 'finished';
      if (finishedNow && !this.#finished.settled) {
        const notify = () => {
          this.#finishMicrotask = false;
          if (this.playState !== 'finished' || this.#finished.settled) return;
          this.#finished.settled = true;
          this.#finished.resolve(this);
          const ev = new AnimationPlaybackEvent('finish', { currentTime: this.currentTime, timelineTime: this.#timelineTime() });
          task(() => fire(this, ev));
        };
        if (sync) notify();
        else if (!this.#finishMicrotask) { this.#finishMicrotask = true; queueMicrotask(notify); }
      } else if (!finishedNow && this.#finished.settled) {
        this.#finished = newDeferred();
      }
      this.#scheduleFinishCheck();
    }
    play() { this.#touch(); this.#controls = true; this.#play(true); }
    #play(autoRewind) {
      const abortedPause = this.#pendingPause;
      let hasPendingReady = false;
      let seek = null;
      const ct = this.currentTime; const end = this.#end(); const rate = this.#effRate();
      if (autoRewind) {
        if (rate >= 0 && (ct === null || ct < 0 || ct >= end)) seek = 0;
        else if (rate < 0 && (ct === null || ct <= 0 || ct > end)) {
          if (end === Infinity) throw domErr("Failed to execute 'play' on 'Animation': Cannot play reversed Animation with infinite target effect end.", 'InvalidStateError');
          seek = end;
        }
      }
      if (seek === null && this.#startTime === null && ct === null) seek = 0;
      if (seek !== null) this.#holdTime = seek;
      if (this.#holdTime !== null) this.#startTime = null;
      if (this.#pendingPlay || this.#pendingPause) { this.#pendingPlay = this.#pendingPause = false; hasPendingReady = true; }
      if (this.#holdTime === null && seek === null && !abortedPause && this.#pendingRate === null) return;
      if (!hasPendingReady) this.#newReady();
      this.#pendingPlay = true;
      if (!this.#backed) allAnimations.add(this);
      this.#schedulePending();
      this.#updateFinished(false, false);
    }
    pause() {
      this.#touch(); this.#controls = true;
      if (this.#pendingPause) return;
      if (this.playState === 'paused') return;
      let seek = null;
      if (this.currentTime === null) {
        if (this.#rate >= 0) seek = 0;
        else {
          if (this.#end() === Infinity) throw domErr("Failed to execute 'pause' on 'Animation': Cannot pause, Animation has infinite target effect end.", 'InvalidStateError');
          seek = this.#end();
        }
      }
      if (seek !== null) this.#holdTime = seek;
      if (this.#pendingPlay) this.#pendingPlay = false; else this.#newReady();
      this.#pendingPause = true;
      if (!this.#backed) allAnimations.add(this);
      this.#schedulePending();
      this.#updateFinished(false, false);
    }
    finish() {
      this.#touch();
      const rate = this.#effRate(); const end = this.#end();
      if (rate === 0 || (rate > 0 && end === Infinity)) throw domErr("Failed to execute 'finish' on 'Animation': Cannot finish Animation with a playbackRate of 0 or an infinite target effect end.", 'InvalidStateError');
      this.#applyPendingRate();
      const limit = this.#rate > 0 ? end : 0;
      this.#silentSeek(limit);
      const tt = this.#timelineTime();
      if (this.#startTime === null && tt !== null) this.#startTime = tt - limit / this.#rate;
      if (this.#pendingPause && this.#startTime !== null) {
        this.#holdTime = null; this.#pendingPause = false; clearTimeout(this.#pendingTimer); this.#resolveReady();
      }
      if (this.#pendingPlay && this.#startTime !== null) {
        this.#pendingPlay = false; clearTimeout(this.#pendingTimer); this.#resolveReady();
      }
      this.#updateFinished(true, true);
    }
    cancel() {
      this.#touch();
      if (this.playState !== 'idle') {
        if (this.#pendingPlay || this.#pendingPause) {
          this.#pendingPlay = this.#pendingPause = false; clearTimeout(this.#pendingTimer);
          this.#applyPendingRate();
          const r = this.#ready;
          r.promise.catch(() => {});
          r.settled = true; r.reject(domErr('The user aborted a request.', 'AbortError'));
          this.#ready = newDeferred(); this.#ready.resolve(this); this.#ready.settled = true;
        }
        const f = this.#finished;
        if (!f.settled) { f.promise.catch(() => {}); f.settled = true; f.reject(domErr('The user aborted a request.', 'AbortError')); }
        this.#finished = newDeferred();
        const ev = new AnimationPlaybackEvent('cancel', { currentTime: null, timelineTime: this.#timelineTime() });
        task(() => fire(this, ev));
      }
      clearTimeout(this.#finishTimer);
      this.#holdTime = null; this.#startTime = null;
      allAnimations.delete(this);
      this[HID.sync]();
    }
    reverse() {
      this.#touch(); this.#controls = true;
      const tt = this.#timelineTime();
      if (tt === null && this.#timeline !== null) throw domErr("Failed to execute 'reverse' on 'Animation': Cannot reverse an animation with no active timeline.", 'InvalidStateError');
      const original = this.#effRate();
      this.#pendingRate = -original;
      try { this.#play(true); } catch (e) { this.#pendingRate = null; this.#rate = original; throw e; }
      if (!this.pending) this.#applyPendingRate();
      this[HID.sync]();
    }
    updatePlaybackRate(rate) {
      rate = Number(rate);
      this.#touch();
      const state = this.playState;
      this.#pendingRate = rate;
      if (this.pending) return;
      if (state === 'idle' || state === 'paused') { this.#applyPendingRate(); this[HID.sync](); } else if (state === 'finished') {
        const tt = this.#timelineTime();
        const unconstrained = tt !== null && this.#startTime !== null ? (tt - this.#startTime) * this.#rate : null;
        this.#applyPendingRate();
        if (this.#rate === 0) this.#startTime = tt;
        else if (unconstrained !== null && tt !== null) this.#startTime = tt - unconstrained / this.#rate;
        this.#updateFinished(false, false);
      } else this.#play(false);
    }
    persist() { this.#replaceState = 'persisted'; }
    commitStyles() {
      const e = this.#effect; const target = e && e.target;
      if (!target) return;
      if (!target.isConnected) throw domErr("Failed to execute 'commitStyles' on 'Animation': Target element is not rendered.", 'InvalidStateError');
      if (typeof N.animValues !== 'function') return;
      if (!this.#backed) this[HID.sync](true);
      const values = N.animValues(this);
      this[HID.sync]();
      for (const [name, value] of values) target.style.setProperty(name, value);
    }
    [HID.timingChanged]() { this.#touch(); this.#retimed = true; this.#updateFinished(false, false); }
    // [HID.sync] hands the effect's current keyframes, timing and play state
    // to the style engine, which samples it whenever styles are read.
    [HID.sync](keep) {
      if (typeof N.animSync !== 'function') return;
      const e = this.#effect;
      if (this.#backed) {
        if (this.#quiet) return;
        const idle = this.playState === 'idle';
        const t = this.#retimed ? Object.assign(e.getTiming(), e.getTiming().duration === 'auto' ? { duration: 0 } : {}) : null;
        const start = this.#startTime === null || idle ? null : this.#startTime + timelineOrigin.get(this.#timeline);
        const gen = N.cssAnimSync(this, start, idle ? null : this.#holdTime, this.#rate, this.#controls, t, this.#reframed ? framesForEngine(e[HID.frames]()) : null);
        if (gen < 0) this.#backed = false; else this.#gen = gen;
        return;
      }
      const target = e instanceof KeyframeEffect ? e.target : null;
      const state = target ? this.playState : 'idle';
      if (!target || state === 'idle' || (!keep && state === 'finished' && e.getComputedTiming().progress === null)) {
        N.animSync(this, null);
        return;
      }
      const t = e.getTiming();
      const timing = { delay: t.delay, endDelay: t.endDelay, duration: t.duration === 'auto' ? 0 : t.duration, iterations: t.iterations,
        iterationStart: t.iterationStart, direction: t.direction, fill: t.fill, easing: t.easing };
      let start = null; let hold = this.#holdTime;
      const tl = this.#timeline;
      if (hold === null && this.#startTime !== null) {
        if (tl instanceof DocumentTimeline) start = this.#startTime + tl[HID.origin]();
        else hold = this.currentTime;
      }
      N.animSync(this, target, e.pseudoElement, framesForEngine(e[HID.frames]()), timing, start, hold, this.#rate);
    }
  }
  tag(Animation, 'Animation');
  handlers(Animation, ['finish', 'cancel', 'remove']);

  // The animations and transitions of style sheets. Only the engine makes
  // their objects, once a script asks for them.
  class CSSAnimation extends Animation {
    #name;
    constructor() {
      if (arguments[0] !== KEY) throw new TypeError("Failed to construct 'CSSAnimation': Illegal constructor");
      super(arguments[1], arguments[2]);
      this.#name = arguments[3];
    }
    get animationName() { return this.#name; }
  }
  tag(CSSAnimation, 'CSSAnimation');
  class CSSTransition extends Animation {
    #name;
    constructor() {
      if (arguments[0] !== KEY) throw new TypeError("Failed to construct 'CSSTransition': Illegal constructor");
      super(arguments[1], arguments[2]);
      this.#name = arguments[3];
    }
    get transitionProperty() { return this.#name; }
  }
  tag(CSSTransition, 'CSSTransition');
  let hooked = false;
  const styleAnimations = (node, deep) => {
    if (typeof N.cssAnimList !== 'function') return [];
    const fresh = [];
    const out = N.cssAnimList(node, deep).map((r, i) => {
      if (!Array.isArray(r)) return r;
      const [transition, name, target, pseudo, timing, frames] = r;
      const effect = new KeyframeEffect(target, null);
      effect[HID.setTiming](timing);
      effect[HID.adopt](frames, pseudo);
      const a = new (transition ? CSSTransition : CSSAnimation)(KEY, effect, timelineFor(target.ownerDocument), name);
      N.cssAnimBind(i, a);
      fresh.push(a);
      return a;
    });
    if (fresh.length && !hooked) { hooked = true; N.cssAnimHook((a) => a[HID.pull]()); }
    for (const a of fresh) a[HID.back](0);
    return out;
  };

  define(Element.prototype, 'animate', function animate(keyframes, options) {
    const effect = new KeyframeEffect(this, keyframes, options);
    const anim = new Animation(effect, timelineFor(this.ownerDocument || document));
    if (isObj(options) && options.id !== undefined) anim.id = options.id;
    if (isObj(options) && options.timeline !== undefined) anim.timeline = options.timeline;
    anim.play();
    return anim;
  });
  // Relevant animations: current (not finished) or still in effect (filling).
  const relevant = (a) => {
    const s = a.playState;
    if (s === 'idle') return false;
    if (s !== 'finished') return true;
    return a.effect.getComputedTiming().progress !== null;
  };
  const animationsFor = (pred) => [...allAnimations].filter((a) => a.effect && a.effect.target && relevant(a) && pred(a.effect.target, a.effect.pseudoElement));
  define(Element.prototype, 'getAnimations', function getAnimations(opts) {
    // a pseudo-element's animations are in the element's subtree (Chrome)
    const el = this; const subtree = !!(opts && opts.subtree);
    return [...styleAnimations(el, subtree).filter(relevant), ...animationsFor((t, pseudo) => (t === el && !pseudo) || (subtree && el.contains(t)))];
  });
  define(Document.prototype, 'getAnimations', function getAnimations() {
    const doc = this;
    return [...styleAnimations(doc, true).filter(relevant), ...animationsFor((t) => t.getRootNode() === doc)];
  });
  if (typeof ShadowRoot !== 'undefined') {
    define(ShadowRoot.prototype, 'getAnimations', function getAnimations() {
      const root = this;
      return [...styleAnimations(root, true).filter(relevant), ...animationsFor((t) => t.getRootNode() === root)];
    });
  }
  for (const [n, c] of [['AnimationTimeline', AnimationTimeline], ['DocumentTimeline', DocumentTimeline], ['AnimationEffect', AnimationEffect],
    ['KeyframeEffect', KeyframeEffect], ['Animation', Animation], ['CSSAnimation', CSSAnimation], ['CSSTransition', CSSTransition], ['AnimationPlaybackEvent', AnimationPlaybackEvent]]) defineGlobal(n, c);

  // ---------------------------------------------------------------- Prioritized Task Scheduling
  const PRIORITIES = ['user-blocking', 'user-visible', 'background'];
  const signalPriority = new WeakMap();
  class TaskPriorityChangeEvent extends Event {
    #previous;
    constructor(type, init) {
      if (arguments.length < 2 || !isObj(init) || init.previousPriority === undefined) {
        throw new TypeError("Failed to construct 'TaskPriorityChangeEvent': required member previousPriority is undefined.");
      }
      if (!PRIORITIES.includes(String(init.previousPriority))) throw new TypeError(`The provided value '${init.previousPriority}' is not a valid enum value of type TaskPriority.`);
      super(type, init);
      this.#previous = String(init.previousPriority);
    }
    get previousPriority() { return this.#previous; }
  }
  tag(TaskPriorityChangeEvent, 'TaskPriorityChangeEvent');

  // TaskSignal objects are AbortSignals (made by an internal AbortController)
  // re-prototyped, so they keep AbortSignal's internal state.
  class TaskSignal extends AbortSignal { constructor() { illegal(); } }
  tag(TaskSignal, 'TaskSignal');
  getter(TaskSignal.prototype, 'priority', function () {
    if (!signalPriority.has(this)) throw new TypeError('Illegal invocation');
    return signalPriority.get(this).priority;
  });
  handlers(TaskSignal, ['prioritychange']);
  const makeTaskSignal = (priority) => {
    const ctl = new AbortController();
    const s = ctl.signal;
    Object.setPrototypeOf(s, TaskSignal.prototype);
    signalPriority.set(s, { priority, changing: false });
    return [s, ctl];
  };
  define(TaskSignal, 'any', function any(signals, init = {}) {
    const p = isObj(init) && init.priority !== undefined ? init.priority : 'user-visible';
    let priority = 'user-visible', source = null;
    if (p instanceof TaskSignal) source = p; else if (PRIORITIES.includes(String(p))) priority = String(p);
    else throw new TypeError(`The provided value '${p}' is not a valid enum value of type TaskPriority.`);
    const [s, ctl] = makeTaskSignal(source ? source.priority : priority);
    for (const x of signals) {
      if (x.aborted) { ctl.abort(x.reason); break; }
      x.addEventListener('abort', () => ctl.abort(x.reason), { once: true });
    }
    if (source) source.addEventListener('prioritychange', () => { signalPriority.get(s).priority = source.priority; });
    return s;
  });

  // A TaskController is an AbortController (its signal and abort()) whose
  // signal is a TaskSignal.
  const controllerSignal = Object.getOwnPropertyDescriptor(AbortController.prototype, 'signal').get;
  class TaskController extends AbortController {
    #signal;
    constructor(init = {}) {
      const p = isObj(init) && init.priority !== undefined ? String(init.priority) : 'user-visible';
      if (!PRIORITIES.includes(p)) throw new TypeError(`Failed to construct 'TaskController': The provided value '${p}' is not a valid enum value of type TaskPriority.`);
      super();
      this.#signal = controllerSignal.call(this);
      Object.setPrototypeOf(this.#signal, TaskSignal.prototype);
      signalPriority.set(this.#signal, { priority: p, changing: false });
    }
    setPriority(priority) {
      priority = String(priority);
      if (!PRIORITIES.includes(priority)) throw new TypeError(`Failed to execute 'setPriority' on 'TaskController': The provided value '${priority}' is not a valid enum value of type TaskPriority.`);
      const st = signalPriority.get(this.#signal);
      if (st.changing) throw domErr("Failed to execute 'setPriority' on 'TaskController': Cannot change priority while a prioritychange event is being dispatched.", 'NotAllowedError');
      if (st.priority === priority) return;
      st.changing = true;
      const previous = st.priority;
      st.priority = priority;
      try { fire(this.#signal, new TaskPriorityChangeEvent('prioritychange', { previousPriority: previous })); } finally { st.changing = false; }
    }
  }
  tag(TaskController, 'TaskController');

  let schedSeq = 0;
  let schedQueue = [];
  let schedTimer = null;
  let currentTask = null;
  const prioRank = (t) => PRIORITIES.indexOf(t.priority());
  function schedRun() {
    schedTimer = null;
    if (!schedQueue.length) return;
    let best = 0;
    for (let i = 1; i < schedQueue.length; i++) {
      const a = schedQueue[i], b = schedQueue[best];
      const ra = prioRank(a), rb = prioRank(b);
      if (ra < rb || (ra === rb && (a.continuation && !b.continuation)) || (ra === rb && a.continuation === b.continuation && a.seq < b.seq)) best = i;
    }
    const t = schedQueue.splice(best, 1)[0];
    if (schedQueue.length) schedTimer = task(schedRun);
    t.run();
  }
  function schedEnqueue(t) {
    t.seq = schedSeq++;
    schedQueue.push(t);
    if (schedTimer === null) schedTimer = task(schedRun);
  }
  const schedRemove = (t) => { const i = schedQueue.indexOf(t); if (i >= 0) schedQueue.splice(i, 1); };

  class Scheduler {
    constructor(key) { if (key !== KEY) illegal(); }
    postTask(callback, options = {}) {
      try {
        if (typeof callback !== 'function') throw new TypeError("Failed to execute 'postTask' on 'Scheduler': parameter 1 is not of type 'SchedulerPostTaskCallback'.");
        if (!isObj(options)) options = {};
        let fixed = null;
        if (options.priority !== undefined) {
          fixed = String(options.priority);
          if (!PRIORITIES.includes(fixed)) throw new TypeError(`Failed to execute 'postTask' on 'Scheduler': The provided value '${fixed}' is not a valid enum value of type TaskPriority.`);
        }
        const signal = options.signal === undefined ? null : options.signal;
        if (signal !== null && !(signal instanceof AbortSignal)) throw new TypeError("Failed to execute 'postTask' on 'Scheduler': member signal is not of type AbortSignal.");
        const delay = Math.max(0, Number(options.delay) || 0);
        if (signal && signal.aborted) return Promise.reject(signal.reason);
        const d = newDeferred();
        const priority = () => fixed || (signal instanceof TaskSignal ? signal.priority : 'user-visible');
        let done = false, queued = false, timer = 0;
        const onAbort = () => {
          if (done) return;
          done = true;
          clearTimeout(timer);
          if (queued) schedRemove(t);
          d.reject(signal.reason);
        };
        const t = {
          priority, continuation: false, signal,
          run() {
            if (done) return;
            const prev = currentTask;
            currentTask = t;
            let result;
            try { result = callback(); } catch (e) { currentTask = prev; finish(); d.reject(e); return; }
            currentTask = prev;
            Promise.resolve(result).then((v) => { finish(); d.resolve(v); }, (e) => { finish(); d.reject(e); });
          },
        };
        const finish = () => { done = true; if (signal) signal.removeEventListener('abort', onAbort); };
        if (signal) signal.addEventListener('abort', onAbort);
        if (delay > 0) timer = task(() => { if (!done) { queued = true; schedEnqueue(t); } }, delay);
        else { queued = true; schedEnqueue(t); }
        return d.promise;
      } catch (e) {
        return Promise.reject(e);
      }
    }
    yield() {
      const parent = currentTask;
      const signal = parent ? parent.signal : null;
      if (signal && signal.aborted) return Promise.reject(signal.reason);
      const d = newDeferred();
      let done = false;
      const onAbort = () => { if (done) return; done = true; schedRemove(t); d.reject(signal.reason); };
      const t = {
        priority: parent ? parent.priority : () => 'user-visible',
        continuation: true, signal,
        run() {
          if (done) return;
          done = true;
          if (signal) signal.removeEventListener('abort', onAbort);
          d.resolve();
        },
      };
      if (signal) signal.addEventListener('abort', onAbort);
      schedEnqueue(t);
      return d.promise;
    }
  }
  tag(Scheduler, 'Scheduler');
  const theScheduler = new Scheduler(KEY);
  // [Replaceable]: assigning replaces the accessor with a data property
  getter(G, 'scheduler', () => theScheduler, function (v) {
    Object.defineProperty(G, 'scheduler', { value: v, writable: true, enumerable: true, configurable: true });
  });
  for (const [n, c] of [['Scheduler', Scheduler], ['TaskController', TaskController], ['TaskSignal', TaskSignal], ['TaskPriorityChangeEvent', TaskPriorityChangeEvent]]) defineGlobal(n, c);

  // ---------------------------------------------------------------- Web Locks
  class Lock {
    #name; #mode;
    constructor(key, name, mode) { if (key !== KEY) illegal(); this.#name = name; this.#mode = mode; }
    get name() { return this.#name; }
    get mode() { return this.#mode; }
  }
  tag(Lock, 'Lock');
  const lockQueues = new Map(); // name -> pending requests
  const heldLocks = []; // { name, mode, req }
  let lockClientId;
  function grantable(req) {
    const queue = lockQueues.get(req.name) || [];
    const held = heldLocks.filter((h) => h.name === req.name);
    if (req.mode === 'exclusive') return held.length === 0 && queue[0] === req;
    if (held.some((h) => h.mode === 'exclusive')) return false;
    for (const q of queue) { if (q === req) return true; if (q.mode !== 'shared') return false; }
    return false;
  }
  function processLockQueue(name) {
    const queue = lockQueues.get(name);
    if (!queue) return;
    for (const req of queue.slice()) {
      if (!grantable(req)) break;
      queue.splice(queue.indexOf(req), 1);
      grantLock(req);
    }
    if (!queue.length) lockQueues.delete(name);
  }
  function releaseLock(h) {
    const i = heldLocks.indexOf(h);
    if (i < 0) return;
    heldLocks.splice(i, 1);
    processLockQueue(h.name);
  }
  function grantLock(req) {
    const h = { name: req.name, mode: req.mode, req };
    heldLocks.push(h);
    req.held = h;
    task(() => {
      if (req.settled || realmGone()) return; // stolen or aborted before its callback ran
      req.started = true;
      if (req.signal) req.signal.removeEventListener('abort', req.onAbort);
      let r;
      try { r = req.callback(new Lock(KEY, req.name, req.mode)); } catch (e) { releaseLock(h); req.settle(false, e); return; }
      Promise.resolve(r).then((v) => { releaseLock(h); req.settle(true, v); }, (e) => { releaseLock(h); req.settle(false, e); });
    });
  }
  class LockManager {
    constructor(key) { if (key !== KEY) illegal(); }
    request(name, options, callback) {
      if (this !== theLockManager && foreignOf(this, 'LockManager')) return N.forwardMethod(this, 'request', arguments);
      try {
        if (this !== theLockManager) throw new TypeError('Illegal invocation');
        if (realmGone()) throw notActive('request', 'LockManager');
        if (typeof options === 'function' && callback === undefined) { callback = options; options = {}; }
        if (typeof callback !== 'function') throw new TypeError("Failed to execute 'request' on 'LockManager': The callback provided as parameter 3 is not a function.");
        if (!isObj(options)) options = {};
        name = String(name);
        const mode = options.mode === undefined ? 'exclusive' : String(options.mode);
        if (mode !== 'exclusive' && mode !== 'shared') throw new TypeError(`Failed to execute 'request' on 'LockManager': The provided value '${mode}' is not a valid enum value of type LockMode.`);
        const steal = !!options.steal, ifAvailable = !!options.ifAvailable;
        const signal = options.signal === undefined ? null : options.signal;
        if (name.startsWith('-')) throw domErr("Failed to execute 'request' on 'LockManager': Names cannot start with '-'.", 'NotSupportedError');
        if (steal && ifAvailable) throw domErr("Failed to execute 'request' on 'LockManager': The 'steal' and 'ifAvailable' options cannot be used together.", 'NotSupportedError');
        if (steal && mode !== 'exclusive') throw domErr("Failed to execute 'request' on 'LockManager': The 'steal' option may only be used with 'exclusive' locks.", 'NotSupportedError');
        if (signal && (steal || ifAvailable)) throw domErr("Failed to execute 'request' on 'LockManager': The 'signal' and 'steal' or 'ifAvailable' options cannot be used together.", 'NotSupportedError');
        if (signal && signal.aborted) return Promise.reject(signal.reason);
        const d = newDeferred();
        const req = {
          name, mode, callback, signal, held: null, settled: false,
          settle(ok, v) { if (req.settled) return; req.settled = true; ok ? d.resolve(v) : d.reject(v); },
        };
        if (steal) {
          for (const h of heldLocks.filter((x) => x.name === name)) {
            heldLocks.splice(heldLocks.indexOf(h), 1);
            h.req.settle(false, domErr('Lock broken by another request with the \'steal\' option.', 'AbortError'));
          }
          const q = lockQueues.get(name) || [];
          q.unshift(req); lockQueues.set(name, q);
          processLockQueue(name);
          return d.promise;
        }
        if (ifAvailable) {
          const q = lockQueues.get(name) || [];
          const held = heldLocks.filter((h) => h.name === name);
          const free = mode === 'exclusive' ? held.length === 0 && q.length === 0 : !held.some((h) => h.mode === 'exclusive') && !q.some((x) => x.mode === 'exclusive');
          if (!free) {
            task(() => {
              let r;
              try { r = callback(null); } catch (e) { req.settle(false, e); return; }
              Promise.resolve(r).then((v) => req.settle(true, v), (e) => req.settle(false, e));
            });
            return d.promise;
          }
        }
        if (signal) {
          req.onAbort = () => {
            if (req.settled || req.started) return;
            if (req.held) {
              // granted but the callback hasn't started: give the lock back
              if (heldLocks.includes(req.held)) { req.settled = true; releaseLock(req.held); d.reject(signal.reason); }
              return;
            }
            const q = lockQueues.get(name);
            if (q && q.includes(req)) { q.splice(q.indexOf(req), 1); if (!q.length) lockQueues.delete(name); }
            req.settle(false, signal.reason);
            processLockQueue(name);
          };
          signal.addEventListener('abort', req.onAbort);
        }
        const q = lockQueues.get(name) || [];
        q.push(req); lockQueues.set(name, q);
        // An abort issued before the callback starts still wins: in the spec
        // the grant happens in parallel, after request() returns.
        processLockQueue(name);
        return d.promise;
      } catch (e) {
        return Promise.reject(e);
      }
    }
    query() {
      if (this !== theLockManager) {
        if (foreignOf(this, 'LockManager')) return N.forwardMethod(this, 'query', arguments);
        return Promise.reject(new TypeError('Illegal invocation'));
      }
      if (realmGone()) return Promise.reject(notActive('query', 'LockManager'));
      const info = (x) => ({ name: x.name, mode: x.mode, clientId: lockClientId ||= crypto.randomUUID() });
      const pending = [];
      for (const q of lockQueues.values()) for (const r of q) pending.push(info(r));
      return Promise.resolve({ held: heldLocks.map(info), pending });
    }
  }
  tag(LockManager, 'LockManager');
  const theLockManager = new LockManager(KEY);
  Object.defineProperty(Navigator.prototype, 'locks', {
    get() {
      if (typeof N.implementsInterface === 'function' && !N.implementsInterface(this, 'Navigator')) throw new TypeError('Illegal invocation');
      return theLockManager;
    },
    configurable: true, enumerable: true,
  });
  defineGlobal('Lock', Lock);
  defineGlobal('LockManager', LockManager);

  // ---------------------------------------------------------------- Cookie Store
  // Cookies live in the browser's jar (through document.cookie); the
  // attributes document.cookie can't report are remembered here.
  const cookieMeta = new Map();
  const loopback = () => /^(127\.\d+\.\d+\.\d+|localhost|\[::1\])$/.test(location.hostname);
  const secureTransport = () => location.protocol === 'https:';
  const cookieDescOwner = (() => { for (let p = Document.prototype; p; p = Object.getPrototypeOf(p)) if (Object.getOwnPropertyDescriptor(p, 'cookie')) return p; return null; })();
  const cookieDesc = cookieDescOwner && Object.getOwnPropertyDescriptor(cookieDescOwner, 'cookie');
  const readCookies = () => {
    const m = new Map();
    const s = cookieDesc ? cookieDesc.get.call(document) : '';
    for (const part of String(s).split(';')) {
      const p = part.replace(/^\s+/, '');
      if (!p) continue;
      const i = p.indexOf('=');
      const name = i < 0 ? '' : p.slice(0, i);
      const value = i < 0 ? p : p.slice(i + 1);
      if (!m.has(name)) m.set(name, value);
    }
    return m;
  };
  const cookieItem = (name, value) => {
    const meta = cookieMeta.get(name) || {};
    return {
      name, value,
      domain: meta.domain ?? null, path: meta.path ?? '/', expires: meta.expires ?? null,
      secure: meta.secure ?? false, sameSite: meta.sameSite ?? 'lax', partitioned: meta.partitioned ?? false,
    };
  };
  class CookieChangeEvent extends Event {
    #changed; #deleted;
    constructor(type, init = {}) {
      super(type, init);
      const copy = (l) => Object.freeze(Array.from(l || [], (x) => Object.assign({}, x)));
      this.#changed = copy(isObj(init) ? init.changed : undefined);
      this.#deleted = copy(isObj(init) ? init.deleted : undefined);
    }
    get changed() { return this.#changed; }
    get deleted() { return this.#deleted; }
  }
  tag(CookieChangeEvent, 'CookieChangeEvent');
  class CookieStore extends EventTarget {
    constructor(key) { if (key !== KEY) illegal(); super(); }
    #query(args, all) {
      let name;
      if (args.length === 0 || args[0] === undefined) {
        if (!all) throw new TypeError("Failed to execute 'get' on 'CookieStore': CookieStoreGetOptions must not be empty");
      } else if (isObj(args[0])) {
        const o = args[0];
        if (o.name === undefined && o.url === undefined && !all) throw new TypeError("Failed to execute 'get' on 'CookieStore': CookieStoreGetOptions must not be empty");
        if (o.url !== undefined) {
          const u = new URL(String(o.url), location.href);
          if (u.origin !== location.origin) throw new TypeError('URL must match the document origin');
        }
        if (o.name !== undefined) name = String(o.name);
      } else name = String(args[0]);
      const out = [];
      for (const [k, v] of readCookies()) if (name === undefined || k === name) out.push(cookieItem(k, v));
      return out;
    }
    get(...args) {
      try { const l = this.#query(args, false); return Promise.resolve(l.length ? l[0] : null); } catch (e) { return Promise.reject(e); }
    }
    getAll(...args) {
      try { return Promise.resolve(this.#query(args, true)); } catch (e) { return Promise.reject(e); }
    }
    set(...args) {
      try {
        let o;
        if (isObj(args[0])) {
          o = Object.assign({}, args[0]);
          if (o.name === undefined || o.value === undefined) throw new TypeError("Failed to execute 'set' on 'CookieStore': required member is undefined.");
        } else {
          if (args.length < 2) throw new TypeError("Failed to execute 'set' on 'CookieStore': 2 arguments required, but only " + args.length + ' present.');
          o = { name: args[0], value: args[1] };
        }
        const name = String(o.name), value = String(o.value);
        const bad = /[\x00-\x08\x0a-\x1f\x7f;]/;
        if (bad.test(name) || name.includes('=')) throw new TypeError('Cookie name contains forbidden characters.');
        if (bad.test(value)) throw new TypeError('Cookie value contains forbidden characters.');
        if (name === '' && (value === '' || value.includes('='))) throw new TypeError('Cookie name and value can\'t both be empty, and a nameless value can\'t contain "=".');
        if (name === '' && /^(__host-|__secure-|__http-|__host-http-)/i.test(value.replace(/^[ \t]+/, ''))) throw new TypeError('A nameless cookie value can\'t look like a prefixed name.');
        if (name.length + value.length > 4096) throw new TypeError('Cookie is too large.');
        let domain = o.domain === undefined || o.domain === null ? null : String(o.domain);
        if (domain !== null) {
          if (bad.test(domain) || domain.startsWith('.')) throw new TypeError('Invalid cookie domain.');
          const host = location.hostname;
          if (host !== domain && !host.endsWith('.' + domain)) throw new TypeError('Cookie domain must domain-match the current host.');
          if (domain.length > 1024) throw new TypeError('Cookie domain is too long.');
        }
        let path = o.path === undefined || o.path === null ? '/' : String(o.path);
        if (!path.startsWith('/') || bad.test(path)) throw new TypeError('Invalid cookie path.');
        if (path.length > 1024) throw new TypeError('Cookie path is too long.');
        if (/^__host-/i.test(name) && (domain !== null || path !== '/')) throw new TypeError('__Host- cookies must have no domain and a path of "/".');
        if (o.expires !== undefined && o.expires !== null && o.maxAge !== undefined && o.maxAge !== null) throw new TypeError('Cookie expires and maxAge are mutually exclusive.');
        const sameSite = o.sameSite === undefined ? 'strict' : String(o.sameSite);
        if (!['strict', 'lax', 'none'].includes(sameSite)) throw new TypeError(`The provided value '${sameSite}' is not a valid enum value of type CookieSameSite.`);
        let expires = null;
        let attrs = '; Path=' + path;
        if (domain !== null) attrs += '; Domain=' + domain;
        if (o.maxAge !== undefined && o.maxAge !== null) {
          const ma = Math.trunc(Number(o.maxAge));
          if (!isFinite(ma)) throw new TypeError('Invalid maxAge.');
          attrs += '; Max-Age=' + ma;
          expires = Date.now() + ma * 1000;
        } else if (o.expires !== undefined && o.expires !== null) {
          expires = Number(o.expires);
          attrs += '; Expires=' + new Date(expires).toUTCString();
        }
        attrs += '; SameSite=' + sameSite[0].toUpperCase() + sameSite.slice(1);
        // http://127.0.0.1 is a secure context: keep the cookie readable there.
        if (secureTransport()) attrs += '; Secure';
        if (expires !== null && expires <= Date.now()) {
          cookieMeta.delete(name);
        } else {
          cookieMeta.set(name, { domain, path, expires, secure: secureTransport() || loopback(), sameSite, partitioned: !!o.partitioned });
        }
        document.cookie = (name === '' ? value : name + '=' + value) + attrs;
        return Promise.resolve();
      } catch (e) {
        return Promise.reject(e);
      }
    }
    delete(arg) {
      try {
        if (arg === undefined) throw new TypeError("Failed to execute 'delete' on 'CookieStore': 1 argument required, but only 0 present.");
        const o = isObj(arg) ? arg : { name: arg };
        if (o.name === undefined) throw new TypeError("Failed to execute 'delete' on 'CookieStore': required member name is undefined.");
        const name = String(o.name);
        const meta = cookieMeta.get(name) || {};
        const path = o.path === undefined || o.path === null ? (meta.path || '/') : String(o.path);
        const domain = o.domain === undefined || o.domain === null ? null : String(o.domain);
        if (/[\x00-\x08\x0a-\x1f\x7f;]/.test(path) || (domain && /[\x00-\x08\x0a-\x1f\x7f;]/.test(domain))) throw new TypeError('Invalid cookie attribute.');
        document.cookie = name + '=; Path=' + path + (domain ? '; Domain=' + domain : '') + '; Max-Age=0' + (secureTransport() ? '; Secure' : '');
        if (!readCookies().has(name)) cookieMeta.delete(name);
        return Promise.resolve();
      } catch (e) {
        return Promise.reject(e);
      }
    }
  }
  tag(CookieStore, 'CookieStore');
  handlers(CookieStore, ['change']);
  const theCookieStore = new CookieStore(KEY);
  if (cookieDesc && cookieDesc.set) {
    Object.defineProperty(cookieDescOwner, 'cookie', {
      configurable: true, enumerable: cookieDesc.enumerable,
      get: cookieDesc.get,
      set(v) {
        let s = String(v);
        if (this !== document) return cookieDesc.set.call(this, s);
        // A loopback http origin is a secure context: a Secure cookie set
        // there must stay readable.
        if (!secureTransport() && loopback()) s = s.replace(/;\s*secure\s*(?=;|$)/ig, '');
        const before = readCookies();
        cookieDesc.set.call(this, s);
        const after = readCookies();
        const changed = [], deleted = [];
        for (const [k, val] of after) if (!before.has(k) || before.get(k) !== val) changed.push(cookieItem(k, val));
        for (const k of before.keys()) if (!after.has(k)) { deleted.push({ name: k, path: (cookieMeta.get(k) || {}).path || '/' }); cookieMeta.delete(k); }
        if (changed.length || deleted.length) fire(theCookieStore, new CookieChangeEvent('change', { changed, deleted }));
      },
    });
  }
  getter(G, 'cookieStore', () => theCookieStore);
  defineGlobal('CookieStore', CookieStore);
  defineGlobal('CookieChangeEvent', CookieChangeEvent);

  // ---------------------------------------------------------------- HTML Sanitizer API
  const NS_HTML = 'http://www.w3.org/1999/xhtml', NS_SVG = 'http://www.w3.org/2000/svg';
  const NS_MATH = 'http://www.w3.org/1998/Math/MathML', NS_XLINK = 'http://www.w3.org/1999/xlink';
  const nsOf = (v, def) => (v === undefined ? def : v === null || v === '' ? null : String(v));
  const nameKey = (x) => (x.namespace === null ? '' : x.namespace) + '\u0000' + x.name;
  const sameName = (a, b) => a.name === b.name && a.namespace === b.namespace;
  const has = (list, x) => !!list && list.some((y) => sameName(y, x));
  const removeFrom = (list, x) => {
    if (!list) return false;
    let found = false;
    for (let i = list.length - 1; i >= 0; i--) if (sameName(list[i], x)) { list.splice(i, 1); found = true; }
    return found;
  };
  const dedupe = (list) => list.filter((x, i) => list.findIndex((y) => sameName(x, y)) === i);
  const hasDup = (list, key) => !!list && new Set(list.map(key)).size !== list.length;
  const isDataAttr = (a) => a.namespace === null && /^data-[^A-Z]+$/.test(a.name);
  const canonAttr = (a) => {
    if (isObj(a)) {
      if (a.name === undefined) throw new TypeError('SanitizerAttributeNamespace: required member name is undefined.');
      return { name: String(a.name), namespace: nsOf(a.namespace, null) };
    }
    return { name: String(a), namespace: null };
  };
  const canonList = (l, fn) => Array.from(l, fn);
  const canonElement = (e, withAttrs) => {
    let out;
    if (isObj(e)) {
      if (e.name === undefined) throw new TypeError('SanitizerElementNamespace: required member name is undefined.');
      out = { name: String(e.name), namespace: nsOf(e.namespace, NS_HTML) };
    } else out = { name: String(e), namespace: NS_HTML };
    if (withAttrs) {
      if (isObj(e) && e.attributes !== undefined) out.attributes = canonList(e.attributes, canonAttr);
      if (isObj(e) && e.removeAttributes !== undefined) out.removeAttributes = canonList(e.removeAttributes, canonAttr);
      if (!out.attributes && !out.removeAttributes) out.removeAttributes = [];
    }
    return out;
  };
  const canonPI = (p) => {
    if (isObj(p)) {
      if (p.target === undefined) throw new TypeError('SanitizerProcessingInstruction: required member target is undefined.');
      return { target: String(p.target) };
    }
    return { target: String(p) };
  };
  function canonConfig(input, permissive) {
    const c = {};
    if (input.elements !== undefined) c.elements = canonList(input.elements, (e) => canonElement(e, true));
    if (input.removeElements !== undefined) c.removeElements = canonList(input.removeElements, (e) => canonElement(e, false));
    if (input.replaceWithChildrenElements !== undefined) c.replaceWithChildrenElements = canonList(input.replaceWithChildrenElements, (e) => canonElement(e, false));
    if (input.processingInstructions !== undefined) c.processingInstructions = canonList(input.processingInstructions, canonPI);
    if (input.removeProcessingInstructions !== undefined) c.removeProcessingInstructions = canonList(input.removeProcessingInstructions, canonPI);
    if (input.attributes !== undefined) c.attributes = canonList(input.attributes, canonAttr);
    if (input.removeAttributes !== undefined) c.removeAttributes = canonList(input.removeAttributes, canonAttr);
    if (input.comments !== undefined) c.comments = !!input.comments;
    if (input.dataAttributes !== undefined) c.dataAttributes = !!input.dataAttributes;
    if (input.javascriptURLs !== undefined) c.javascriptURLs = !!input.javascriptURLs;
    if (!c.elements && !c.removeElements) c.removeElements = [];
    if (!c.attributes && !c.removeAttributes) c.removeAttributes = [];
    if (!c.processingInstructions && !c.removeProcessingInstructions) {
      if (permissive) c.removeProcessingInstructions = []; else c.processingInstructions = [];
    }
    if (c.comments === undefined) c.comments = permissive;
    if (c.attributes && c.dataAttributes === undefined) c.dataAttributes = permissive;
    if (c.javascriptURLs === undefined) c.javascriptURLs = permissive;
    return c;
  }
  const NON_REPLACEABLE = [{ name: 'html', namespace: NS_HTML }, { name: 'svg', namespace: NS_SVG }, { name: 'math', namespace: NS_MATH }];
  function configValid(c) {
    if (!!c.elements === !!c.removeElements) return false;
    if (!!c.attributes === !!c.removeAttributes) return false;
    if (!!c.processingInstructions === !!c.removeProcessingInstructions) return false;
    for (const l of [c.elements, c.removeElements, c.replaceWithChildrenElements, c.attributes, c.removeAttributes]) if (hasDup(l, nameKey)) return false;
    for (const l of [c.processingInstructions, c.removeProcessingInstructions]) if (hasDup(l, (p) => p.target)) return false;
    if (c.replaceWithChildrenElements) {
      for (const e of c.replaceWithChildrenElements) {
        if (has(NON_REPLACEABLE, e)) return false;
        if (has(c.elements, e) || has(c.removeElements, e)) return false;
      }
    }
    if (c.attributes) {
      if (c.dataAttributes === undefined) return false;
      for (const e of c.elements || []) {
        if (hasDup(e.attributes, nameKey) || hasDup(e.removeAttributes, nameKey)) return false;
        if ((e.attributes || []).some((a) => has(c.attributes, a))) return false;
        if ((e.removeAttributes || []).some((a) => !has(c.attributes, a))) return false;
        if (c.dataAttributes && (e.attributes || []).some(isDataAttr)) return false;
      }
      if (c.dataAttributes && c.attributes.some(isDataAttr)) return false;
    } else {
      for (const e of c.elements || []) {
        if (e.attributes && e.removeAttributes) return false;
        if (hasDup(e.attributes, nameKey) || hasDup(e.removeAttributes, nameKey)) return false;
        if ((e.attributes || []).some((a) => has(c.removeAttributes, a))) return false;
        if ((e.removeAttributes || []).some((a) => has(c.removeAttributes, a))) return false;
      }
      if (c.dataAttributes !== undefined) return false;
    }
    return true;
  }
  const cloneConfig = (c) => JSON.parse(JSON.stringify(c));
  const elementsEqual = (a, b) => {
    const same = (x, y) => (x === undefined && y === undefined) || (!!x && !!y && x.length === y.length && x.every((v) => has(y, v)));
    return sameName(a, b) && same(a.attributes, b.attributes) && same(a.removeAttributes, b.removeAttributes);
  };
  function cfgAllowElement(c, element) {
    const e = canonElement(element, true);
    if (c.elements) {
      const modified = removeFrom(c.replaceWithChildrenElements, e);
      if (c.attributes) {
        if (e.attributes) {
          e.attributes = dedupe(e.attributes).filter((a) => !has(c.attributes, a));
          if (c.dataAttributes) e.attributes = e.attributes.filter((a) => !isDataAttr(a));
        }
        if (e.removeAttributes) e.removeAttributes = dedupe(e.removeAttributes).filter((a) => has(c.attributes, a));
      } else {
        if (e.attributes) e.attributes = dedupe(e.attributes).filter((a) => !has(c.removeAttributes, a));
        if (e.removeAttributes) e.removeAttributes = dedupe(e.removeAttributes).filter((a) => !has(c.removeAttributes, a));
      }
      const i = c.elements.findIndex((x) => sameName(x, e));
      if (i < 0) { c.elements.push(e); return true; }
      if (elementsEqual(c.elements[i], e)) return modified;
      c.elements.splice(i, 1); c.elements.push(e);
      return true;
    }
    if (e.attributes || (e.removeAttributes && e.removeAttributes.length)) return false;
    const modified = removeFrom(c.replaceWithChildrenElements, e);
    if (!has(c.removeElements, e)) return modified;
    removeFrom(c.removeElements, e);
    return true;
  }
  function cfgRemoveElement(c, element) {
    const e = canonElement(element, false);
    const modified = removeFrom(c.replaceWithChildrenElements, e);
    if (c.elements) {
      if (has(c.elements, e)) { removeFrom(c.elements, e); return true; }
      return modified;
    }
    if (has(c.removeElements, e)) return modified;
    c.removeElements.push(e);
    return true;
  }
  function cfgReplaceElement(c, element) {
    const e = canonElement(element, false);
    if (has(NON_REPLACEABLE, e)) return false;
    let modified = removeFrom(c.elements, e);
    if (removeFrom(c.removeElements, e)) modified = true;
    if (!has(c.replaceWithChildrenElements, e)) {
      (c.replaceWithChildrenElements || (c.replaceWithChildrenElements = [])).push(e);
      return true;
    }
    return modified;
  }
  function cfgAllowAttribute(c, attribute) {
    const a = canonAttr(attribute);
    if (c.attributes) {
      if (c.dataAttributes && isDataAttr(a)) return false;
      if (has(c.attributes, a)) return false;
      for (const e of c.elements || []) removeFrom(e.attributes, a);
      c.attributes.push(a);
      return true;
    }
    if (!has(c.removeAttributes, a)) return false;
    removeFrom(c.removeAttributes, a);
    return true;
  }
  function cfgRemoveAttribute(c, attribute) {
    const a = canonAttr(attribute);
    if (c.attributes) {
      let modified = removeFrom(c.attributes, a);
      for (const e of c.elements || []) {
        if (removeFrom(e.attributes, a)) modified = true;
        if (removeFrom(e.removeAttributes, a)) modified = true;
      }
      return modified;
    }
    if (has(c.removeAttributes, a)) return false;
    for (const e of c.elements || []) { removeFrom(e.attributes, a); removeFrom(e.removeAttributes, a); }
    c.removeAttributes.push(a);
    return true;
  }
  function cfgSetDataAttributes(c, allow) {
    allow = !!allow;
    if (!c.attributes) return false;
    if (c.dataAttributes === allow) return false;
    if (allow) {
      c.attributes = c.attributes.filter((a) => !isDataAttr(a));
      for (const e of c.elements || []) if (e.attributes) e.attributes = e.attributes.filter((a) => !isDataAttr(a));
    }
    c.dataAttributes = allow;
    return true;
  }
  const UNSAFE_ELEMENTS = [['base', NS_HTML], ['embed', NS_HTML], ['frame', NS_HTML], ['iframe', NS_HTML], ['object', NS_HTML],
    ['script', NS_HTML], ['script', NS_SVG], ['use', NS_SVG]].map(([name, namespace]) => ({ name, namespace }));
  const EVENT_HANDLERS = [...new Set(`abort afterprint animationcancel animationend animationiteration animationstart auxclick
    beforecopy beforecut beforeinput beforematch beforepaste beforeprint beforetoggle beforeunload beforexrselect blur cancel
    canplay canplaythrough change click close command contentvisibilityautostatechange contextlost contextmenu
    contextrestored copy cuechange cut dblclick drag dragend dragenter dragexit dragleave dragover dragstart drop
    durationchange emptied ended error focus focusin focusout formdata freeze fullscreenchange fullscreenerror
    gotpointercapture hashchange input invalid keydown keypress keyup languagechange load loadeddata loadedmetadata
    loadend loadstart lostpointercapture message messageerror mousedown mouseenter mouseleave mousemove mouseout
    mouseover mouseup mousewheel offline online overscroll pagehide pagereveal pageshow pageswap paste pause play playing
    pointercancel pointerdown pointerenter pointerleave pointerlockchange pointerlockerror pointermove pointerout
    pointerover pointerrawupdate pointerup popstate prerenderingchange progress ratechange readystatechange
    rejectionhandled reset resize resume scroll scrollend scrollsnapchange scrollsnapchanging search
    securitypolicyviolation seeked seeking select selectionchange selectstart slotchange stalled storage submit suspend
    timeupdate toggle touchcancel touchend touchmove touchstart transitioncancel transitionend transitionrun
    transitionstart unhandledrejection unload visibilitychange volumechange waiting webkitanimationend
    webkitanimationiteration webkitanimationstart webkitfullscreenchange webkitfullscreenerror webkittransitionend
    wheel`.split(/\s+/).filter(Boolean).map((n) => 'on' + n))];
  function cfgRemoveUnsafe(c) {
    let result = false;
    for (const e of UNSAFE_ELEMENTS) if (cfgRemoveElement(c, e)) result = true;
    for (const name of EVENT_HANDLERS) if (cfgRemoveAttribute(c, { name, namespace: null })) result = true;
    if (c.javascriptURLs !== false) { c.javascriptURLs = false; result = true; }
    return result;
  }
  // The built-in safe default configuration.
  const DEFAULT_CONFIG = (() => {
    const els = [];
    const add = (ns, spec) => {
      for (const item of spec.trim().split(/\s+/)) {
        const m = /^([^(]+)(?:\(([^)]*)\))?$/.exec(item);
        els.push({ name: m[1], namespace: ns, attributes: m[2] ? m[2].split(',').map((name) => ({ name, namespace: null })) : [] });
      }
    };
    add(NS_HTML, `html head title body article section nav aside h1 h2 h3 h4 h5 h6 hgroup header footer address p hr pre
      blockquote(cite) ol(reversed,start,type) ul menu li(value) dl dt dd figure figcaption main search div
      a(href,hreflang,type) em strong small s cite q(cite) dfn abbr ruby rt rp data(value) time(datetime) code var samp kbd
      sub sup i b u mark bdi bdo span br wbr ins(cite,datetime) del(cite,datetime) table caption colgroup(span) col(span)
      tbody thead tfoot tr td(colspan,headers,rowspan) th(abbr,colspan,headers,rowspan,scope)`);
    add(NS_MATH, `math merror mfrac mi mmultiscripts mn
      mo(fence,form,largeop,lspace,maxsize,minsize,movablelimits,rspace,separator,stretchy,symmetric) mover(accent)
      mpadded(depth,height,lspace,voffset,width) mphantom mprescripts mroot mrow ms mspace(depth,height,width) msqrt mstyle
      msub msubsup msup mtable mtd(columnspan,rowspan) mtext mtr munder(accentunder) munderover(accent,accentunder)
      semantics`);
    add(NS_SVG, `a(href,hreflang,type) circle(cx,cy,pathLength,r) defs desc ellipse(cx,cy,pathLength,rx,ry)
      foreignObject(height,width,x,y) g line(pathLength,x1,x2,y1,y2)
      marker(markerHeight,markerUnits,markerWidth,orient,preserveAspectRatio,refX,refY,viewBox) metadata
      path(d,pathLength) polygon(pathLength,points) polyline(pathLength,points) rect(height,pathLength,rx,ry,width,x,y)
      svg(height,preserveAspectRatio,viewBox,width,x,y) text(dx,dy,lengthAdjust,rotate,textLength,x,y)
      textPath(lengthAdjust,method,path,side,spacing,startOffset,textLength) title tspan(dx,dy,lengthAdjust,rotate,textLength,x,y)`);
    const attributes = `dir lang title alignment-baseline baseline-shift clip-path clip-rule color color-interpolation cursor
      direction display displaystyle dominant-baseline fill fill-opacity fill-rule font-family font-size font-size-adjust
      font-stretch font-style font-variant font-weight letter-spacing marker-end marker-mid marker-start mathbackground
      mathcolor mathsize opacity paint-order pointer-events scriptlevel shape-rendering stop-color stop-opacity stroke
      stroke-dasharray stroke-dashoffset stroke-linecap stroke-linejoin stroke-miterlimit stroke-opacity stroke-width
      text-anchor text-decoration text-overflow text-rendering transform transform-origin unicode-bidi vector-effect
      visibility white-space word-spacing writing-mode`.trim().split(/\s+/).map((name) => ({ name, namespace: null }));
    return { elements: els, attributes, processingInstructions: [], comments: false, dataAttributes: false, javascriptURLs: false };
  })();
  const sortNames = (l) => l.sort((a, b) => {
    if (a.namespace !== b.namespace) {
      if (a.namespace === null) return -1;
      if (b.namespace === null) return 1;
      return a.namespace < b.namespace ? -1 : 1;
    }
    return a.name < b.name ? -1 : a.name > b.name ? 1 : 0;
  });
  const sanitizerConfig = new WeakMap();
  class Sanitizer {
    constructor(configuration = 'default') {
      let c;
      if (configuration === null) configuration = {};
      if (isObj(configuration)) {
        c = canonConfig(configuration, true);
        if (!configValid(c)) throw new TypeError("Failed to construct 'Sanitizer': Invalid configuration.");
      } else {
        if (String(configuration) !== 'default') throw new TypeError(`Failed to construct 'Sanitizer': The provided value '${configuration}' is not a valid enum value of type SanitizerPresets.`);
        c = cloneConfig(DEFAULT_CONFIG);
      }
      sanitizerConfig.set(this, c);
    }
    get() {
      const c = cloneConfig(sanitizerConfig.get(this));
      if (c.elements) {
        for (const e of c.elements) { if (e.attributes) sortNames(e.attributes); if (e.removeAttributes) sortNames(e.removeAttributes); }
        sortNames(c.elements);
      } else sortNames(c.removeElements);
      if (c.replaceWithChildrenElements) sortNames(c.replaceWithChildrenElements);
      const byTarget = (a, b) => (a.target < b.target ? -1 : a.target > b.target ? 1 : 0);
      if (c.processingInstructions) c.processingInstructions.sort(byTarget); else c.removeProcessingInstructions.sort(byTarget);
      if (c.attributes) sortNames(c.attributes); else sortNames(c.removeAttributes);
      return c;
    }
    allowElement(element) { return cfgAllowElement(sanitizerConfig.get(this), element); }
    removeElement(element) { return cfgRemoveElement(sanitizerConfig.get(this), element); }
    replaceElementWithChildren(element) { return cfgReplaceElement(sanitizerConfig.get(this), element); }
    allowAttribute(attribute) { return cfgAllowAttribute(sanitizerConfig.get(this), attribute); }
    removeAttribute(attribute) { return cfgRemoveAttribute(sanitizerConfig.get(this), attribute); }
    allowProcessingInstruction(pi) {
      const c = sanitizerConfig.get(this); const p = canonPI(pi);
      if (c.processingInstructions) {
        if (c.processingInstructions.some((x) => x.target === p.target)) return false;
        c.processingInstructions.push(p); return true;
      }
      const i = c.removeProcessingInstructions.findIndex((x) => x.target === p.target);
      if (i < 0) return false;
      c.removeProcessingInstructions.splice(i, 1); return true;
    }
    removeProcessingInstruction(pi) {
      const c = sanitizerConfig.get(this); const p = canonPI(pi);
      if (c.processingInstructions) {
        const i = c.processingInstructions.findIndex((x) => x.target === p.target);
        if (i < 0) return false;
        c.processingInstructions.splice(i, 1); return true;
      }
      if (c.removeProcessingInstructions.some((x) => x.target === p.target)) return false;
      c.removeProcessingInstructions.push(p); return true;
    }
    setComments(allow) {
      const c = sanitizerConfig.get(this); allow = !!allow;
      if (c.comments === allow) return false;
      c.comments = allow; return true;
    }
    setDataAttributes(allow) { return cfgSetDataAttributes(sanitizerConfig.get(this), allow); }
    removeUnsafe() { return cfgRemoveUnsafe(sanitizerConfig.get(this)); }
  }
  tag(Sanitizer, 'Sanitizer');
  defineGlobal('Sanitizer', Sanitizer);

  // Returns the configuration to sanitize with, or null for no sanitizing.
  function configFromOptions(options, safe) {
    let input = isObj(options) ? options.sanitizer : undefined;
    if (input === undefined) {
      if (!safe) return null;
      input = 'default';
    }
    let c;
    if (input instanceof Sanitizer) c = cloneConfig(sanitizerConfig.get(input));
    else if (isObj(input) || input === null) {
      c = canonConfig(input || {}, !safe);
      if (!configValid(c)) throw new TypeError('The sanitizer configuration is invalid.');
    } else {
      if (String(input) !== 'default') throw new TypeError(`The provided value '${input}' is not a valid enum value of type SanitizerPresets.`);
      c = cloneConfig(DEFAULT_CONFIG);
    }
    if (safe) cfgRemoveUnsafe(c);
    return c;
  }
  const isJavascriptURL = (v) => /^javascript:/i.test(String(v).replace(/^[\x00-\x20]+|[\x00-\x20]+$/g, '').replace(/[\t\n\r]/g, ''));
  const NAVIGATING = { [NS_HTML]: { a: ['href'], area: ['href'], form: ['action'], button: ['formaction'], input: ['formaction'] }, [NS_SVG]: { a: ['href'] } };
  const ANIMATING = ['animate', 'animateMotion', 'animateTransform', 'set'];
  function mergeTexts(node) {
    for (let ch = node.firstChild; ch;) {
      const next = ch.nextSibling;
      if (ch.nodeType === 3 && next && next.nodeType === 3) {
        ch.data = ch.data + next.data;
        next.remove();
        continue;
      }
      ch = next;
    }
  }
  function sanitizeTree(node, c, handleJS) {
    let changed = false;
    for (let child = node.firstChild; child;) {
      const next = child.nextSibling;
      const t = child.nodeType;
      if (t === 8) {
        if (!c.comments) { child.remove(); changed = true; }
      } else if (t === 7) {
        const target = child.target;
        const ok = c.processingInstructions ? c.processingInstructions.some((p) => p.target === target) : !c.removeProcessingInstructions.some((p) => p.target === target);
        if (!ok) { child.remove(); changed = true; }
      } else if (t === 1) {
        if (sanitizeElement(child, c, handleJS)) changed = true;
      }
      child = next;
    }
    if (changed) mergeTexts(node);
  }
  const PREFIX_NS = { xlink: NS_XLINK, xml: 'http://www.w3.org/XML/1998/namespace', xmlns: 'http://www.w3.org/2000/xmlns/' };
  const attrNamespace = (attr) => {
    let ns = attr.namespaceURI === '' ? null : attr.namespaceURI;
    // Foreign attributes such as xlink:href parsed from HTML carry their
    // namespace even where the DOM reports none.
    if (ns === null && attr.name !== attr.localName && attr.name.includes(':')) ns = PREFIX_NS[attr.name.slice(0, attr.name.indexOf(':'))] || null;
    return ns;
  };
  function sanitizeElement(el, c, handleJS) {
    const name = { name: el.localName, namespace: el.namespaceURI };
    if (has(c.replaceWithChildrenElements, name)) {
      sanitizeTree(el, c, handleJS);
      el.replaceWith(...Array.from(el.childNodes));
      return true;
    }
    if (c.removeElements && has(c.removeElements, name)) { el.remove(); return true; }
    if (c.elements && !has(c.elements, name)) { el.remove(); return true; }
    if (name.namespace === NS_HTML && name.name === 'template' && el.content) sanitizeTree(el.content, c, handleJS);
    const sr = el.shadowRoot || dsdRoots.get(el);
    if (sr) sanitizeTree(sr, c, handleJS);
    sanitizeAttributes(el, name, c, handleJS);
    sanitizeTree(el, c, handleJS);
    return false;
  }
  // sanitizeOne sanitizes a node the streaming parser is about to insert:
  // 0 keep (its attributes sanitized), 1 drop, 2 replace with its children.
  function sanitizeOne(node, c, handleJS) {
    if (node.nodeType === 8) return c.comments ? 0 : 1;
    if (node.nodeType !== 1) return 0;
    const name = { name: node.localName, namespace: node.namespaceURI };
    if (has(c.replaceWithChildrenElements, name)) return 2;
    if (c.removeElements && has(c.removeElements, name)) return 1;
    if (c.elements && !has(c.elements, name)) return 1;
    sanitizeAttributes(node, name, c, handleJS);
    return 0;
  }
  function sanitizeAttributes(el, name, c, handleJS) {
    const local = c.elements ? c.elements.find((x) => sameName(x, name)) : null;
    for (const attr of Array.from(el.attributes)) {
      const an = { name: attr.localName, namespace: attrNamespace(attr) };
      const value = attr.value || (an.namespace !== null && el.getAttributeNS(an.namespace, an.name)) || '';
      let remove = false;
      if (local && has(local.removeAttributes, an)) remove = true;
      else if (c.attributes) {
        if (!has(c.attributes, an) && !(local && has(local.attributes, an)) && !(c.dataAttributes && isDataAttr(an))) remove = true;
      } else if (local && local.attributes && !has(local.attributes, an)) remove = true;
      else if (has(c.removeAttributes, an)) remove = true;
      if (!remove && handleJS) {
        const nav = NAVIGATING[name.namespace] && NAVIGATING[name.namespace][name.name];
        const xlinkOrNull = an.namespace === null || an.namespace === NS_XLINK || an.namespace === 'xlink';
        if (nav && nav.includes(an.name) && (an.namespace === null || (name.namespace === NS_SVG && xlinkOrNull)) && isJavascriptURL(value)) remove = true;
        if (name.namespace === NS_MATH && an.name === 'href' && xlinkOrNull && isJavascriptURL(value)) remove = true;
        if (name.namespace === NS_SVG && ANIMATING.includes(name.name) && an.name === 'attributeName' && an.namespace === null &&
          /^(href|xlink:href)$/.test(value.trim())) remove = true;
      }
      if (remove) {
        if (an.namespace !== null) el.removeAttributeNS(an.namespace, an.name);
        else el.removeAttribute(attr.name);
      }
    }
  }
  const nativeSetHTMLUnsafe = Element.prototype.setHTMLUnsafe;
  const isHTMLTemplate = (n) => n && n.nodeType === 1 && n.localName === 'template' && n.namespaceURI === NS_HTML;
  // Declarative shadow roots: <template shadowrootmode> becomes its parent's
  // shadow root, as setHTMLUnsafe() parses with them enabled.
  const dsdRoots = new WeakMap();
  function attachDeclarativeShadowRoots(root, host = root) {
    for (let ch = root.firstChild; ch; ch = ch.nextSibling) {
      if (ch.nodeType !== 1) continue;
      if (isHTMLTemplate(ch)) attachDeclarativeShadowRoots(ch.content);
      attachDeclarativeShadowRoots(ch);
    }
    for (let ch = root.firstChild; ch;) {
      const next = ch.nextSibling;
      if (isHTMLTemplate(ch) && host && host.nodeType === 1 && !host.shadowRoot && !dsdRoots.has(host)) {
        const mode = (ch.getAttribute('shadowrootmode') || '').toLowerCase();
        if (mode === 'open' || mode === 'closed') {
          try {
            const sr = host.attachShadow({
              mode, delegatesFocus: ch.hasAttribute('shadowrootdelegatesfocus'),
              clonable: ch.hasAttribute('shadowrootclonable'), serializable: ch.hasAttribute('shadowrootserializable'),
            });
            sr.append(...Array.from(ch.content.childNodes));
            dsdRoots.set(host, sr);
            ch.remove();
          } catch (e) { /* not a valid shadow host: keep the template */ }
        }
      }
      ch = next;
    }
  }
  function parseInContext(target, html) {
    const ctx = target.nodeType === 11 ? target.host : target;
    const doc = ctx.ownerDocument;
    const local = ctx.localName.includes('-') ? 'div' : ctx.localName;
    const scratch = ctx.namespaceURI === NS_HTML ? doc.createElement(local) : doc.createElementNS(ctx.namespaceURI, local);
    nativeSetHTMLUnsafe.call(scratch, html);
    const container = isHTMLTemplate(scratch) ? scratch.content : scratch;
    // Top-level declarative shadow roots attach to the context element.
    attachDeclarativeShadowRoots(container, target.nodeType === 1 && !isHTMLTemplate(target) ? target : null);
    return container;
  }
  function setAndFilter(target, html, options, safe) {
    const c = configFromOptions(options, safe);
    html = String(html);
    if (c === null) {
      if (target.nodeType === 11) {
        // Parsed natively, so that nested declarative shadow roots are
        // marked declarative (a later attachShadow() returns them).
        if (typeof N.shadowSetHTMLUnsafe === 'function') { N.shadowSetHTMLUnsafe(target, html); return; }
        target.innerHTML = html;
      } else nativeSetHTMLUnsafe.call(target, html);
      attachDeclarativeShadowRoots(isHTMLTemplate(target) ? target.content : target);
      return;
    }
    if (safe && target.nodeType === 1 && target.localName === 'script' && (target.namespaceURI === NS_HTML || target.namespaceURI === NS_SVG)) return;
    const hadRoot = target.nodeType === 1 && (target.shadowRoot || dsdRoots.get(target));
    const container = parseInContext(target, html);
    sanitizeTree(container, c, !c.javascriptURLs);
    const newRoot = target.nodeType === 1 && !hadRoot && dsdRoots.get(target);
    if (newRoot) sanitizeTree(newRoot, c, !c.javascriptURLs);
    const doc = target.nodeType === 11 ? target.host.ownerDocument : target.ownerDocument;
    const frag = doc.createDocumentFragment();
    frag.append(...Array.from(container.childNodes));
    (isHTMLTemplate(target) ? target.content : target).replaceChildren(frag);
  }
  define(Element.prototype, 'setHTML', function setHTML(html, options = {}) { setAndFilter(this, html, options, true); });
  define(Element.prototype, 'setHTMLUnsafe', function setHTMLUnsafe(html, options = {}) { setAndFilter(this, html, options, false); });
  if (typeof ShadowRoot !== 'undefined') {
    define(ShadowRoot.prototype, 'setHTML', function setHTML(html, options = {}) { setAndFilter(this, html, options, true); });
    define(ShadowRoot.prototype, 'setHTMLUnsafe', function setHTMLUnsafe(html, options = {}) { setAndFilter(this, html, options, false); });
  }
  // The HTML parsing methods {append,prepend,before,after,replaceWith}HTML
  // and their Unsafe variants: parse in the context of the insertion parent
  // (the HTML parser even in XML documents), sanitize, insert.
  const isScriptEl = (n) => n && n.nodeType === 1 && n.localName === 'script' && (n.namespaceURI === NS_HTML || n.namespaceURI === NS_SVG);
  const isHTMLRoot = (n) => n && n.nodeType === 1 && n.localName === 'html' && n.namespaceURI === NS_HTML;
  const hierarchyError = (what) => new DOMException(`Failed to execute '${what}': the parent cannot hold parsed HTML.`, 'HierarchyRequestError');
  function parseForInsertion(parent, html, options, safe, inert) {
    const c = configFromOptions(options, safe);
    const runScripts = !safe && !inert && isObj(options) && !!options.runScripts;
    const frag = N.parseHTMLFor(parent, String(html), runScripts);
    if (frag === null) return null;
    if (c !== null) sanitizeTree(frag, c, !c.javascriptURLs);
    return frag;
  }
  for (const [pos, safe] of [['append', true], ['append', false], ['prepend', true], ['prepend', false]]) {
    const name = `${pos}HTML${safe ? '' : 'Unsafe'}`;
    const method = {
      [name](html, options = {}) {
        if (isHTMLRoot(this)) throw hierarchyError(name);
        if (safe && isScriptEl(this)) return;
        const target = isHTMLTemplate(this) ? this.content : this;
        const frag = parseForInsertion(this, html, options, safe, target !== this);
        if (frag === null) throw hierarchyError(name);
        if (pos === 'append') target.appendChild(frag);
        else target.insertBefore(frag, target.firstChild);
      },
    }[name];
    define(Element.prototype, name, method);
    if (typeof ShadowRoot !== 'undefined') define(ShadowRoot.prototype, name, method);
  }
  for (const pos of ['before', 'after', 'replaceWith']) {
    for (const safe of [true, false]) {
      const name = `${pos}HTML${safe ? '' : 'Unsafe'}`;
      const method = {
        [name](html, options = {}) {
          const parent = this.parentNode;
          if (parent === null) return;
          if (parent.nodeType === 9 || isHTMLRoot(parent) || isHTMLTemplate(parent)) throw hierarchyError(name);
          if (safe && isScriptEl(parent)) return;
          const inert = parent.nodeType === 11 && !(typeof ShadowRoot !== 'undefined' && parent instanceof ShadowRoot);
          const frag = parseForInsertion(parent, html, options, safe, inert);
          if (frag === null) throw hierarchyError(name);
          if (this.parentNode !== parent) return;
          if (pos === 'before') parent.insertBefore(frag, this);
          else if (pos === 'after') parent.insertBefore(frag, this.nextSibling);
          else parent.replaceChild(frag, this);
        },
      }[name];
      define(Element.prototype, name, method);
      define(CharacterData.prototype, name, method);
    }
  }
  // The HTML streaming methods: a WritableStream whose chunks an
  // incremental fragment parser inserts as they come.
  function htmlStream(name, parent, ref, options, safe, prepare) {
    const c = configFromOptions(options, safe);
    const inert = parent.nodeType === 11 && !(typeof ShadowRoot !== 'undefined' && parent instanceof ShadowRoot);
    const runScripts = !safe && !inert && isObj(options) && !!options.runScripts;
    const filter = c === null ? null : (node) => sanitizeOne(node, c, !c.javascriptURLs);
    if (prepare) prepare();
    const h = N.streamParser(parent, ref, runScripts, filter);
    if (h === null) throw hierarchyError(name);
    return new WritableStream({
      // A rejected write stops the parser: a pending parser-blocking script
      // and the markup buffered after it never run.
      write(chunk) { try { h.write('' + chunk); } catch (e) { h.abort(); throw e; } },
      // Settles once a pending parser-blocking script ran and the rest of
      // the input is parsed.
      close() {
        h.close();
        return new Promise((resolve, reject) => h.whenDone((ok) => ok ? resolve() :
          reject(new DOMException('The node to insert before is no longer a child of the target.', 'HierarchyRequestError'))));
      },
      abort() { h.abort(); },
    });
  }
  const notSupported = (name) => new DOMException(`Failed to execute '${name}': script elements can't be streamed into.`, 'NotSupportedError');
  for (const [pos, safe] of [['', true], ['', false], ['Append', true], ['Append', false], ['Prepend', true], ['Prepend', false]]) {
    const name = `stream${pos}HTML${safe ? '' : 'Unsafe'}`;
    const method = {
      [name](options = {}) {
        if (pos !== '' && isHTMLRoot(this)) throw hierarchyError(name);
        if (isScriptEl(this)) throw notSupported(name);
        const parent = isHTMLTemplate(this) ? this.content : this;
        if (N.htmlContextOf && !N.htmlContextOf(this)) throw hierarchyError(name);
        const ref = pos === 'Prepend' ? parent.firstChild : null;
        return htmlStream(name, this, ref, options, safe, pos === '' ? () => parent.replaceChildren() : null);
      },
    }[name];
    define(Element.prototype, name, method);
    if (typeof ShadowRoot !== 'undefined') define(ShadowRoot.prototype, name, method);
  }
  for (const pos of ['Before', 'After', 'ReplaceWith']) {
    for (const safe of [true, false]) {
      const name = `stream${pos}HTML${safe ? '' : 'Unsafe'}`;
      const method = {
        [name](options = {}) {
          const parent = this.parentNode;
          if (parent === null || parent.nodeType === 9 || isHTMLRoot(parent) || isHTMLTemplate(parent)) throw hierarchyError(name);
          if (isScriptEl(parent)) throw notSupported(name);
          if (!N.htmlContextOf(parent)) throw hierarchyError(name);
          const ref = pos === 'Before' ? this : this.nextSibling;
          return htmlStream(name, parent, ref, options, safe, pos === 'ReplaceWith' ? () => this.remove() : null);
        },
      }[name];
      define(Element.prototype, name, method);
      define(CharacterData.prototype, name, method);
    }
  }
  function parseDocument(html, options, safe) {
    const c = configFromOptions(options, safe);
    const doc = document.implementation.createHTMLDocument();
    nativeSetHTMLUnsafe.call(doc.documentElement, String(html));
    if (c !== null) sanitizeTree(doc, c, !c.javascriptURLs);
    return doc;
  }
  define(Document, 'parseHTML', function parseHTML(html, options = {}) { return parseDocument(html, options, true); });
  define(Document, 'parseHTMLUnsafe', function parseHTMLUnsafe(html, options = {}) { return parseDocument(html, options, false); });

  // ---------------------------------------------------------------- WebMCP (document.modelContext): behind
  // Options.WebMCP, as Chrome keeps it behind a flag; the APIs show only then.
  if (typeof N.webMCP === 'function' && N.webMCP()) {
    const TOOL_NAME = /^[A-Za-z0-9_.-]{1,128}$/;
    class ToolActivatedEvent extends Event {
      #toolName;
      constructor(type, init = {}) { super(type, init); this.#toolName = isObj(init) && init.toolName !== undefined ? String(init.toolName) : ''; }
      get toolName() { return this.#toolName; }
    }
    tag(ToolActivatedEvent, 'ToolActivatedEvent');
    class ToolCancelEvent extends Event {
      #toolName;
      constructor(type, init = {}) { super(type, init); this.#toolName = isObj(init) && init.toolName !== undefined ? String(init.toolName) : ''; }
      get toolName() { return this.#toolName; }
    }
    tag(ToolCancelEvent, 'ToolCancelEvent');
    class ModelContextClient {
      constructor(key) { if (key !== KEY) illegal(); }
      requestUserInteraction(callback) {
        if (typeof callback !== 'function') return Promise.reject(new TypeError("Failed to execute 'requestUserInteraction' on 'ModelContextClient': parameter 1 is not a function."));
        try { return Promise.resolve(callback()); } catch (e) { return Promise.reject(e); }
      }
    }
    tag(ModelContextClient, 'ModelContextClient');
    const toolError = (e) => domErr(e && typeof e === 'object' && 'message' in e ? String(e.message) : String(e), 'UnknownError');
    const toJSONText = (v, what) => {
      let json;
      try { json = JSON.stringify(v); } catch (e) { throw new TypeError(`${what} must be serializable to JSON: ${e && e.message}`); }
      if (json === undefined) throw new TypeError(`${what} must be serializable to JSON.`);
      return json;
    };
    class ModelContext extends EventTarget {
      #tools = new Map();
      constructor(key) { if (key !== KEY) illegal(); super(); }
      #changed() { if (!realmGone()) fire(this, new Event('toolchange')); }
      registerTool(tool, options = {}) {
        try {
          if (realmGone() && this.#tools) throw notActive('registerTool', 'ModelContext');
          if (!isObj(tool)) throw new TypeError("Failed to execute 'registerTool' on 'ModelContext': parameter 1 is not of type 'ModelContextTool'.");
          for (const k of ['name', 'description', 'execute']) {
            if (tool[k] === undefined) throw new TypeError(`Failed to execute 'registerTool' on 'ModelContext': required member ${k} is undefined.`);
          }
          if (typeof tool.execute !== 'function') throw new TypeError("Failed to execute 'registerTool' on 'ModelContext': member execute is not a function.");
          const name = String(tool.name), description = String(tool.description);
          const title = tool.title === undefined ? '' : String(tool.title);
          if (!TOOL_NAME.test(name)) throw domErr(`Invalid tool name '${name}': use 1 to 128 letters, digits, '_', '-' or '.'.`, 'InvalidStateError');
          if (description === '') throw domErr('A tool description must not be empty.', 'InvalidStateError');
          let schema;
          if (tool.inputSchema !== undefined) {
            if (!isObj(tool.inputSchema) || typeof tool.inputSchema === 'function') throw new TypeError('The tool inputSchema must be an object.');
            schema = toJSONText(tool.inputSchema, 'The tool inputSchema');
          }
          let annotations;
          if (isObj(tool.annotations)) {
            const a = tool.annotations;
            annotations = { consequentialHint: !!a.consequentialHint, debugging: !!a.debugging, readOnlyHint: !!a.readOnlyHint, untrustedContentHint: !!a.untrustedContentHint };
          }
          const signal = isObj(options) && options.signal !== undefined && options.signal !== null ? options.signal : null;
          if (this.#tools.has(name)) throw domErr(`A tool named '${name}' is already registered.`, 'InvalidStateError');
          if (signal && signal.aborted) return Promise.reject(signal.reason);
          const entry = { name, title, description, schema, annotations, execute: tool.execute };
          this.#tools.set(name, entry);
          this.#changed();
          const d = newDeferred();
          if (signal) {
            signal.addEventListener('abort', () => {
              if (this.#tools.get(name) !== entry) return;
              this.#tools.delete(name);
              if (!d.settled) { d.settled = true; d.reject(signal.reason); } else this.#changed();
            }, { once: true });
          }
          queueMicrotask(() => { if (!d.settled) { d.settled = true; d.resolve(undefined); } });
          return d.promise;
        } catch (e) {
          return Promise.reject(e);
        }
      }
      unregisterTool(name) {
        if (this.#tools.delete(String(name))) this.#changed();
      }
      provideContext(context = {}) {
        this.#tools.clear();
        for (const t of (isObj(context) && context.tools) || []) this.registerTool(t).catch(() => {});
        this.#changed();
      }
      clearContext() { this.#tools.clear(); this.#changed(); }
      getTools() {
        const list = [...this.#tools.values()].sort((a, b) => (a.name < b.name ? -1 : a.name > b.name ? 1 : 0)).map((t) => {
          const o = { name: t.name, title: t.title, description: t.description, window, origin: location.origin };
          if (t.schema !== undefined) o.inputSchema = JSON.parse(t.schema);
          if (t.annotations) o.annotations = Object.assign({}, t.annotations);
          return o;
        });
        return Promise.resolve(list);
      }
      executeTool(tool, input = undefined, options = {}) {
        try {
          if (realmGone() && this.#tools) throw notActive('executeTool', 'ModelContext');
          if (!isObj(tool)) throw new TypeError("Failed to execute 'executeTool' on 'ModelContext': parameter 1 is not of type 'ModelContextToolInfo'.");
          for (const k of ['name', 'description', 'window', 'origin']) {
            if (tool[k] === undefined) throw new TypeError(`Failed to execute 'executeTool' on 'ModelContext': required member ${k} is undefined.`);
          }
          let json = '{}';
          if (input !== undefined) {
            if (!isObj(input) || typeof input === 'function') throw new TypeError('The tool input must be an object.');
            json = toJSONText(input, 'The tool input');
            if (json[0] !== '{' && json[0] !== '[') throw new TypeError('The tool input must be an object.');
          }
          const entry = this.#tools.get(String(tool.name));
          if (!entry) throw domErr(`No tool named '${tool.name}' is registered.`, 'UnknownError');
          const signal = isObj(options) && options.signal !== undefined && options.signal !== null ? options.signal : null;
          if (signal && signal.aborted) return Promise.reject(signal.reason);
          const d = newDeferred();
          const ctl = new AbortController();
          const client = new ModelContextClient(KEY);
          Object.defineProperty(client, 'signal', { value: ctl.signal, enumerable: true });
          const settle = (ok, v) => {
            if (d.settled) return;
            d.settled = true;
            if (signal) signal.removeEventListener('abort', onAbort);
            ok ? d.resolve(v) : d.reject(v);
          };
          const onAbort = () => {
            if (d.settled) return;
            settle(false, signal.reason);
            // After the rejection's reactions: abort the tool's own signal, then
            // tell listeners the call was cancelled.
            queueMicrotask(() => queueMicrotask(() => { ctl.abort(); fire(this, new ToolCancelEvent('toolcancel', { toolName: entry.name })); }));
          };
          if (signal) signal.addEventListener('abort', onAbort);
          queueMicrotask(() => {
            if (d.settled) return;
            if (realmGone()) { settle(false, notActive('executeTool', 'ModelContext')); return; }
            let r;
            try { r = entry.execute(JSON.parse(json), client); } catch (e) { settle(false, toolError(e)); return; }
            fire(this, new ToolActivatedEvent('toolactivated', { toolName: entry.name }));
            Promise.resolve(r).then((v) => {
              let out;
              if (typeof v === 'string') out = v === '' ? 'Operation succeeded' : v;
              else if (v === undefined) out = 'undefined';
              else {
                try { out = JSON.stringify(v); } catch (e) { settle(false, toolError(e)); return; }
                if (out === undefined) out = 'undefined';
              }
              settle(true, out);
            }, (e) => settle(false, toolError(e)));
          });
          return d.promise;
        } catch (e) {
          return Promise.reject(e);
        }
      }
    }
    tag(ModelContext, 'ModelContext');
    handlers(ModelContext, ['toolchange', 'toolactivated', 'toolcancel']);
    const modelContexts = new WeakMap();
    const modelContextFor = (doc) => {
      let m = modelContexts.get(doc);
      if (!m) { m = new ModelContext(KEY); modelContexts.set(doc, m); }
      return m;
    };
    getter(Document.prototype, 'modelContext', function () { return modelContextFor(this); });
    Object.defineProperty(Navigator.prototype, 'modelContext', { get() { return modelContextFor(document); }, configurable: true, enumerable: true });
    for (const [n, c] of [['ModelContext', ModelContext], ['ModelContextClient', ModelContextClient], ['ToolActivatedEvent', ToolActivatedEvent], ['ToolCancelEvent', ToolCancelEvent]]) defineGlobal(n, c);
  }

  // ---------------------------------------------------------------- Payment Request
  // No payment handler is available: show() rejects with NotSupportedError.
  // Exposed in secure contexts only, and subject to the "payment"
  // permissions policy (allow attribute) of every ancestor frame.
  // The permissions policy of the containing frames ("allow" attributes),
  // which cross-origin documents can't inspect from JS.
  const featureAllowed = (feature) => (typeof N.policyAllows === 'function' ? N.policyAllows(feature) : true);
  if (G.isSecureContext) {
    const MAX = 1024;
    const validPMI = (id) => {
      let u = null;
      if (/^[A-Za-z][A-Za-z0-9+.-]*:/.test(id)) { try { u = new URL(id); } catch (e) { u = null; } }
      if (u) {
        if (u.username || u.password) return false;
        if (u.protocol === 'https:') return true;
        return u.protocol === 'http:' && /^(localhost|127\.0\.0\.1|\[::1\])$/.test(u.hostname);
      }
      return /^[a-z][a-z0-9]*(-[a-z][a-z0-9]*)*$/.test(id);
    };
    const checkPMI = (id) => { if (!validPMI(id)) throw new RangeError(`'${id}' is not a valid payment method identifier.`); };
    const req = (o, k, where) => {
      if (!isObj(o) || o[k] === undefined) throw new TypeError(`Failed to construct 'PaymentRequest': required member ${k} is undefined${where ? ' in ' + where : ''}.`);
      return o[k];
    };
    const checkLen = (s, what) => { if (s.length > MAX) throw new TypeError(`${what} cannot be longer than ${MAX} characters.`); };
    const checkAmount = (amount, what, nonNegative) => {
      const currency = String(req(amount, 'currency', 'PaymentCurrencyAmount')), value = String(req(amount, 'value', 'PaymentCurrencyAmount'));
      checkLen(currency, what + ' currency');
      checkLen(value, what + ' value');
      if (!/^-?[0-9]+(\.[0-9]+)?$/.test(value)) throw new TypeError(`'${value}' is not a valid amount format for ${what}.`);
      if (!/^[A-Za-z]{3}$/.test(currency)) throw new RangeError(`'${currency}' is not a valid ISO 4217 currency code.`);
      if (nonNegative && value[0] === '-') throw new TypeError(`${what} must not be negative.`);
      return { currency: currency.toUpperCase(), value };
    };
    const checkItem = (item, what, nonNegative) => {
      const label = String(req(item, 'label', what));
      checkLen(label, what + ' label');
      return { label, amount: checkAmount(req(item, 'amount', what), what, nonNegative), pending: !!item.pending };
    };
    const checkData = (d) => {
      if (d === undefined) return null;
      if (!isObj(d) || typeof d === 'function') throw new TypeError("Failed to construct 'PaymentRequest': member data is not an object.");
      return toJSONText(d, 'Payment method data');
    };
    const prState = new WeakMap();
    class PaymentRequest extends EventTarget {
      constructor(methodData, details, options = {}) {
        if (arguments.length < 2) throw new TypeError(`Failed to construct 'PaymentRequest': 2 arguments required, but only ${arguments.length} present.`);
        if (!isObj(methodData) || typeof methodData[Symbol.iterator] !== 'function') throw new TypeError("Failed to construct 'PaymentRequest': The provided value cannot be converted to a sequence.");
        const methods = Array.from(methodData, (m) => ({ supportedMethods: String(req(m, 'supportedMethods', 'PaymentMethodData')), data: checkData(m.data) }));
        if (!isObj(details)) throw new TypeError("Failed to construct 'PaymentRequest': required member total is undefined.");
        const total = req(details, 'total', 'PaymentDetailsInit');
        super();
        if (!featureAllowed('payment')) throw domErr("Failed to construct 'PaymentRequest': Must be in a top-level browsing context or an iframe needs to specify allow=\"payment\" explicitly.", 'SecurityError');
        if (details.id !== undefined) checkLen(String(details.id), 'ID');
        if (!methods.length) throw new TypeError("Failed to construct 'PaymentRequest': At least one payment method is required.");
        const seen = new Set();
        for (const m of methods) {
          checkPMI(m.supportedMethods);
          if (seen.has(m.supportedMethods)) throw new RangeError(`Payment method '${m.supportedMethods}' is listed more than once.`);
          seen.add(m.supportedMethods);
        }
        checkItem(total, 'Total', true);
        if (details.displayItems !== undefined) {
          const items = Array.from(details.displayItems);
          if (items.length > MAX) throw new TypeError(`At most ${MAX} display items are allowed.`);
          items.forEach((i) => checkItem(i, 'Display item', false));
        }
        let shippingOption = null;
        if (options && options.requestShipping && details.shippingOptions !== undefined) {
          const ids = new Set();
          for (const o of Array.from(details.shippingOptions)) {
            const id = String(req(o, 'id', 'PaymentShippingOption'));
            checkLen(id, 'Shipping option ID');
            checkItem(o, 'Shipping option', false);
            if (ids.has(id)) throw new TypeError(`Shipping option ID '${id}' is used more than once.`);
            ids.add(id);
            if (o.selected) shippingOption = id;
          }
        }
        for (const mod of details.modifiers === undefined ? [] : Array.from(details.modifiers)) {
          const id = String(req(mod, 'supportedMethods', 'PaymentDetailsModifier'));
          if (mod.total !== undefined) checkItem(mod.total, 'Modifier total', true);
          checkPMI(id);
          for (const i of mod.additionalDisplayItems === undefined ? [] : Array.from(mod.additionalDisplayItems)) checkItem(i, 'Additional display item', false);
          checkData(mod.data);
        }
        const requestShipping = !!(options && options.requestShipping);
        let shippingType = null;
        if (requestShipping) {
          shippingType = options.shippingType === undefined ? 'shipping' : String(options.shippingType);
          if (!['shipping', 'delivery', 'pickup'].includes(shippingType)) throw new TypeError(`The provided value '${shippingType}' is not a valid enum value of type PaymentShippingType.`);
        }
        prState.set(this, {
          id: details.id !== undefined ? String(details.id) : crypto.randomUUID(),
          state: 'created', shippingOption, shippingType,
        });
      }
      get id() { return prState.get(this).id; }
      get shippingAddress() { return null; }
      get shippingOption() { return prState.get(this).shippingOption; }
      get shippingType() { return prState.get(this).shippingType; }
      show() {
        const st = prState.get(this);
        if (st.state !== 'created') return Promise.reject(domErr("Failed to execute 'show' on 'PaymentRequest': Already called show() once.", 'InvalidStateError'));
        st.state = 'closed';
        return Promise.reject(domErr("Failed to execute 'show' on 'PaymentRequest': The payment method is not supported.", 'NotSupportedError'));
      }
      abort() {
        const st = prState.get(this);
        if (st.state !== 'interactive') return Promise.reject(domErr("Failed to execute 'abort' on 'PaymentRequest': No show() or retry() in progress, so nothing to abort.", 'InvalidStateError'));
        st.state = 'closed';
        return Promise.resolve();
      }
      canMakePayment() {
        const st = prState.get(this);
        if (st.state !== 'created') return Promise.reject(domErr("Failed to execute 'canMakePayment' on 'PaymentRequest': Cannot query payment request.", 'InvalidStateError'));
        return Promise.resolve(false);
      }
      hasEnrolledInstrument() {
        const st = prState.get(this);
        if (st.state !== 'created') return Promise.reject(domErr("Failed to execute 'hasEnrolledInstrument' on 'PaymentRequest': Cannot query payment request.", 'InvalidStateError'));
        return Promise.resolve(false);
      }
    }
    tag(PaymentRequest, 'PaymentRequest');
    handlers(PaymentRequest, ['shippingaddresschange', 'shippingoptionchange', 'paymentmethodchange']);
    class PaymentResponse extends EventTarget {
      constructor(key) { if (key !== KEY) illegal(); super(); }
    }
    tag(PaymentResponse, 'PaymentResponse');
    handlers(PaymentResponse, ['payerdetailchange']);
    class PaymentRequestUpdateEvent extends Event {
      updateWith(detailsPromise) {
        if (!this.isTrusted) throw domErr("Failed to execute 'updateWith' on 'PaymentRequestUpdateEvent': The event is not trusted.", 'InvalidStateError');
        throw domErr("Failed to execute 'updateWith' on 'PaymentRequestUpdateEvent': No payment UI is showing.", 'InvalidStateError');
      }
    }
    tag(PaymentRequestUpdateEvent, 'PaymentRequestUpdateEvent');
    class PaymentMethodChangeEvent extends PaymentRequestUpdateEvent {
      #name; #details;
      constructor(type, init = {}) {
        super(type, init);
        this.#name = isObj(init) && init.methodName !== undefined ? String(init.methodName) : '';
        this.#details = isObj(init) && init.methodDetails !== undefined ? init.methodDetails : null;
      }
      get methodName() { return this.#name; }
      get methodDetails() { return this.#details; }
    }
    tag(PaymentMethodChangeEvent, 'PaymentMethodChangeEvent');
    for (const [n, c] of [['PaymentRequest', PaymentRequest], ['PaymentResponse', PaymentResponse], ['PaymentRequestUpdateEvent', PaymentRequestUpdateEvent], ['PaymentMethodChangeEvent', PaymentMethodChangeEvent]]) defineGlobal(n, c);
  }
  void finishedOf;

  // ---------------------------------------------------------------- CloseWatcher
  if (typeof document === 'object') {
    class CloseWatcher extends EventTarget {
      #act;
      constructor(options = {}) {
        super();
        let signal;
        if (options !== undefined && options !== null) {
          if (!isObj(options)) throw new TypeError("Failed to construct 'CloseWatcher': The provided value is not of type 'CloseWatcherOptions'.");
          signal = options.signal;
          if (signal !== undefined && !(signal instanceof AbortSignal)) throw new TypeError("Failed to construct 'CloseWatcher': Failed to read the 'signal' property from 'CloseWatcherOptions': Failed to convert value to 'AbortSignal'.");
        }
        if (signal && signal.aborted) { this.#act = () => {}; return; }
        this.#act = N.closeWatcher((cancelable) => fire(this, new Event('cancel', { cancelable })), () => { fire(this, new Event('close')); });
        if (signal) EventTarget.prototype.addEventListener.call(signal, 'abort', () => this.#act('destroy'), { once: true });
      }
      requestClose() { this.#act('request'); }
      close() { this.#act('close'); }
      destroy() { this.#act('destroy'); }
    }
    handlers(CloseWatcher, ['cancel', 'close']);
    for (const k of ['requestClose', 'close', 'destroy']) Object.defineProperty(CloseWatcher.prototype, k, { enumerable: true });
    tag(CloseWatcher, 'CloseWatcher');
    defineGlobal('CloseWatcher', CloseWatcher);
  }

  if (G.console && typeof G.console === 'object') {
    Object.defineProperty(G.console, Symbol.toStringTag, { value: 'console', configurable: true });
  }

  // ---------------------------------------------------------------- Service Worker interfaces
  // A secure document that is no service worker client (serviceworker.js:
  // one not in a tab) still has the interfaces, as Chrome exposes them in
  // every secure context.
  for (const name of ['ServiceWorker', 'ServiceWorkerContainer', 'ServiceWorkerRegistration']) {
    if (name in G || !G.isSecureContext) continue;
    const cls = { [name]: class extends EventTarget { constructor() { throw new TypeError('Illegal constructor'); super(); } } }[name];
    Object.defineProperty(cls.prototype, Symbol.toStringTag, { value: name, configurable: true });
    Object.defineProperty(G, name, { value: cls, writable: true, configurable: true, enumerable: false });
  }
})

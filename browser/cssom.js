(function (N) {
  'use strict';
  const G = globalThis;
  const P = G.__scoutCSS;
  delete G.__scoutCSS;
  const define = (obj, name, value) =>
    Object.defineProperty(obj, name, { value, writable: true, configurable: true, enumerable: false });
  const defineGlobal = (name, value) => define(G, name, value);
  const tag = (cls, name) =>
    Object.defineProperty(cls.prototype, Symbol.toStringTag, { value: name, configurable: true });

  // ---------------------------------------------------------------- CSS namespace
  const escape = function escape(ident) {
    const s = String(ident);
    let out = '';
    for (let i = 0; i < s.length; i++) {
      const c = s.charCodeAt(i);
      if (c === 0) { out += '�'; continue; }
      if ((c >= 1 && c <= 0x1f) || c === 0x7f || (i === 0 && c >= 0x30 && c <= 0x39) ||
        (i === 1 && c >= 0x30 && c <= 0x39 && s.charCodeAt(0) === 0x2d)) {
        out += '\\' + c.toString(16) + ' ';
        continue;
      }
      if (i === 0 && c === 0x2d && s.length === 1) { out += '\\' + s[i]; continue; }
      if (c >= 0x80 || c === 0x2d || c === 0x5f || (c >= 0x30 && c <= 0x39) || (c >= 0x41 && c <= 0x5a) || (c >= 0x61 && c <= 0x7a)) {
        out += s[i];
        continue;
      }
      out += '\\' + s[i];
    }
    return out;
  };
  const supports = function supports(a, b) {
    if (arguments.length >= 2) return P.supports(String(a), String(b));
    return P.supports(String(a));
  };
  const registerProperty = function registerProperty(def) { P.registerProperty(def); };
  const CSSns = {};
  for (const [k, v] of Object.entries({ escape, supports, registerProperty })) {
    Object.defineProperty(CSSns, k, { value: v, writable: true, enumerable: true, configurable: true });
  }
  Object.defineProperty(CSSns, Symbol.toStringTag, { value: 'CSS', configurable: true });
  defineGlobal('CSS', CSSns);

  // ---------------------------------------------------------------- iterables
  for (const name of ['CSSRuleList', 'StyleSheetList', 'MediaList', 'CSSStyleDeclaration']) {
    const cls = G[name];
    if (cls) define(cls.prototype, Symbol.iterator, Array.prototype.values);
  }

  // ---------------------------------------------------------------- getComputedStyle
  define(G, 'getComputedStyle', function getComputedStyle(elt, pseudoElt) {
    if (arguments.length === 0) throw new TypeError("Failed to execute 'getComputedStyle' on 'Window': 1 argument required, but only 0 present.");
    return P.computed(elt, pseudoElt);
  });
  Object.defineProperty(G, 'getComputedStyle', { enumerable: true });

  // ---------------------------------------------------------------- MediaQueryList
  const mqlToken = Symbol('mql');
  const mqlState = new WeakMap();
  // Every list, in creation order, for "evaluate media queries and report
  // changes"; one with change listeners stays alive through them.
  const mqlRefs = [];
  const mql = (that, what) => {
    const st = mqlState.get(that);
    if (!st) throw new TypeError('Illegal invocation');
    return st;
  };
  const listenerArg = (method, args) => {
    if (args.length < 1) throw new TypeError(`Failed to execute '${method}' on 'MediaQueryList': 1 argument required, but only 0 present.`);
    const fn = args[0];
    if (fn === null || fn === undefined) return null;
    if (typeof fn !== 'function' && typeof fn !== 'object') throw new TypeError(`Failed to execute '${method}' on 'MediaQueryList': The callback provided as parameter 1 is not an object.`);
    return fn;
  };
  class MediaQueryList extends EventTarget {
    constructor(token, query) {
      if (token !== mqlToken) throw new TypeError('Illegal constructor');
      super();
      const st = { query: String(query), matches: false };
      mqlState.set(this, st);
      st.matches = P.mediaMatches(st.query);
      P.mediaList(this);
      mqlRefs.push(new WeakRef(this));
    }
    get media() { return P.mediaText(mql(this).query); }
    get matches() { return P.mediaMatches(mql(this).query); }
    addListener(callback) {
      mql(this);
      const fn = listenerArg('addListener', arguments);
      if (fn !== null) this.addEventListener('change', fn);
    }
    removeListener(callback) {
      mql(this);
      const fn = listenerArg('removeListener', arguments);
      if (fn !== null) this.removeEventListener('change', fn);
    }
  }
  // mqlEvaluate is HTML's "evaluate media queries and report changes" (the
  // viewport changed): every list whose result changed fires change, in
  // creation order, once all have been evaluated.
  N.mqlEvaluate = () => {
    const changed = [];
    for (let i = 0; i < mqlRefs.length; i++) {
      const m = mqlRefs[i].deref();
      if (!m) { mqlRefs.splice(i--, 1); continue; }
      const st = mqlState.get(m);
      const now = P.mediaMatches(st.query);
      if (now !== st.matches) {
        st.matches = now;
        changed.push([m, now, P.mediaText(st.query)]);
      }
    }
    for (const [m, matches, media] of changed) {
      const ev = new MediaQueryListEvent('change', { matches, media });
      if (typeof N.dispatchTrusted === 'function') N.dispatchTrusted(m, ev);
      else m.dispatchEvent(ev);
    }
  };
  if (N.defineEventHandler) N.defineEventHandler(MediaQueryList.prototype, 'change');
  tag(MediaQueryList, 'MediaQueryList');
  defineGlobal('MediaQueryList', MediaQueryList);
  class MediaQueryListEvent extends Event {
    #matches; #media;
    constructor(type, init) {
      if (arguments.length === 0) throw new TypeError("Failed to construct 'MediaQueryListEvent': 1 argument required, but only 0 present.");
      super(type, init);
      this.#matches = !!(init && init.matches);
      this.#media = init && init.media !== undefined ? String(init.media) : '';
    }
    get matches() { return this.#matches; }
    get media() { return this.#media; }
  }
  tag(MediaQueryListEvent, 'MediaQueryListEvent');
  defineGlobal('MediaQueryListEvent', MediaQueryListEvent);
  define(G, 'matchMedia', function matchMedia(query) {
    if (typeof N.windowThis === 'function' && !N.windowThis(this)) throw new TypeError('Illegal invocation');
    if (arguments.length === 0) throw new TypeError("Failed to execute 'matchMedia' on 'Window': 1 argument required, but only 0 present.");
    return new MediaQueryList(mqlToken, String(query));
  });
  Object.defineProperty(G, 'matchMedia', { enumerable: true });

  // ---------------------------------------------------------------- FontFace / FontFaceSet
  const faceToken = Symbol('face');
  // A face's descriptors are attributes of FontFace.prototype, kept in
  // faceDescriptors (width is stretch's newer name).
  const FACE_DEFAULTS = { ascentOverride: 'normal', descentOverride: 'normal', display: 'auto', featureSettings: 'normal',
    lineGapOverride: 'normal', sizeAdjust: '100%', stretch: 'normal', style: 'normal', unicodeRange: 'U+0-10FFFF',
    variant: 'normal', variationSettings: 'normal', weight: 'normal' };
  const faceDescriptors = new WeakMap();
  // A font's first bytes: TrueType, OpenType, a collection, WOFF, WOFF2.
  const FONT_SIGNATURES = ['\0\x01\0\0', 'OTTO', 'true', 'typ1', 'ttcf', 'wOFF', 'wOF2'];
  const isFontData = (src) => {
    const b = src instanceof ArrayBuffer ? new Uint8Array(src, 0, Math.min(4, src.byteLength))
      : ArrayBuffer.isView(src) ? new Uint8Array(src.buffer, src.byteOffset, Math.min(4, src.byteLength)) : null;
    return !!b && b.length === 4 && FONT_SIGNATURES.includes(String.fromCharCode(b[0], b[1], b[2], b[3]));
  };
  // A face's font, for fonts.go: a handle of the parsed font (null until
  // loaded) and the src list of a url() face.
  const faceFonts = new WeakMap();
  const hasFontNatives = typeof N.fontParse === 'function';
  let settleFace; // a FontFace's #settle, for the loads fonts.go starts
  class FontFace {
    #family; #state;
    // A buffer is parsed at once; a url() source loads on load(), or when
    // text in a document the face was added to needs it. The stand-ins of
    // FontFaceSet.load are made loaded (arguments[3]).
    constructor(family, source, descriptors) {
      if (arguments.length < 2) throw new TypeError("Failed to construct 'FontFace': 2 arguments required, but only " + arguments.length + ' present.');
      this.#family = String(family);
      const d = Object.assign({}, FACE_DEFAULTS);
      if (descriptors !== undefined && descriptors !== null) {
        for (const k of Object.keys(FACE_DEFAULTS)) { const v = descriptors[k]; if (v !== undefined) d[k] = String(v); }
      }
      faceDescriptors.set(this, d);
      let resolve, reject;
      const loaded = new Promise((res, rej) => { resolve = res; reject = rej; });
      this.#state = { status: 'unloaded', loaded, resolve, reject };
      const font = { handle: null, src: typeof source === 'string' ? source : null };
      faceFonts.set(this, font);
      if (arguments[3] === faceToken) {
        this.#state.status = 'loaded';
        resolve(this);
      } else if (typeof source !== 'string') {
        const bytes = source instanceof ArrayBuffer ? source : ArrayBuffer.isView(source) ? new Uint8Array(source.buffer, source.byteOffset, source.byteLength).slice().buffer : null;
        font.handle = hasFontNatives && bytes ? N.fontParse(bytes) : null;
        if (hasFontNatives ? font.handle : isFontData(source)) {
          this.#state.status = 'loaded';
          resolve(this);
        } else {
          this.#state.status = 'error';
          loaded.catch(() => {});
          reject(new DOMException('Invalid font data in ArrayBuffer.', 'SyntaxError'));
        }
      }
    }
    get family() { return this.#family; }
    set family(v) { this.#family = String(v); faceChanged(this); }
    get status() { return this.#state.status; }
    get loaded() { return this.#state.loaded; }
    load() {
      const st = this.#state;
      if (st.status !== 'unloaded') return st.loaded;
      st.status = 'loading';
      const font = faceFonts.get(this);
      if (!hasFontNatives || font.src === null) {
        Promise.resolve().then(() => { st.status = 'loaded'; st.resolve(this); });
        return st.loaded;
      }
      N.fontFetch(font.src, (h) => this.#settle(h));
      return st.loaded;
    }
    // #settle completes a load: h is the font's handle, null when it failed.
    #settle(h) {
      const st = this.#state;
      if (st.status === 'loaded' || st.status === 'error') return;
      if (h) {
        faceFonts.get(this).handle = h;
        st.status = 'loaded';
        faceChanged(this);
        st.resolve(this);
      } else {
        st.status = 'error';
        st.loaded.catch(() => {});
        st.reject(new DOMException('A network error occurred.', 'NetworkError'));
      }
    }
    static { settleFace = (face, h) => face.#settle(h); }
  }
  for (const [name, key] of [...Object.keys(FACE_DEFAULTS).map((k) => [k, k]), ['width', 'stretch']]) {
    const desc = (o) => { const d = faceDescriptors.get(o); if (!d) throw new TypeError('Illegal invocation'); return d; };
    Object.defineProperty(FontFace.prototype, name, Object.assign(Object.getOwnPropertyDescriptor({
      get [name]() { return desc(this)[key]; },
      set [name](v) { desc(this)[key] = String(v); faceChanged(this); },
    }, name), { enumerable: true }));
  }
  tag(FontFace, 'FontFace');
  defineGlobal('FontFace', FontFace);

  const generic = new Set(['serif', 'sans-serif', 'monospace', 'cursive', 'fantasy', 'system-ui', 'math', 'emoji',
    'fangsong', 'ui-serif', 'ui-sans-serif', 'ui-monospace', 'ui-rounded', 'inherit', 'initial', 'unset', 'default']);
  // Families of a CSS font shorthand value.
  const fontFamilies = (font) => {
    const s = String(font);
    const m = /(?:^|\s)(?:[+-]?(?:\d+\.?\d*|\.\d+)(?:px|pt|pc|em|rem|ex|ch|%|vw|vh|cm|mm|in|q)|xx-small|x-small|small|medium|large|x-large|xx-large|xxx-large|larger|smaller)(?:\s*\/\s*\S+)?\s+(.+)$/i.exec(s);
    if (!m) throw new DOMException("Failed to execute 'load' on 'FontFaceSet': Could not resolve '" + s + "' as a font.", 'SyntaxError');
    return m[1].split(',').map((f) => f.trim().replace(/^(['"])(.*)\1$/, '$2').trim()).filter((f) => f !== '');
  };
  // The faces added to a document's FontFaceSet are its fonts (fonts.go)
  // with those of its @font-face rules; faceChanged tells it of a change.
  const faceSets = new WeakMap(); // face → the document FontFaceSets it is in
  const registerFace = (face) => {
    const font = faceFonts.get(face), d = faceDescriptors.get(face);
    if (!hasFontNatives || !font || !d) return;
    N.fontAdd(face, face.family, d.weight, d.style, d.unicodeRange === FACE_DEFAULTS.unicodeRange ? '' : d.unicodeRange,
      font.handle, font.src === null ? '' : font.src, (h) => settleFace(face, h));
  };
  const faceChanged = (face) => { const sets = faceSets.get(face); if (sets && sets.size) registerFace(face); };
  class FontFaceSet extends EventTarget {
    #faces = new Set(); #standIns = new Map(); #ready; #readyPending = false;
    constructor(token) {
      if (token !== faceToken) throw new TypeError('Illegal constructor');
      super();
      this.#ready = Promise.resolve(this);
    }
    get size() { return this.#faces.size; }
    get status() { return hasFontNatives && N.fontsLoading() ? 'loading' : 'loaded'; }
    // ready settles once no font is loading.
    // ready settles once no font is loading: the layout is brought up to
    // date first and the fonts its text needs start loading.
    get ready() {
      if (hasFontNatives && N.fontsLayout) N.fontsLayout();
      if (hasFontNatives && N.fontsLoading() && !this.#readyPending) {
        this.#readyPending = true;
        this.#ready = new Promise((resolve) => N.fontsIdle(() => { this.#readyPending = false; resolve(this); }));
      }
      return this.#ready;
    }
    add(face) {
      // A FontFace of another realm (a frame's) counts too
      const foreign = face !== null && typeof face === 'object' && !(face instanceof FontFace) &&
        typeof face.constructor === 'function' && face.constructor.name === 'FontFace' &&
        typeof face.family === 'string' && typeof face.load === 'function';
      if (!(face instanceof FontFace) && !foreign) {
        throw new TypeError("Failed to execute 'add' on 'FontFaceSet': parameter 1 is not of type 'FontFace'.");
      }
      this.#faces.add(face);
      if (!foreign) {
        let sets = faceSets.get(face);
        if (!sets) faceSets.set(face, (sets = new Set()));
        sets.add(this);
        registerFace(face);
      }
      return this;
    }
    delete(face) {
      const had = this.#faces.delete(face);
      const sets = faceSets.get(face);
      if (had && sets && sets.delete(this) && !sets.size && hasFontNatives) N.fontRemove(face);
      return had;
    }
    has(face) { return this.#faces.has(face); }
    clear() { for (const f of [...this.#faces]) this.delete(f); }
    check(font, text = ' ') {
      fontFamilies(font);
      return !hasFontNatives || N.fontsCheck(String(font), String(text)) !== false;
    }
    // load waits for the faces text in font uses to load.
    load(font, text = ' ') {
      let fams;
      try { fams = fontFamilies(font); } catch (e) { return Promise.reject(e); }
      const out = [];
      const seen = new Set();
      for (const fam of fams) {
        const key = fam.toLowerCase();
        if (generic.has(key) || seen.has(key)) continue;
        seen.add(key);
        const own = [...this.#faces].filter((f) => f.family.toLowerCase() === key);
        if (own.length) { out.push(...own); continue; }
        let s = this.#standIns.get(key);
        if (!s) { s = new FontFace(fam, 'local(' + fam + ')', undefined, faceToken); this.#standIns.set(key, s); }
        out.push(s);
      }
      if (!hasFontNatives) return Promise.resolve(out);
      return new Promise((resolve, reject) => {
        const ok = N.fontsLoad(String(font), String(text), () => resolve(out));
        if (!ok) reject(new DOMException("Failed to execute 'load' on 'FontFaceSet': Could not resolve '" + String(font) + "' as a font.", 'SyntaxError'));
      });
    }
    forEach(cb, thisArg) { for (const f of [...this.#faces]) cb.call(thisArg, f, f, this); }
    entries() { return [...this.#faces].map((f) => [f, f])[Symbol.iterator](); }
    keys() { return this.#faces.values(); }
    values() { return this.#faces.values(); }
    [Symbol.iterator]() { return this.#faces.values(); }
  }
  if (N.defineEventHandler) for (const e of ['loading', 'loadingdone', 'loadingerror']) N.defineEventHandler(FontFaceSet.prototype, e);
  tag(FontFaceSet, 'FontFaceSet');
  defineGlobal('FontFaceSet', FontFaceSet);
  const fontSets = new WeakMap();
  if (G.Document) {
    Object.defineProperty(G.Document.prototype, 'fonts', {
      get() {
        let s = fontSets.get(this);
        if (!s) { s = new FontFaceSet(faceToken); fontSets.set(this, s); }
        return s;
      },
      configurable: true, enumerable: true,
    });
  }
})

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
  const faceKeys = Object.keys(FACE_DEFAULTS);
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
  // The faces of @font-face rules, which fonts.go loads.
  const ruleFaces = new WeakSet();
  let startFace, settleFace; // a FontFace's #start and #settle, for the loads fonts.go starts
  class FontFace {
    #family; #state;
    // A buffer is parsed at once; a url() source loads on load(), or when
    // text in a document the face was added to needs it. The face of an
    // @font-face rule is as far as fonts.go says (arguments[4]).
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
        ruleFaces.add(this);
        const status = arguments[4];
        if (status === 'loading') this.#state.status = status;
        else if (status !== 'unloaded') this.#settle(status === 'loaded');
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
      this.#start();
      if (ruleFaces.has(this)) { N.fontLoadFace(this); return st.loaded; }
      const font = faceFonts.get(this);
      if (!hasFontNatives || font.src === null) {
        Promise.resolve().then(() => this.#settle(true));
        return st.loaded;
      }
      N.fontFetch(font.src, (h) => this.#settle(h));
      return st.loaded;
    }
    #start() {
      if (this.#state.status !== 'unloaded') return;
      this.#state.status = 'loading';
      for (const s of setsOf(this)) trackFace(s, this);
    }
    // #settle completes a load: h is the font's handle, null when it failed.
    #settle(h) {
      const st = this.#state;
      if (st.status === 'loaded' || st.status === 'error') return;
      if (h) {
        if (h !== true) faceFonts.get(this).handle = h;
        st.status = 'loaded';
        faceChanged(this);
        st.resolve(this);
      } else {
        st.status = 'error';
        st.loaded.catch(() => {});
        st.reject(new DOMException('A network error occurred.', 'NetworkError'));
      }
      for (const s of setsOf(this)) trackFace(s, this, !!h);
    }
    static { startFace = (face) => face.#start(); settleFace = (face, h) => face.#settle(h); }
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

  // The faces added to a document's FontFaceSet are its fonts (fonts.go)
  // with those of its @font-face rules; faceChanged tells it of a change.
  const faceSets = new WeakMap(); // face → the document FontFaceSets it is in
  const registerFace = (face) => {
    const font = faceFonts.get(face), d = faceDescriptors.get(face);
    if (!hasFontNatives || !font || !d) return;
    N.fontAdd(face, face.family, d.weight, d.style, d.unicodeRange === FACE_DEFAULTS.unicodeRange ? '' : d.unicodeRange,
      font.handle, font.src === null ? '' : font.src, d.sizeAdjust, d.ascentOverride, d.descentOverride, d.lineGapOverride, d.display);
  };
  let trackFace; // a FontFaceSet's #track
  let ownFonts = null; // the document's FontFaceSet, which has its rules' faces
  const setsOf = (face) => (ruleFaces.has(face) ? (ownFonts ? [ownFonts] : []) : faceSets.get(face) || []);
  const noFont = (method, font) => new DOMException("Failed to execute '" + method + "' on 'FontFaceSet': Could not resolve '" + font + "' as a font.", 'SyntaxError');
  const faceChanged = (face) => { const sets = faceSets.get(face); if (sets && sets.size) registerFace(face); };
  class FontFaceSetLoadEvent extends Event {
    #faces;
    constructor(type, init) {
      if (arguments.length === 0) throw new TypeError("Failed to construct 'FontFaceSetLoadEvent': 1 argument required, but only 0 present.");
      super(type, init);
      this.#faces = init && init.fontfaces ? [...init.fontfaces] : [];
    }
    get fontfaces() { return Object.freeze([...this.#faces]); }
  }
  tag(FontFaceSetLoadEvent, 'FontFaceSetLoadEvent');
  defineGlobal('FontFaceSetLoadEvent', FontFaceSetLoadEvent);
  const faceIterators = new WeakMap();
  const FaceIteratorPrototype = Object.create(Object.getPrototypeOf(Object.getPrototypeOf([][Symbol.iterator]())));
  define(FaceIteratorPrototype, 'next', function next() {
    const st = faceIterators.get(this);
    if (!st) throw new TypeError('Illegal invocation');
    return st.i < st.list.length ? { value: st.list[st.i++], done: false } : { value: undefined, done: true };
  });
  Object.defineProperty(FaceIteratorPrototype, Symbol.toStringTag, { value: 'FontFaceSet Iterator', configurable: true });
  const faceIterator = (list) => { const it = Object.create(FaceIteratorPrototype); faceIterators.set(it, { list, i: 0 }); return it; };
  // The faces of the document's @font-face rules come first, then the
  // added ones.
  class FontFaceSet extends EventTarget {
    #faces = new Set();
    // the faces loading, and the ones that loaded or failed since the
    // loading event; #busy until the loadingdone event
    #loading = new Set(); #loaded = []; #failed = []; #busy = false;
    #ready; #resolveReady = null;
    constructor(token) {
      if (token !== faceToken) throw new TypeError('Illegal constructor');
      super();
      this.#ready = Promise.resolve(this);
    }
    #rules() { return this === ownFonts && hasFontNatives ? N.fontsCSS() : []; }
    #all() { return [...this.#rules(), ...this.#faces]; }
    get size() { return this.#rules().length + this.#faces.size; }
    get status() { return this.#busy ? 'loading' : 'loaded'; }
    // ready settles once no font is loading: the layout is brought up to
    // date first and the fonts its text needs start loading.
    get ready() {
      if (this === ownFonts && hasFontNatives) N.fontsLayout();
      if (this.#busy && !this.#resolveReady) this.#ready = new Promise((resolve) => { this.#resolveReady = resolve; });
      return this.#ready;
    }
    // #track follows a face's loading: it starts, or ends (ok says how).
    #track(face, ok) {
      if (ok === undefined) {
        this.#loading.add(face);
        if (this.#busy) return;
        this.#busy = true;
        this.#later(() => this.#fire('loading', []));
      } else if (this.#loading.delete(face)) {
        (ok ? this.#loaded : this.#failed).push(face);
        if (!this.#loading.size) this.#later(() => this.#finish());
      }
    }
    #later(fn) { if (hasFontNatives) N.fontsTask(fn); else Promise.resolve().then(fn); }
    #fire(type, fontfaces) {
      const e = new FontFaceSetLoadEvent(type, { fontfaces });
      if (N.dispatchTrusted) N.dispatchTrusted(this, e); else this.dispatchEvent(e);
    }
    #finish() {
      if (!this.#busy || this.#loading.size) return;
      // A loading set stays pending on the environment through document
      // load. Check layout again then, in case later markup uses more faces.
      if (this === ownFonts && hasFontNatives && N.fontsLayout(() => this.#later(() => this.#finish()))) return;
      if (this.#loading.size) return;
      const loaded = this.#loaded, failed = this.#failed, resolve = this.#resolveReady;
      this.#loaded = []; this.#failed = []; this.#busy = false; this.#resolveReady = null;
      this.#fire('loadingdone', loaded);
      if (failed.length) this.#fire('loadingerror', failed);
      if (resolve) resolve(this);
    }
    static { trackFace = (set, face, ok) => set.#track(face, ok); }
    add(face) {
      // A FontFace of another realm (a frame's) counts too
      const foreign = face !== null && typeof face === 'object' && !(face instanceof FontFace) &&
        typeof face.constructor === 'function' && face.constructor.name === 'FontFace' &&
        typeof face.family === 'string' && typeof face.load === 'function';
      if (!(face instanceof FontFace) && !foreign) {
        throw new TypeError("Failed to execute 'add' on 'FontFaceSet': parameter 1 is not of type 'FontFace'.");
      }
      if (ruleFaces.has(face)) return this;
      this.#faces.add(face);
      if (!foreign) {
        let sets = faceSets.get(face);
        if (!sets) faceSets.set(face, (sets = new Set()));
        if (face.status === 'loading' && !sets.has(this)) this.#track(face);
        sets.add(this);
        if (this === ownFonts) registerFace(face);
      }
      return this;
    }
    delete(face) {
      const had = this.#faces.delete(face);
      const sets = faceSets.get(face);
      if (had && sets) {
        sets.delete(this);
        if (this === ownFonts && hasFontNatives) N.fontRemove(face);
      }
      return had;
    }
    has(face) { return this.#faces.has(face) || this.#rules().includes(face); }
    clear() { for (const f of [...this.#faces]) this.delete(f); }
    check(font, text = ' ') {
      const ok = !hasFontNatives || N.fontsCheck(String(font), String(text));
      if (ok === null) throw noFont('check', font);
      return ok;
    }
    // load loads the faces text in font uses.
    load(font, text = ' ') {
      return new Promise((resolve, reject) => {
        if (!hasFontNatives) { resolve([]); return; }
        const ok = N.fontsLoad(String(font), String(text), (faces, all) => {
          if (all) resolve(faces); else reject(new DOMException('A network error occurred.', 'NetworkError'));
        });
        if (!ok) reject(new DOMException("Could not resolve '" + font + "' as a font.", 'SyntaxError'));
      });
    }
    forEach(cb, thisArg) { for (const f of this.#all()) cb.call(thisArg, f, f, this); }
    entries() { return faceIterator(this.#all().map((f) => [f, f])); }
    keys() { return faceIterator(this.#all()); }
    values() { return faceIterator(this.#all()); }
    [Symbol.iterator]() { return faceIterator(this.#all()); }
  }
  if (N.defineEventHandler) for (const e of ['loading', 'loadingdone', 'loadingerror']) N.defineEventHandler(FontFaceSet.prototype, e);
  tag(FontFaceSet, 'FontFaceSet');
  defineGlobal('FontFaceSet', FontFaceSet);
  const fontSets = new WeakMap();
  if (G.Document) {
    Object.defineProperty(G.Document.prototype, 'fonts', {
      get() {
        let s = fontSets.get(this);
        if (!s) {
          s = new FontFaceSet(faceToken);
          fontSets.set(this, s);
          if (this === G.document) {
            ownFonts = s;
            if (hasFontNatives) {
              N.fontsWatch((family, status, ...values) => {
                const d = {};
                faceKeys.forEach((k, i) => { if (values[i] !== '') d[k] = values[i]; });
                return new FontFace(family, '', d, faceToken, status);
              }, (face, status, h) => { if (status === 'loading') startFace(face); else settleFace(face, h); });
              for (const f of s) if (f.status === 'loading') trackFace(s, f);
            }
          }
        }
        return s;
      },
      configurable: true, enumerable: true,
    });
  }
})

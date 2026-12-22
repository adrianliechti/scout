(function (N) {
  'use strict';
  // SVG DOM: typed attribute reflection (SVGAnimated*), SVGLength/SVGAngle/
  // SVGNumber/SVGRect/SVGPreserveAspectRatio, the SVG list interfaces, and
  // geometry (getBBox, getCTM, path length) computed from attributes. The
  // element classes come from svg.go. Implemented from SVG 2 and Geometry
  // Interfaces Level 1.
  const G = globalThis;
  if (typeof SVGElement !== 'function' || typeof DOMMatrix !== 'function' || typeof DOMPoint !== 'function') return;
  const SVGNS = 'http://www.w3.org/2000/svg';
  const XLINK = 'http://www.w3.org/1999/xlink';
  const define = (obj, name, value) =>
    Object.defineProperty(obj, name, { value, writable: true, configurable: true, enumerable: false });
  const defineGlobal = (name, value) => define(G, name, value);
  const tag = (cls, name) =>
    Object.defineProperty(cls.prototype, Symbol.toStringTag, { value: name, configurable: true });
  const accessor = (proto, name, get, set) =>
    Object.defineProperty(proto, name, { get, set, enumerable: true, configurable: true });
  const method = (proto, name, fn) =>
    Object.defineProperty(proto, name, { value: fn, writable: true, enumerable: true, configurable: true });
  const constants = (cls, map) => {
    for (const k of Object.keys(map)) {
      Object.defineProperty(cls, k, { value: map[k], enumerable: true });
      Object.defineProperty(cls.prototype, k, { value: map[k], enumerable: true });
    }
  };
  const KEY = Symbol('svg');
  const guardNew = (k) => { if (k !== KEY) throw new TypeError('Illegal constructor'); };
  // pre is Chrome's "Failed to execute 'm' on 'I': " where it is known.
  const readOnlyError = (pre = '') => new DOMException(pre + 'This object is read-only.', 'NoModificationAllowedError');
  const indexError = (i, n, pre = '', what = 'index') =>
    new DOMException(`${pre}The ${what} provided (${i}) is greater than ${i === n ? 'or equal to ' : ''}the maximum bound (${n}).`, 'IndexSizeError');
  const finite = (v) => {
    const n = Number(v);
    if (!Number.isFinite(n)) throw new TypeError('The provided float value is non-finite.');
    return n;
  };
  const f32 = Math.fround;
  // fmt serializes a float as the shortest decimal that round-trips.
  const fmt = (v) => {
    const f = f32(v);
    if (Number.isInteger(f) || !Number.isFinite(f)) return String(f);
    for (let p = 1; p <= 9; p++) {
      const s = Number(f.toPrecision(p));
      if (f32(s) === f) return String(s);
    }
    return String(f);
  };

  const EP = Element.prototype;
  const getA = EP.getAttribute, setA = EP.setAttribute, hasA = EP.hasAttribute, remA = EP.removeAttribute;
  const getANS = EP.getAttributeNS, setANS = EP.setAttributeNS, hasANS = EP.hasAttributeNS;
  const attr = (el, name) => getA.call(el, name);
  const isSVG = (n) => n && n.nodeType === 1 && n.namespaceURI === SVGNS;
  const isSVGTag = (n, ...names) => isSVG(n) && names.includes(n.localName);

  // Per-element [SameObject] cache.
  const cache = new WeakMap();
  const cached = (el, key, make) => {
    let m = cache.get(el);
    if (!m) cache.set(el, (m = new Map()));
    let v = m.get(key);
    if (v === undefined) { v = make(); m.set(key, v); }
    return v;
  };

  // ---------------------------------------------------------------- parsing
  const NUM = /[+-]?(?:\d+(?:\.\d*)?|\.\d+)(?:[eE][+-]?\d+)?/y;
  const isWs = (c) => c === ' ' || c === '\t' || c === '\n' || c === '\r' || c === '\f';
  // parseNumbers parses a list of numbers separated by whitespace and/or a
  // comma. strict rejects a trailing comma. Returns null on a syntax error.
  const parseNumbers = (s, strict) => {
    s = String(s);
    const out = [];
    const n = s.length;
    let i = 0;
    while (i < n && isWs(s[i])) i++;
    while (i < n) {
      NUM.lastIndex = i;
      const m = NUM.exec(s);
      if (!m) return null;
      out.push(Number(m[0]));
      i = NUM.lastIndex;
      while (i < n && isWs(s[i])) i++;
      if (s[i] === ',') {
        i++;
        while (i < n && isWs(s[i])) i++;
        if (i >= n && strict) return null;
      }
    }
    return out;
  };
  const NUMBER_RE = /^\s*([+-]?(?:\d+(?:\.\d*)?|\.\d+)(?:[eE][+-]?\d+)?)\s*$/;
  const parseNumber = (s) => {
    if (s == null) return null;
    const m = NUMBER_RE.exec(s);
    return m ? Number(m[1]) : null;
  };

  // ---------------------------------------------------------------- lengths
  const UNITS = ['', '', '%', 'em', 'ex', 'px', 'cm', 'mm', 'in', 'pt', 'pc'];
  const ABS = [0, 1, 0, 0, 0, 1, 96 / 2.54, 96 / 25.4, 96, 4 / 3, 16];
  const LENGTH_RE = /^\s*([+-]?(?:\d+(?:\.\d*)?|\.\d+)(?:[eE][+-]?\d+)?)(px|em|ex|%|cm|mm|in|pt|pc)?\s*$/i;
  const parseLength = (s) => {
    if (s == null) return null;
    const m = LENGTH_RE.exec(String(s));
    if (!m) return null;
    const v = Number(m[1]);
    if (!Number.isFinite(v)) return null;
    return { unit: m[2] ? UNITS.indexOf(m[2].toLowerCase()) : 1, v: f32(v) };
  };
  const FONT_KEYWORDS = { 'xx-small': 9, 'x-small': 10, small: 13, medium: 16, large: 18, 'x-large': 24, 'xx-large': 32, 'xxx-large': 48 };
  const parseFontSize = (s, parent) => {
    if (s == null) return null;
    s = String(s).trim().toLowerCase();
    if (s === '') return null;
    if (s in FONT_KEYWORDS) return FONT_KEYWORDS[s];
    if (s === 'smaller') return parent / 1.2;
    if (s === 'larger') return parent * 1.2;
    const m = /^([+-]?(?:\d+(?:\.\d*)?|\.\d+)(?:e[+-]?\d+)?)(px|em|ex|%|cm|mm|in|pt|pc|rem)?$/.exec(s);
    if (!m) return null;
    const v = Number(m[1]);
    if (!(v >= 0)) return null;
    switch (m[2]) {
      case 'em': return v * parent;
      case 'ex': return (v * parent) / 2;
      case '%': return (v * parent) / 100;
      case 'rem': return v * 16;
      case undefined: return v;
      default: return v * ABS[UNITS.indexOf(m[2])];
    }
  };
  const styleValue = (el, prop) => {
    const st = el.style;
    if (!st || typeof st.getPropertyValue !== 'function') return '';
    return st.getPropertyValue(prop);
  };
  // fontSizeOf resolves font-size from inline styles and SVG presentation
  // attributes down the ancestor chain (no style sheets).
  const fontSizeOf = (el) => {
    const chain = [];
    for (let p = el; p && p.nodeType === 1; p = p.parentNode) chain.push(p);
    let size = 16;
    // the top of a shadow tree inherits from its host (the cascade knows)
    const host = chain.length ? chain[chain.length - 1].parentNode?.host : null;
    if (host && host.isConnected && typeof getComputedStyle === 'function') {
      const v = parseFloat(getComputedStyle(host).fontSize);
      if (v > 0) size = v;
    }
    for (let i = chain.length - 1; i >= 0; i--) {
      const e = chain[i];
      let v = parseFontSize(styleValue(e, 'font-size'), size);
      if (v == null && isSVG(e)) v = parseFontSize(attr(e, 'font-size'), size);
      if (v != null) size = v;
    }
    return size;
  };
  // inheritedProp reads an inheritable presentation property.
  const inheritedProp = (el, prop, def) => {
    for (let p = el; p && p.nodeType === 1; p = p.parentNode) {
      const s = styleValue(p, prop);
      if (s) return s.trim();
      if (isSVG(p)) {
        const a = attr(p, prop);
        if (a != null && a.trim() !== '' && a.trim() !== 'inherit') return a.trim();
      }
    }
    return def;
  };
  const isHidden = (el) => {
    for (let p = el; p && p.nodeType === 1; p = p.parentNode) {
      if (styleValue(p, 'display').trim() === 'none') return true;
      if (isSVG(p) && (attr(p, 'display') || '').trim() === 'none') return true;
    }
    return false;
  };
  const viewportOf = (el) => {
    for (let p = el.parentNode; p && p.nodeType === 1; p = p.parentNode) {
      if (!isSVG(p)) return null;
      if (p.localName === 'svg') return p;
    }
    return null;
  };
  // viewportDim resolves the width (dir 'x') or height of the viewport
  // that percentages on el refer to: the nearest <svg> ancestor's viewBox
  // or size, or the window for an outermost <svg>.
  const viewportDim = (el, dir) => {
    const vp = viewportOf(el);
    if (!vp) return (dir === 'x' ? G.innerWidth : G.innerHeight) || 0;
    const vb = parseViewBox(attr(vp, 'viewBox'));
    if (vb && vb[2] > 0 && vb[3] > 0) return dir === 'x' ? vb[2] : vb[3];
    return dir === 'x' ? lengthValue(vp, 'width', 'x', '100%') : lengthValue(vp, 'height', 'y', '100%');
  };
  const toUser = (unit, v, el, dir) => {
    switch (unit) {
      case 2: {
        if (!el) return 0;
        let base;
        if (dir === 'x' || dir === 'y') base = viewportDim(el, dir);
        else {
          const w = viewportDim(el, 'x'), h = viewportDim(el, 'y');
          base = Math.sqrt((w * w + h * h) / 2);
        }
        return (v * base) / 100;
      }
      case 3: return v * (el ? fontSizeOf(el) : 16);
      case 4: return (v * (el ? fontSizeOf(el) : 16)) / 2;
      default: return v * ABS[unit];
    }
  };
  const lengthValue = (el, name, dir, def) => {
    const l = parseLength(attr(el, name)) || parseLength(def);
    return toUser(l.unit, l.v, el, dir);
  };

  // SVGLength. State: { unit, v } for a detached or list-owned length, or
  // { el, attr, dir, def } for one reflecting an attribute.
  const LEN = new WeakMap();
  const lenState = (o) => LEN.get(o) || (() => { throw new TypeError('Illegal invocation'); })();
  const lenRead = (st) => {
    if (st.el) {
      const l = parseLength(attr(st.el, st.attr)) || parseLength(st.def);
      return { unit: l.unit, v: l.v };
    }
    return st;
  };
  const lenWrite = (o, unit, v) => {
    const st = lenState(o);
    if (st.readOnly) throw readOnlyError();
    v = f32(v);
    if (st.el) { setA.call(st.el, st.attr, fmt(v) + UNITS[unit]); return; }
    st.unit = unit; st.v = v;
    itemChanged(o);
  };
  const lenContext = (st) => st.el || st.ctx || null;
  const checkUnit = (t) => {
    t = Number(t);
    if (!(t >= 1 && t <= 10) || !Number.isInteger(t)) throw new DOMException('The unit type provided is invalid.', 'NotSupportedError');
    return t;
  };
  class SVGLength {
    constructor(k) { guardNew(k); }
    get unitType() { return lenRead(lenState(this)).unit; }
    get value() { const st = lenState(this); const l = lenRead(st); return f32(toUser(l.unit, l.v, lenContext(st), st.dir)); }
    set value(x) {
      const st = lenState(this);
      if (st.readOnly) throw readOnlyError();
      x = finite(x);
      const l = lenRead(st);
      const f = toUser(l.unit, 1, lenContext(st), st.dir);
      lenWrite(this, l.unit, f ? x / f : 0);
    }
    get valueInSpecifiedUnits() { return lenRead(lenState(this)).v; }
    set valueInSpecifiedUnits(x) {
      const st = lenState(this);
      if (st.readOnly) throw readOnlyError();
      lenWrite(this, lenRead(st).unit, finite(x));
    }
    get valueAsString() { const l = lenRead(lenState(this)); return fmt(l.v) + UNITS[l.unit]; }
    set valueAsString(s) {
      if (lenState(this).readOnly) throw readOnlyError();
      const l = parseLength(s);
      if (!l) throw new DOMException(`The value provided ('${s}') is invalid.`, 'SyntaxError');
      lenWrite(this, l.unit, l.v);
    }
    newValueSpecifiedUnits(type, v) {
      if (lenState(this).readOnly) throw readOnlyError();
      lenWrite(this, checkUnit(type), finite(v));
    }
    convertToSpecifiedUnits(type) {
      const st = lenState(this);
      if (st.readOnly) throw readOnlyError();
      type = checkUnit(type);
      const user = this.value;
      const f = toUser(type, 1, lenContext(st), st.dir);
      lenWrite(this, type, f ? user / f : 0);
    }
  }
  constants(SVGLength, {
    SVG_LENGTHTYPE_UNKNOWN: 0, SVG_LENGTHTYPE_NUMBER: 1, SVG_LENGTHTYPE_PERCENTAGE: 2, SVG_LENGTHTYPE_EMS: 3,
    SVG_LENGTHTYPE_EXS: 4, SVG_LENGTHTYPE_PX: 5, SVG_LENGTHTYPE_CM: 6, SVG_LENGTHTYPE_MM: 7, SVG_LENGTHTYPE_IN: 8,
    SVG_LENGTHTYPE_PT: 9, SVG_LENGTHTYPE_PC: 10,
  });
  tag(SVGLength, 'SVGLength');
  const newLength = (st) => { const o = new SVGLength(KEY); LEN.set(o, st); return o; };

  class SVGAnimatedLength {
    constructor(k) { guardNew(k); }
    get baseVal() { return ANIM.get(this).base; }
    get animVal() { return ANIM.get(this).anim; }
  }
  tag(SVGAnimatedLength, 'SVGAnimatedLength');
  const ANIM = new WeakMap();
  const animatedLength = (el, name, dir, def) => cached(el, 'len:' + name, () => {
    const o = new SVGAnimatedLength(KEY);
    ANIM.set(o, {
      base: newLength({ el, attr: name, dir, def }),
      anim: newLength({ el, attr: name, dir, def, readOnly: true }),
    });
    return o;
  });

  // ---------------------------------------------------------------- SVGAngle
  const ANGLE_UNITS = ['', '', 'deg', 'rad', 'grad'];
  const ANGLE_RE = /^\s*([+-]?(?:\d+(?:\.\d*)?|\.\d+)(?:[eE][+-]?\d+)?)(deg|rad|grad)?\s*$/;
  const toDeg = (unit, v) => (unit === 3 ? (v * 180) / Math.PI : unit === 4 ? v * 0.9 : v);
  const fromDeg = (unit, v) => (unit === 3 ? (v * Math.PI) / 180 : unit === 4 ? v / 0.9 : v);
  const ANG = new WeakMap();
  const angState = (o) => ANG.get(o) || (() => { throw new TypeError('Illegal invocation'); })();
  const checkAngleUnit = (t) => {
    t = Number(t);
    if (!(t >= 1 && t <= 4) || !Number.isInteger(t)) throw new DOMException('The unit type provided is invalid.', 'NotSupportedError');
    return t;
  };
  class SVGAngle {
    constructor(k) { guardNew(k); }
    get unitType() { return angState(this).unit; }
    get value() { const s = angState(this); return f32(toDeg(s.unit, s.v)); }
    set value(x) { const s = angState(this); x = finite(x); s.v = f32(fromDeg(s.unit, x)); }
    get valueInSpecifiedUnits() { return angState(this).v; }
    set valueInSpecifiedUnits(x) { angState(this).v = f32(finite(x)); }
    get valueAsString() { const s = angState(this); return fmt(s.v) + ANGLE_UNITS[s.unit]; }
    set valueAsString(str) {
      const m = ANGLE_RE.exec(String(str));
      if (!m) throw new DOMException(`The value provided ('${str}') is invalid.`, 'SyntaxError');
      const s = angState(this);
      s.unit = m[2] ? ANGLE_UNITS.indexOf(m[2]) : 1;
      s.v = f32(Number(m[1]));
    }
    newValueSpecifiedUnits(type, v) { const s = angState(this); s.unit = checkAngleUnit(type); s.v = f32(finite(v)); }
    convertToSpecifiedUnits(type) {
      const s = angState(this);
      type = checkAngleUnit(type);
      const deg = toDeg(s.unit, s.v);
      s.unit = type; s.v = f32(fromDeg(type, deg));
    }
  }
  constants(SVGAngle, { SVG_ANGLETYPE_UNKNOWN: 0, SVG_ANGLETYPE_UNSPECIFIED: 1, SVG_ANGLETYPE_DEG: 2, SVG_ANGLETYPE_RAD: 3, SVG_ANGLETYPE_GRAD: 4 });
  tag(SVGAngle, 'SVGAngle');

  // ---------------------------------------------------------------- SVGNumber
  const NUMS = new WeakMap();
  class SVGNumber {
    constructor(k) { guardNew(k); }
    get value() { return NUMS.get(this).v; }
    set value(x) {
      const st = NUMS.get(this);
      if (st.readOnly) throw readOnlyError();
      st.v = f32(finite(x));
      itemChanged(this);
    }
  }
  tag(SVGNumber, 'SVGNumber');
  const newNumber = (v) => { const o = new SVGNumber(KEY); NUMS.set(o, { v: f32(v) }); return o; };

  // ---------------------------------------------------------------- animated scalars
  const SCAL = new WeakMap();
  class SVGAnimatedNumber {
    constructor(k) { guardNew(k); }
    get baseVal() { return SCAL.get(this).get(); }
    set baseVal(v) { SCAL.get(this).set(v); }
    get animVal() { return SCAL.get(this).get(); }
  }
  tag(SVGAnimatedNumber, 'SVGAnimatedNumber');
  const animatedNumber = (el, name, def, percent) => cached(el, 'num:' + name, () => {
    const o = new SVGAnimatedNumber(KEY);
    SCAL.set(o, {
      get() {
        const s = attr(el, name);
        if (s == null) return def;
        if (percent) {
          const m = /^\s*([+-]?(?:\d+(?:\.\d*)?|\.\d+)(?:[eE][+-]?\d+)?)%\s*$/.exec(s);
          if (m) return f32(Number(m[1]) / 100);
        }
        const v = parseNumber(s);
        return v == null ? def : f32(v);
      },
      set(v) { setA.call(el, name, fmt(finite(v))); },
    });
    return o;
  });
  class SVGAnimatedEnumeration {
    constructor(k) { guardNew(k); }
    get baseVal() { return SCAL.get(this).get(); }
    set baseVal(v) { SCAL.get(this).set(v); }
    get animVal() { return SCAL.get(this).get(); }
  }
  tag(SVGAnimatedEnumeration, 'SVGAnimatedEnumeration');
  const animatedEnum = (el, name, keywords, def) => cached(el, 'enum:' + name, () => {
    const o = new SVGAnimatedEnumeration(KEY);
    SCAL.set(o, {
      get() { const v = keywords[attr(el, name)]; return v === undefined ? def : v; },
      set(v) {
        const n = Number(v);
        const kw = Object.keys(keywords).find((k) => keywords[k] === n);
        if (kw === undefined) throw new TypeError(`The enumeration value provided (${v}) is not valid.`);
        setA.call(el, name, kw);
      },
    });
    return o;
  });
  class SVGAnimatedString {
    constructor(k) { guardNew(k); }
    get baseVal() { return SCAL.get(this).get(); }
    set baseVal(v) { SCAL.get(this).set(String(v)); }
    get animVal() { return SCAL.get(this).get(); }
  }
  tag(SVGAnimatedString, 'SVGAnimatedString');
  const animatedString = (el, name) => cached(el, 'str:' + name, () => {
    const o = new SVGAnimatedString(KEY);
    SCAL.set(o, {
      get() { return attr(el, name) ?? ''; },
      set(v) { setA.call(el, name, v); },
    });
    return o;
  });
  // href reflects href, else the SVG 1.1 xlink:href.
  const animatedHref = (el) => cached(el, 'href', () => {
    const o = new SVGAnimatedString(KEY);
    SCAL.set(o, {
      get() {
        if (hasA.call(el, 'href')) return attr(el, 'href');
        if (hasANS.call(el, XLINK, 'href')) return getANS.call(el, XLINK, 'href');
        return '';
      },
      set(v) {
        if (!hasA.call(el, 'href') && hasANS.call(el, XLINK, 'href')) setANS.call(el, XLINK, 'xlink:href', v);
        else setA.call(el, 'href', v);
      },
    });
    return o;
  });

  // ---------------------------------------------------------------- SVGRect
  const RECT = new WeakMap();
  const parseViewBox = (s) => {
    if (s == null) return null;
    const v = parseNumbers(s, true);
    return v && v.length === 4 ? v.map(f32) : null;
  };
  const rectRead = (st) => (st.el ? parseViewBox(attr(st.el, st.attr)) || [0, 0, 0, 0] : st.r);
  const rectWrite = (o, i, v) => {
    const st = RECT.get(o);
    if (st.readOnly) throw readOnlyError();
    v = f32(Number(v));
    if (st.el) {
      const r = rectRead(st).slice();
      r[i] = v;
      setA.call(st.el, st.attr, r.map(fmt).join(' '));
    } else st.r[i] = v;
  };
  class SVGRect {
    constructor(k) { guardNew(k); }
    get x() { return rectRead(RECT.get(this))[0]; }
    set x(v) { rectWrite(this, 0, v); }
    get y() { return rectRead(RECT.get(this))[1]; }
    set y(v) { rectWrite(this, 1, v); }
    get width() { return rectRead(RECT.get(this))[2]; }
    set width(v) { rectWrite(this, 2, v); }
    get height() { return rectRead(RECT.get(this))[3]; }
    set height(v) { rectWrite(this, 3, v); }
  }
  tag(SVGRect, 'SVGRect');
  const newRect = (x, y, w, h) => { const o = new SVGRect(KEY); RECT.set(o, { r: [f32(x), f32(y), f32(w), f32(h)] }); return o; };
  class SVGAnimatedRect {
    constructor(k) { guardNew(k); }
    get baseVal() { return ANIM.get(this).base; }
    get animVal() { return ANIM.get(this).anim; }
  }
  tag(SVGAnimatedRect, 'SVGAnimatedRect');
  const animatedViewBox = (el) => cached(el, 'viewBox', () => {
    const o = new SVGAnimatedRect(KEY);
    const base = new SVGRect(KEY), anim = new SVGRect(KEY);
    RECT.set(base, { el, attr: 'viewBox' });
    RECT.set(anim, { el, attr: 'viewBox', readOnly: true });
    ANIM.set(o, { base, anim });
    return o;
  });

  // ---------------------------------------------------------------- SVGPreserveAspectRatio
  const ALIGNS = ['', 'none', 'xMinYMin', 'xMidYMin', 'xMaxYMin', 'xMinYMid', 'xMidYMid', 'xMaxYMid', 'xMinYMax', 'xMidYMax', 'xMaxYMax'];
  const parsePAR = (s) => {
    const m = /^\s*(none|x(?:Min|Mid|Max)Y(?:Min|Mid|Max))(?:\s+(meet|slice))?\s*$/.exec(s == null ? '' : s);
    if (!m) return { align: 6, meetOrSlice: 1 };
    return { align: ALIGNS.indexOf(m[1]), meetOrSlice: m[2] === 'slice' ? 2 : 1 };
  };
  const PAR = new WeakMap();
  const parWrite = (o, key, v, max) => {
    const st = PAR.get(o);
    if (st.readOnly) throw readOnlyError();
    const n = Number(v);
    if (!(n >= 1 && n <= max) || !Number.isInteger(n)) throw new TypeError(`The value provided (${v}) is not a valid value.`);
    if (!st.el) { st[key] = n; return; }
    const cur = parsePAR(attr(st.el, 'preserveAspectRatio'));
    cur[key] = n;
    setA.call(st.el, 'preserveAspectRatio', ALIGNS[cur.align] + (cur.meetOrSlice === 2 ? ' slice' : ''));
  };
  const parRead = (st) => (st.el ? parsePAR(attr(st.el, 'preserveAspectRatio')) : st);
  class SVGPreserveAspectRatio {
    constructor(k) { guardNew(k); }
    get align() { return parRead(PAR.get(this)).align; }
    set align(v) { parWrite(this, 'align', v, 10); }
    get meetOrSlice() { return parRead(PAR.get(this)).meetOrSlice; }
    set meetOrSlice(v) { parWrite(this, 'meetOrSlice', v, 2); }
  }
  constants(SVGPreserveAspectRatio, {
    SVG_PRESERVEASPECTRATIO_UNKNOWN: 0, SVG_PRESERVEASPECTRATIO_NONE: 1, SVG_PRESERVEASPECTRATIO_XMINYMIN: 2,
    SVG_PRESERVEASPECTRATIO_XMIDYMIN: 3, SVG_PRESERVEASPECTRATIO_XMAXYMIN: 4, SVG_PRESERVEASPECTRATIO_XMINYMID: 5,
    SVG_PRESERVEASPECTRATIO_XMIDYMID: 6, SVG_PRESERVEASPECTRATIO_XMAXYMID: 7, SVG_PRESERVEASPECTRATIO_XMINYMAX: 8,
    SVG_PRESERVEASPECTRATIO_XMIDYMAX: 9, SVG_PRESERVEASPECTRATIO_XMAXYMAX: 10,
    SVG_MEETORSLICE_UNKNOWN: 0, SVG_MEETORSLICE_MEET: 1, SVG_MEETORSLICE_SLICE: 2,
  });
  tag(SVGPreserveAspectRatio, 'SVGPreserveAspectRatio');
  class SVGAnimatedPreserveAspectRatio {
    constructor(k) { guardNew(k); }
    get baseVal() { return ANIM.get(this).base; }
    get animVal() { return ANIM.get(this).anim; }
  }
  tag(SVGAnimatedPreserveAspectRatio, 'SVGAnimatedPreserveAspectRatio');
  const animatedPAR = (el) => cached(el, 'par', () => {
    const o = new SVGAnimatedPreserveAspectRatio(KEY);
    const base = new SVGPreserveAspectRatio(KEY), anim = new SVGPreserveAspectRatio(KEY);
    PAR.set(base, { el });
    PAR.set(anim, { el, readOnly: true });
    ANIM.set(o, { base, anim });
    return o;
  });

  // ---------------------------------------------------------------- list items
  // ITEM: list item -> { list, readOnly }. A mutation of an item still in a
  // list re-serializes the list into its attribute.
  const ITEM = new WeakMap();
  const itemChanged = (o) => {
    const it = ITEM.get(o);
    if (it && it.list) commitList(it.list);
  };
  const itemWritable = (o) => {
    const it = ITEM.get(o);
    if (it && it.readOnly) throw readOnlyError();
  };

  // needArgs throws Chrome's error for a method called with too few
  // arguments; pre is "Failed to execute 'm' on 'I': ".
  const needArgs = (n, have, pre) => {
    if (have < n) throw new TypeError(`${pre}${n} argument${n > 1 ? 's' : ''} required, but only ${have} present.`);
  };
  // restricted converts a float (or double) argument or attribute value.
  const restricted = (v, pre, type = 'float') => {
    const n = Number(v);
    if (!Number.isFinite(n)) throw new TypeError(`${pre}The provided ${type} value is non-finite.`);
    return type === 'float' ? f32(n) : n;
  };
  const setterPre = (iface, prop) => `Failed to set the '${prop}' property on '${iface}': `;

  // SVGPoint: x and y are floats. PT: point -> { x, y, bound } (bound: the
  // element's currentTranslate, which a list copies).
  const PT = new WeakMap();
  const ptState = (o) => PT.get(o) || (() => { throw new TypeError('Illegal invocation'); })();
  const ptSet = (o, k, v) => {
    const st = ptState(o);
    const pre = setterPre('SVGPoint', k);
    v = restricted(v, pre);
    const it = ITEM.get(o);
    if (it && it.readOnly) throw readOnlyError(pre);
    st[k] = v;
    itemChanged(o);
  };
  class SVGPoint {
    constructor(k) { guardNew(k); }
    get x() { return ptState(this).x; }
    set x(v) { ptSet(this, 'x', v); }
    get y() { return ptState(this).y; }
    set y(v) { ptSet(this, 'y', v); }
    matrixTransform(matrix) {
      const p = ptState(this);
      const pre = "Failed to execute 'matrixTransform' on 'SVGPoint': ";
      needArgs(1, arguments.length, pre);
      const [a, b, c, d, e, f] = mxValues(matrix, pre);
      return newPoint(a * p.x + c * p.y + e, b * p.x + d * p.y + f);
    }
  }
  tag(SVGPoint, 'SVGPoint');
  const newPoint = (x, y, bound = false) => {
    const p = new SVGPoint(KEY);
    PT.set(p, { x: f32(x), y: f32(y), bound });
    return p;
  };

  // SVGMatrix: a 2D matrix [a b c d e f] of doubles whose methods return new
  // matrices. MX: matrix -> { v, t }; that of an SVGTransform (t) is live.
  const M2D = ['a', 'b', 'c', 'd', 'e', 'f'];
  const MX = new WeakMap();
  const mxState = (o) => MX.get(o) || (() => { throw new TypeError('Illegal invocation'); })();
  const mxValues = (m, pre) => {
    const st = MX.get(m);
    if (!st) throw new TypeError(`${pre}parameter 1 is not of type 'SVGMatrix'.`);
    return st.v;
  };
  const newMatrix = (v) => {
    const m = new SVGMatrix(KEY);
    MX.set(m, { v: v.slice(), t: null });
    return m;
  };
  const rad = (d) => (d * Math.PI) / 180;
  // mxOp is a method returning this matrix times the matrix make(args)
  // makes from its float arguments.
  const mxOp = (name, n, make) => function (...args) {
    const st = mxState(this);
    const pre = `Failed to execute '${name}' on 'SVGMatrix': `;
    needArgs(n, args.length, pre);
    const v = [];
    for (let i = 0; i < n; i++) v.push(restricted(args[i], pre));
    return newMatrix(mul(st.v, make(pre, ...v)));
  };
  class SVGMatrix {
    constructor(k) { guardNew(k); }
    flipX() { return newMatrix(mul(mxState(this).v, [-1, 0, 0, 1, 0, 0])); }
    flipY() { return newMatrix(mul(mxState(this).v, [1, 0, 0, -1, 0, 0])); }
    inverse() {
      const [a, b, c, d, e, f] = mxState(this).v;
      const det = a * d - b * c;
      if (!det || !Number.isFinite(det)) throw new DOMException("Failed to execute 'inverse' on 'SVGMatrix': The matrix is not invertible.", 'InvalidStateError');
      return newMatrix([d / det, -b / det, -c / det, a / det, (c * f - d * e) / det, (b * e - a * f) / det]);
    }
    multiply(secondMatrix) {
      const st = mxState(this);
      const pre = "Failed to execute 'multiply' on 'SVGMatrix': ";
      needArgs(1, arguments.length, pre);
      return newMatrix(mul(st.v, mxValues(secondMatrix, pre)));
    }
  }
  for (const [name, n, make] of [
    ['rotate', 1, (pre, a) => rotateMatrix(a, 0, 0)],
    ['rotateFromVector', 2, (pre, x, y) => {
      if (!x || !y) throw new DOMException(`${pre}Arguments cannot be zero.`, 'InvalidAccessError');
      const t = Math.atan2(y, x);
      return [Math.cos(t), Math.sin(t), -Math.sin(t), Math.cos(t), 0, 0];
    }],
    ['scale', 1, (pre, k) => [k, 0, 0, k, 0, 0]],
    ['scaleNonUniform', 2, (pre, x, y) => [x, 0, 0, y, 0, 0]],
    ['skewX', 1, (pre, a) => [1, 0, Math.tan(rad(a)), 1, 0, 0]],
    ['skewY', 1, (pre, a) => [1, Math.tan(rad(a)), 0, 1, 0, 0]],
    ['translate', 2, (pre, x, y) => [1, 0, 0, 1, x, y]],
  ]) {
    const f = mxOp(name, n, make);
    Object.defineProperty(f, 'name', { value: name });
    Object.defineProperty(f, 'length', { value: n });
    method(SVGMatrix.prototype, name, f);
  }
  M2D.forEach((k, i) => {
    accessor(SVGMatrix.prototype, k, function () { return mxState(this).v[i]; }, function (v) {
      const st = mxState(this);
      const pre = setterPre('SVGMatrix', k);
      v = restricted(v, pre, 'double');
      if (st.t) {
        // a transform's matrix: setting it makes the transform a matrix()
        const ts = TR.get(st.t);
        if (ts.readOnly) throw readOnlyError(pre);
        st.v[i] = v;
        ts.type = 1; ts.angle = 0;
        itemChanged(st.t);
        return;
      }
      st.v[i] = v;
    });
  });
  tag(SVGMatrix, 'SVGMatrix');

  const TR = new WeakMap();
  const trState = (o) => TR.get(o) || (() => { throw new TypeError('Illegal invocation'); })();
  const trValues = (o) => MX.get(TR.get(o).matrix).v;
  const trSet = (o, m, type, vals, angle, extra) => {
    const st = TR.get(o);
    if (st.readOnly) throw readOnlyError(`Failed to execute '${m}' on 'SVGTransform': `);
    st.type = type; st.angle = angle; st.args = extra;
    const v = trValues(o);
    for (let i = 0; i < 6; i++) v[i] = vals[i];
    itemChanged(o);
  };
  const trArgs = (o, m, n, args) => {
    trState(o);
    const pre = `Failed to execute '${m}' on 'SVGTransform': `;
    needArgs(n, args.length, pre);
    return Array.from(args).slice(0, n).map((v) => restricted(v, pre));
  };
  const rotateMatrix = (a, cx, cy) => {
    const c = Math.cos(rad(a)), s = Math.sin(rad(a));
    return [c, s, -s, c, cx - c * cx + s * cy, cy - s * cx - c * cy];
  };
  class SVGTransform {
    constructor(k) { guardNew(k); }
    get type() { return trState(this).type; }
    get matrix() { return trState(this).matrix; }
    get angle() { return trState(this).angle; }
    setMatrix(matrix) {
      trState(this);
      const pre = "Failed to execute 'setMatrix' on 'SVGTransform': ";
      needArgs(1, arguments.length, pre);
      const v = mxValues(matrix, pre).slice();
      trSet(this, 'setMatrix', 1, v, 0, v);
    }
    setTranslate(tx, ty) { [tx, ty] = trArgs(this, 'setTranslate', 2, arguments); trSet(this, 'setTranslate', 2, [1, 0, 0, 1, tx, ty], 0, [tx, ty]); }
    setScale(sx, sy) { [sx, sy] = trArgs(this, 'setScale', 2, arguments); trSet(this, 'setScale', 3, [sx, 0, 0, sy, 0, 0], 0, [sx, sy]); }
    setRotate(a, cx, cy) {
      [a, cx, cy] = trArgs(this, 'setRotate', 3, arguments);
      trSet(this, 'setRotate', 4, rotateMatrix(a, cx, cy), a, [a, cx, cy]);
    }
    setSkewX(a) { [a] = trArgs(this, 'setSkewX', 1, arguments); trSet(this, 'setSkewX', 5, [1, 0, Math.tan(rad(a)), 1, 0, 0], a, [a]); }
    setSkewY(a) { [a] = trArgs(this, 'setSkewY', 1, arguments); trSet(this, 'setSkewY', 6, [1, Math.tan(rad(a)), 0, 1, 0, 0], a, [a]); }
  }
  constants(SVGTransform, {
    SVG_TRANSFORM_UNKNOWN: 0, SVG_TRANSFORM_MATRIX: 1, SVG_TRANSFORM_TRANSLATE: 2, SVG_TRANSFORM_SCALE: 3,
    SVG_TRANSFORM_ROTATE: 4, SVG_TRANSFORM_SKEWX: 5, SVG_TRANSFORM_SKEWY: 6,
  });
  tag(SVGTransform, 'SVGTransform');
  // fromMatrixArg is the values of the SVGMatrix argument of method m of
  // interface iface.
  const fromMatrixArg = (args, m, iface) => {
    const pre = `Failed to execute '${m}' on '${iface}': `;
    needArgs(1, args.length, pre);
    return mxValues(args[0], pre).slice();
  };
  const newTransform = (type, vals, angle, args) => {
    const t = new SVGTransform(KEY);
    const matrix = newMatrix(vals);
    MX.get(matrix).t = t;
    TR.set(t, { type, angle, args, matrix });
    return t;
  };
  const transformString = (t) => {
    const st = TR.get(t);
    const [a, b, c, d, e, f] = trValues(t);
    const m = { a, b, c, d, e, f };
    switch (st.type) {
      case 2: return `translate(${fmt(m.e)} ${fmt(m.f)})`;
      case 3: return `scale(${fmt(m.a)} ${fmt(m.d)})`;
      case 4: {
        const [a, cx, cy] = st.args;
        return cx || cy ? `rotate(${fmt(a)} ${fmt(cx)} ${fmt(cy)})` : `rotate(${fmt(a)})`;
      }
      case 5: return `skewX(${fmt(st.angle)})`;
      case 6: return `skewY(${fmt(st.angle)})`;
      default: return `matrix(${M2D.map((k) => fmt(m[k])).join(' ')})`;
    }
  };
  // parseTransforms parses the SVG transform attribute grammar into
  // [type, matrix, angle, args] entries, or null on a syntax error.
  const TRANSFORM_FN = /(matrix|translate|scale|rotate|skewX|skewY)\s*\(/y;
  const parseTransforms = (s) => {
    if (s == null) return [];
    s = String(s);
    const out = [];
    const n = s.length;
    let i = 0;
    const ws = () => { while (i < n && isWs(s[i])) i++; };
    ws();
    while (i < n) {
      TRANSFORM_FN.lastIndex = i;
      const fm = TRANSFORM_FN.exec(s);
      if (!fm) return null;
      i = TRANSFORM_FN.lastIndex;
      const close = s.indexOf(')', i);
      if (close < 0) return null;
      const args = parseNumbers(s.slice(i, close), true);
      if (!args) return null;
      i = close + 1;
      const k = args.length;
      switch (fm[1]) {
        case 'matrix':
          if (k !== 6) return null;
          out.push([1, args, 0, args]);
          break;
        case 'translate': {
          if (k !== 1 && k !== 2) return null;
          const ty = k === 2 ? args[1] : 0;
          out.push([2, [1, 0, 0, 1, args[0], ty], 0, [args[0], ty]]);
          break;
        }
        case 'scale': {
          if (k !== 1 && k !== 2) return null;
          const sy = k === 2 ? args[1] : args[0];
          out.push([3, [args[0], 0, 0, sy, 0, 0], 0, [args[0], sy]]);
          break;
        }
        case 'rotate': {
          if (k !== 1 && k !== 3) return null;
          const cx = k === 3 ? args[1] : 0, cy = k === 3 ? args[2] : 0;
          out.push([4, rotateMatrix(args[0], cx, cy), args[0], [args[0], cx, cy]]);
          break;
        }
        case 'skewX':
          if (k !== 1) return null;
          out.push([5, [1, 0, Math.tan(rad(args[0])), 1, 0, 0], args[0], args]);
          break;
        case 'skewY':
          if (k !== 1) return null;
          out.push([6, [1, Math.tan(rad(args[0])), 0, 1, 0, 0], args[0], args]);
          break;
      }
      ws();
      if (s[i] === ',') { i++; ws(); }
    }
    return out;
  };

  // ---------------------------------------------------------------- lists
  // A list mirrors an attribute: it is re-parsed into fresh items whenever
  // the attribute changed from outside, and serialized back on mutation.
  const LIST = new WeakMap();
  const LISTNAME = { point: 'SVGPointList', transform: 'SVGTransformList', length: 'SVGLengthList', number: 'SVGNumberList', string: 'SVGStringList' };
  const ITEMNAME = { point: 'SVGPoint', transform: 'SVGTransform', length: 'SVGLength', number: 'SVGNumber' };
  const listState = (o) => LIST.get(o) || (() => { throw new TypeError('Illegal invocation'); })();
  const KINDS = {
    point: {
      parse(s) {
        const v = s == null ? [] : parseNumbers(s, false);
        if (!v) return [];
        const out = [];
        for (let i = 0; i + 1 < v.length; i += 2) out.push(newPoint(v[i], v[i + 1]));
        return out;
      },
      serialize: (items) => items.map((p) => { const st = PT.get(p); return fmt(st.x) + ' ' + fmt(st.y); }).join(' '),
      accepts: (v) => PT.has(v),
      copy: (p) => { const st = PT.get(p); return newPoint(st.x, st.y); },
      fresh: (p) => !PT.get(p).bound,
    },
    transform: {
      parse(s) {
        const v = parseTransforms(s);
        return v ? v.map(([type, vals, angle, args]) => newTransform(type, vals, angle, args)) : [];
      },
      serialize: (items) => items.map(transformString).join(' '),
      accepts: (v) => v instanceof SVGTransform,
      copy(t) { const st = TR.get(t); return newTransform(st.type, trValues(t), st.angle, st.args); },
      fresh: () => true,
    },
    length: {
      parse(s, st) {
        if (s == null) return [];
        const parts = String(s).trim().split(/[\s,]+/).filter((p) => p !== '');
        const out = [];
        for (const p of parts) {
          const l = parseLength(p);
          if (!l) return [];
          out.push(newLength({ unit: l.unit, v: l.v, ctx: st.el, dir: st.dir }));
        }
        return out;
      },
      serialize: (items) => items.map((l) => l.valueAsString).join(' '),
      accepts: (v) => v instanceof SVGLength,
      copy(l, st) { const r = lenRead(LEN.get(l)); return newLength({ unit: r.unit, v: r.v, ctx: st.el, dir: st.dir }); },
      fresh: (l) => !LEN.get(l).el,
    },
    number: {
      parse(s) {
        const v = s == null ? [] : parseNumbers(s, false);
        return v ? v.map(newNumber) : [];
      },
      serialize: (items) => items.map((n) => fmt(n.value)).join(' '),
      accepts: (v) => v instanceof SVGNumber,
      copy: (n) => newNumber(n.value),
      fresh: () => true,
    },
    string: {
      parse(s, st) {
        if (s == null) return [];
        if (st.comma) return String(s).split(',').map((t) => t.replace(/^[\s]+|[\s]+$/g, ''));
        return String(s).split(/[\s]+/).filter((t) => t !== '');
      },
      serialize: (items, st) => items.join(st.comma ? ',' : ' '),
    },
  };
  const syncList = (st) => {
    const cur = attr(st.el, st.attr);
    if (st.items && cur === st.synced) return;
    if (st.items) for (const it of st.items) orphan(it);
    st.items = KINDS[st.kind].parse(cur, st);
    for (const it of st.items) adopt(st, it);
    st.synced = cur;
  };
  const orphan = (it) => {
    if (typeof it !== 'object') return;
    const o = ITEM.get(it);
    if (o) o.list = null;
  };
  const adopt = (st, it) => {
    if (typeof it !== 'object') return;
    const readOnly = st.readOnly || !!(ITEM.get(it) && ITEM.get(it).readOnly);
    ITEM.set(it, { list: st, readOnly });
    if (readOnly) for (const m of [LEN, NUMS, TR]) { const x = m.get(it); if (x) x.readOnly = true; }
  };
  const commitList = (st) => {
    const s = KINDS[st.kind].serialize(st.items, st);
    setA.call(st.el, st.attr, s);
    st.synced = attr(st.el, st.attr);
  };
  const failed = (st, m) => `Failed to execute '${m}' on '${LISTNAME[st.kind]}': `;
  // listWritable checks a write by method m, of item v[0] if given (whose
  // type Chrome's binding checks first).
  const listWritable = (st, m, ...v) => {
    if (v.length && st.kind !== 'string' && !KINDS[st.kind].accepts(v[0])) {
      throw new TypeError(`${failed(st, m)}parameter 1 is not of type '${ITEMNAME[st.kind]}'.`);
    }
    if (st.readOnly) throw readOnlyError(failed(st, m));
    syncList(st);
  };
  // prepare returns the item to insert: the object itself, or a copy when it
  // already belongs to a list or is read-only.
  const prepare = (st, v, m) => {
    const kind = KINDS[st.kind];
    if (st.kind === 'string') return String(v);
    if (!kind.accepts(v)) throw new TypeError(`${failed(st, m)}parameter 1 is not of type '${ITEMNAME[st.kind]}'.`);
    const own = ITEM.get(v);
    if ((own && (own.list || own.readOnly)) || !kind.fresh(v)) return kind.copy(v, st);
    return v;
  };
  const checkIndex = (st, i, max, m) => {
    i = Number(i) >>> 0;
    if (i >= max) throw indexError(i, max, failed(st, m));
    return i;
  };
  const listClass = (name) => {
    const cls = { [name]: class {
      constructor(k) { guardNew(k); }
      get length() { const st = listState(this); syncList(st); return st.items.length; }
      get numberOfItems() { return this.length; }
      clear() {
        const st = listState(this);
        listWritable(st, 'clear');
        for (const it of st.items) orphan(it);
        st.items = [];
        if (st.kind === 'string') { remA.call(st.el, st.attr); st.synced = null; } else commitList(st);
      }
      initialize(v) {
        const st = listState(this);
        listWritable(st, 'initialize', v);
        const item = prepare(st, v, 'initialize');
        for (const it of st.items) orphan(it);
        st.items = [item];
        adopt(st, item);
        commitList(st);
        return item;
      }
      getItem(i) {
        const st = listState(this);
        syncList(st);
        return st.items[checkIndex(st, i, st.items.length, 'getItem')];
      }
      insertItemBefore(v, i) {
        const st = listState(this);
        listWritable(st, 'insertItemBefore', v);
        const item = prepare(st, v, 'insertItemBefore');
        i = Math.min(Number(i) >>> 0, st.items.length);
        st.items.splice(i, 0, item);
        adopt(st, item);
        commitList(st);
        return item;
      }
      replaceItem(v, i) {
        const st = listState(this);
        listWritable(st, 'replaceItem', v);
        i = checkIndex(st, i, st.items.length, 'replaceItem');
        const item = prepare(st, v, 'replaceItem');
        orphan(st.items[i]);
        st.items[i] = item;
        adopt(st, item);
        commitList(st);
        return item;
      }
      removeItem(i) {
        const st = listState(this);
        listWritable(st, 'removeItem');
        i = checkIndex(st, i, st.items.length, 'removeItem');
        const [item] = st.items.splice(i, 1);
        orphan(item);
        commitList(st);
        return item;
      }
      appendItem(v) {
        const st = listState(this);
        listWritable(st, 'appendItem', v);
        const item = prepare(st, v, 'appendItem');
        st.items.push(item);
        adopt(st, item);
        commitList(st);
        return item;
      }
    } }[name];
    tag(cls, name);
    defineGlobal(name, cls);
    return cls;
  };
  const SVGPointList = listClass('SVGPointList');
  const SVGTransformList = listClass('SVGTransformList');
  const SVGLengthList = listClass('SVGLengthList');
  const SVGNumberList = listClass('SVGNumberList');
  const SVGStringList = listClass('SVGStringList');
  method(SVGTransformList.prototype, 'createSVGTransformFromMatrix', function (matrix) {
    listState(this);
    const v = fromMatrixArg(arguments, 'createSVGTransformFromMatrix', 'SVGTransformList');
    return newTransform(1, v, 0, v);
  });
  method(SVGTransformList.prototype, 'consolidate', function () {
    const st = listState(this);
    listWritable(st, 'consolidate');
    if (st.items.length === 0) return null;
    let m = [1, 0, 0, 1, 0, 0];
    for (const t of st.items) m = mul(m, trValues(t));
    const item = newTransform(1, m, 0, m);
    for (const it of st.items) orphan(it);
    st.items = [item];
    adopt(st, item);
    commitList(st);
    return item;
  });
  // A list has indexed properties: list[i] is getItem(i), and setting it
  // replaces the item.
  const { replaceItem } = SVGTransformList.prototype;
  const listLength = (o) => { const st = listState(o); syncList(st); return st.items.length; };
  const listItem = (o, i) => listState(o).items[i];
  const listSet = (o, i, v) => {
    const st = listState(o);
    const pre = `Failed to set an indexed property [${i}] on '${LISTNAME[st.kind]}': `;
    if (st.kind !== 'string' && !KINDS[st.kind].accepts(v)) throw new TypeError(pre + `parameter 2 is not of type '${ITEMNAME[st.kind]}'.`);
    if (st.readOnly) throw new DOMException(pre + 'This object is read-only.', 'NoModificationAllowedError');
    syncList(st);
    if (i >= st.items.length) throw new DOMException(pre + `The index provided (${i}) is greater than the maximum bound (${st.items.length}).`, 'IndexSizeError');
    replaceItem.call(o, v, i);
  };
  const newList = (cls, st) => {
    const o = N.indexedList(cls.prototype, listLength, listItem, listSet);
    LIST.set(o, st);
    return o;
  };
  const LISTCLS = { point: SVGPointList, transform: SVGTransformList, length: SVGLengthList, number: SVGNumberList, string: SVGStringList };
  const list = (el, name, kind, opts, readOnly) => cached(el, `list:${name}:${readOnly ? 'anim' : 'base'}`, () =>
    newList(LISTCLS[kind], Object.assign({ el, attr: name, kind, readOnly: !!readOnly }, opts)));
  const animatedListClass = (name) => {
    const cls = class {
      constructor(k) { guardNew(k); }
      get baseVal() { return ANIM.get(this).base; }
      get animVal() { return ANIM.get(this).anim; }
    };
    Object.defineProperty(cls, 'name', { value: name });
    tag(cls, name);
    defineGlobal(name, cls);
    return cls;
  };
  const SVGAnimatedTransformList = animatedListClass('SVGAnimatedTransformList');
  const SVGAnimatedLengthList = animatedListClass('SVGAnimatedLengthList');
  const SVGAnimatedNumberList = animatedListClass('SVGAnimatedNumberList');
  const animatedList = (el, name, kind, cls, opts) => cached(el, 'alist:' + name, () => {
    const o = new cls(KEY);
    ANIM.set(o, { base: list(el, name, kind, opts, false), anim: list(el, name, kind, opts, true) });
    return o;
  });

  // ---------------------------------------------------------------- geometry
  // Affine matrices are [a, b, c, d, e, f].
  const ID = [1, 0, 0, 1, 0, 0];
  const mul = (m, n) => [
    m[0] * n[0] + m[2] * n[1], m[1] * n[0] + m[3] * n[1],
    m[0] * n[2] + m[2] * n[3], m[1] * n[2] + m[3] * n[3],
    m[0] * n[4] + m[2] * n[5] + m[4], m[1] * n[4] + m[3] * n[5] + m[5],
  ];
  const apply = (m, x, y) => [m[0] * x + m[2] * y + m[4], m[1] * x + m[3] * y + m[5]];
  const transformOf = (el) => {
    const t = parseTransforms(attr(el, 'transform'));
    let m = ID;
    if (t) for (const [, v] of t) m = mul(m, v);
    return m;
  };
  // Boxes are [minX, minY, maxX, maxY] or null for no geometry.
  const addPoint = (b, x, y) => {
    if (!b) return [x, y, x, y];
    if (x < b[0]) b[0] = x;
    if (y < b[1]) b[1] = y;
    if (x > b[2]) b[2] = x;
    if (y > b[3]) b[3] = y;
    return b;
  };
  const union = (a, b) => (!b ? a : !a ? b.slice() : [Math.min(a[0], b[0]), Math.min(a[1], b[1]), Math.max(a[2], b[2]), Math.max(a[3], b[3])]);
  const transformBox = (b, m) => {
    if (!b) return null;
    let r = null;
    for (const [x, y] of [[b[0], b[1]], [b[2], b[1]], [b[0], b[3]], [b[2], b[3]]]) {
      const p = apply(m, x, y);
      r = addPoint(r, p[0], p[1]);
    }
    return r;
  };
  const num = (el, name, dir, def) => lengthValue(el, name, dir, def || '0');

  // Path data: absolute segments { t: 'L'|'C'|'Q'|'A'|'M', ... }.
  const parsePath = (d) => {
    const segs = [];
    if (d == null) return segs;
    const s = String(d), n = s.length;
    let i = 0;
    const skip = () => { while (i < n && isWs(s[i])) i++; };
    const sep = () => { skip(); if (s[i] === ',') { i++; skip(); } };
    const number = () => {
      sep();
      NUM.lastIndex = i;
      const m = NUM.exec(s);
      if (!m) return null;
      i = NUM.lastIndex;
      return Number(m[0]);
    };
    const flag = () => {
      sep();
      const c = s[i];
      if (c === '0' || c === '1') { i++; return c === '1'; }
      return null;
    };
    let x = 0, y = 0, sx = 0, sy = 0, cmd = '', prevCtrl = null, prevCmd = '';
    skip();
    while (i < n) {
      const c = s[i];
      if (/[MmZzLlHhVvCcSsQqTtAa]/.test(c)) {
        cmd = c; i++;
      } else if (cmd === '' || cmd === 'Z' || cmd === 'z') {
        break;
      } else if (cmd === 'M') cmd = 'L';
      else if (cmd === 'm') cmd = 'l';
      if (segs.length === 0 && cmd !== 'M' && cmd !== 'm') break;
      const rel = cmd === cmd.toLowerCase();
      const ox = rel ? x : 0, oy = rel ? y : 0;
      const up = cmd.toUpperCase();
      let ctrl = null;
      if (up === 'Z') {
        segs.push({ t: 'L', x0: x, y0: y, x: sx, y: sy, close: true });
        x = sx; y = sy;
      } else if (up === 'M' || up === 'L' || up === 'T') {
        const a = number(), b = a === null ? null : number();
        if (b === null) break;
        const nx = a + ox, ny = b + oy;
        if (up === 'M') { segs.push({ t: 'M', x: nx, y: ny }); sx = nx; sy = ny; }
        else if (up === 'L') segs.push({ t: 'L', x0: x, y0: y, x: nx, y: ny });
        else {
          const cx = prevCtrl && (prevCmd === 'Q' || prevCmd === 'T') ? 2 * x - prevCtrl[0] : x;
          const cy = prevCtrl && (prevCmd === 'Q' || prevCmd === 'T') ? 2 * y - prevCtrl[1] : y;
          segs.push({ t: 'Q', x0: x, y0: y, x1: cx, y1: cy, x: nx, y: ny });
          ctrl = [cx, cy];
        }
        x = nx; y = ny;
      } else if (up === 'H' || up === 'V') {
        const a = number();
        if (a === null) break;
        const nx = up === 'H' ? a + ox : x, ny = up === 'V' ? a + oy : y;
        segs.push({ t: 'L', x0: x, y0: y, x: nx, y: ny });
        x = nx; y = ny;
      } else if (up === 'C' || up === 'S' || up === 'Q') {
        const want = up === 'C' ? 6 : 4;
        const v = [];
        for (let k = 0; k < want; k++) {
          const a = number();
          if (a === null) break;
          v.push(a + (k % 2 === 0 ? ox : oy));
        }
        if (v.length < want) break;
        if (up === 'C') {
          segs.push({ t: 'C', x0: x, y0: y, x1: v[0], y1: v[1], x2: v[2], y2: v[3], x: v[4], y: v[5] });
          ctrl = [v[2], v[3]];
        } else if (up === 'S') {
          const cx = prevCtrl && (prevCmd === 'C' || prevCmd === 'S') ? 2 * x - prevCtrl[0] : x;
          const cy = prevCtrl && (prevCmd === 'C' || prevCmd === 'S') ? 2 * y - prevCtrl[1] : y;
          segs.push({ t: 'C', x0: x, y0: y, x1: cx, y1: cy, x2: v[0], y2: v[1], x: v[2], y: v[3] });
          ctrl = [v[0], v[1]];
        } else {
          segs.push({ t: 'Q', x0: x, y0: y, x1: v[0], y1: v[1], x: v[2], y: v[3] });
          ctrl = [v[0], v[1]];
        }
        x = v[want - 2]; y = v[want - 1];
      } else if (up === 'A') {
        const rx = number(), ry = rx === null ? null : number(), phi = ry === null ? null : number();
        const fa = phi === null ? null : flag(), fs = fa === null ? null : flag();
        const ex = fs === null ? null : number(), ey = ex === null ? null : number();
        if (ey === null) break;
        const nx = ex + ox, ny = ey + oy;
        if (rx === 0 || ry === 0) segs.push({ t: 'L', x0: x, y0: y, x: nx, y: ny });
        else if (nx !== x || ny !== y) segs.push(arcSegment(x, y, rx, ry, phi, fa, fs, nx, ny));
        x = nx; y = ny;
      }
      prevCtrl = ctrl;
      prevCmd = up;
      sep();
    }
    return segs;
  };
  // arcSegment converts an endpoint-parameterized arc to center form.
  const arcSegment = (x1, y1, rx, ry, phiDeg, fa, fs, x2, y2) => {
    rx = Math.abs(rx); ry = Math.abs(ry);
    const phi = rad(phiDeg), cos = Math.cos(phi), sin = Math.sin(phi);
    const dx = (x1 - x2) / 2, dy = (y1 - y2) / 2;
    const xp = cos * dx + sin * dy, yp = -sin * dx + cos * dy;
    const lambda = (xp * xp) / (rx * rx) + (yp * yp) / (ry * ry);
    if (lambda > 1) { const k = Math.sqrt(lambda); rx *= k; ry *= k; }
    const numr = rx * rx * ry * ry - rx * rx * yp * yp - ry * ry * xp * xp;
    const den = rx * rx * yp * yp + ry * ry * xp * xp;
    let coef = den === 0 ? 0 : Math.sqrt(Math.max(0, numr / den));
    if (fa === fs) coef = -coef;
    const cxp = (coef * rx * yp) / ry, cyp = (-coef * ry * xp) / rx;
    const cx = cos * cxp - sin * cyp + (x1 + x2) / 2, cy = sin * cxp + cos * cyp + (y1 + y2) / 2;
    const angle = (ux, uy, vx, vy) => Math.atan2(ux * vy - uy * vx, ux * vx + uy * vy);
    const ux = (xp - cxp) / rx, uy = (yp - cyp) / ry;
    const th1 = angle(1, 0, ux, uy);
    let dth = angle(ux, uy, (-xp - cxp) / rx, (-yp - cyp) / ry);
    if (!fs && dth > 0) dth -= 2 * Math.PI;
    else if (fs && dth < 0) dth += 2 * Math.PI;
    return { t: 'A', x0: x1, y0: y1, x: x2, y: y2, cx, cy, rx, ry, cos, sin, th1, dth };
  };
  const arcPoint = (s, th) => {
    const ct = Math.cos(th), st = Math.sin(th);
    return [s.cx + s.rx * ct * s.cos - s.ry * st * s.sin, s.cy + s.rx * ct * s.sin + s.ry * st * s.cos];
  };
  const segPoint = (s, t) => {
    const u = 1 - t;
    switch (s.t) {
      case 'L': return [s.x0 + (s.x - s.x0) * t, s.y0 + (s.y - s.y0) * t];
      case 'Q': return [u * u * s.x0 + 2 * u * t * s.x1 + t * t * s.x, u * u * s.y0 + 2 * u * t * s.y1 + t * t * s.y];
      case 'C': return [
        u * u * u * s.x0 + 3 * u * u * t * s.x1 + 3 * u * t * t * s.x2 + t * t * t * s.x,
        u * u * u * s.y0 + 3 * u * u * t * s.y1 + 3 * u * t * t * s.y2 + t * t * t * s.y,
      ];
      case 'A': return arcPoint(s, s.th1 + s.dth * t);
    }
    return [s.x, s.y];
  };
  const quadRoots = (a, b, c) => {
    if (Math.abs(a) < 1e-12) return Math.abs(b) < 1e-12 ? [] : [-c / b];
    const disc = b * b - 4 * a * c;
    if (disc < 0) return [];
    const r = Math.sqrt(disc);
    return [(-b + r) / (2 * a), (-b - r) / (2 * a)];
  };
  const segBox = (b, s) => {
    if (s.t === 'M') return addPoint(b, s.x, s.y);
    b = addPoint(b, s.x0, s.y0);
    b = addPoint(b, s.x, s.y);
    const ts = [];
    if (s.t === 'Q') {
      for (const [p0, p1, p2] of [[s.x0, s.x1, s.x], [s.y0, s.y1, s.y]]) {
        const d = p0 - 2 * p1 + p2;
        if (d !== 0) ts.push((p0 - p1) / d);
      }
    } else if (s.t === 'C') {
      for (const [p0, p1, p2, p3] of [[s.x0, s.x1, s.x2, s.x], [s.y0, s.y1, s.y2, s.y]]) {
        ts.push(...quadRoots(p3 - 3 * p2 + 3 * p1 - p0, 2 * (p2 - 2 * p1 + p0), p1 - p0));
      }
    } else if (s.t === 'A') {
      const cands = [Math.atan2(-s.ry * s.sin, s.rx * s.cos), Math.atan2(s.ry * s.cos, s.rx * s.sin)];
      for (const c of cands) {
        for (const th of [c, c + Math.PI]) {
          let d = th - s.th1;
          const sweep = Math.abs(s.dth);
          d = s.dth >= 0 ? d : -d;
          d = ((d % (2 * Math.PI)) + 2 * Math.PI) % (2 * Math.PI);
          if (d <= sweep) ts.push(d / sweep);
        }
      }
    }
    for (const t of ts) {
      if (t > 0 && t < 1) { const p = segPoint(s, t); b = addPoint(b, p[0], p[1]); }
    }
    return b;
  };
  // Flattened polylines for length measurement.
  const STEPS = 512;
  const flatten = (segs) => {
    const pieces = []; // [x0, y0, x1, y1, len]
    for (const s of segs) {
      if (s.t === 'M') continue;
      const n = s.t === 'L' ? 1 : STEPS;
      let prev = [s.x0, s.y0];
      for (let k = 1; k <= n; k++) {
        const p = k === n ? [s.x, s.y] : segPoint(s, k / n);
        pieces.push([prev[0], prev[1], p[0], p[1], Math.hypot(p[0] - prev[0], p[1] - prev[1])]);
        prev = p;
      }
    }
    return pieces;
  };
  const shapeSegments = (el) => {
    const L = (x0, y0, x, y) => ({ t: 'L', x0, y0, x, y });
    switch (el.localName) {
      case 'path': return parsePath(attr(el, 'd'));
      case 'line': {
        const x1 = num(el, 'x1', 'x'), y1 = num(el, 'y1', 'y'), x2 = num(el, 'x2', 'x'), y2 = num(el, 'y2', 'y');
        return [{ t: 'M', x: x1, y: y1 }, L(x1, y1, x2, y2)];
      }
      case 'polyline': case 'polygon': {
        const pts = KINDS.point.parse(attr(el, 'points')).map((p) => { const st = PT.get(p); return [st.x, st.y]; });
        if (!pts.length) return [];
        const segs = [{ t: 'M', x: pts[0][0], y: pts[0][1] }];
        for (let i = 1; i < pts.length; i++) segs.push(L(pts[i - 1][0], pts[i - 1][1], pts[i][0], pts[i][1]));
        if (el.localName === 'polygon' && pts.length > 1) segs.push(L(pts[pts.length - 1][0], pts[pts.length - 1][1], pts[0][0], pts[0][1]));
        return segs;
      }
      case 'rect': {
        const x = num(el, 'x', 'x'), y = num(el, 'y', 'y'), w = num(el, 'width', 'x'), h = num(el, 'height', 'y');
        if (!(w > 0 && h > 0)) return [];
        let rx = parseLength(attr(el, 'rx')) ? num(el, 'rx', 'x') : null;
        let ry = parseLength(attr(el, 'ry')) ? num(el, 'ry', 'y') : null;
        if (rx === null) rx = ry === null ? 0 : ry;
        if (ry === null) ry = rx;
        rx = Math.max(0, Math.min(rx, w / 2)); ry = Math.max(0, Math.min(ry, h / 2));
        if (!rx || !ry) {
          return [{ t: 'M', x, y }, L(x, y, x + w, y), L(x + w, y, x + w, y + h), L(x + w, y + h, x, y + h), L(x, y + h, x, y)];
        }
        const A = (x0, y0, x1, y1) => arcSegment(x0, y0, rx, ry, 0, false, true, x1, y1);
        return [{ t: 'M', x: x + rx, y }, L(x + rx, y, x + w - rx, y), A(x + w - rx, y, x + w, y + ry),
          L(x + w, y + ry, x + w, y + h - ry), A(x + w, y + h - ry, x + w - rx, y + h),
          L(x + w - rx, y + h, x + rx, y + h), A(x + rx, y + h, x, y + h - ry), L(x, y + h - ry, x, y + ry), A(x, y + ry, x + rx, y)];
      }
      case 'circle': case 'ellipse': {
        const cx = num(el, 'cx', 'x'), cy = num(el, 'cy', 'y');
        let rx, ry;
        if (el.localName === 'circle') rx = ry = num(el, 'r', '');
        else {
          rx = parseLength(attr(el, 'rx')) ? num(el, 'rx', 'x') : null;
          ry = parseLength(attr(el, 'ry')) ? num(el, 'ry', 'y') : null;
          if (rx === null) rx = ry === null ? 0 : ry;
          if (ry === null) ry = rx;
        }
        if (!(rx > 0 && ry > 0)) return [];
        const A = (x0, y0, x1, y1) => arcSegment(x0, y0, rx, ry, 0, false, true, x1, y1);
        return [{ t: 'M', x: cx + rx, y: cy }, A(cx + rx, cy, cx, cy + ry), A(cx, cy + ry, cx - rx, cy),
          A(cx - rx, cy, cx, cy - ry), A(cx, cy - ry, cx + rx, cy)];
      }
    }
    return [];
  };
  const NON_RENDERED = new Set(['defs', 'title', 'desc', 'metadata', 'linearGradient', 'radialGradient', 'pattern',
    'clipPath', 'mask', 'marker', 'symbol', 'style', 'script', 'filter', 'stop', 'view', 'switch']);
  // ownBox computes an element's bounding box in its user space, without
  // its own transform. depth bounds <use> recursion.
  const ownBox = (el, depth) => {
    if (!isSVG(el)) return null;
    switch (el.localName) {
      case 'rect': case 'image': case 'foreignObject': {
        const x = num(el, 'x', 'x'), y = num(el, 'y', 'y');
        const w = Math.max(0, num(el, 'width', 'x')), h = Math.max(0, num(el, 'height', 'y'));
        if (el.localName === 'image' && !(w > 0 && h > 0)) return null;
        return [x, y, x + w, y + h];
      }
      case 'circle': case 'ellipse': {
        const segs = shapeSegments(el);
        if (!segs.length) {
          const cx = num(el, 'cx', 'x'), cy = num(el, 'cy', 'y');
          return [cx, cy, cx, cy];
        }
        const cx = num(el, 'cx', 'x'), cy = num(el, 'cy', 'y');
        const s = segs[1];
        return [cx - s.rx, cy - s.ry, cx + s.rx, cy + s.ry];
      }
      case 'line': case 'polyline': case 'polygon': case 'path': {
        let b = null;
        for (const s of shapeSegments(el)) b = segBox(b, s);
        return b;
      }
      case 'text': case 'tspan': case 'textPath':
        return textBox(el);
      case 'switch':
        return null;
      case 'use': {
        if (depth > 16) return null;
        const id = (animatedHref(el).baseVal || '').replace(/^#/, '');
        const ref = id && el.ownerDocument ? el.ownerDocument.getElementById(id) : null;
        if (!ref || ref === el || ref.contains(el)) return null;
        const b = transformBox(ownBox(ref, depth + 1), transformOf(ref));
        return transformBox(b, [1, 0, 0, 1, num(el, 'x', 'x'), num(el, 'y', 'y')]);
      }
    }
    return childrenBox(el, depth);
  };
  const childrenBox = (el, depth) => {
    let b = null;
    for (let c = el.firstElementChild; c; c = c.nextElementSibling) {
      if (!isSVG(c) || NON_RENDERED.has(c.localName) && c.localName !== 'switch' || isHiddenSelf(c)) continue;
      let m = transformOf(c);
      if (c.localName === 'svg') m = mul(m, mul([1, 0, 0, 1, num(c, 'x', 'x'), num(c, 'y', 'y')], viewBoxTransform(c)));
      b = union(b, transformBox(ownBox(c, depth), m));
    }
    return b;
  };
  const isHiddenSelf = (el) => styleValue(el, 'display').trim() === 'none' || (attr(el, 'display') || '').trim() === 'none';
  const viewBoxTransform = (svg) => {
    const vb = parseViewBox(attr(svg, 'viewBox'));
    if (!vb || !(vb[2] > 0 && vb[3] > 0)) return ID;
    const w = lengthValue(svg, 'width', 'x', '100%'), h = lengthValue(svg, 'height', 'y', '100%');
    let sx = w / vb[2], sy = h / vb[3];
    const par = parsePAR(attr(svg, 'preserveAspectRatio'));
    let tx = -vb[0] * sx, ty = -vb[1] * sy;
    if (par.align !== 1) {
      const s = par.meetOrSlice === 2 ? Math.max(sx, sy) : Math.min(sx, sy);
      sx = sy = s;
      tx = -vb[0] * s; ty = -vb[1] * s;
      const name = ALIGNS[par.align];
      const fx = name.includes('xMid') ? 0.5 : name.includes('xMax') ? 1 : 0;
      const fy = name.includes('YMid') ? 0.5 : name.includes('YMax') ? 1 : 0;
      tx += (w - vb[2] * s) * fx; ty += (h - vb[3] * s) * fy;
    }
    return [sx, 0, 0, sy, tx, ty];
  };
  const toSVGRect = (b) => (b ? newRect(b[0], b[1], b[2] - b[0], b[3] - b[1]) : newRect(0, 0, 0, 0));

  // ---------------------------------------------------------------- text
  // Fallback metrics: 0.6em advances, 1em for wide (CJK, emoji) glyphs; a
  // line box from 0.8em above the baseline to 0.2em below.
  const wide = (cp) => cp >= 0x2e80 || (cp >= 0x1100 && cp <= 0x115f) || (cp >= 0x2600 && cp <= 0x27bf);
  // textLayout lays out the glyphs of the <text> element containing el.
  const textRoot = (el) => {
    for (let p = el; p && isSVG(p); p = p.parentNode) if (p.localName === 'text') return p;
    return el;
  };
  const lengthsOf = (el, name, dir) => {
    const s = attr(el, name);
    if (s == null) return [];
    const out = [];
    for (const part of String(s).trim().split(/[\s,]+/)) {
      const l = parseLength(part);
      if (!l) return [];
      out.push(toUser(l.unit, l.v, el, dir));
    }
    return out;
  };
  const textLayout = (root) => {
    const glyphs = [];
    let pendingSpace = false, started = false;
    const walk = (el) => {
      if (isHiddenSelf(el)) return;
      const fs = fontSizeOf(el);
      const pos = { el, x: lengthsOf(el, 'x', 'x'), y: lengthsOf(el, 'y', 'y'), dx: lengthsOf(el, 'dx', 'x'), dy: lengthsOf(el, 'dy', 'y'), n: 0 };
      for (let c = el.firstChild; c; c = c.nextSibling) {
        if (c.nodeType === 3 || c.nodeType === 4) {
          for (const ch of String(c.data)) {
            if (isWs(ch)) { pendingSpace = started; continue; }
            if (pendingSpace) { glyphs.push({ ch: ' ', el, fs, pos: null, owners: owners(el) }); pendingSpace = false; }
            glyphs.push({ ch, el, fs, pos, owners: owners(el) });
            started = true;
          }
        } else if (isSVGTag(c, 'tspan', 'textPath', 'a')) walk(c);
      }
    };
    const owners = (el) => {
      const s = new Set();
      for (let p = el; p && p !== root.parentNode; p = p.parentNode) s.add(p);
      return s;
    };
    walk(root);
    let x = 0, y = 0;
    const chunks = [];
    let chunk = null;
    for (const g of glyphs) {
      const cp = g.ch.codePointAt(0);
      g.adv = (wide(cp) ? 1 : 0.6) * g.fs;
      g.units = g.ch.length;
      let abs = false;
      if (g.pos) {
        const p = g.pos, k = p.n++;
        if (k < p.x.length) { x = p.x[k]; abs = true; }
        if (k < p.y.length) y = p.y[k];
        if (k < p.dx.length) x += p.dx[k];
        if (k < p.dy.length) y += p.dy[k];
      }
      if (abs || !chunk) { chunk = { glyphs: [], start: x }; chunks.push(chunk); }
      g.x = x; g.y = y;
      x += g.adv;
      chunk.glyphs.push(g);
    }
    const anchor = inheritedProp(root, 'text-anchor', 'start');
    for (const c of chunks) {
      if (!c.glyphs.length) continue;
      const last = c.glyphs[c.glyphs.length - 1];
      const width = last.x + last.adv - c.glyphs[0].x;
      const shift = anchor === 'middle' ? -width / 2 : anchor === 'end' ? -width : 0;
      for (const g of c.glyphs) g.x += shift;
    }
    return glyphs;
  };
  const ownedGlyphs = (el) => {
    if (!el.isConnected || isHidden(el)) return [];
    return textLayout(textRoot(el)).filter((g) => g.owners.has(el));
  };
  const textBox = (el) => {
    let b = null;
    for (const g of ownedGlyphs(el)) {
      b = addPoint(b, g.x, g.y - 0.8 * g.fs);
      b = addPoint(b, g.x + g.adv, g.y + 0.2 * g.fs);
    }
    return b;
  };
  const charCount = (el) => ownedGlyphs(el).reduce((n, g) => n + g.units, 0);
  // glyphsInRange returns the glyphs overlapping UTF-16 range [from, to).
  const glyphsInRange = (glyphs, from, to) => {
    const out = [];
    let i = 0;
    for (const g of glyphs) {
      if (i < to && i + g.units > from) out.push(g);
      i += g.units;
    }
    return out;
  };
  const glyphAt = (el, i, m) => {
    const glyphs = ownedGlyphs(el);
    const n = glyphs.reduce((k, g) => k + g.units, 0);
    i = Number(i) >>> 0;
    if (i >= n) throw indexError(i, n, `Failed to execute '${m}' on 'SVGTextContentElement': `, 'charnum');
    return glyphsInRange(glyphs, i, i + 1)[0];
  };

  // ---------------------------------------------------------------- CTM
  const ctm = (el, screen) => {
    if (!el.isConnected) return newMatrix(ID);
    let m = el.localName === 'svg' ? ID : transformOf(el);
    let outer = el.localName === 'svg' ? el : null;
    for (let p = el.parentNode; p && isSVG(p); p = p.parentNode) {
      if (p.localName === 'svg') {
        m = mul(viewBoxTransform(p), m);
        outer = p;
        if (!screen) break;
        if (viewportOf(p)) m = mul([1, 0, 0, 1, num(p, 'x', 'x'), num(p, 'y', 'y')], m);
        m = mul(transformOf(p), m);
        continue;
      }
      m = mul(transformOf(p), m);
    }
    if (screen && outer && typeof outer.getBoundingClientRect === 'function') {
      const r = outer.getBoundingClientRect();
      m = mul([1, 0, 0, 1, r.left, r.top], m);
    }
    return newMatrix(m);
  };

  // ---------------------------------------------------------------- interfaces
  const P = (name) => (G[name] && G[name].prototype) || null;
  const lengths = (name, specs) => {
    const proto = P(name);
    if (!proto) return;
    for (const [prop, dir, def, attrName] of specs) {
      accessor(proto, prop, function () { return animatedLength(this, attrName || prop, dir, def); });
    }
  };
  const enums = (name, specs) => {
    const proto = P(name);
    if (!proto) return;
    for (const [prop, keywords, def] of specs) {
      accessor(proto, prop, function () { return animatedEnum(this, prop, keywords, def); });
    }
  };
  const UNITS_KW = { userSpaceOnUse: 1, objectBoundingBox: 2 };
  const hrefProp = (name) => { const p = P(name); if (p) accessor(p, 'href', function () { return animatedHref(this); }); };
  const viewBoxProps = (name) => {
    const p = P(name);
    if (!p) return;
    accessor(p, 'viewBox', function () { return animatedViewBox(this); });
    accessor(p, 'preserveAspectRatio', function () { return animatedPAR(this); });
  };
  const transformProp = (name, prop) => {
    const p = P(name);
    if (p) accessor(p, prop, function () { return animatedList(this, prop, 'transform', SVGAnimatedTransformList, {}); });
  };
  const testsProps = (name) => {
    const p = P(name);
    if (!p) return;
    accessor(p, 'requiredExtensions', function () { return list(this, 'requiredExtensions', 'string', {}, false); });
    accessor(p, 'systemLanguage', function () { return list(this, 'systemLanguage', 'string', { comma: true }, false); });
  };

  // SVGElement
  const SE = SVGElement.prototype;
  accessor(SE, 'className', function () { return animatedString(this, 'class'); });
  accessor(SE, 'ownerSVGElement', function () {
    if (this.localName === 'svg' && !viewportOf(this)) return null;
    return viewportOf(this);
  });
  accessor(SE, 'viewportElement', function () { return viewportOf(this); });

  // SVGGraphicsElement
  const GE = SVGGraphicsElement.prototype;
  transformProp('SVGGraphicsElement', 'transform');
  testsProps('SVGGraphicsElement');
  method(GE, 'getBBox', function () { return toSVGRect(ownBox(this, 0)); });
  method(GE, 'getCTM', function () { return ctm(this, false); });
  method(GE, 'getScreenCTM', function () { return ctm(this, true); });

  // SVGGeometryElement
  const GEO = P('SVGGeometryElement');
  accessor(GEO, 'pathLength', function () { return animatedNumber(this, 'pathLength', 0, false); });
  method(GEO, 'getTotalLength', function () {
    return flatten(shapeSegments(this)).reduce((n, p) => n + p[4], 0);
  });
  method(GEO, 'getPointAtLength', function (d) {
    d = Number(d);
    const segs = shapeSegments(this);
    const pieces = flatten(segs);
    if (!pieces.length) {
      const m = segs.find((s) => s.t === 'M');
      return newPoint(m ? m.x : 0, m ? m.y : 0);
    }
    if (!(d > 0)) return newPoint(pieces[0][0], pieces[0][1]);
    for (const p of pieces) {
      if (d <= p[4]) {
        const t = p[4] ? d / p[4] : 0;
        return newPoint(p[0] + (p[2] - p[0]) * t, p[1] + (p[3] - p[1]) * t);
      }
      d -= p[4];
    }
    const last = pieces[pieces.length - 1];
    return newPoint(last[2], last[3]);
  });
  // isPointInFill and isPointInStroke test a point of the element's user
  // space against its flattened shape: the fill by its fill-rule (a point
  // on an edge is in it), the stroke as the band stroke-width wide along the
  // edges (without caps, joins or dashes).
  const subpaths = (el) => {
    const out = [];
    let cur = null;
    for (const sg of shapeSegments(el)) {
      if (sg.t === 'M' || !cur) {
        cur = { pts: [sg.t === 'M' ? [sg.x, sg.y] : [sg.x0, sg.y0]], closed: false };
        out.push(cur);
        if (sg.t === 'M') continue;
      }
      const n = sg.t === 'L' ? 1 : STEPS;
      for (let k = 1; k <= n; k++) cur.pts.push(k === n ? [sg.x, sg.y] : segPoint(sg, k / n));
      if (sg.close) cur.closed = true;
    }
    return out;
  };
  const segDist = (px, py, [ax, ay], [bx, by]) => {
    const dx = bx - ax, dy = by - ay, l2 = dx * dx + dy * dy;
    const t = l2 ? Math.max(0, Math.min(1, ((px - ax) * dx + (py - ay) * dy) / l2)) : 0;
    return Math.hypot(px - (ax + t * dx), py - (ay + t * dy));
  };
  const gcs = getComputedStyle, gpv = CSSStyleDeclaration.prototype.getPropertyValue;
  const styleOf = (el, prop) => {
    const v = el.isConnected && gcs ? String(gpv.call(gcs.call(G, el), prop)).trim() : '';
    return v || attr(el, prop) || '';
  };
  const pointInit = (p, m) => {
    if (p === undefined || p === null) return [0, 0];
    if (typeof p !== 'object' && typeof p !== 'function') {
      throw new TypeError(`Failed to execute '${m}' on 'SVGGeometryElement': The provided value is not of type 'DOMPointInit'.`);
    }
    const r = {};
    for (const k of ['w', 'x', 'y', 'z']) { const v = p[k]; r[k] = v === undefined ? 0 : Number(v); }
    return [r.x, r.y];
  };
  method(GEO, 'isPointInFill', function (point) {
    const [px, py] = pointInit(point, 'isPointInFill');
    const evenOdd = styleOf(this, 'fill-rule') === 'evenodd';
    let wind = 0;
    for (const { pts } of subpaths(this)) {
      for (let i = 0; i < pts.length; i++) {
        const a = pts[i], b = pts[(i + 1) % pts.length];
        if (segDist(px, py, a, b) < 1e-9) return true;
        if (a[1] <= py) {
          if (b[1] > py && (b[0] - a[0]) * (py - a[1]) - (px - a[0]) * (b[1] - a[1]) > 0) wind++;
        } else if (b[1] <= py && (b[0] - a[0]) * (py - a[1]) - (px - a[0]) * (b[1] - a[1]) < 0) wind--;
      }
    }
    return evenOdd ? (wind & 1) === 1 : wind !== 0;
  });
  method(GEO, 'isPointInStroke', function (point) {
    const [px, py] = pointInit(point, 'isPointInStroke');
    let w = parseFloat(styleOf(this, 'stroke-width'));
    if (!Number.isFinite(w)) w = 1;
    for (const { pts, closed } of subpaths(this)) {
      const n = closed ? pts.length : pts.length - 1;
      for (let i = 0; i < n; i++) if (segDist(px, py, pts[i], pts[(i + 1) % pts.length]) <= w / 2) return true;
    }
    return false;
  });

  lengths('SVGRectElement', [['x', 'x', '0'], ['y', 'y', '0'], ['width', 'x', '0'], ['height', 'y', '0'], ['rx', 'x', '0'], ['ry', 'y', '0']]);
  lengths('SVGCircleElement', [['cx', 'x', '0'], ['cy', 'y', '0'], ['r', '', '0']]);
  lengths('SVGEllipseElement', [['cx', 'x', '0'], ['cy', 'y', '0'], ['rx', 'x', '0'], ['ry', 'y', '0']]);
  lengths('SVGLineElement', [['x1', 'x', '0'], ['y1', 'y', '0'], ['x2', 'x', '0'], ['y2', 'y', '0']]);
  for (const name of ['SVGPolylineElement', 'SVGPolygonElement']) {
    const p = P(name);
    if (!p) continue;
    accessor(p, 'points', function () { return list(this, 'points', 'point', {}, false); });
    accessor(p, 'animatedPoints', function () { return list(this, 'points', 'point', {}, true); });
  }
  lengths('SVGSVGElement', [['x', 'x', '0'], ['y', 'y', '0'], ['width', 'x', '100%'], ['height', 'y', '100%']]);
  for (const name of ['SVGUseElement', 'SVGImageElement', 'SVGForeignObjectElement', 'SVGPatternElement']) {
    lengths(name, [['x', 'x', '0'], ['y', 'y', '0'], ['width', 'x', '0'], ['height', 'y', '0']]);
  }
  for (const name of ['SVGUseElement', 'SVGImageElement', 'SVGAElement', 'SVGGradientElement', 'SVGPatternElement', 'SVGTextPathElement']) hrefProp(name);
  if (P('SVGAElement')) accessor(P('SVGAElement'), 'target', function () { return animatedString(this, 'target'); });
  if (P('SVGImageElement')) accessor(P('SVGImageElement'), 'preserveAspectRatio', function () { return animatedPAR(this); });
  for (const name of ['SVGSVGElement', 'SVGSymbolElement', 'SVGMarkerElement', 'SVGPatternElement', 'SVGViewElement']) viewBoxProps(name);

  // Paint servers and resources
  enums('SVGGradientElement', [['gradientUnits', UNITS_KW, 2], ['spreadMethod', { pad: 1, reflect: 2, repeat: 3 }, 1]]);
  transformProp('SVGGradientElement', 'gradientTransform');
  if (SVGGradientElement) constants(SVGGradientElement, { SVG_SPREADMETHOD_UNKNOWN: 0, SVG_SPREADMETHOD_PAD: 1, SVG_SPREADMETHOD_REFLECT: 2, SVG_SPREADMETHOD_REPEAT: 3 });
  lengths('SVGLinearGradientElement', [['x1', 'x', '0%'], ['y1', 'y', '0%'], ['x2', 'x', '100%'], ['y2', 'y', '0%']]);
  lengths('SVGRadialGradientElement', [['cx', 'x', '50%'], ['cy', 'y', '50%'], ['r', '', '50%'], ['fx', 'x', '50%'], ['fy', 'y', '50%'], ['fr', '', '0%']]);
  enums('SVGClipPathElement', [['clipPathUnits', UNITS_KW, 1]]);
  transformProp('SVGClipPathElement', 'transform');
  lengths('SVGMaskElement', [['x', 'x', '-10%'], ['y', 'y', '-10%'], ['width', 'x', '120%'], ['height', 'y', '120%']]);
  enums('SVGMaskElement', [['maskUnits', UNITS_KW, 2], ['maskContentUnits', UNITS_KW, 1]]);
  testsProps('SVGMaskElement');
  lengths('SVGMarkerElement', [['refX', 'x', '0'], ['refY', 'y', '0'], ['markerWidth', 'x', '3'], ['markerHeight', 'y', '3']]);
  enums('SVGMarkerElement', [['markerUnits', { userSpaceOnUse: 1, strokeWidth: 2 }, 2]]);
  if (SVGMarkerElement) {
    constants(SVGMarkerElement, { SVG_MARKERUNITS_UNKNOWN: 0, SVG_MARKERUNITS_USERSPACEONUSE: 1, SVG_MARKERUNITS_STROKEWIDTH: 2, SVG_MARKER_ORIENT_UNKNOWN: 0, SVG_MARKER_ORIENT_AUTO: 1, SVG_MARKER_ORIENT_ANGLE: 2 });
  }
  enums('SVGPatternElement', [['patternUnits', UNITS_KW, 2], ['patternContentUnits', UNITS_KW, 1]]);
  transformProp('SVGPatternElement', 'patternTransform');
  if (P('SVGStopElement')) accessor(P('SVGStopElement'), 'offset', function () { return animatedNumber(this, 'offset', 0, true); });

  // Text
  const TC = P('SVGTextContentElement');
  if (TC) {
    lengths('SVGTextContentElement', [['textLength', 'x', '0']]);
    enums('SVGTextContentElement', [['lengthAdjust', { spacing: 1, spacingAndGlyphs: 2 }, 1]]);
    constants(SVGTextContentElement, { LENGTHADJUST_UNKNOWN: 0, LENGTHADJUST_SPACING: 1, LENGTHADJUST_SPACINGANDGLYPHS: 2 });
    method(TC, 'getNumberOfChars', function () { return charCount(this); });
    method(TC, 'getComputedTextLength', function () { return ownedGlyphs(this).reduce((n, g) => n + g.adv, 0); });
    method(TC, 'getSubStringLength', function (from, count) {
      const glyphs = ownedGlyphs(this);
      const n = glyphs.reduce((k, g) => k + g.units, 0);
      from = Number(from) >>> 0;
      count = Number(count) >>> 0;
      if (from >= n) throw indexError(from, n, 'Failed to execute \'getSubStringLength\' on \'SVGTextContentElement\': ', 'charnum');
      return glyphsInRange(glyphs, from, Math.min(n, from + count)).reduce((k, g) => k + g.adv, 0);
    });
    method(TC, 'getStartPositionOfChar', function (i) { const g = glyphAt(this, i, 'getStartPositionOfChar'); return newPoint(g.x, g.y); });
    method(TC, 'getEndPositionOfChar', function (i) { const g = glyphAt(this, i, 'getEndPositionOfChar'); return newPoint(g.x + g.adv, g.y); });
    method(TC, 'getExtentOfChar', function (i) { const g = glyphAt(this, i, 'getExtentOfChar'); return newRect(g.x, g.y - 0.8 * g.fs, g.adv, g.fs); });
    method(TC, 'getRotationOfChar', function (i) { glyphAt(this, i, 'getRotationOfChar'); return 0; });
    method(TC, 'getCharNumAtPosition', function (p) {
      const x = Number(p && p.x), y = Number(p && p.y);
      let i = 0;
      for (const g of ownedGlyphs(this)) {
        if (x >= g.x && x < g.x + g.adv && y >= g.y - 0.8 * g.fs && y < g.y + 0.2 * g.fs) return i;
        i += g.units;
      }
      return -1;
    });
    method(TC, 'selectSubString', function (i) { glyphAt(this, i, 'selectSubString'); });
  }
  const TP = P('SVGTextPositioningElement');
  if (TP) {
    for (const [prop, dir] of [['x', 'x'], ['y', 'y'], ['dx', 'x'], ['dy', 'y']]) {
      accessor(TP, prop, function () { return animatedList(this, prop, 'length', SVGAnimatedLengthList, { dir }); });
    }
    accessor(TP, 'rotate', function () { return animatedList(this, 'rotate', 'number', SVGAnimatedNumberList, {}); });
  }
  if (P('SVGTextPathElement')) {
    lengths('SVGTextPathElement', [['startOffset', 'x', '0']]);
    enums('SVGTextPathElement', [['method', { align: 1, stretch: 2 }, 1], ['spacing', { auto: 1, exact: 2 }, 2]]);
    constants(SVGTextPathElement, {
      TEXTPATH_METHODTYPE_UNKNOWN: 0, TEXTPATH_METHODTYPE_ALIGN: 1, TEXTPATH_METHODTYPE_STRETCH: 2,
      TEXTPATH_SPACINGTYPE_UNKNOWN: 0, TEXTPATH_SPACINGTYPE_AUTO: 1, TEXTPATH_SPACINGTYPE_EXACT: 2,
    });
  }

  // SVGSVGElement
  const SVGP = SVGSVGElement.prototype;
  method(SVGP, 'createSVGNumber', function () { return newNumber(0); });
  method(SVGP, 'createSVGLength', function () { return newLength({ unit: 1, v: 0 }); });
  method(SVGP, 'createSVGAngle', function () { const a = new SVGAngle(KEY); ANG.set(a, { unit: 1, v: 0 }); return a; });
  method(SVGP, 'createSVGPoint', function () { return newPoint(0, 0); });
  method(SVGP, 'createSVGMatrix', function () { return newMatrix(ID); });
  method(SVGP, 'createSVGRect', function () { return newRect(0, 0, 0, 0); });
  method(SVGP, 'createSVGTransform', function () { return newTransform(1, ID, 0, ID); });
  method(SVGP, 'createSVGTransformFromMatrix', function (matrix) {
    const v = fromMatrixArg(arguments, 'createSVGTransformFromMatrix', 'SVGSVGElement');
    return newTransform(1, v, 0, v);
  });
  method(SVGP, 'getElementById', function (id) {
    id = String(id);
    if (id === '') return null;
    for (const e of this.querySelectorAll('*')) if (e.id === id) return e;
    return null;
  });
  let currentScale = 1;
  accessor(SVGP, 'currentScale', function () { return currentScale; }, function (v) { currentScale = f32(finite(v)); });
  accessor(SVGP, 'currentTranslate', function () { return cached(this, 'currentTranslate', () => newPoint(0, 0, true)); });
  method(SVGP, 'suspendRedraw', function () { return 1; });
  for (const name of ['unsuspendRedraw', 'unsuspendRedrawAll', 'forceRedraw', 'pauseAnimations', 'unpauseAnimations', 'setCurrentTime', 'deselectAll']) {
    method(SVGP, name, function () {});
  }
  method(SVGP, 'animationsPaused', function () { return false; });
  method(SVGP, 'getCurrentTime', function () { return 0; });
  method(SVGP, 'checkIntersection', function () { return false; });
  method(SVGP, 'checkEnclosure', function () { return false; });

  // Globals
  class SVGUnitTypes { constructor() { throw new TypeError('Illegal constructor'); } }
  constants(SVGUnitTypes, { SVG_UNIT_TYPE_UNKNOWN: 0, SVG_UNIT_TYPE_USERSPACEONUSE: 1, SVG_UNIT_TYPE_OBJECTBOUNDINGBOX: 2 });
  for (const [name, cls] of Object.entries({
    SVGLength, SVGAnimatedLength, SVGAngle, SVGNumber, SVGAnimatedNumber, SVGAnimatedEnumeration, SVGAnimatedString,
    SVGRect, SVGAnimatedRect, SVGPreserveAspectRatio, SVGAnimatedPreserveAspectRatio, SVGTransform, SVGUnitTypes,
    SVGPoint, SVGMatrix,
  })) defineGlobal(name, cls);
})
